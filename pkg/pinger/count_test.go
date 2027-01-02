package pinger

import (
	"fmt"
	"testing"
)

// The counts of the hosts of each CIDR. With many hosts, CountByCIDR lets the probes use
// the lock between two batches.
func TestCountByCIDR(t *testing.T) {
	e := NewEngine(EngineConfig{})
	hosts := map[string]*HostState{}
	add := func(cidr string, n int, status HostStatus, excluded bool) {
		for range n {
			ip := fmt.Sprintf("10.0.%d.%d", len(hosts)/256, len(hosts)%256)
			hosts[ip] = &HostState{IP: ip, CIDR: cidr, Status: status, IsExcluded: excluded}
		}
	}
	add("a", 300, StatusUp, false)
	add("a", 20, StatusDown, false)
	add("a", 3, StatusPending, false)
	add("a", 4, StatusExcluded, true)
	add("b", 2*snapshotBatch, StatusDown, false)
	e.SetHosts(hosts)
	pauses := 0
	e.betweenBatches = func() {
		pauses++
		// The lock is free: a write does not block
		e.mu.Lock()
		defer e.mu.Unlock()
	}

	got := e.CountByCIDR()

	want := map[string]StatusCounts{"a": {Up: 300, Down: 20, Pending: 3, Excluded: 4}, "b": {Down: 2 * snapshotBatch}}
	if len(got) != len(want) || got["a"] != want["a"] || got["b"] != want["b"] {
		t.Errorf("%v, expected %v", got, want)
	}
	if pauses != (len(hosts)-1)/snapshotBatch {
		t.Errorf("%d pauses for %d hosts", pauses, len(hosts))
	}
}
