package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"dinis/pkg/store"
)

// newServerWithDataFile returns a server with a known data file. It has a CIDR with two
// hosts, a single-IP CIDR with its static host, an exclusion rule and the text of one host.
// It does not have the public default targets.
func newServerWithDataFile(t *testing.T) (*Server, *Coordinator, string) {
	t.Helper()
	dataPath := filepath.Join(t.TempDir(), "dinis.json")
	st, err := store.NewStore(dataPath)
	if err != nil {
		t.Fatal(err)
	}
	coord := NewCoordinator(st)
	t.Cleanup(func() {
		coord.Stop()
		_ = st.Close()
	})

	now := time.Now()
	for _, err := range []error{
		// No public default target: the CIDR and its static host
		coord.DeleteCIDR("1.1.1.1/32"),
		coord.DeleteCIDR("8.8.8.8/32"),
		st.AddOrUpdateCIDR(store.CIDRConfig{CIDR: "192.0.2.0/28", Description: "lab", Enabled: true}),
		st.AddOrUpdateCIDR(store.CIDRConfig{CIDR: "198.51.100.7/32", Description: "printer", Enabled: true}),
		st.AddOrUpdateExclusion(store.ExclusionConfig{Rule: "192.0.2.9", Reason: "test", Enabled: true}),
		st.AddOrUpdateDiscoveredHost(store.DiscoveredHost{IP: "192.0.2.5", CIDR: "192.0.2.0/28", DiscoveredAt: now, LastDiscovered: now}),
		st.AddOrUpdateDiscoveredHost(store.DiscoveredHost{IP: "192.0.2.6", CIDR: "192.0.2.0/28", DiscoveredAt: now, LastDiscovered: now}),
		st.SetHostMeta(store.HostMeta{IP: "192.0.2.5", Alias: "switch", Notes: "rack 4"}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	// The rebuild makes the static host of the single-IP CIDR
	coord.RebuildTargetList()
	return NewServer(coord, ""), coord, dataPath
}

// newServerFromDataFile returns a server that starts with a copy of a data file. It is much
// faster than newServerWithDataFile: DINIS reads the file, and it saves nothing if each
// setting of the file is in its range.
func newServerFromDataFile(t *testing.T, content []byte) (*Server, *Coordinator, string) {
	t.Helper()
	dataPath := filepath.Join(t.TempDir(), "dinis.json")
	if err := os.WriteFile(dataPath, content, 0600); err != nil {
		t.Fatal(err)
	}
	st, err := store.NewStore(dataPath)
	if err != nil {
		t.Fatal(err)
	}
	coord := NewCoordinator(st)
	t.Cleanup(func() {
		coord.Stop()
		_ = st.Close()
	})
	return NewServer(coord, ""), coord, dataPath
}

// savedState is the data of DINIS that the data file holds.
type savedState struct {
	CIDRs      []store.CIDRConfig
	Exclusions []store.ExclusionConfig
	HostMeta   map[string]store.HostMeta
	Hosts      map[string]store.DiscoveredHost
	Settings   store.AppSettings
}

// runningState is the state of the running parts of DINIS: the hosts that the probe engine
// monitors, with the alias and the notes that the engine has for each one, the limit that
// the latency history of the engine uses, and the interval of the discovery schedule. The
// running parts get this state from the store, so the data file has the same values. A
// request that DINIS cannot save must change nothing of it.
type runningState struct {
	Monitored            []string
	HistoryLimit         int
	DiscoveryIntervalMin int
}

func stateText(t *testing.T, saved savedState, running runningState) string {
	t.Helper()
	raw, err := json.Marshal(struct {
		Saved   savedState
		Running runningState
	}{saved, running})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// stateInMemory returns the data that DINIS has in memory and the state that it runs with.
func stateInMemory(t *testing.T, coord *Coordinator) (savedState, runningState) {
	t.Helper()
	running := runningState{Monitored: []string{}, HistoryLimit: historyLimit(coord), DiscoveryIntervalMin: coord.GetDiscoveryStatus().IntervalMin}
	for _, h := range coord.pinger.GetAllHostsLite() {
		running.Monitored = append(running.Monitored, h.IP+" alias="+h.Alias+" notes="+h.Notes)
	}
	sort.Strings(running.Monitored)
	st := coord.store
	return savedState{st.GetCIDRs(), st.GetExclusions(), st.GetAllHostMeta(), st.GetDiscoveredHosts(), st.GetSettings()}, running
}

// stateInFile returns the data that the data file holds now.
func stateInFile(t *testing.T, dataPath string) savedState {
	t.Helper()
	raw, err := os.ReadFile(dataPath)
	if err != nil {
		t.Fatal(err)
	}
	var d store.StoreData
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	return savedState{d.CIDRs, d.Exclusions, d.HostMeta, d.DiscoveredHosts, d.Settings}
}

// difference returns the part of each of two texts around the first place where they are
// not equal. The full texts of stateText are too long to read in a test failure.
func difference(nameA, a, nameB, b string) string {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	part := func(s string) string {
		from, to := max(i-80, 0), min(i+120, len(s))
		return s[from:to]
	}
	return nameA + ": ..." + part(a) + "...\n" + nameB + ": ..." + part(b) + "..."
}

// replacementConfigFile is a configuration file that changes the settings, the CIDRs and the
// exclusion rules of the data file of newServerWithDataFile.
const replacementConfigFile = `{"version": 1, "settings": {"intervalSec": 30, "discoveryIntervalMin": 7, "maxMetricHosts": 777},
		"cidrs": [{"cidr": "203.0.113.0/30", "description": "only this one", "enabled": true}],
		"exclusions": []}`

// requestsThatSave has a request for each place in which a handler saves a change of an
// operator. Each request changes the data file of newServerWithDataFile. No URL has a
// query.
var requestsThatSave = []struct {
	name, method, url, body string
}{
	{"add a CIDR", http.MethodPost, "/api/cidrs", `{"cidr":"203.0.113.0/30","description":"new"}`},
	{"change a CIDR", http.MethodPut, "/api/cidrs", `{"cidr":"192.0.2.0/28","description":"changed","enabled":false}`},
	{"delete a CIDR", http.MethodDelete, "/api/cidrs", `{"cidr":"192.0.2.0/28"}`},
	{"delete a single-IP CIDR with its host", http.MethodDelete, "/api/cidrs", `{"cidr":"198.51.100.7/32"}`},
	{"add an exclusion rule", http.MethodPost, "/api/exclusions", `{"rule":"192.0.2.3","reason":"new"}`},
	{"delete an exclusion rule", http.MethodDelete, "/api/exclusions", `{"rule":"192.0.2.9"}`},
	{"change the text of a host", http.MethodPut, "/api/hosts/192.0.2.5/meta", `{"alias":"changed","notes":"changed"}`},
	{"import the text of hosts", http.MethodPost, "/api/hosts/import", "ip,alias,notes\n192.0.2.5,imported,from a file\n192.0.2.6,second,x\n"},
	{"change the settings", http.MethodPut, "/api/settings", `{"intervalSec":5,"autoDiscovery":false,"discoveryIntervalMin":7,"maxMetricHosts":777}`},
	{"stop monitoring a host", http.MethodDelete, "/api/hosts/192.0.2.5/enrollment", ""},
	{"make a host a static target", http.MethodPost, "/api/hosts/192.0.2.6/promote", ""},
	{"apply a configuration file", http.MethodPost, "/api/config", replacementConfigFile},
}

// seedDataFile returns the content of the data file of newServerWithDataFile. A test gives it
// to newServerFromDataFile, so that each of its requests gets its own server with this data.
func seedDataFile(t *testing.T) []byte {
	t.Helper()
	_, _, seedPath := newServerWithDataFile(t)
	seed, err := os.ReadFile(seedPath)
	if err != nil {
		t.Fatal(err)
	}
	return seed
}

// A request that changes data gets 500 if DINIS cannot save the change. Then the change
// must not be made: DINIS has the data of before in memory, it monitors the same hosts, the
// probe engine and the discovery schedule have the settings of before, and the next save
// that works does not write the change to the data file. Before, DINIS answered 500 and
// kept the change in memory, and the next save wrote it.
func TestRequestThatCannotBeSavedChangesNothing(t *testing.T) {
	seed := seedDataFile(t)

	for _, tc := range requestsThatSave {
		t.Run(tc.name, func(t *testing.T) {
			srv, coord, dataPath := newServerFromDataFile(t, seed)
			savedBefore, runningBefore := stateInMemory(t, coord)
			before := stateText(t, savedBefore, runningBefore)
			if inFile := stateText(t, stateInFile(t, dataPath), runningBefore); inFile != before {
				t.Fatalf("test setup: the data file is not the data in memory\n%s", difference("memory", before, "file", inFile))
			}
			if len(runningBefore.Monitored) != 4 {
				t.Fatalf("test setup: expected 4 monitored hosts (127.0.0.1, 192.0.2.5, 192.0.2.6, 198.51.100.7), got %q", runningBefore.Monitored)
			}
			// The two rows that change the settings ask for a discovery interval of 7 minutes
			// (the discovery schedule) and for a history limit of 777 hosts (the probe engine)
			if runningBefore.DiscoveryIntervalMin == 7 || runningBefore.HistoryLimit == 777 {
				t.Fatalf("test setup: before the request, the discovery interval is %d minutes and the history limit is %d hosts, so the rows that set 7 minutes and 777 hosts cannot show a change", runningBefore.DiscoveryIntervalMin, runningBefore.HistoryLimit)
			}

			// Each save fails: the store cannot make its temporary file, because a directory
			// has that name
			tmp := dataPath + ".tmp"
			if err := os.Mkdir(tmp, 0755); err != nil {
				t.Fatal(err)
			}
			rec := serve(srv, tc.method, tc.url, tc.body)
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("expected 500, got %d: %s", rec.Code, rec.Body.String())
			}
			saved, running := stateInMemory(t, coord)
			if after := stateText(t, saved, running); after != before {
				t.Errorf("the request got 500, but DINIS made the change in memory\n%s", difference("before", before, "after", after))
			}

			// Saves work again. The next change that DINIS saves must not bring the change
			// of the refused request to the data file.
			if err := os.Remove(tmp); err != nil {
				t.Fatal(err)
			}
			if rec := serve(srv, http.MethodPut, "/api/hosts/192.0.2.6/meta", `{"alias":"later"}`); rec.Code != http.StatusOK {
				t.Fatalf("the request after the failure: expected 200, got %d: %s", rec.Code, rec.Body.String())
			}
			inFile := stateInFile(t, dataPath)
			if m := inFile.HostMeta["192.0.2.6"]; m.Alias != "later" {
				t.Errorf("the data file does not have the change that DINIS saved after the failure: %+v", m)
			}
			delete(inFile.HostMeta, "192.0.2.6")
			if got := stateText(t, inFile, runningBefore); got != before {
				t.Errorf("the data file has the change of the request that got 500\n%s", difference("before", before, "in file", got))
			}
		})
	}
}

// The text of a save error has the path of the data file. A request that DINIS cannot save
// must not get it: the answer has a text of DINIS, with the error of the operating system
// and no path. The log gets one line with the request and the full error. Before, the
// answer was the text of the save error, and DINIS wrote a line to the log for only 2 of
// these requests.
func TestRequestThatCannotBeSavedGetsNoPathAndWritesTheLog(t *testing.T) {
	seed := seedDataFile(t)
	wantAnswer := "DINIS cannot save the change (" + syscall.EISDIR.Error() + "), and it did not make the change. Refer to the log of DINIS."

	for _, tc := range requestsThatSave {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, dataPath := newServerFromDataFile(t, seed)
			logged := captureLog(t)

			// Each save fails: the store cannot make its temporary file, because a directory
			// has that name
			tmp := dataPath + ".tmp"
			if err := os.Mkdir(tmp, 0755); err != nil {
				t.Fatal(err)
			}
			rec := serve(srv, tc.method, tc.url, tc.body)
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("expected 500, got %d: %s", rec.Code, rec.Body.String())
			}

			var answer struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
				t.Fatalf("the answer is not JSON: %v: %s", err, rec.Body.String())
			}
			if answer.Error != wantAnswer {
				t.Errorf("the answer has the error %q, expected %q", answer.Error, wantAnswer)
			}
			for _, part := range []string{filepath.Dir(dataPath), filepath.Base(dataPath), ".tmp"} {
				if strings.Contains(rec.Body.String(), part) {
					t.Errorf("the answer has %q, a part of the path of the data file: %s", part, rec.Body.String())
				}
			}

			// The log has the request and the full error, with the path
			wantLine := fmt.Sprintf("[DINIS] Cannot save the change of the request %s %q: failed to create tmp file: open %s: %s. DINIS did not make the change.\n", tc.method, tc.url, tmp, syscall.EISDIR.Error())
			if got := logged.String(); !strings.HasSuffix(got, wantLine) || strings.Count(got, "\n") != 1 {
				t.Errorf("expected one line in the log, which ends with %q, got %d lines: %s", wantLine, strings.Count(got, "\n"), got)
			}
		})
	}
}

