package server

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"dinis/pkg/pinger"
	"dinis/pkg/store"
)

// The benchmarks of this package send no packet: no benchmark starts the Coordinator, and
// no request starts a probe or a sweep.

var benchSizes = []int{1000, 10000}

// benchTime is a fixed time for the fixtures.
var benchTime = time.Unix(1700000000, 0).UTC()

func benchIP(i int) string {
	return fmt.Sprintf("10.%d.%d.%d", i>>16&255, i>>8&255, i&255)
}

// benchCoordinator makes a Coordinator with n discovered hosts in /24 networks, with 20
// exclusion rules and with metadata for each 10th host. The hosts are as after some time
// of operation: UP, or DOWN with the start of its outage (each 20th), with a full latency
// history.
// The excluded hosts have no probe result.
func benchCoordinator(b testing.TB, n int) *Coordinator {
	b.Helper()
	oldLog := log.Writer()
	log.SetOutput(io.Discard)
	b.Cleanup(func() { log.SetOutput(oldLog) })

	st, err := store.NewStore(filepath.Join(b.TempDir(), "dinis.json"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })

	// A new data file has default targets. Replace them.
	cfg := store.ConfigReplacement{Settings: st.GetSettings()}
	for i := 0; i*256 < n; i++ {
		cfg.CIDRs = append(cfg.CIDRs, store.CIDRConfig{CIDR: fmt.Sprintf("10.%d.%d.0/24", i>>8, i&255), Description: "net", Enabled: true, CreatedAt: benchTime})
	}
	for i := range 20 {
		cfg.Exclusions = append(cfg.Exclusions, store.ExclusionConfig{Rule: fmt.Sprintf("10.0.%d.16/29", i), Reason: "bench", Enabled: true, CreatedAt: benchTime})
	}
	if err := st.ReplaceConfig(cfg); err != nil {
		b.Fatal(err)
	}
	hosts := make([]store.DiscoveredHost, n)
	var metas []store.HostMeta
	for i := range hosts {
		hosts[i] = store.DiscoveredHost{IP: benchIP(i), CIDR: fmt.Sprintf("10.%d.%d.0/24", i>>16&255, i>>8&255), DiscoveredAt: benchTime, LastDiscovered: benchTime}
		if i%10 == 0 {
			metas = append(metas, store.HostMeta{IP: benchIP(i), Alias: fmt.Sprintf("host-%d", i), Notes: "rack 1"})
		}
	}
	if err := st.AddOrUpdateDiscoveredHostsBatch(hosts); err != nil {
		b.Fatal(err)
	}
	if err := st.SetHostMetaBatch(metas); err != nil {
		b.Fatal(err)
	}

	c := NewCoordinator(st)
	b.Cleanup(c.Stop)
	states := make(map[string]*pinger.HostState, n)
	for _, h := range c.pinger.GetAllHosts() {
		states[h.IP] = h
	}
	if len(states) != n {
		b.Fatalf("%d hosts, expected %d", len(states), n)
	}

	// The engine takes the state of a new host as it is. So remove all hosts and add them
	// again, with the state that their probes would give.
	size := engineConfig(st.GetSettings()).HistorySize
	for i := range n {
		h := states[benchIP(i)]
		if h.IsExcluded {
			continue
		}
		down := i%20 == 0
		h.Status, h.SentPackets = pinger.StatusUp, uint64(size)
		h.LatencyHistory = make([]float64, size)
		for j := range size {
			// A DOWN host has replies only at the start, and each 20th host loses each 4th
			// probe
			if down && j >= 5 || i%20 == 1 && j%4 == 0 {
				h.LatencyHistory[j] = -1
				continue
			}
			v := float64(1+(i+j)%50) + 0.25
			h.LatencyHistory[j] = v
			h.RecvPackets++
			h.LatencyMs, h.AvgLatencyMs, h.MinLatencyMs, h.MaxLatencyMs = v, v, 1.25, 50.25
		}
		h.PacketLoss = float64(h.SentPackets-h.RecvPackets) / float64(h.SentPackets) * 100
		checked := benchTime
		h.LastChecked, h.LastSeen, h.LastStateChange = &checked, &checked, &checked
		if down {
			h.Status, h.LastError, h.ConsecutiveFails = pinger.StatusDown, "request timed out", size-5
			h.DownSince = &checked
		}
	}
	c.pinger.SetHosts(nil)
	c.pinger.SetHosts(states)

	ts := c.pinger.GetTimeseriesStore()
	for ip, h := range states {
		for j, v := range h.LatencyHistory {
			ts.Record(ip, benchTime.Add(time.Duration(j)*time.Second), max(v, 0), v >= 0)
		}
	}
	return c
}

