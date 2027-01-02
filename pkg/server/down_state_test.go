package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dinis/pkg/pinger"
	"dinis/pkg/store"
)

// downTestData is a data file with three monitored hosts. 192.0.2.x never replies, and
// 127.0.0.2 always replies.
const downTestData = `{"schemaVersion": 2,
	"settings": {"autoDiscovery": false, "timeoutMs": 200, "failThreshold": 2, "recoveryThreshold": 2},
	"cidrs": [{"cidr": "192.0.2.0/24", "enabled": true}, {"cidr": "127.0.0.0/24", "enabled": true}],
	"discoveredHosts": {
		"192.0.2.5": {"ip": "192.0.2.5", "cidr": "192.0.2.0/24"},
		"192.0.2.6": {"ip": "192.0.2.6", "cidr": "192.0.2.0/24"},
		"127.0.0.2": {"ip": "127.0.0.2", "cidr": "127.0.0.0/24"}}}`

var (
	firstDown  = time.Date(2026, 12, 30, 8, 15, 0, 123456789, time.UTC)
	secondDown = time.Date(2026, 12, 31, 22, 0, 5, 0, time.UTC)
)

// downDir makes a directory with the data file downTestData and returns the path of the
// data file.
func downDir(t *testing.T) string {
	t.Helper()
	dataPath := filepath.Join(t.TempDir(), "dinis.json")
	writeTestFile(t, dataPath, downTestData)
	return dataPath
}

func statePath(dataPath string) string {
	return strings.TrimSuffix(dataPath, ".json") + ".state.json"
}

func oldAlertPath(dataPath string) string {
	return strings.TrimSuffix(dataPath, ".json") + ".alerts.json"
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

// writeState writes a state file with these DOWN hosts.
func writeState(t *testing.T, dataPath string, down map[string]time.Time) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"downSince": down})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, statePath(dataPath), string(raw))
}

// readState returns the DOWN hosts of the state file.
func readState(t *testing.T, dataPath string) map[string]time.Time {
	t.Helper()
	raw, err := os.ReadFile(statePath(dataPath))
	if err != nil {
		t.Fatalf("no state file: %v", err)
	}
	var state struct {
		DownSince map[string]time.Time `json:"downSince"`
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatalf("state file %s: %v", raw, err)
	}
	return state.DownSince
}

// startOn starts DINIS (without its background routines) on a data file. stop saves and
// releases the data file, as a stop of DINIS does.
func startOn(t *testing.T, dataPath string) (srv *Server, coord *Coordinator, stop func()) {
	t.Helper()
	st, err := store.NewStore(dataPath)
	if err != nil {
		t.Fatal(err)
	}
	coord = NewCoordinator(st)
	stopped := false
	stop = func() {
		if !stopped {
			stopped = true
			coord.Stop()
			_ = st.Close()
		}
	}
	t.Cleanup(stop)
	return NewServer(coord, ""), coord, stop
}

// hostJSON returns the answer of GET /api/hosts/{ip}.
func hostJSON(t *testing.T, srv *Server, ip string) map[string]any {
	t.Helper()
	rec := serve(srv, http.MethodGet, "/api/hosts/"+ip, "")
	var h map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &h); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("GET /api/hosts/%s: %d %v: %s", ip, rec.Code, err, rec.Body.String())
	}
	return h
}

// expectHost checks the status of a host and its downSince. A zero time means that the
// host must have no downSince.
func expectHost(t *testing.T, srv *Server, ip string, status pinger.HostStatus, since time.Time) {
	t.Helper()
	h := hostJSON(t, srv, ip)
	if h["status"] != string(status) {
		t.Errorf("%s: status %v, expected %s", ip, h["status"], status)
	}
	text, has := h["downSince"].(string)
	if since.IsZero() {
		if _, present := h["downSince"]; present {
			t.Errorf("%s: downSince %v, expected none", ip, h["downSince"])
		}
		return
	}
	if got, err := time.Parse(time.RFC3339Nano, text); !has || err != nil || !got.Equal(since) {
		t.Errorf("%s: downSince %v, expected %s", ip, h["downSince"], since.Format(time.RFC3339Nano))
	}
}