// The handler of /api/hosts/ does not look at the text after the action of a path, so a
// client decides the length and the content of such a path. The line in the log for a
// failed save has only the start of the path, in quotes. So a client cannot write a line of
// its own to the log, and one request cannot write a long text to the log.
func TestFailedSaveLogsOnlyTheStartOfALongPath(t *testing.T) {
	srv, _, dataPath := newServerWithDataFile(t)
	logged := captureLog(t)
	if err := os.Mkdir(dataPath+".tmp", 0755); err != nil {
		t.Fatal(err)
	}

	url := "/api/hosts/192.0.2.5/meta/%0A2026%2F12%2F29%20%5BDINIS%5D%20a%20line%20of%20the%20client/" + strings.Repeat("a", 5000) + "/the-end-of-the-path"
	rec := serve(srv, http.MethodPut, url, `{"alias":"changed"}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d: %s", rec.Code, rec.Body.String())
	}

	got := logged.String()
	if strings.Count(got, "\n") != 1 || !strings.HasSuffix(got, ". DINIS did not make the change.\n") {
		t.Fatalf("expected one line in the log, got %d lines: %.500q", strings.Count(got, "\n"), got)
	}
	wantStart := `[DINIS] Cannot save the change of the request PUT "/api/hosts/192.0.2.5/meta/\n2026/12/29 [DINIS] a line of the client/aaaa`
	if !strings.Contains(got, wantStart) {
		t.Errorf("expected the line of the log to have %q, got: %.500q", wantStart, got)
	}
	if strings.Contains(got, "the-end-of-the-path") {
		t.Errorf("the log has the end of a path of %d characters: %.500q", len(url), got)
	}
	if len(got) > 1000 {
		t.Errorf("the line of the log has %d characters for a path of %d characters, expected only the start of the path", len(got), len(url))
	}
}

// Many requests that DINIS cannot save do not fill the log: the first one gets a line, and
// the other ones of the same minute get one line with their number and the last request.
// DINIS also writes that line when it stops. Before, each request wrote its own line.
func TestManyRequestsThatCannotBeSavedWriteTwoLines(t *testing.T) {
	srv, coord, dataPath := newServerWithDataFile(t)
	logged := captureLog(t)
	if err := os.Mkdir(dataPath+".tmp", 0755); err != nil {
		t.Fatal(err)
	}
	const requests = 200
	for i := range requests {
		rec := serve(srv, http.MethodPut, fmt.Sprintf("/api/hosts/192.0.2.5/meta/%d", i), `{"alias":"changed"}`)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("request %d: expected 500, got %d: %s", i, rec.Code, rec.Body.String())
		}
	}
	if got := logged.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, `the request PUT "/api/hosts/192.0.2.5/meta/0": `) {
		t.Errorf("expected one line in the log, for the first request, got %d lines: %.500s", strings.Count(got, "\n"), got)
	}

	coord.Stop()
	want := fmt.Sprintf(`[DINIS] %d more error(s) of this kind in the last minute. The last one: Cannot save the change of the request PUT "/api/hosts/192.0.2.5/meta/%d": `, requests-1, requests-1)
	if got := logged.String(); strings.Count(got, "\n") != 2 || !strings.Contains(got, want) {
		t.Errorf("after the stop, expected a second line with %q, got %d lines: %.500s", want, strings.Count(got, "\n"), got)
	}
}