// A rebuild follows each change of the targets.
func BenchmarkRebuildTargetList(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprintf("hosts=%d", n), func(b *testing.B) {
			c := benchCoordinator(b, n)
			b.ReportAllocs()
			for b.Loop() {
				c.RebuildTargetList()
			}
		})
	}
}

// benchCIDRs gives n CIDRs with three prefix lengths.
func benchCIDRs(n int) []store.CIDRConfig {
	res := make([]store.CIDRConfig, n)
	for i := range res {
		var cidr string
		switch i % 3 {
		case 0:
			cidr = benchIP(i) + "/32"
		case 1:
			cidr = fmt.Sprintf("172.%d.%d.0/24", 16+i>>16&15, i>>8&255)
		default:
			cidr = fmt.Sprintf("192.168.%d.%d/28", i>>4&255, (i&15)*16)
		}
		res[i] = store.CIDRConfig{CIDR: cidr, Enabled: true}
	}
	return res
}

func BenchmarkCIDRIndexBuild(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprintf("cidrs=%d", n), func(b *testing.B) {
			cidrs := benchCIDRs(n)
			b.ReportAllocs()
			for b.Loop() {
				newCIDRIndex(cidrs)
			}
		})
	}
}

// One operation looks up 1,000 addresses.
func BenchmarkCIDRIndexLookup(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprintf("cidrs=%d", n), func(b *testing.B) {
			idx := newCIDRIndex(benchCIDRs(n))
			ips := make([]string, 1000)
			for i := range ips {
				ips[i] = benchIP(i)
			}
			b.ReportAllocs()
			for b.Loop() {
				for _, ip := range ips {
					idx.lookup(ip)
				}
			}
		})
	}
}

// The check of a configuration file for an import. The store has n single-address CIDRs.
// The file keeps 90% of them, changes the description of each 10th one, and adds 10%.
func BenchmarkPlanConfig(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprintf("cidrs=%d", n), func(b *testing.B) {
			c := benchCoordinator(b, 0)
			current := store.ConfigReplacement{Settings: c.store.GetSettings()}
			var cidrs []store.CIDRConfig
			for i := range n {
				cfg := store.CIDRConfig{CIDR: benchIP(i) + "/32", Enabled: true, CreatedAt: benchTime}
				current.CIDRs = append(current.CIDRs, cfg)
				if i%10 == 1 {
					cfg.CIDR = benchIP(i+n) + "/32"
				}
				if i%10 == 2 {
					cfg.Description = "changed"
				}
				cidrs = append(cidrs, cfg)
			}
			if err := c.store.ReplaceConfig(current); err != nil {
				b.Fatal(err)
			}
			var exclusions []store.ExclusionConfig
			for i := range 100 {
				exclusions = append(exclusions, store.ExclusionConfig{Rule: fmt.Sprintf("10.200.%d.0/24", i), Enabled: true})
			}
			file := ConfigFile{Version: configFileVersion, SchemaVersion: store.SchemaVersion, CIDRs: &cidrs, Exclusions: &exclusions}
			b.ReportAllocs()
			for b.Loop() {
				if plan := c.planConfig(file); !plan.changes.Valid || len(plan.changes.CIDRs.Added) != n/10 {
					b.Fatalf("unexpected plan: valid %t, errors %d", plan.changes.Valid, len(plan.changes.Errors))
				}
			}
		})
	}
}

// The check of a CSV file with one row for each host.
func BenchmarkPlanHostImport(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprintf("hosts=%d", n), func(b *testing.B) {
			c := benchCoordinator(b, n)
			var csv strings.Builder
			csv.WriteString("ip,alias,notes\n")
			for i := range n {
				fmt.Fprintf(&csv, "%s,name-%d,rack 2\n", benchIP(i), i)
			}
			data := []byte(csv.String())
			b.ReportAllocs()
			for b.Loop() {
				res, metas, err := c.planHostImport(data)
				if err != nil || res.Rows != n || len(metas) != n {
					b.Fatalf("rows %d, changes %d, error %v", res.Rows, len(metas), err)
				}
			}
		})
	}
}

// discardResponse is a ResponseWriter that keeps only the status and the size of the body.
type discardResponse struct {
	header http.Header
	status int
	size   int
}

func (d *discardResponse) Header() http.Header    { return d.header }
func (d *discardResponse) WriteHeader(status int) { d.status = status }
func (d *discardResponse) Write(p []byte) (int, error) {
	d.size += len(p)
	return len(p), nil
}