func expectState(t *testing.T, dataPath string, want map[string]time.Time) {
	t.Helper()
	got := readState(t, dataPath)
	same := len(got) == len(want)
	for ip, since := range want {
		same = same && got[ip].Equal(since)
	}
	if !same {
		t.Errorf("state file: %v, expected %v", got, want)
	}
}

// failTwice makes a host DOWN with two manual probes.
func failTwice(coord *Coordinator, ip string) {
	coord.pinger.PingSingle(context.Background(), ip)
	coord.pinger.PingSingle(context.Background(), ip)
}

// A DOWN host is DOWN with the same start time after a restart.
func TestDownHostKeepsDownSinceAfterRestart(t *testing.T) {
	dataPath := downDir(t)
	srv, coord, stop := startOn(t, dataPath)
	expectHost(t, srv, "192.0.2.5", pinger.StatusPending, time.Time{})

	before := time.Now()
	failTwice(coord, "192.0.2.5")
	text, _ := hostJSON(t, srv, "192.0.2.5")["downSince"].(string)
	since, err := time.Parse(time.RFC3339Nano, text)
	if err != nil || since.Before(before) || since.After(time.Now()) {
		t.Fatalf("downSince of a new DOWN host is %q", text)
	}
	// More failed probes do not move the start
	coord.pinger.PingSingle(context.Background(), "192.0.2.5")
	expectHost(t, srv, "192.0.2.5", pinger.StatusDown, since)
	stop()
	expectState(t, dataPath, map[string]time.Time{"192.0.2.5": since})

	srv2, coord2, stop2 := startOn(t, dataPath)
	expectHost(t, srv2, "192.0.2.5", pinger.StatusDown, since)
	expectHost(t, srv2, "192.0.2.6", pinger.StatusPending, time.Time{})
	if h := hostJSON(t, srv2, "192.0.2.5"); h["consecutiveFails"] != 2.0 {
		t.Errorf("consecutiveFails of the restored host: %v, expected the fail threshold", h["consecutiveFails"])
	}
	if h := hostJSON(t, srv2, "192.0.2.5"); h["lastStateChange"] != h["downSince"] {
		t.Errorf("lastStateChange %v is not downSince %v", h["lastStateChange"], h["downSince"])
	}
	// A failed probe after the restart keeps the start
	coord2.pinger.PingSingle(context.Background(), "192.0.2.5")
	expectHost(t, srv2, "192.0.2.5", pinger.StatusDown, since)
	stop2()
	expectState(t, dataPath, map[string]time.Time{"192.0.2.5": since})
}

// A restored host stays DOWN until the probes show otherwise: one reply is not enough with
// a recovery threshold of 2. A recovered host leaves the state file.
func TestRestoredHostRecoversByProbes(t *testing.T) {
	dataPath := downDir(t)
	writeState(t, dataPath, map[string]time.Time{"127.0.0.2": firstDown, "192.0.2.5": secondDown})
	srv, coord, stop := startOn(t, dataPath)

	expectHost(t, srv, "127.0.0.2", pinger.StatusDown, firstDown)
	coord.pinger.PingSingle(context.Background(), "127.0.0.2")
	expectHost(t, srv, "127.0.0.2", pinger.StatusDown, firstDown)
	coord.pinger.PingSingle(context.Background(), "127.0.0.2")
	expectHost(t, srv, "127.0.0.2", pinger.StatusUp, time.Time{})
	stop()
	expectState(t, dataPath, map[string]time.Time{"192.0.2.5": secondDown})
}

