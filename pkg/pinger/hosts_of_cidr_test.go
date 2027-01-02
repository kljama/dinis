package pinger

import (
	"fmt"
	"testing"
)

// HostsOfCIDR returns copies of the hosts of one CIDR, without their latency history. With
// many hosts, it lets the probes use the lock between two batches.
func TestHostsOfCIDR(t *testing.T) {
	e := NewEngine(EngineConfig{})
	hosts := map[string]*HostState{}
	add := func(cidr string, n int) {
		for range n {
			ip := fmt.Sprintf("10.0.%d.%d", len(hosts)/256, len(hosts)%256)
			hosts[ip] = &HostState{IP: ip, CIDR: cidr, Status: StatusDown, LatencyHistory: []float64{1}}
		}
	}
	add("a", 300)
	add("b", 2*snapshotBatch)
	e.SetHosts(hosts)
	pauses := 0
	e.betweenBatches = func() {
		pauses++
		// The lock is free: a write does not block
		e.mu.Lock()
		defer e.mu.Unlock()
	}

	got := e.HostsOfCIDR("a")

	if len(got) != 300 {
		t.Fatalf("%d hosts", len(got))
	}
	seen := map[string]bool{}
	for _, h := range got {
		if h.CIDR != "a" || h.Status != StatusDown || h.LatencyHistory != nil || seen[h.IP] {
			t.Fatalf("%+v", h)
		}
		seen[h.IP] = true
	}
	if pauses != (len(hosts)-1)/snapshotBatch {
		t.Errorf("%d pauses for %d hosts", pauses, len(hosts))
	}
	// A copy: a change of the result does not change the host of the engine
	got[0].Status = StatusUp
	if h, ok := e.GetHost(got[0].IP); !ok || h.Status != StatusDown {
		t.Errorf("%+v", h)
	}
	if none := e.HostsOfCIDR("c"); len(none) != 0 {
		t.Errorf("%d hosts of an unknown CIDR", len(none))
	}
}