// DINIS tries to save the state of the DOWN hosts again each 5 seconds until a save works.
// While the saves fail, it does not write a line for each try. The last try is at the stop
// of DINIS, and the log then has the number of all tries.
func TestDownStateThatCannotBeSavedWritesTwoLines(t *testing.T) {
	_, coord, dataPath := newServerWithDataFile(t)
	logged := captureLog(t)
	if err := os.Mkdir(statePath(dataPath)+".tmp", 0755); err != nil {
		t.Fatal(err)
	}
	failTwice(coord, "192.0.2.5")
	for range 10 {
		coord.saveDownState()
	}
	if got := logged.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "[DINIS] Error saving the state of the DOWN hosts: ") {
		t.Errorf("expected one line in the log for 10 tries, got %d lines: %.500s", strings.Count(got, "\n"), got)
	}
	expectState(t, dataPath, map[string]time.Time{}) // the file of before is complete

	coord.Stop()
	want := "[DINIS] 10 more error(s) of this kind in the last minute. The last one: Error saving the state of the DOWN hosts: "
	if got := logged.String(); strings.Count(got, "\n") != 2 || !strings.Contains(got, want) {
		t.Errorf("after the stop, expected a second line with %q, got %d lines: %.500s", want, strings.Count(got, "\n"), got)
	}
}

