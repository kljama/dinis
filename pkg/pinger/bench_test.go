package pinger

import (
	"context"
	"fmt"
	"testing"
	"time"

	"dinis/pkg/timeseries"
)

// The benchmarks of the probe engine send no packet: the engine gets a fake prober, and no
// benchmark starts its goroutines.

var benchSizes = []int{1000, 10000}

func benchHosts(n int) (map[string]*HostState, []string) {
	hosts := make(map[string]*HostState, n)
	ips := make([]string, n)
	for i := range n {
		ip := fmt.Sprintf("10.%d.%d.%d", i>>16&255, i>>8&255, i&255)
		ips[i] = ip
		hosts[ip] = &HostState{
			IP: ip, Alias: fmt.Sprintf("host-%d", i), CIDR: fmt.Sprintf("10.%d.%d.0/24", i>>16&255, i>>8&255),
			Status: StatusUp, LatencyMs: 1.5, LatencyHistory: make([]float64, DefaultConfig().HistorySize),
		}
	}
	return hosts, ips
}

func benchEngine(b *testing.B, n int) *Engine {
	b.Helper()
	e := NewEngine(DefaultConfig())
	e.prober = &fakeProber{res: PingResult{Success: true, LatencyMs: 1.25, Sent: time.Unix(1700000000, 0)}}
	hosts, _ := benchHosts(n)
	e.SetHosts(hosts)
	return e
}

// One operation is one scheduled probe: the scheduler takes the next job, and the engine
// applies the result. The benchmark moves the clock of the schedule, so it does not wait.
func BenchmarkScheduleAndApplyProbe(b *testing.B) {
	benchProbes(b, PingResult{Success: true, LatencyMs: 1.25}, StatusUp)
}

// The same during an outage: no host answers, and all hosts are DOWN.
func BenchmarkScheduleAndApplyLostProbe(b *testing.B) {
	benchProbes(b, PingResult{Error: "request timed out"}, StatusDown)
}

func benchProbes(b *testing.B, res PingResult, status HostStatus) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprintf("hosts=%d", n), func(b *testing.B) {
			e := benchEngine(b, n)
			res.Sent = time.Unix(1700000000, 0)
			e.prober = &fakeProber{res: res}
			for _, h := range e.hosts {
				e.schedAddUnsafe(h, true)
			}
			probe := func() {
				for {
					e.mu.Lock()
					job, wait, ok := e.nextJobUnsafe()
					e.mu.Unlock()
					if ok {
						e.probeAndApply(job)
						return
					}
					if wait < 0 {
						b.Fatal("no probe is scheduled")
					}
					e.epoch = e.epoch.Add(-wait) // the next probe is due now
				}
			}
			// Fill the histories first: a buffer that still grows gives a number of
			// allocations that depends on the number of operations.
			for range n * (timeseries.RawSampleRetention + 10) {
				probe()
			}
			b.ReportAllocs()
			for b.Loop() {
				probe()
			}
			if up := e.GetSummary(); status == StatusUp && up.UpCount != n || status == StatusDown && up.DownCount != n {
				b.Fatalf("expected %d hosts that are %s: %+v", n, status, up)
			}
		})
	}
}

// A rebuild of the target list gives the engine all hosts again, and the engine brings its
// schedule in line.
func BenchmarkSetTargets(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprintf("hosts=%d", n), func(b *testing.B) {
			e := benchEngine(b, n)
			e.ctx = context.Background() // as after Start, without its goroutines
			hosts, _ := benchHosts(n)
			intervals := map[string]time.Duration{"10.0.0.0/24": 10 * time.Second}
			e.SetTargetsAndIntervals(hosts, intervals)
			b.ReportAllocs()
			for b.Loop() {
				e.SetTargetsAndIntervals(hosts, intervals)
			}
		})
	}
}

func BenchmarkGetAllHosts(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprintf("hosts=%d", n), func(b *testing.B) {
			e := benchEngine(b, n)
			b.ReportAllocs()
			for b.Loop() {
				if len(e.GetAllHosts()) != n {
					b.Fatal("wrong number of hosts")
				}
			}
		})
	}
}

// The heartbeat of the dashboard reads the summary each second.
func BenchmarkGetSummary(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprintf("hosts=%d", n), func(b *testing.B) {
			e := benchEngine(b, n)
			b.ReportAllocs()
			for b.Loop() {
				if e.GetSummary().TotalTargets != n {
					b.Fatal("wrong number of hosts")
				}
			}
		})
	}
}