// A host that DINIS removes or excludes leaves the state file. When it comes back, it
// starts as a new host and not with the old start time.
func TestRemovedAndExcludedHostsLeaveTheState(t *testing.T) {
	const ip = "192.0.2.5"
	for _, tc := range []struct {
		name              string
		method, url, body string
		status            pinger.HostStatus // "" : the host is not monitored after the request
		back              [3]string         // the request that brings the host back
	}{
		{"exclusion rule", "POST", "/api/exclusions", `{"rule":"192.0.2.5"}`, pinger.StatusExcluded,
			[3]string{"DELETE", "/api/exclusions?rule=192.0.2.5", ""}},
		{"stop monitoring", "DELETE", "/api/hosts/192.0.2.5/enrollment", "", "",
			[3]string{"POST", "/api/hosts/192.0.2.5/promote", ""}},
		{"disable the CIDR", "PUT", "/api/cidrs", `{"cidr":"192.0.2.0/24","enabled":false}`, "",
			[3]string{"PUT", "/api/cidrs", `{"cidr":"192.0.2.0/24","enabled":true}`}},
		{"delete the CIDR", "DELETE", "/api/cidrs?cidr=192.0.2.0/24", "", "",
			[3]string{"POST", "/api/hosts/192.0.2.5/promote", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataPath := downDir(t)
			writeState(t, dataPath, map[string]time.Time{ip: firstDown, "127.0.0.2": secondDown})
			srv, _, stop := startOn(t, dataPath)
			expectHost(t, srv, ip, pinger.StatusDown, firstDown)

			if rec := serve(srv, tc.method, tc.url, tc.body); rec.Code != http.StatusOK {
				t.Fatalf("%s %s: %d %s", tc.method, tc.url, rec.Code, rec.Body.String())
			}
			if tc.status != "" {
				expectHost(t, srv, ip, tc.status, time.Time{})
			} else if rec := serve(srv, http.MethodGet, "/api/hosts/"+ip, ""); rec.Code != http.StatusNotFound {
				t.Fatalf("the host is still monitored: %s", rec.Body.String())
			}
			if rec := serve(srv, tc.back[0], tc.back[1], tc.back[2]); rec.Code != http.StatusOK {
				t.Fatalf("%s %s: %d %s", tc.back[0], tc.back[1], rec.Code, rec.Body.String())
			}
			expectHost(t, srv, ip, pinger.StatusPending, time.Time{})
			stop()
			expectState(t, dataPath, map[string]time.Time{"127.0.0.2": secondDown})
		})
	}
}

// At the start, the state file can have hosts that DINIS does not monitor now, or that an
// exclusion rule covers now. They are not DOWN, and they leave the file.
func TestStateOfHostThatIsNotMonitoredAtTheStart(t *testing.T) {
	dataPath := downDir(t)
	writeTestFile(t, dataPath, strings.Replace(downTestData, `"cidrs"`, `"exclusions": [{"rule": "192.0.2.6", "enabled": true}], "cidrs"`, 1))
	writeState(t, dataPath, map[string]time.Time{"192.0.2.5": firstDown, "192.0.2.6": firstDown, "198.51.100.1": firstDown})
	srv, _, stop := startOn(t, dataPath)
	expectHost(t, srv, "192.0.2.5", pinger.StatusDown, firstDown)
	expectHost(t, srv, "192.0.2.6", pinger.StatusExcluded, time.Time{})
	stop()
	expectState(t, dataPath, map[string]time.Time{"192.0.2.5": firstDown})
}

// oldAlerts is an alert file of DINIS 1.x: an acknowledged alert, a firing alert, an alert
// of a host that DINIS does not monitor, and a resolved alert in the history.
const oldAlerts = `{"active": [
	{"id": "alt-192.0.2.5-1-1", "ip": "192.0.2.5", "state": "ACKNOWLEDGED", "startedAt": "2026-12-30T08:15:00.123456789Z", "acknowledged": true, "acknowledgedBy": "Alice"},
	{"id": "alt-127.0.0.2-1-2", "ip": "127.0.0.2", "state": "FIRING", "startedAt": "2026-12-31T23:00:05+01:00", "acknowledged": false},
	{"id": "alt-198.51.100.1-1-3", "ip": "198.51.100.1", "state": "FIRING", "startedAt": "2026-12-31T22:00:05Z"}],
	"history": [{"id": "alt-192.0.2.6-1-4", "ip": "192.0.2.6", "state": "RESOLVED", "startedAt": "2026-12-01T00:00:00Z"}]}`