// After a save that failed, DINIS tries again, and it saves when it can.
func TestDownStateIsSavedAfterASaveThatFailed(t *testing.T) {
	_, coord, dataPath := newServerWithDataFile(t)
	captureLog(t)
	if err := os.Mkdir(statePath(dataPath)+".tmp", 0755); err != nil {
		t.Fatal(err)
	}
	failTwice(coord, "192.0.2.5")
	coord.saveDownState()
	expectState(t, dataPath, map[string]time.Time{})
	if err := os.Remove(statePath(dataPath) + ".tmp"); err != nil {
		t.Fatal(err)
	}
	coord.saveDownState()
	expectState(t, dataPath, coord.pinger.DownSince())
	if len(readState(t, dataPath)) != 1 {
		t.Errorf("expected the DOWN host in the file")
	}
}

// With no state file at the start and a save that fails there, DINIS saves later, also
// with no DOWN host: the file stops a second read of the alert file of DINIS 1.x.
func TestStateFileThatCannotBeMadeAtTheStartIsMadeLater(t *testing.T) {
	dataPath := downDir(t)
	if err := os.Mkdir(statePath(dataPath)+".tmp", 0755); err != nil {
		t.Fatal(err)
	}
	captureLog(t)
	_, coord, _ := startOn(t, dataPath)
	if err := os.Remove(statePath(dataPath) + ".tmp"); err != nil {
		t.Fatal(err)
	}
	coord.saveDownState()
	expectState(t, dataPath, map[string]time.Time{})
}

