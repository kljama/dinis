package server

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"dinis/pkg/pinger"
	"dinis/pkg/store"
)

// benchLargeCoordinator makes a Coordinator with n hosts in /24 subnets with names, each
// 20th host DOWN. Unlike benchCoordinator, it puts the hosts into the engine directly: it
// has no data of hosts in the store and no latency history. So it is fast for 100,000 hosts.
func benchLargeCoordinator(b *testing.B, n int) *Coordinator {
	b.Helper()
	c := benchCoordinator(b, 0)
	cfg := store.ConfigReplacement{Settings: c.store.GetSettings()}
	for i := 0; i*256 < n; i++ {
		cfg.CIDRs = append(cfg.CIDRs, store.CIDRConfig{CIDR: fmt.Sprintf("10.%d.%d.0/24", i>>8, i&255), Description: fmt.Sprintf("net %d", i), Enabled: true, CreatedAt: benchTime})
	}
	if err := c.store.ReplaceConfig(cfg); err != nil {
		b.Fatal(err)
	}
	hosts := make(map[string]*pinger.HostState, n)
	for i := range n {
		h := &pinger.HostState{IP: benchIP(i), CIDR: cfg.CIDRs[i/256].CIDR, Alias: fmt.Sprintf("host-%d", i), Status: pinger.StatusUp, LatencyMs: 1.5}
		if i%20 == 0 {
			since := benchTime.Add(time.Duration(i) * time.Second)
			h.Status, h.DownSince = pinger.StatusDown, &since
		}
		hosts[h.IP] = h
	}
	c.pinger.SetHosts(nil)
	c.pinger.SetHosts(hosts)
	return c
}

// benchLargeRequest is benchRequest with benchLargeCoordinator.
func benchLargeRequest(b *testing.B, url string, handler func(*Server) http.HandlerFunc) {
	benchRequestOn(b, []int{10000, 100000}, benchLargeCoordinator, url, handler)
}

// The list of subnets after a change: one count of all hosts, a sort and one page.
func BenchmarkSubnetsJSON(b *testing.B) {
	benchLargeRequest(b, "/api/subnets?limit=25", func(s *Server) http.HandlerFunc { return s.handleSubnets })
}

// The hosts of one subnet in a search by the name of the subnet, sorted by downSince.
func BenchmarkHostsOfSubnetJSON(b *testing.B) {
	benchLargeRequest(b, "/api/hosts?subnet=10.0.1.0/24&search=net+1&sort=downsince-desc&limit=50&lightweight=true",
		func(s *Server) http.HandlerFunc { return s.handleHosts })
}

// A search by the name of a subnet over all hosts, sorted by downSince. Only the names
// have the text "net": each host needs the search in all its fields, and the sort has all
// hosts.
func BenchmarkHostsNameSearchJSON(b *testing.B) {
	benchLargeRequest(b, "/api/hosts?search=net&sort=downsince-desc&limit=50&lightweight=true",
		func(s *Server) http.HandlerFunc { return s.handleHosts })
}