// With no state file, DINIS takes the start times of the active alerts of DINIS 1.x, one
// time. It does not change the old file.
func TestStartTimesComeFromTheAlertFileOfVersion1(t *testing.T) {
	dataPath := downDir(t)
	writeTestFile(t, oldAlertPath(dataPath), oldAlerts)
	then := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(oldAlertPath(dataPath), then, then); err != nil {
		t.Fatal(err)
	}
	oldUnchanged := func(want string) {
		t.Helper()
		raw, err := os.ReadFile(oldAlertPath(dataPath))
		if err != nil || string(raw) != want {
			t.Errorf("DINIS changed the old alert file: %v %s", err, raw)
		}
	}

	srv, _, stop := startOn(t, dataPath)
	expectHost(t, srv, "192.0.2.5", pinger.StatusDown, firstDown)
	expectHost(t, srv, "127.0.0.2", pinger.StatusDown, secondDown)
	expectHost(t, srv, "192.0.2.6", pinger.StatusPending, time.Time{})
	// The state file is there from the start on, so that this happens one time only
	expectState(t, dataPath, map[string]time.Time{"192.0.2.5": firstDown, "127.0.0.2": secondDown})
	stop()
	oldUnchanged(oldAlerts)
	if info, err := os.Stat(oldAlertPath(dataPath)); err != nil || !info.ModTime().Equal(then) {
		t.Errorf("DINIS wrote the old alert file: %v", err)
	}

	// The second start does not read the old file again
	changed := `{"active": [{"ip": "192.0.2.6", "startedAt": "2026-12-01T00:00:00Z"}]}`
	writeTestFile(t, oldAlertPath(dataPath), changed)
	srv2, _, stop2 := startOn(t, dataPath)
	expectHost(t, srv2, "192.0.2.5", pinger.StatusDown, firstDown)
	expectHost(t, srv2, "192.0.2.6", pinger.StatusPending, time.Time{})
	stop2()
	oldUnchanged(changed)
}

// A state file that DINIS cannot read does not start the migration again: the old file has
// older data.
func TestBrokenStateFileDoesNotStopTheStart(t *testing.T) {
	dataPath := downDir(t)
	writeTestFile(t, oldAlertPath(dataPath), oldAlerts)
	writeTestFile(t, statePath(dataPath), `{"downSince": {"192.0.2.5": "yester`)
	logged := captureLog(t)
	srv, coord, stop := startOn(t, dataPath)
	expectHost(t, srv, "192.0.2.5", pinger.StatusPending, time.Time{})
	if !strings.Contains(logged.String(), "Warning: ") || !strings.Contains(logged.String(), "dinis.state.json") {
		t.Errorf("no warning for the state file:\n%s", logged)
	}
	failTwice(coord, "192.0.2.6")
	stop()
	if got := readState(t, dataPath); len(got) != 1 || got["192.0.2.6"].IsZero() {
		t.Errorf("expected a new state file with 192.0.2.6, got %v", got)
	}
}

// An old alert file that DINIS cannot read, or that is very large, gives no start times.
// DINIS starts, and it does not change the file.
func TestOldAlertFileThatDINISCannotReadDoesNotStopTheStart(t *testing.T) {
	// A valid file with white space after it, so only its size is the fault
	large := oldAlerts + strings.Repeat(" ", 65<<20)
	for _, tc := range []struct{ name, content string }{
		{"not JSON", `{"active": [`},
		{"empty", ""},
		{"other type", `{"active": 5}`},
		{"bad time", `{"active": [{"ip": "192.0.2.5", "startedAt": "yesterday"}]}`},
		{"larger than 64 MiB", large},
		{"directory", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataPath := downDir(t)
			path := oldAlertPath(dataPath)
			if tc.name == "directory" {
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			} else {
				writeTestFile(t, path, tc.content)
			}
			logged := captureLog(t)
			srv, _, stop := startOn(t, dataPath)
			expectHost(t, srv, "192.0.2.5", pinger.StatusPending, time.Time{})
			if !strings.Contains(logged.String(), "Warning: ") || !strings.Contains(logged.String(), "dinis.alerts.json") {
				t.Errorf("no warning for the old file:\n%s", logged)
			}
			stop()
			expectState(t, dataPath, map[string]time.Time{})
			if tc.name != "directory" {
				if raw, err := os.ReadFile(path); err != nil || string(raw) != tc.content {
					t.Errorf("DINIS changed the old file: %v", err)
				}
			}
		})
	}
}

