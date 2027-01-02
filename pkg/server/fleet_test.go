package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"dinis/pkg/pinger"
	"dinis/pkg/store"
)

// noTargets is a data file with no target: a Coordinator on it sends no probe.
const noTargets = `{"schemaVersion": 2, "cidrs": []}`

// fleetNow is a time at the start of a 5-minute slot.
var fleetNow = time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)

func fleetPath(dataPath string) string {
	return strings.TrimSuffix(dataPath, ".json") + ".history.json"
}

func noTargetsDir(t *testing.T) string {
	t.Helper()
	dataPath := filepath.Join(t.TempDir(), "dinis.json")
	writeTestFile(t, dataPath, noTargets)
	return dataPath
}

// noTargetsWith is noTargetsDir with a copy of the history file history.
func noTargetsWith(t *testing.T, history string) string {
	t.Helper()
	raw, err := os.ReadFile(history)
	if err != nil {
		t.Fatal(err)
	}
	dataPath := noTargetsDir(t)
	writeTestFile(t, fleetPath(dataPath), string(raw))
	return dataPath
}

// setFleet gives the engine of coord hosts with these states.
func setFleet(coord *Coordinator, up, down, pending, excluded int) {
	hosts := map[string]*pinger.HostState{}
	add := func(n int, status pinger.HostStatus) {
		for range n {
			i := len(hosts)
			ip := fmt.Sprintf("192.0.%d.%d", 2+i/250, i%250+1)
			hosts[ip] = &pinger.HostState{IP: ip, Status: status, IsExcluded: status == pinger.StatusExcluded}
		}
	}
	add(up, pinger.StatusUp)
	add(down, pinger.StatusDown)
	add(pending, pinger.StatusPending)
	add(excluded, pinger.StatusExcluded)
	coord.pinger.SetHosts(nil)
	coord.pinger.SetHosts(hosts)
}

type fleetAnswer struct {
	Window      string              `json:"window"`
	IntervalSec int                 `json:"intervalSec"`
	Samples     []store.FleetSample `json:"samples"`
}

