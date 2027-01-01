package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"dinis/pkg/pinger"
)

// The benchmarks of the JSON answers measure what DINIS sends for hosts that it probed.
// With hosts that wait for their first probe, an answer has no latency history, and the
// benchmarks would not see a cost of it.
func TestBenchmarkFixtureHasStatesAndHistory(t *testing.T) {
	c := benchCoordinator(t, 1000)
	s := NewServer(c, "")
	get := func(url string, answer any) {
		res := httptest.NewRecorder()
		s.handleHosts(res, httptest.NewRequest(http.MethodGet, url, nil))
		if err := json.Unmarshal(res.Body.Bytes(), answer); err != nil {
			t.Fatalf("status %d: %v", res.Code, err)
		}
	}
	check := func(url string, hosts []*pinger.HostState) map[pinger.HostStatus]int {
		states := map[pinger.HostStatus]int{}
		for _, h := range hosts {
			states[h.Status]++
			size := engineConfig(c.store.GetSettings()).HistorySize
			if h.Status == pinger.StatusExcluded {
				size = 0 // DINIS does not probe an excluded host
			}
			if len(h.LatencyHistory) != size {
				t.Fatalf("%s: %s is %s and has %d values of latency history", url, h.IP, h.Status, len(h.LatencyHistory))
			}
			if h.AlertActive != (h.Status == pinger.StatusDown) {
				t.Fatalf("%s: %s is %s, alert %t", url, h.IP, h.Status, h.AlertActive)
			}
		}
		return states
	}

	var all []*pinger.HostState
	get("/api/hosts", &all)
	states := check("all hosts", all)
	down := states[pinger.StatusDown]
	if len(all) != 1000 || states[pinger.StatusPending] != 0 || states[pinger.StatusUp] < 900 || down < 40 {
		t.Errorf("%d hosts: %v", len(all), states)
	}
	if active := len(c.alerts.GetActiveAlerts()); active != down {
		t.Errorf("%d active alerts for %d hosts that are DOWN", active, down)
	}
	var page struct {
		Hosts []*pinger.HostState `json:"hosts"`
	}
	const url = "/api/hosts?page=2&limit=50&sort=status&search=10.&lightweight=true"
	get(url, &page)
	if check(url, page.Hosts); len(page.Hosts) != 50 {
		t.Errorf("%d hosts on the page", len(page.Hosts))
	}

	// A rebuild keeps the states, the history and the alerts
	c.RebuildTargetList()
	all = nil
	get("/api/hosts", &all)
	if states := check("after a rebuild", all); states[pinger.StatusDown] != down || len(c.alerts.GetActiveAlerts()) != down {
		t.Errorf("after a rebuild: %v, %d active alerts", states, len(c.alerts.GetActiveAlerts()))
	}
}