// listOf returns the addresses of a page of GET /api/hosts.
func listOf(t *testing.T, srv *Server, status string) []string {
	t.Helper()
	rec := serve(srv, http.MethodGet, "/api/hosts?sort=ip-asc&status="+status, "")
	var page struct {
		Total int
		Hosts []struct{ IP string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); rec.Code != http.StatusOK || err != nil || page.Total != len(page.Hosts) {
		t.Fatalf("status=%s: %d %v: %s", status, rec.Code, err, rec.Body.String())
	}
	ips := []string{}
	for _, h := range page.Hosts {
		ips = append(ips, h.IP)
	}
	return ips
}

// The status filter "down" lists all DOWN hosts, also those whose alert was acknowledged in
// DINIS 1.x. "ack" is an unknown value: as each unknown value, it lists no host.
func TestStatusFilterDownListsAllDownHosts(t *testing.T) {
	dataPath := downDir(t)
	writeTestFile(t, oldAlertPath(dataPath), oldAlerts)
	srv, _, _ := startOn(t, dataPath)
	if got, want := listOf(t, srv, "down"), []string{"127.0.0.2", "192.0.2.5"}; !reflect.DeepEqual(got, want) {
		t.Errorf("status=down: %v, expected %v", got, want)
	}
	for _, status := range []string{"ack", "bogus"} {
		if got := listOf(t, srv, status); len(got) != 0 {
			t.Errorf("status=%s: %v, expected no hosts", status, got)
		}
	}
}

// The alert endpoints of DINIS 1.x answer as each path that DINIS does not have.
func TestRemovedAlertEndpointsAnswerAsAnUnknownPath(t *testing.T) {
	srv, _, _ := startOn(t, downDir(t))
	for _, method := range []string{"GET", "POST", "PUT", "DELETE"} {
		unknown := serve(srv, method, "/api/no-such-path", `{"ip":"192.0.2.5"}`)
		if unknown.Code != http.StatusNotFound {
			t.Fatalf("%s of an unknown path: %d", method, unknown.Code)
		}
		for _, path := range []string{"/api/alerts", "/api/alerts/history", "/api/alerts/acknowledge", "/api/alerts/acknowledge-all"} {
			rec := serve(srv, method, path, `{"ip":"192.0.2.5"}`)
			if rec.Code != unknown.Code || rec.Body.String() != unknown.Body.String() {
				t.Errorf("%s %s: %d %q, expected %d %q", method, path, rec.Code, rec.Body.String(), unknown.Code, unknown.Body.String())
			}
		}
	}
}

// The API, the metrics and the events have no alert data. The number of DOWN hosts is in
// the summary and in the metrics.
func TestNoAlertData(t *testing.T) {
	dataPath := downDir(t)
	srv, coord, _ := startOn(t, dataPath)
	events := make(chan []byte, 20)
	coord.clientsMu.Lock()
	coord.sseClients[events] = true
	coord.clientsMu.Unlock()

	failTwice(coord, "192.0.2.5")
	coord.pinger.PingSingle(context.Background(), "127.0.0.2")
	if rec := serve(srv, "POST", "/api/exclusions", `{"rule":"192.0.2.5"}`); rec.Code != http.StatusOK {
		t.Fatalf("exclusion: %d %s", rec.Code, rec.Body.String())
	}
	failTwice(coord, "192.0.2.6")
	time.Sleep(200 * time.Millisecond) // alert events of DINIS 1.x came from a queue

	var types []string
	for len(events) > 0 {
		types = append(types, strings.TrimPrefix(strings.SplitN(string(<-events), "\n", 2)[0], "event: "))
	}
	if want := []string{"host_state_change", "host_state_change", "host_state_change"}; !reflect.DeepEqual(types, want) {
		t.Errorf("events %v, expected %v", types, want)
	}

	for _, url := range []string{"/api/summary", "/api/hosts", "/api/hosts/192.0.2.6", "/api/subnets/matrix", "/api/outliers"} {
		body := serve(srv, http.MethodGet, url, "").Body.String()
		for _, word := range []string{`"alert`, `"ackCount"`} {
			if strings.Contains(body, word) {
				t.Errorf("GET %s has %s: %.300s", url, word, body)
			}
		}
	}
	var summary struct{ DownCount int }
	if err := json.Unmarshal(serve(srv, http.MethodGet, "/api/summary", "").Body.Bytes(), &summary); err != nil || summary.DownCount != 1 {
		t.Errorf("downCount %d, expected 1 (%v)", summary.DownCount, err)
	}
	metrics := serve(srv, http.MethodGet, "/metrics", "").Body.String()
	if !strings.Contains(metrics, "\ndinis_hosts{status=\"down\"} 1\n") || strings.Contains(metrics, "alert") {
		t.Errorf("metrics:\n%s", metrics)
	}
}

// A state file that is there but that DINIS cannot read is not "no state file": DINIS does
// not take the older start times of DINIS 1.x.
func TestStateFileWithReadErrorIsNotNoStateFile(t *testing.T) {
	dataPath := downDir(t)
	writeTestFile(t, oldAlertPath(dataPath), oldAlerts)
	// A directory: the read fails, also for the user root
	if err := os.Mkdir(statePath(dataPath), 0700); err != nil {
		t.Fatal(err)
	}
	logged := captureLog(t)
	srv, _, _ := startOn(t, dataPath)
	expectHost(t, srv, "192.0.2.5", pinger.StatusPending, time.Time{})
	expectHost(t, srv, "127.0.0.2", pinger.StatusPending, time.Time{})
	if !strings.Contains(logged.String(), "could not restore the DOWN hosts: failed to read state file") {
		t.Errorf("no warning for the state file:\n%s", logged)
	}
}

// A host can recover and fail again between two saves. The hosts of the file are then the
// same, but the new start time must be saved.
func TestNewStartTimeOfTheSameHostsIsSaved(t *testing.T) {
	dataPath := downDir(t)
	writeState(t, dataPath, map[string]time.Time{"192.0.2.5": firstDown})
	srv, coord, _ := startOn(t, dataPath)
	// An exclusion ends the outage, and without the rule the host fails again
	for _, req := range [][3]string{
		{"POST", "/api/exclusions", `{"rule":"192.0.2.5"}`},
		{"DELETE", "/api/exclusions?rule=192.0.2.5", ""},
	} {
		if rec := serve(srv, req[0], req[1], req[2]); rec.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", req[0], req[1], rec.Code, rec.Body.String())
		}
	}
	failTwice(coord, "192.0.2.5")
	since := coord.pinger.DownSince()["192.0.2.5"]
	if !since.After(firstDown) {
		t.Fatalf("no new outage: downSince %v", since)
	}
	coord.saveDownState()
	expectState(t, dataPath, map[string]time.Time{"192.0.2.5": since})
}