// storedSamples returns the samples of the history file.
func storedSamples(t *testing.T, dataPath string) []store.FleetSample {
	t.Helper()
	raw, err := os.ReadFile(fleetPath(dataPath))
	if err != nil {
		t.Fatalf("no history file: %v", err)
	}
	var file struct {
		Samples []store.FleetSample `json:"samples"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("history file %s: %v", raw, err)
	}
	return file.Samples
}

func sample(at time.Time, up, down, pending int) store.FleetSample {
	return store.FleetSample{Time: at, Up: up, Down: down, Pending: pending}
}

func writeHistory(t *testing.T, dataPath string, samples ...store.FleetSample) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"samples": samples})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, fleetPath(dataPath), string(raw))
}

func expectSamples(t *testing.T, got []store.FleetSample, want ...store.FleetSample) {
	t.Helper()
	if len(got) != len(want) || len(want) > 0 && !reflect.DeepEqual(got, want) {
		t.Errorf("samples %v, expected %v", got, want)
	}
}

func TestFleetSampleHasTheCountsOfTheSummary(t *testing.T) {
	dataPath := noTargetsDir(t)
	_, coord, _ := startOn(t, dataPath)
	setFleet(coord, 300, 2, 1, 4)

	coord.sampleFleet(fleetNow.Add(1500 * time.Millisecond))

	// Whole seconds, UTC. Excluded hosts are not in a sample.
	expectSamples(t, storedSamples(t, dataPath), sample(fleetNow.Add(time.Second), 300, 2, 1))
	info, err := os.Stat(fleetPath(dataPath))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Errorf("mode of the history file: %v, %v", info.Mode(), err)
	}
}

// No sample while more than 1 % of the hosts are not pinged yet: after a restart, the share
// of hosts that are up would be wrong. Excluded hosts are never pinged, so they do not
// count.
func TestNoFleetSampleWhileHostsAreNotPinged(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		up, down, pending, exclude int
		saved                      bool
	}{
		{"no pending host", 10, 1, 0, 0, true},
		{"exactly 1 percent", 98, 1, 1, 0, true},
		{"more than 1 percent", 97, 1, 1, 0, false},
		{"2 percent", 98, 0, 2, 0, false},
		{"all pending", 0, 0, 5, 0, false},
		{"excluded hosts do not lower the share", 1, 0, 1, 98, false},
		{"all down", 0, 5, 0, 0, true},
		{"no hosts", 0, 0, 0, 0, false},
		{"only excluded hosts", 0, 0, 0, 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataPath := noTargetsDir(t)
			_, coord, _ := startOn(t, dataPath)
			setFleet(coord, tc.up, tc.down, tc.pending, tc.exclude)

			coord.sampleFleet(fleetNow)

			if tc.saved {
				expectSamples(t, storedSamples(t, dataPath), sample(fleetNow, tc.up, tc.down, tc.pending))
			} else if _, err := os.Stat(fleetPath(dataPath)); !os.IsNotExist(err) {
				t.Errorf("a history file: %v", err)
			}
		})
	}
}

func TestOneFleetSampleForEachFiveMinutes(t *testing.T) {
	dataPath := noTargetsDir(t)
	_, coord, _ := startOn(t, dataPath)
	setFleet(coord, 1, 0, 0, 0)

	coord.sampleFleet(fleetNow.Add(3 * time.Second))
	setFleet(coord, 2, 0, 0, 0)
	coord.sampleFleet(fleetNow.Add(4*time.Minute + 59*time.Second))
	expectSamples(t, storedSamples(t, dataPath), sample(fleetNow.Add(3*time.Second), 1, 0, 0))

	coord.sampleFleet(fleetNow.Add(5 * time.Minute))
	expectSamples(t, storedSamples(t, dataPath),
		sample(fleetNow.Add(3*time.Second), 1, 0, 0), sample(fleetNow.Add(5*time.Minute), 2, 0, 0))
}

// A slot without a sample because of pending hosts gets its sample when they are pinged.
func TestFleetSampleComesWhenTheHostsArePinged(t *testing.T) {
	dataPath := noTargetsDir(t)
	_, coord, _ := startOn(t, dataPath)
	setFleet(coord, 0, 0, 3, 0)
	coord.sampleFleet(fleetNow)
	setFleet(coord, 3, 0, 0, 0)
	coord.sampleFleet(fleetNow.Add(10 * time.Second))
	expectSamples(t, storedSamples(t, dataPath), sample(fleetNow.Add(10*time.Second), 3, 0, 0))
}

func TestFleetHistoryKeepsSevenDays(t *testing.T) {
	dataPath := noTargetsDir(t)
	week := 7 * 24 * time.Hour
	old := []store.FleetSample{
		sample(fleetNow.Add(-week-time.Second), 1, 0, 0), // too old
		sample(fleetNow.Add(-week), 2, 0, 0),             // exactly 7 days: too old
		sample(fleetNow.Add(-week+time.Second), 3, 0, 0),
		sample(fleetNow.Add(-time.Hour), 4, 0, 0),
	}
	writeHistory(t, dataPath, old...)
	_, coord, _ := startOn(t, dataPath)
	setFleet(coord, 5, 0, 0, 0)

	coord.sampleFleet(fleetNow)

	expectSamples(t, storedSamples(t, dataPath), old[2], old[3], sample(fleetNow, 5, 0, 0))
}

// A file can have more samples than 7 days, for example one from another program.
func TestFleetHistoryHasAtMost2016Samples(t *testing.T) {
	dataPath := noTargetsDir(t)
	var many []store.FleetSample
	for i := range 3000 {
		many = append(many, sample(fleetNow.Add(time.Duration(i-3000)*time.Minute), i, 0, 0))
	}
	writeHistory(t, dataPath, many...)
	_, coord, _ := startOn(t, dataPath)
	if n := len(coord.fleetSamples(fleetNow, 7*24*time.Hour)); n != 2016 {
		t.Errorf("%d samples after the start", n)
	}
	setFleet(coord, 5, 0, 0, 0)

	coord.sampleFleet(fleetNow)

	got := storedSamples(t, dataPath)
	if len(got) != 2016 || got[2015].Up != 5 || got[0].Up != 3000-2015 {
		t.Errorf("%d samples, first %v", len(got), got[:min(1, len(got))])
	}
}

// After the clock was set back, the samples of the future leave the history. The history
// stays in the order of the time.
func TestFleetHistoryAfterTheClockWasSetBack(t *testing.T) {
	dataPath := noTargetsDir(t)
	writeHistory(t, dataPath, sample(fleetNow.Add(-time.Hour), 1, 0, 0), sample(fleetNow.Add(time.Hour), 2, 0, 0))
	_, coord, _ := startOn(t, dataPath)
	setFleet(coord, 5, 0, 0, 0)

	coord.sampleFleet(fleetNow)

	expectSamples(t, storedSamples(t, dataPath), sample(fleetNow.Add(-time.Hour), 1, 0, 0), sample(fleetNow, 5, 0, 0))
}

func TestFleetHistorySurvivesARestart(t *testing.T) {
	dataPath := noTargetsDir(t)
	at := time.Now().UTC().Truncate(time.Second).Add(-10 * time.Minute)
	_, coord, stop := startOn(t, dataPath)
	setFleet(coord, 3, 1, 0, 0)
	coord.sampleFleet(at)
	stop()

	srv, coord, _ := startOn(t, dataPath)
	setFleet(coord, 4, 0, 0, 0)
	coord.sampleFleet(at.Add(5 * time.Minute))

	want := []store.FleetSample{sample(at, 3, 1, 0), sample(at.Add(5*time.Minute), 4, 0, 0)}
	expectSamples(t, storedSamples(t, dataPath), want...)
	rec := serve(srv, http.MethodGet, "/api/fleet/history", "")
	var answer fleetAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("%d %v: %s", rec.Code, err, rec.Body)
	}
	expectSamples(t, answer.Samples, want...)
}

// The order of the samples of a file does not matter, and an entry that cannot be a sample
// is not used.
func TestFleetHistoryFileWithWrongEntries(t *testing.T) {
	dataPath := noTargetsDir(t)
	at := fleetNow
	writeHistory(t, dataPath,
		sample(at.Add(-5*time.Minute), 2, 0, 0),
		sample(at.Add(-10*time.Minute), 1, 0, 0),
		sample(time.Time{}, 7, 0, 0),
		sample(at.Add(-4*time.Minute), -1, 0, 0),
		sample(at.Add(-3*time.Minute), 0, -1, 0),
		sample(at.Add(-2*time.Minute), 0, 0, -1),
	)
	_, coord, _ := startOn(t, dataPath)

	expectSamples(t, coord.fleetSamples(at, 24*time.Hour),
		sample(at.Add(-10*time.Minute), 1, 0, 0), sample(at.Add(-5*time.Minute), 2, 0, 0))

	// The times are whole seconds in UTC, also if the file has them in another form
	writeTestFile(t, fleetPath(dataPath), `{"samples":[{"time":"2027-01-10T13:00:00.5+01:00","up":1}]}`)
	_, coord, _ = startOn(t, noTargetsWith(t, fleetPath(dataPath)))
	expectSamples(t, coord.fleetSamples(at, 24*time.Hour), sample(at, 1, 0, 0))
}

func TestFleetHistoryEndpoint(t *testing.T) {
	dataPath := noTargetsDir(t)
	now := time.Now().UTC().Truncate(time.Second)
	week := sample(now.Add(-6*24*time.Hour), 1, 2, 0)
	day := sample(now.Add(-23*time.Hour), 3, 4, 0)
	older := sample(now.Add(-25*time.Hour), 5, 6, 0)
	writeHistory(t, dataPath, sample(now.Add(-8*24*time.Hour), 9, 9, 0), week, older, day,
		sample(now.Add(time.Hour), 8, 8, 0)) // after now: the clock was set back
	srv, _, _ := startOn(t, dataPath)

	for _, tc := range []struct {
		query, window string
		want          []store.FleetSample
	}{
		{"", "24h", []store.FleetSample{day}},
		{"?window=24h", "24h", []store.FleetSample{day}},
		{"?window=7d", "7d", []store.FleetSample{week, older, day}},
		{"?window=7d&other=1", "7d", []store.FleetSample{week, older, day}},
	} {
		rec := serve(srv, http.MethodGet, "/api/fleet/history"+tc.query, "")
		var answer fleetAnswer
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); rec.Code != http.StatusOK || err != nil {
			t.Fatalf("%q: %d %v: %s", tc.query, rec.Code, err, rec.Body)
		}
		if answer.Window != tc.window || answer.IntervalSec != 300 {
			t.Errorf("%q: window %q, interval %d", tc.query, answer.Window, answer.IntervalSec)
		}
		expectSamples(t, answer.Samples, tc.want...)
		if got := rec.Header().Get("Content-Type"); got != "application/json" {
			t.Errorf("%q: Content-Type %q", tc.query, got)
		}
	}

	// The names of the fields are a part of the API
	rec := serve(srv, http.MethodGet, "/api/fleet/history", "")
	want := `{"window":"24h","intervalSec":300,"samples":[{"time":"` + day.Time.Format(time.RFC3339) + `","up":3,"down":4,"pending":0}]}` + "\n"
	if rec.Body.String() != want {
		t.Errorf("answer %s, expected %s", rec.Body, want)
	}

	for _, query := range []string{
		"window=", "window", "window=1h", "window=168h", "window=24H", "window=7D", "window=%207d", "window=7d%0A",
		"window=24h&window=7d", "window=7d&window=7d", "window=7d;x=1", "window=%zz",
	} {
		rec := serve(srv, http.MethodGet, "/api/fleet/history?"+query, "")
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"error":"The query parameter window must be 24h or 7d"`) {
			t.Errorf("%q: %d %s", query, rec.Code, rec.Body)
		}
	}

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodHead} {
		if rec := serve(srv, method, "/api/fleet/history", ""); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: %d", method, rec.Code)
		}
	}
}