// The state file changes only when the DOWN hosts change.
func TestDownStateIsSavedOnlyWhenItChanges(t *testing.T) {
	dataPath := downDir(t)
	// Not the format in which DINIS writes: a write shows
	const found = `{"downSince": {"192.0.2.5": "2026-12-30T08:15:00.123456789Z"}}`
	writeTestFile(t, statePath(dataPath), found)
	_, coord, stop := startOn(t, dataPath)
	if raw, err := os.ReadFile(statePath(dataPath)); err != nil || string(raw) != found {
		t.Errorf("the start wrote the state file with no change: %s %v", raw, err)
	}
	const mark = "not written again"
	writeTestFile(t, statePath(dataPath), mark)
	unchanged := func() {
		t.Helper()
		if raw, err := os.ReadFile(statePath(dataPath)); err != nil || string(raw) != mark {
			t.Errorf("DINIS wrote the state file with no change: %s %v", raw, err)
		}
	}
	coord.saveDownState()
	coord.pinger.PingSingle(context.Background(), "192.0.2.5") // stays DOWN with the same start
	coord.saveDownState()
	unchanged()
	failTwice(coord, "192.0.2.6")
	coord.saveDownState()
	if got := readState(t, dataPath); len(got) != 2 {
		t.Errorf("expected 2 DOWN hosts, got %v", got)
	}
	writeTestFile(t, statePath(dataPath), mark)
	stop()
	unchanged()
}

// The request that deletes a single-IP CIDR also deletes the static host of that CIDR. The
// two go to the data file with one save. A host of another CIDR stays.
func TestDeleteSingleIPCIDRDeletesItsHostInTheDataFile(t *testing.T) {
	srv, coord, dataPath := newServerWithDataFile(t)
	if h, ok := stateInFile(t, dataPath).Hosts["198.51.100.7"]; !ok || !h.IsStatic {
		t.Fatalf("test setup: the data file does not have the static host of the single-IP CIDR: %+v", h)
	}
	if _, ok := coord.pinger.GetHost("198.51.100.7"); !ok {
		t.Fatal("test setup: DINIS does not monitor the host of the single-IP CIDR")
	}

	if rec := serve(srv, http.MethodDelete, "/api/cidrs", `{"cidr":"198.51.100.7/32"}`); rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	inFile := stateInFile(t, dataPath)
	for _, c := range inFile.CIDRs {
		if c.CIDR == "198.51.100.7/32" {
			t.Error("the data file has the CIDR that the request deleted")
		}
	}
	if _, ok := inFile.Hosts["198.51.100.7"]; ok {
		t.Error("the data file has the static host of the CIDR that the request deleted")
	}
	if _, ok := coord.pinger.GetHost("198.51.100.7"); ok {
		t.Error("DINIS monitors the host of the CIDR that the request deleted")
	}
	if _, ok := inFile.Hosts["192.0.2.5"]; !ok {
		t.Error("the data file does not have the host of the other CIDR")
	}
	if _, ok := coord.pinger.GetHost("192.0.2.5"); !ok {
		t.Error("DINIS does not monitor the host of the other CIDR")
	}
}