// Stop saves after the engine stopped: a probe that ends while DINIS stops can make a host
// DOWN, and this outage must be in the file.
func TestStopSavesAfterTheLastProbeResults(t *testing.T) {
	dataPath := downDir(t)
	_, coord, stop := startOn(t, dataPath)
	// The first scheduled probe keeps its worker busy until DINIS stops. Then it makes a
	// host DOWN, as a late probe result does. The engine waits for its workers.
	busy := make(chan struct{})
	var first atomic.Bool
	coord.pinger.OnHostUpdated = func(*pinger.HostState) {
		// failTwice calls this function again, so not sync.Once: it would wait for itself
		if first.CompareAndSwap(false, true) {
			close(busy)
			<-coord.stopChan
			time.Sleep(500 * time.Millisecond) // a save before the engine stops is done now
			failTwice(coord, "192.0.2.6")
		}
	}
	coord.Start()
	select {
	case <-busy:
	case <-time.After(20 * time.Second):
		t.Fatal("no scheduled probe")
	}
	stop()
	if got := readState(t, dataPath); got["192.0.2.6"].IsZero() {
		t.Errorf("state file: %v, expected 192.0.2.6", got)
	}
}

// DINIS saves the state while it runs, not only at the stop.
func TestStateIsSavedWhileDINISRuns(t *testing.T) {
	dataPath := downDir(t)
	_, coord, _ := startOn(t, dataPath)
	coord.Start()
	failTwice(coord, "192.0.2.5")
	deadline := time.Now().Add(12 * time.Second)
	for {
		raw, _ := os.ReadFile(statePath(dataPath))
		if strings.Contains(string(raw), `"192.0.2.5"`) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("after 12 s, the state file does not have the DOWN host: %s", raw)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