func TestFleetHistoryWithoutSamples(t *testing.T) {
	srv, _, _ := startOn(t, noTargetsDir(t))
	rec := serve(srv, http.MethodGet, "/api/fleet/history?window=7d", "")
	if want := `{"window":"7d","intervalSec":300,"samples":[]}` + "\n"; rec.Code != http.StatusOK || rec.Body.String() != want {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

// The endpoint has the authentication and the filters of the other endpoints.
func TestFleetHistoryHasTheFiltersOfTheAPI(t *testing.T) {
	srv, _, _ := startOn(t, noTargetsDir(t))
	srv.SetAPIToken("secret")
	get := func(change func(r *http.Request)) int {
		req := httptest.NewRequest(http.MethodGet, "/api/fleet/history", nil)
		req.Header.Set("Authorization", "Bearer secret")
		change(req)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := get(func(*http.Request) {}); code != http.StatusOK {
		t.Errorf("with the token: %d", code)
	}
	if code := get(func(r *http.Request) { r.Header.Del("Authorization") }); code != http.StatusUnauthorized {
		t.Errorf("without a token: %d", code)
	}
	if code := get(func(r *http.Request) { r.Header.Set("Authorization", "Bearer wrong") }); code != http.StatusUnauthorized {
		t.Errorf("with a wrong token: %d", code)
	}

	if err := srv.SetAllowedClientIPs([]string{"198.51.100.1"}); err != nil {
		t.Fatal(err)
	}
	if code := get(func(r *http.Request) { r.RemoteAddr = "203.0.113.5:1000" }); code != http.StatusForbidden {
		t.Errorf("from an address that the filter does not permit: %d", code)
	}
	srv.SetAllowedHosts([]string{"dinis.example"})
	if code := get(func(r *http.Request) { r.RemoteAddr, r.Host = "198.51.100.1:1000", "other.example" }); code != http.StatusForbidden {
		t.Errorf("with a host name that the filter does not permit: %d", code)
	}
}

// A history file that DINIS cannot use does not stop the start: DINIS writes one warning,
// starts with an empty history, and the next sample replaces the file.
func TestHistoryFileThatDINISCannotUse(t *testing.T) {
	long := strings.Repeat("9", 100000)
	for name, make := range map[string]func(path string) error{
		"not JSON":    func(p string) error { return os.WriteFile(p, []byte("\x00\n[FAKE] line"), 0600) },
		"cut":         func(p string) error { return os.WriteFile(p, []byte(`{"samples":[{"time":"2027-`), 0600) },
		"wrong type":  func(p string) error { return os.WriteFile(p, []byte(`{"samples":"no"}`), 0600) },
		"line break":  func(p string) error { return os.WriteFile(p, []byte(`{"samples":[{"time":"a\n[FAKE] line"}]}`), 0600) },
		"long number": func(p string) error { return os.WriteFile(p, []byte(`{"samples":[{"up":`+long+`}]}`), 0600) },
		"long time":   func(p string) error { return os.WriteFile(p, []byte(`{"samples":[{"time":"`+long+`"}]}`), 0600) },
		"deep":        func(p string) error { return os.WriteFile(p, []byte(strings.Repeat("[", 500000)), 0600) },
		"too large": func(p string) error {
			return os.WriteFile(p, []byte(`{"samples":[]}`+strings.Repeat(" ", 1<<20)), 0600)
		},
		"a named pipe":     func(p string) error { return syscall.Mkfifo(p, 0600) },
		"a link to itself": func(p string) error { return os.Symlink(p, p) },
	} {
		t.Run(name, func(t *testing.T) {
			dataPath := noTargetsDir(t)
			if err := make(fleetPath(dataPath)); err != nil {
				t.Fatal(err)
			}
			out := captureLog(t)

			_, coord, _ := startOn(t, dataPath)

			var warnings []string
			for _, line := range strings.Split(out.String(), "\n") {
				if strings.Contains(line, "fleet history") {
					warnings = append(warnings, line)
				}
				if strings.HasPrefix(line, "[FAKE]") {
					t.Errorf("the file made a line of the log: %q", line)
				}
			}
			if len(warnings) != 1 || len(warnings[0]) > 1000 {
				t.Fatalf("warnings: %d lines: %.2000q", len(warnings), warnings)
			}
			if got := coord.fleetSamples(fleetNow, 7*24*time.Hour); len(got) != 0 {
				t.Errorf("samples: %v", got)
			}
			setFleet(coord, 1, 0, 0, 0)
			coord.sampleFleet(fleetNow)
			expectSamples(t, storedSamples(t, dataPath), sample(fleetNow, 1, 0, 0))
		})
	}
}

// The path of the file is in some errors, and a directory name can have a line break.
func TestHistoryWarningQuotesThePath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a\n[FAKE] line")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	dataPath := filepath.Join(dir, "dinis.json")
	writeTestFile(t, dataPath, noTargets)
	if err := os.Symlink(fleetPath(dataPath), fleetPath(dataPath)); err != nil {
		t.Fatal(err)
	}
	out := captureLog(t)

	startOn(t, dataPath)

	if text := out.String(); !strings.Contains(text, "fleet history") || strings.Contains(text, "\n[FAKE]") {
		t.Errorf("log: %q", text)
	}
}

// A history that DINIS cannot save stays in memory, and the next save that works writes it.
func TestFleetHistoryThatCannotBeSaved(t *testing.T) {
	dataPath := noTargetsDir(t)
	_, coord, _ := startOn(t, dataPath)
	setFleet(coord, 1, 0, 0, 0)
	out := captureLog(t)
	blocked := fleetPath(dataPath) + ".tmp"
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}

	coord.sampleFleet(fleetNow)

	if !strings.Contains(out.String(), "Error saving the fleet history") {
		t.Errorf("log: %q", out.String())
	}
	expectSamples(t, coord.fleetSamples(fleetNow, 24*time.Hour), sample(fleetNow, 1, 0, 0))
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	coord.sampleFleet(fleetNow.Add(5 * time.Minute))
	expectSamples(t, storedSamples(t, dataPath), sample(fleetNow, 1, 0, 0), sample(fleetNow.Add(5*time.Minute), 1, 0, 0))
}

// A DINIS that runs saves a sample by itself. The only target is an address of this system.
func TestRunningDINISSavesAFleetSample(t *testing.T) {
	dataPath := filepath.Join(t.TempDir(), "dinis.json")
	writeTestFile(t, dataPath, `{"schemaVersion": 2, "settings": {"autoDiscovery": false},
		"cidrs": [{"cidr": "127.0.0.2/32", "enabled": true}]}`)
	captureLog(t)
	srv, coord, _ := startOn(t, dataPath)
	coord.fleetCheckEvery = 20 * time.Millisecond
	coord.Start()

	var answer fleetAnswer
	deadline := time.Now().Add(20 * time.Second)
	for len(answer.Samples) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no sample after 20 s")
		}
		time.Sleep(20 * time.Millisecond)
		rec := serve(srv, http.MethodGet, "/api/fleet/history", "")
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
			t.Fatal(err)
		}
	}
	if s := answer.Samples[0]; s.Up != 1 || s.Down != 0 || s.Pending != 0 {
		t.Errorf("sample %v", s)
	}
}
