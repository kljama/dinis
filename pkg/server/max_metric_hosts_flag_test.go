package server

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// The flag -max-metric-hosts replaces the saved setting maxMetricHosts. As for each
// setting, a value outside the range (500 to 500000) becomes the nearest value in the
// range, and the log says it. DINIS saves the setting only if it is not the saved one.
// Zero (the default of the flag) and a negative value keep the saved setting.
//
// Before, DINIS saved the value of the flag as it was. With the flag 100, the API gave
// 100, and the latency history used 500.
func TestMaxMetricHostsFlag(t *testing.T) {
	for _, tc := range []struct {
		name      string
		saved     int // maxMetricHosts in the data file
		flag      int
		want      int
		wantSave  bool   // DINIS writes the data file
		wantInLog string // "" for no line about the flag
	}{
		{"under the range", 10000, 100, 500, true, "-max-metric-hosts 100 is outside the range of maxMetricHosts (500 to 500000). DINIS uses 500."},
		{"above the range", 10000, 900000, 500000, true, "-max-metric-hosts 900000 is outside the range of maxMetricHosts (500 to 500000). DINIS uses 500000."},
		{"one under the range", 10000, 499, 500, true, "DINIS uses 500."},
		{"one above the range", 10000, 500001, 500000, true, "DINIS uses 500000."},
		{"the first value of the range", 10000, 500, 500, true, ""},
		{"the last value of the range", 10000, 500000, 500000, true, ""},
		{"in the range", 10000, 2000, 2000, true, ""},
		{"the saved setting", 2000, 2000, 2000, false, ""},
		// The second start with a flag under the range: the saved setting is the value that
		// DINIS uses, so there is nothing to save
		{"under the range, and the saved setting is the first value of the range", 500, 100, 500, false, "DINIS uses 500."},
		{"zero keeps the saved setting", 2000, 0, 2000, false, ""},
		{"a negative value keeps the saved setting", 2000, -5, 2000, false, "-max-metric-hosts -5 is not a number of hosts. DINIS keeps the saved setting."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content := fmt.Sprintf(`{"cidrs":[],"settings":{"maxMetricHosts":%d}}`, tc.saved)
			st, dataPath := storeFromDataFile(t, content)
			logged := captureLog(t)

			OverrideMaxMetricHosts(st, tc.flag)

			if got := st.GetSettings().MaxMetricHosts; got != tc.want {
				t.Errorf("the limit in the store is %d, expected %d", got, tc.want)
			}
			after, err := os.ReadFile(dataPath)
			if err != nil {
				t.Fatal(err)
			}
			if saved := string(after) != content; saved != tc.wantSave {
				t.Errorf("DINIS wrote the data file: %v, expected: %v. The data file: %s", saved, tc.wantSave, after)
			}
			if got := stateInFile(t, dataPath).Settings.MaxMetricHosts; tc.wantSave && got != tc.want {
				t.Errorf("the limit in the data file is %d, expected %d", got, tc.want)
			}
			if tc.wantInLog == "" && logged.String() != "" {
				t.Errorf("expected no line in the log, got: %s", logged.String())
			}
			if !strings.Contains(logged.String(), tc.wantInLog) {
				t.Errorf("expected the log to have %q, got: %s", tc.wantInLog, logged.String())
			}

			// The engine uses the limit that the store has
			coord := NewCoordinator(st)
			t.Cleanup(coord.Stop)
			if got := historyLimit(coord); got != tc.want {
				t.Errorf("the latency history has a limit of %d hosts, expected %d", got, tc.want)
			}
			if got := st.GetSettings().MaxMetricHosts; got != tc.want {
				t.Errorf("after NewCoordinator, the limit in the store is %d, expected %d", got, tc.want)
			}
		})
	}
}

// The limit of the flag applies to the run also if DINIS cannot save it: the store has the
// limit in its range, and the engine uses it. The log says that DINIS could not save.
func TestMaxMetricHostsFlagAppliesIfDINISCannotSaveIt(t *testing.T) {
	const content = `{"cidrs":[],"settings":{"maxMetricHosts":10000}}`
	st, dataPath := storeFromDataFile(t, content)
	// Each save fails: a directory has the name of the temporary file of the store
	if err := os.Mkdir(dataPath+".tmp", 0755); err != nil {
		t.Fatal(err)
	}
	logged := captureLog(t)

	OverrideMaxMetricHosts(st, 100)

	if got := st.GetSettings().MaxMetricHosts; got != 500 {
		t.Errorf("the limit in the store is %d, expected 500", got)
	}
	if after, err := os.ReadFile(dataPath); err != nil || string(after) != content {
		t.Errorf("expected the data file without a change, got %v: %s", err, after)
	}
	if want := "Cannot save the setting of -max-metric-hosts (500)"; !strings.Contains(logged.String(), want) {
		t.Errorf("expected the log to have %q, got: %s", want, logged.String())
	}
	coord := NewCoordinator(st)
	t.Cleanup(coord.Stop)
	if got := historyLimit(coord); got != 500 {
		t.Errorf("the latency history has a limit of %d hosts, expected 500", got)
	}
}
