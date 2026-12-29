package server

import (
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"dinis/pkg/store"
)

// logText collects the lines that DINIS writes to the log during a test.
type logText struct {
	mu   sync.Mutex
	text strings.Builder
}

func (l *logText) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

func (l *logText) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

// captureLog sends the log of DINIS to the returned text until the test ends.
func captureLog(t *testing.T) *logText {
	t.Helper()
	captured := &logText{}
	before := log.Writer()
	log.SetOutput(captured)
	t.Cleanup(func() { log.SetOutput(before) })
	return captured
}

// storeFromDataFile opens a store on a new data file with this content.
func storeFromDataFile(t *testing.T, content string) (*store.Store, string) {
	t.Helper()
	dataPath := filepath.Join(t.TempDir(), "dinis.json")
	if err := os.WriteFile(dataPath, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	st, err := store.NewStore(dataPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, dataPath
}

// historyLimit returns the limit that the latency history of the engine uses. The metric
// dinis_history_hosts_max gives the same number.
func historyLimit(coord *Coordinator) int {
	return coord.pinger.GetTimeseriesStore().Stats().MaxHosts
}

// settingsOutsideTheirRanges is a data file in which each setting with a range is above
// its range, or under it.
const settingsOutsideTheirRanges = `{"cidrs":[],"settings":{"maxMetricHosts":100,"intervalSec":0.1,"timeoutMs":99999,` +
	`"failThreshold":500,"recoveryThreshold":500,"concurrency":50000,"discoveryIntervalMin":999999999,` +
	`"downProbeIntervalSec":999999,"confirmProbeSec":999999,"autoDiscovery":false}}`

// settingsInTheirRanges are the settings that DINIS uses for settingsOutsideTheirRanges:
// the nearest value in each range.
var settingsInTheirRanges = store.AppSettings{
	MaxMetricHosts: 500, IntervalSec: 0.5, TimeoutMs: 30000, FailThreshold: 100,
	RecoveryThreshold: 100, Concurrency: maxConcurrency, DiscoveryIntervalMin: maxDiscoveryIntervalMin,
	DownProbeIntervalSec: 86400, ConfirmProbeSec: 3600, AutoDiscovery: false,
}

// A setting in the data file can be outside its range: an operator changed the file, or an
// older version of DINIS saved the value of the flag -max-metric-hosts as it was. The probe
// engine uses the nearest value in the range. At the start, DINIS also puts that value in
// the store and in the data file. Then the API gives the settings that DINIS uses, and each
// part of DINIS that reads a setting from the store gets the value of the engine.
//
// Before, the store kept the values of the file. With "maxMetricHosts": 100, the API gave
// 100, the log gave the memory for 100 hosts, and the latency history used 500.
func TestSavedSettingsOutsideTheirRangesAreCorrectedAtTheStart(t *testing.T) {
	logged := captureLog(t)
	_, coord, dataPath := newServerFromDataFile(t, []byte(settingsOutsideTheirRanges))

	if got := coord.store.GetSettings(); got != settingsInTheirRanges {
		t.Errorf("the settings in the store are %+v, expected %+v", got, settingsInTheirRanges)
	}
	if got := stateInFile(t, dataPath).Settings; got != settingsInTheirRanges {
		t.Errorf("the settings in the data file are %+v, expected %+v", got, settingsInTheirRanges)
	}
	if got := historyLimit(coord); got != settingsInTheirRanges.MaxMetricHosts {
		t.Errorf("the latency history has a limit of %d hosts, expected %d", got, settingsInTheirRanges.MaxMetricHosts)
	}
	if got := coord.GetDiscoveryStatus().IntervalMin; got != settingsInTheirRanges.DiscoveryIntervalMin {
		t.Errorf("the discovery interval in use is %d minutes, expected %d", got, settingsInTheirRanges.DiscoveryIntervalMin)
	}
	// The log names each setting that DINIS changed, with the two values: one line for each
	// of the 9 settings with a range. autoDiscovery has no range and no line.
	changes := []string{
		"concurrency: 50000 → 10000", "confirmProbeSec: 999999 → 3600",
		"discoveryIntervalMin: 999999999 → 525600", "downProbeIntervalSec: 999999 → 86400",
		"failThreshold: 500 → 100", "intervalSec: 0.1 → 0.5", "maxMetricHosts: 100 → 500",
		"recoveryThreshold: 500 → 100", "timeoutMs: 99999 → 30000",
	}
	for _, want := range changes {
		if !strings.Contains(logged.String(), "DINIS uses the nearest value in the range: "+want+"\n") {
			t.Errorf("expected the log to have a line that ends with %q, got: %s", want, logged.String())
		}
	}
	if got := strings.Count(logged.String(), "A saved setting is outside its range"); got != len(changes) {
		t.Errorf("the log has %d lines about a saved setting outside its range, expected %d: %s", got, len(changes), logged.String())
	}
}

// The settings that DINIS brought into their ranges apply to the run also if DINIS cannot
// save them. The store has them, so the API and the engine agree. The data file does not
// change, and the log says that DINIS could not save.
func TestSavedSettingsOutsideTheirRangesApplyIfDINISCannotSaveThem(t *testing.T) {
	st, dataPath := storeFromDataFile(t, settingsOutsideTheirRanges)
	// Each save fails: a directory has the name of the temporary file of the store
	if err := os.Mkdir(dataPath+".tmp", 0755); err != nil {
		t.Fatal(err)
	}
	logged := captureLog(t)
	coord := NewCoordinator(st)
	t.Cleanup(coord.Stop)

	if got := st.GetSettings(); got != settingsInTheirRanges {
		t.Errorf("the settings in the store are %+v, expected %+v", got, settingsInTheirRanges)
	}
	if got := historyLimit(coord); got != settingsInTheirRanges.MaxMetricHosts {
		t.Errorf("the latency history has a limit of %d hosts, expected %d", got, settingsInTheirRanges.MaxMetricHosts)
	}
	if after, err := os.ReadFile(dataPath); err != nil || string(after) != settingsOutsideTheirRanges {
		t.Errorf("expected the data file without a change, got %v: %s", err, after)
	}
	if want := "Cannot save the settings"; !strings.Contains(logged.String(), want) {
		t.Errorf("expected the log to have %q, got: %s", want, logged.String())
	}
}

// DINIS saves the settings at the start only if a setting is outside its range. With
// settings in their ranges, the start does not write the data file and does not write a
// line about the settings to the log.
func TestSavedSettingsInTheirRangesAreNotSavedAtTheStart(t *testing.T) {
	const content = `{"cidrs":[],"settings":{"maxMetricHosts":2000,"intervalSec":30}}`
	logged := captureLog(t)
	_, coord, dataPath := newServerFromDataFile(t, []byte(content))

	if got := coord.store.GetSettings(); got.MaxMetricHosts != 2000 || got.IntervalSec != 30 {
		t.Errorf("the settings in the store are %+v, expected the limit 2000 and the interval 30", got)
	}
	if got := historyLimit(coord); got != 2000 {
		t.Errorf("the latency history has a limit of %d hosts, expected 2000", got)
	}
	if after, err := os.ReadFile(dataPath); err != nil || string(after) != content {
		t.Errorf("expected the data file without a change, got %v: %s", err, after)
	}
	if strings.Contains(logged.String(), "outside its range") {
		t.Errorf("the log has a line about a setting outside its range: %s", logged.String())
	}
}

// The default settings are in their ranges. If they were not, each start with a new data
// file would change and save them.
func TestDefaultSettingsAreInTheirRanges(t *testing.T) {
	if got, want := normalizeSettings(store.DefaultSettings()), store.DefaultSettings(); got != want {
		t.Errorf("normalizeSettings changes the default settings: %+v, expected %+v", got, want)
	}
}

// After a start that brought the settings into their ranges, the next start finds them in
// their ranges: it does not write the data file, and it writes no line about the settings
// to the log.
func TestCorrectedSettingsAreNotSavedAgainAtTheNextStart(t *testing.T) {
	dataPath := filepath.Join(t.TempDir(), "dinis.json")
	if err := os.WriteFile(dataPath, []byte(settingsOutsideTheirRanges), 0600); err != nil {
		t.Fatal(err)
	}
	// start opens the data file and makes the Coordinator, as the start of DINIS does. It
	// returns the settings of the store, the data file and the log after that.
	start := func() (store.AppSettings, string, string) {
		logged := captureLog(t)
		st, err := store.NewStore(dataPath)
		if err != nil {
			t.Fatal(err)
		}
		coord := NewCoordinator(st)
		settings := st.GetSettings()
		coord.Stop()
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(dataPath)
		if err != nil {
			t.Fatal(err)
		}
		return settings, string(raw), logged.String()
	}

	first, fileAfterFirst, logOfFirst := start()
	if first != settingsInTheirRanges || !strings.Contains(logOfFirst, "outside its range") {
		t.Fatalf("test setup: the first start did not bring the settings into their ranges: %+v, log: %s", first, logOfFirst)
	}
	second, fileAfterSecond, logOfSecond := start()
	if second != settingsInTheirRanges {
		t.Errorf("the settings after the second start are %+v, expected %+v", second, settingsInTheirRanges)
	}
	if fileAfterSecond != fileAfterFirst {
		t.Errorf("the second start wrote the data file.\nbefore: %s\nafter: %s", fileAfterFirst, fileAfterSecond)
	}
	if strings.Contains(logOfSecond, "outside its range") || strings.Contains(logOfSecond, "Cannot save") {
		t.Errorf("the second start wrote a line about the settings to the log: %s", logOfSecond)
	}
}

// normalizeSettings changes nothing in settings that it has already brought into their
// ranges. DINIS compares the saved settings with their normalized form at each start, and
// it saves them if they differ. So if this were not true for some settings, DINIS would
// write the data file and the log at each start.
func FuzzNormalizeSettingsIsStable(f *testing.F) {
	d := store.DefaultSettings()
	f.Add(d.DiscoveryIntervalMin, d.IntervalSec, d.TimeoutMs, d.FailThreshold, d.RecoveryThreshold, d.Concurrency, d.MaxMetricHosts, d.DownProbeIntervalSec, d.ConfirmProbeSec)
	f.Add(0, 0.0, 0, 0, 0, 0, 0, 0, 0)
	f.Add(-1, -1.0, -1, -1, -1, -1, -1, -1, -1)
	f.Add(1, 0.5, 1, 1, 1, 1, 500, 1, 1)
	f.Add(1, 0.49, 1, 1, 1, 1, 499, 1, 1)
	f.Add(525600, 3600.0, 30000, 100, 100, 10000, 500000, 86400, 3600)
	f.Add(525601, 3600.5, 30001, 101, 101, 10001, 500001, 86401, 3601)
	f.Add(999999999, 0.1, 99999, 500, 500, 50000, 100, 999999, 999999)
	f.Add(math.MaxInt, math.MaxFloat64, math.MaxInt, math.MaxInt, math.MaxInt, math.MaxInt, math.MaxInt, math.MaxInt, math.MaxInt)
	f.Add(math.MinInt, -math.MaxFloat64, math.MinInt, math.MinInt, math.MinInt, math.MinInt, math.MinInt, math.MinInt, math.MinInt)
	f.Add(0, math.SmallestNonzeroFloat64, 0, 0, 0, 0, 0, 0, 0)
	f.Add(0, math.Inf(1), 0, 0, 0, 0, 0, 0, 0)
	f.Add(0, math.Inf(-1), 0, 0, 0, 0, 0, 0, 0)
	f.Fuzz(func(t *testing.T, discoveryIntervalMin int, intervalSec float64, timeoutMs, failThreshold, recoveryThreshold, concurrency, maxMetricHosts, downProbeIntervalSec, confirmProbeSec int) {
		if math.IsNaN(intervalSec) {
			// JSON has no NaN, so a data file and a request cannot give it
			t.Skip()
		}
		for _, autoDiscovery := range []bool{false, true} {
			settings := store.AppSettings{
				DiscoveryIntervalMin: discoveryIntervalMin, IntervalSec: intervalSec, TimeoutMs: timeoutMs,
				FailThreshold: failThreshold, RecoveryThreshold: recoveryThreshold, Concurrency: concurrency,
				MaxMetricHosts: maxMetricHosts, AutoDiscovery: autoDiscovery,
				DownProbeIntervalSec: downProbeIntervalSec, ConfirmProbeSec: confirmProbeSec,
			}
			once := normalizeSettings(settings)
			if twice := normalizeSettings(once); twice != once {
				t.Errorf("normalizeSettings(%+v) = %+v, and normalizeSettings of that result changes it again: %+v", settings, once, twice)
			}
			if once.AutoDiscovery != autoDiscovery {
				t.Errorf("normalizeSettings(%+v) changed autoDiscovery", settings)
			}
		}
	})
}

// settingsDiff gives each number as the data file has it, also a large one. Before, a
// number from 1,000,000 had the form "1e+06".
func TestSettingsDiffGivesLargeNumbersInFull(t *testing.T) {
	a := store.DefaultSettings()
	a.MaxMetricHosts = 1000000
	a.IntervalSec = 0.25
	got := strings.Join(settingsDiff(a, store.DefaultSettings()), ", ")
	if want := "intervalSec: 0.25 → 60, maxMetricHosts: 1000000 → 10000"; got != want {
		t.Errorf("settingsDiff gives %q, expected %q", got, want)
	}
}