// benchRequest measures one GET request to a handler. Each operation first makes the cached
// answers invalid, as a change of a host does.
//
// encoding/json keeps its buffers in a pool, and a garbage collection empties it. With a
// collection at a random time, the B/op of the same code differs by more than 10% from one
// run to the next. So there is no collection while the benchmark runs (up to a limit of
// the memory): ns/op does not have the time of the collections.
func benchRequest(b *testing.B, url string, handler func(*Server) http.HandlerFunc) {
	benchRequestOn(b, benchSizes, func(b *testing.B, n int) *Coordinator { return benchCoordinator(b, n) }, url, handler)
}

// benchRequestOn is benchRequest with these numbers of hosts and this fixture.
func benchRequestOn(b *testing.B, sizes []int, fixture func(*testing.B, int) *Coordinator, url string, handler func(*Server) http.HandlerFunc) {
	for _, n := range sizes {
		b.Run(fmt.Sprintf("hosts=%d", n), func(b *testing.B) {
			c := fixture(b, n)
			h := handler(NewServer(c, ""))
			req := httptest.NewRequest(http.MethodGet, url, nil)
			request := func() {
				c.invalidateSnapshots()
				res := &discardResponse{header: make(http.Header), status: http.StatusOK}
				h(res, req)
				if res.status != http.StatusOK || res.size < 100 {
					b.Fatalf("status %d, %d bytes", res.status, res.size)
				}
			}
			runtime.GC()
			oldLimit := debug.SetMemoryLimit(2 << 30)
			oldPercent := debug.SetGCPercent(-1)
			defer func() {
				debug.SetGCPercent(oldPercent)
				debug.SetMemoryLimit(oldLimit)
			}()
			request() // fill the pool
			b.ReportAllocs()
			for b.Loop() {
				request()
			}
		})
	}
}

func BenchmarkHostsJSON(b *testing.B) {
	benchRequest(b, "/api/hosts", func(s *Server) http.HandlerFunc { return s.handleHosts })
}

// One page of the host table of the dashboard: a snapshot, a filter and a sort of all hosts.
func BenchmarkHostsPageJSON(b *testing.B) {
	benchRequest(b, "/api/hosts?page=2&limit=50&sort=status&search=10.&lightweight=true",
		func(s *Server) http.HandlerFunc { return s.handleHosts })
}

func BenchmarkSubnetsMatrixJSON(b *testing.B) {
	benchRequest(b, "/api/subnets/matrix", func(s *Server) http.HandlerFunc { return s.handleSubnetsMatrix })
}

func BenchmarkOutliersJSON(b *testing.B) {
	benchRequest(b, "/api/metrics/outliers", func(s *Server) http.HandlerFunc { return s.handleOutliers })
}

// An outage: one operation is a host that goes DOWN and comes back UP. The engine calls
// this function for each of the two changes: it makes the cached answers invalid and sends
// the event to one open stream.
func BenchmarkStateChange(b *testing.B) {
	c := benchCoordinator(b, 1000)
	stream := make(chan []byte, 1)
	c.sseClients[stream] = true
	defer clear(c.sseClients)
	h, ok := c.pinger.GetHost(benchIP(1))
	if !ok || h.Status != pinger.StatusUp {
		b.Fatal("expected a host that is UP")
	}
	h.LastError = "request timed out"
	change := func(from, to pinger.HostStatus) {
		c.handleEngineStateChange(h, from, to)
		<-stream
	}
	outage := func() {
		change(pinger.StatusUp, pinger.StatusDown)
		change(pinger.StatusDown, pinger.StatusUp)
	}
	outage() // fill the buffers
	b.ReportAllocs()
	for b.Loop() {
		outage()
	}
}

// One event to all open streams.
func BenchmarkBroadcastEvent(b *testing.B) {
	for _, clients := range []int{1, 100} {
		b.Run(fmt.Sprintf("clients=%d", clients), func(b *testing.B) {
			c := benchCoordinator(b, 0)
			streams := make([]chan []byte, clients)
			for i := range streams {
				streams[i] = make(chan []byte, 1)
				c.sseClients[streams[i]] = true
			}
			defer clear(c.sseClients) // Stop closes no stream of this benchmark
			event := map[string]any{"ip": "10.0.0.1", "status": "DOWN", "alias": "core-switch-01", "latencyMs": 1.25}
			b.ReportAllocs()
			for b.Loop() {
				c.broadcastEvent("state_change", event)
				for _, ch := range streams {
					<-ch
				}
			}
		})
	}
}
