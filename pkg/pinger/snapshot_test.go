package pinger

import (
	"fmt"
	"testing"
)

// A snapshot of many hosts must let the probes write their results between its batches.
func TestSnapshotReleasesTheEngine(t *testing.T) {
	const count = 2*snapshotBatch + 10
	hosts := func(notes string) map[string]*HostState {
		m := make(map[string]*HostState)
		for i := range count {
			ip := fmt.Sprintf("10.0.%d.%d", i>>8, i&255)
			m[ip] = &HostState{IP: ip, Notes: notes, LatencyHistory: []float64{1, 2}}
		}
		return m
	}
	for name, snapshot := range map[string]func(*Engine) []*HostState{
		"GetAllHosts":     (*Engine).GetAllHosts,
		"GetAllHostsLite": (*Engine).GetAllHostsLite,
	} {
		t.Run(name, func(t *testing.T) {
			e := NewEngine(DefaultConfig())
			e.SetHosts(hosts("before"))
			pauses := 0
			e.betweenBatches = func() {
				pauses++
				if !e.mu.TryLock() {
					t.Fatal("the snapshot holds the lock between two batches")
				}
				e.mu.Unlock()
				e.SetHosts(map[string]*HostState{"10.9.9.9": {IP: "10.9.9.9"}}) // a new list of targets
			}
			got := snapshot(e)
			if pauses != 2 {
				t.Errorf("%d pauses, expected 2", pauses)
			}
			seen := make(map[string]bool)
			for _, h := range got {
				seen[h.IP] = true
				if h.Notes != "before" {
					t.Fatalf("wrong copy: %+v", h)
				}
				if hasHistory := len(h.LatencyHistory) == 2; hasHistory != (name == "GetAllHosts") {
					t.Fatalf("latency history: %v", h.LatencyHistory)
				}
			}
			if len(got) != count || len(seen) != count {
				t.Errorf("%d hosts, %d different, expected %d", len(got), len(seen), count)
			}
		})
	}
}
