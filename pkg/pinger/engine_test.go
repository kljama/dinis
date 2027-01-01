package pinger

import (
	"container/heap"
	"context"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestEngineLifecycle(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Interval = 200 * time.Millisecond
	cfg.Timeout = 200 * time.Millisecond
	cfg.FailThreshold = 1

	engine := NewEngine(cfg)

	hosts := map[string]*HostState{
		"127.0.0.1": {
			IP:     "127.0.0.1",
			Alias:  "Localhost Loopback",
			CIDR:   "127.0.0.1/32",
			Status: StatusPending,
		},
		"192.0.2.1": {
			IP:         "192.0.2.1",
			Alias:      "Excluded Test Host",
			CIDR:       "192.0.2.0/24",
			Status:     StatusExcluded,
			IsExcluded: true,
		},
	}

	engine.SetHosts(hosts)

	// Test PingSingle
	res := engine.PingSingle(context.Background(), "127.0.0.1")
	if !res.Success {
		t.Fatalf("PingSingle failed: %v", res.Error)
	}

	h, ok := engine.GetHost("127.0.0.1")
	if !ok || h.Status != StatusUp {
		t.Fatalf("expected host 127.0.0.1 to be UP, got status %s", h.Status)
	}
	// A manual probe sets the status, not the statistics of the scheduled probes
	if h.SentPackets != 0 || h.RecvPackets != 0 || len(h.LatencyHistory) != 0 || h.LatencyMs <= 0 || h.LastSeen == nil {
		t.Errorf("expected status and latency without statistics, got sent=%d recv=%d history=%v latency=%f",
			h.SentPackets, h.RecvPackets, h.LatencyHistory, h.LatencyMs)
	}

	summary := engine.GetSummary()
	if summary.TotalTargets != 2 {
		t.Errorf("expected 2 total targets, got %d", summary.TotalTargets)
	}
	if summary.UpCount != 1 {
		t.Errorf("expected 1 UP host, got %d", summary.UpCount)
	}
	if summary.ExcludedCount != 1 {
		t.Errorf("expected 1 Excluded host, got %d", summary.ExcludedCount)
	}
}

func TestEnginePacing(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Interval = 1000 * time.Millisecond
	cfg.Timeout = 200 * time.Millisecond

	engine := NewEngine(cfg)

	hosts := make(map[string]*HostState)
	for i := 1; i <= 10; i++ {
		ip := fmt.Sprintf("127.0.0.%d", i)
		hosts[ip] = &HostState{
			IP:     ip,
			CIDR:   "127.0.0.0/24",
			Status: StatusPending,
		}
	}
	engine.SetHosts(hosts)

	summary := engine.GetSummary()
	if summary.PacketsPerSec <= 0 {
		t.Errorf("expected positive PacketsPerSec, got %f", summary.PacketsPerSec)
	}
	if summary.PacedDelayMs <= 0 {
		t.Errorf("expected positive PacedDelayMs, got %f", summary.PacedDelayMs)
	}

	// 10 hosts at a 1000ms interval: one probe every 100ms on average
	expectedPace := 100.0
	if summary.PacedDelayMs < 95.0 || summary.PacedDelayMs > 105.0 {
		t.Errorf("expected ~%f ms pace delay, got %f ms", expectedPace, summary.PacedDelayMs)
	}
}

func TestEnginePacingWithWake(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Interval = 500 * time.Millisecond
	cfg.Timeout = 100 * time.Millisecond
	cfg.Concurrency = 10

	engine := NewEngine(cfg)

	hosts := make(map[string]*HostState)
	for i := 1; i <= 5; i++ {
		ip := fmt.Sprintf("127.0.0.%d", i)
		hosts[ip] = &HostState{
			IP:     ip,
			CIDR:   "127.0.0.0/24",
			Status: StatusPending,
		}
	}
	engine.SetHosts(hosts)

	engine.Start()
	defer engine.Stop()

	// Simulate the Wake() call RebuildTargetList makes right after startup
	engine.Wake()

	// Every host is probed within one interval of Start (first probes are spread over it)
	deadline := time.Now().Add(3 * cfg.Interval)
	for {
		unprobed := 0
		for ip := range hosts {
			if h, ok := engine.GetHost(ip); !ok || h.SentPackets == 0 {
				unprobed++
			}
		}
		if unprobed == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected all hosts to be probed within %v of Start, %d still unprobed", 3*cfg.Interval, unprobed)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestEngineMinMaxAvgLatencyProgression(t *testing.T) {
	engine := NewEngine(DefaultConfig())
	h := &HostState{
		IP:     "10.0.0.1",
		Status: StatusPending,
	}

	// 1st probe: 20ms
	engine.applyResult(h, PingResult{Success: true, LatencyMs: 20.0})
	if h.MinLatencyMs != 20.0 || h.MaxLatencyMs != 20.0 || h.AvgLatencyMs != 20.0 {
		t.Fatalf("expected min=20, max=20, avg=20 after first probe, got min=%f, max=%f, avg=%f", h.MinLatencyMs, h.MaxLatencyMs, h.AvgLatencyMs)
	}

	// 2nd probe: 50ms (higher latency -> max should update, min should remain 20ms)
	engine.applyResult(h, PingResult{Success: true, LatencyMs: 50.0})
	if h.MinLatencyMs != 20.0 || h.MaxLatencyMs != 50.0 {
		t.Fatalf("expected min=20, max=50 after higher probe, got min=%f, max=%f", h.MinLatencyMs, h.MaxLatencyMs)
	}

	// 3rd probe: 5ms (lower latency -> min should update to 5ms, max should remain 50ms)
	engine.applyResult(h, PingResult{Success: true, LatencyMs: 5.0})
	if h.MinLatencyMs != 5.0 || h.MaxLatencyMs != 50.0 {
		t.Fatalf("expected min=5, max=50 after lower probe, got min=%f, max=%f", h.MinLatencyMs, h.MaxLatencyMs)
	}

	// The average is the mean of the replies in the history; a lost probe does not count
	engine.applyResult(h, PingResult{Success: false, Error: "Request timeout"})
	if h.AvgLatencyMs != 25.0 {
		t.Fatalf("expected avg=25 (mean of 20, 50 and 5), got %f", h.AvgLatencyMs)
	}
}

func TestPacketLossZeroLatency(t *testing.T) {
	cfg := EngineConfig{
		Interval:      100 * time.Millisecond,
		Timeout:       50 * time.Millisecond,
		FailThreshold: 2,
		HistorySize:   5,
	}
	engine := NewEngine(cfg)

	host := &HostState{
		IP: "127.0.0.1",
	}

	// Simulate host with ultra-fast 0.0ms latency probe
	engine.applyResult(host, PingResult{
		IP:        "127.0.0.1",
		Success:   true,
		LatencyMs: 0.0,
	})

	if host.PacketLoss != 0.0 {
		t.Errorf("expected 0%% packet loss for 0.0ms probe, got %f%%", host.PacketLoss)
	}

	// Now record a failed probe (-1)
	engine.applyResult(host, PingResult{
		IP:      "127.0.0.1",
		Success: false,
		Error:   "request timeout",
	})

	// 1 success (0.0ms), 1 failure (-1) => 50% packet loss
	if host.PacketLoss != 50.0 {
		t.Errorf("expected 50%% packet loss, got %f%%", host.PacketLoss)
	}
}

func TestCumulativePacketLoss(t *testing.T) {
	cfg := EngineConfig{
		Interval:      100 * time.Millisecond,
		Timeout:       50 * time.Millisecond,
		FailThreshold: 2,
		HistorySize:   5,
	}
	engine := NewEngine(cfg)

	host := &HostState{
		IP: "192.168.1.1",
	}

	// 1 failure
	engine.applyResult(host, PingResult{
		IP:      "192.168.1.1",
		Success: false,
		Error:   "timeout",
	})
	if host.PacketLoss != 100.0 {
		t.Fatalf("expected 100%% loss after 1 failed probe, got %f%%", host.PacketLoss)
	}

	// 9 successes
	for i := 0; i < 9; i++ {
		engine.applyResult(host, PingResult{
			IP:        "192.168.1.1",
			Success:   true,
			LatencyMs: 10.0,
		})
	}

	// Total: 10 sent, 9 received, 1 lost => 10% packet loss
	// Even though HistorySize is 5 and the failure rolled out of LatencyHistory
	if host.SentPackets != 10 || host.RecvPackets != 9 {
		t.Fatalf("expected sent=10 recv=9, got sent=%d recv=%d", host.SentPackets, host.RecvPackets)
	}
	if host.PacketLoss != 10.0 {
		t.Errorf("expected cumulative packet loss of 10.0%%, got %f%%", host.PacketLoss)
	}
}

func TestPerSubnetPacingAndExecution(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Interval = 1000 * time.Millisecond
	cfg.Timeout = 100 * time.Millisecond
	cfg.Concurrency = 10

	engine := NewEngine(cfg)

	hosts := map[string]*HostState{
		"127.0.0.1": {
			IP:     "127.0.0.1",
			CIDR:   "127.0.0.0/24",
			Status: StatusPending,
		},
		"127.0.0.2": {
			IP:     "127.0.0.2",
			CIDR:   "127.0.0.0/24",
			Status: StatusPending,
		},
		"127.0.1.1": {
			IP:     "127.0.1.1",
			CIDR:   "127.0.1.0/24",
			Status: StatusPending,
		},
	}

	subnetIntervals := map[string]time.Duration{
		"127.0.0.0/24": 500 * time.Millisecond,
		"127.0.1.0/24": 1500 * time.Millisecond,
	}

	engine.SetTargetsAndIntervals(hosts, subnetIntervals)

	summary := engine.GetSummary()
	// 2 hosts @ 500ms = 4 pkts/sec; 1 host @ 1500ms = 0.67 pkt/sec => total ~4.67 pkts/sec
	if summary.PacketsPerSec < 4.5 || summary.PacketsPerSec > 4.8 {
		t.Errorf("expected ~4.67 pkts/sec across subnets, got %f", summary.PacketsPerSec)
	}
	if summary.PacedDelayMs <= 0 {
		t.Errorf("expected positive weighted PacedDelayMs, got %f", summary.PacedDelayMs)
	}

	engine.Start()
	time.Sleep(1600 * time.Millisecond)
	engine.Stop()

	// Verify that targets received probes according to their independent intervals
	h1, ok1 := engine.GetHost("127.0.0.1")
	if !ok1 || h1.SentPackets < 3 {
		t.Errorf("expected 127.0.0.1 (500ms interval) to have sent at least 3 packets, got ok=%v, sent=%d", ok1, h1.SentPackets)
	}
	h2, ok2 := engine.GetHost("127.0.1.1")
	if !ok2 || h2.SentPackets == 0 {
		t.Errorf("expected 127.0.1.1 (1500ms interval) to have sent packets, got ok=%v, sent=%d", ok2, h2.SentPackets)
	}
	if h1.SentPackets <= h2.SentPackets {
		t.Errorf("expected 500ms subnet host to send more packets than 1500ms subnet host, got h1=%d, h2=%d", h1.SentPackets, h2.SentPackets)
	}
}

func TestEngineUpdateConfigResizesWorkers(t *testing.T) {
	waitWorkers := func(e *Engine, want int) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if e.ActiveWorkers() == want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("expected %d active workers, got %d", want, e.ActiveWorkers())
	}

	cfg := DefaultConfig()
	cfg.Concurrency = 2
	engine := NewEngine(cfg)
	engine.Start()
	waitWorkers(engine, 2)

	cfg.Concurrency = 6
	engine.UpdateConfig(cfg)
	waitWorkers(engine, 6)

	cfg.Concurrency = 1
	engine.UpdateConfig(cfg)
	waitWorkers(engine, 1)

	engine.Stop()
	waitWorkers(engine, 0)
}

func TestGetAllHostsLiteOmitsHistory(t *testing.T) {
	engine := NewEngine(DefaultConfig())
	engine.SetHosts(map[string]*HostState{
		"127.0.0.1": {IP: "127.0.0.1", CIDR: "127.0.0.1/32", Status: StatusPending},
	})
	applyProbe(engine, "127.0.0.1", true)

	full := engine.GetAllHosts()
	if len(full) != 1 || len(full[0].LatencyHistory) == 0 {
		t.Fatalf("expected full snapshot to include latency history, got %+v", full)
	}

	lite := engine.GetAllHostsLite()
	if len(lite) != 1 {
		t.Fatalf("expected 1 host, got %d", len(lite))
	}
	if lite[0].LatencyHistory != nil {
		t.Errorf("expected lite snapshot without latency history")
	}
	if lite[0].IP != "127.0.0.1" || lite[0].SentPackets != 1 {
		t.Errorf("expected lite snapshot to carry host fields, got %+v", lite[0])
	}

	// Snapshot is a copy: mutating it must not affect engine state
	lite[0].Alias = "mutated"
	if h, _ := engine.GetHost("127.0.0.1"); h.Alias == "mutated" {
		t.Errorf("expected lite snapshot to be detached from engine state")
	}
}

// probeRecorder collects probe completion times per IP via OnProbeRecorded.
type probeRecorder struct {
	mu    sync.Mutex
	times map[string][]time.Time
}

func newProbeRecorder(e *Engine) *probeRecorder {
	r := &probeRecorder{times: map[string][]time.Time{}}
	e.OnProbeRecorded = func(ip, alias, subnet string, latencyMs float64, success bool, ts time.Time) {
		r.mu.Lock()
		r.times[ip] = append(r.times[ip], ts)
		r.mu.Unlock()
	}
	return r
}

func (r *probeRecorder) get(ip string) []time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]time.Time(nil), r.times[ip]...)
}

func loopbackHosts(n int, cidr string) map[string]*HostState {
	hosts := make(map[string]*HostState, n)
	for i := 1; i <= n; i++ {
		ip := fmt.Sprintf("127.0.0.%d", i)
		hosts[ip] = &HostState{IP: ip, CIDR: cidr, Status: StatusPending}
	}
	return hosts
}

func TestNextSlot(t *testing.T) {
	s := time.Second
	cases := []struct {
		phase       float64
		iv, after   time.Duration
		want        time.Duration
		description string
	}{
		{0.25, 4 * s, 0, 1 * s, "first slot after start"},
		{0.25, 4 * s, 1 * s, 5 * s, "strictly after a slot"},
		{0.25, 4 * s, 4900 * time.Millisecond, 5 * s, "next slot in the same cycle"},
		{0.25, 4 * s, 5001 * time.Millisecond, 9 * s, "skips to the following cycle"},
		{0.5, 4 * s, -3 * s, -2 * s, "works before the epoch"},
		{0, 4 * s, 8 * s, 12 * s, "phase zero"},
	}
	for _, c := range cases {
		if got := nextSlot(c.phase, c.iv, c.after); got != c.want {
			t.Errorf("%s: nextSlot(%v, %v, %v) = %v, want %v", c.description, c.phase, c.iv, c.after, got, c.want)
		}
	}
}

// probeTimes returns the probe times (ms) within one cycle for hosts with the given interval.
func probeTimes(ips []string, iv, cycle float64) []float64 {
	var ts []float64
	for _, ip := range ips {
		for t := ipPhase(ip) * iv; t < cycle; t += iv {
			ts = append(ts, t)
		}
	}
	sort.Float64s(ts)
	return ts
}

// maxInWindow returns the largest number of probes within any window of w ms (cyclic).
func maxInWindow(ts []float64, w, cycle float64) int {
	best := 0
	for i, start := range ts {
		n := 0
		for j := 0; j < len(ts); j++ {
			d := ts[(i+j)%len(ts)] - start
			if d < 0 {
				d += cycle
			}
			if d > w {
				break
			}
			n++
		}
		if n > best {
			best = n
		}
	}
	return best
}

func subnetIPs(prefix string, nets int) []string {
	var ips []string
	for n := 0; n < nets; n++ {
		for i := 1; i <= 254; i++ {
			ips = append(ips, fmt.Sprintf("%s.%d.%d", prefix, n, i))
		}
	}
	return ips
}

// The hosts of a subnet must be spread over the interval. The former FNV hash of the address
// text put 80 hosts of 10.130.17.0/24 into the same 11 ms; the replies to such bursts were
// lost in the network.
func TestIPPhaseSpreadsSubnet(t *testing.T) {
	var ips []string
	for i := 1; i <= 254; i++ {
		ips = append(ips, fmt.Sprintf("10.130.17.%d", i))
	}
	ts := probeTimes(ips, 30000, 30000)
	minGap := ts[0] + 30000 - ts[len(ts)-1]
	for i := 1; i < len(ts); i++ {
		if g := ts[i] - ts[i-1]; g < minGap {
			minGap = g
		}
	}
	// Even spacing would be 118 ms
	if minGap < 50 {
		t.Errorf("two hosts of the /24 are probed %.3f ms apart, want at least 50 ms", minGap)
	}
	if n := maxInWindow(ts, 10, 30000); n > 1 {
		t.Errorf("%d probes of the /24 within 10 ms, want 1", n)
	}
}

func TestIPPhaseNoBurstsAcrossSubnets(t *testing.T) {
	// 16 subnets at 30 s and 16 at 60 s: 12,192 probes a minute, 2 per 10 ms on average
	ts := append(probeTimes(subnetIPs("10.130", 16), 30000, 60000), probeTimes(subnetIPs("10.131", 16), 60000, 60000)...)
	sort.Float64s(ts)
	if n := maxInWindow(ts, 10, 60000); n > 4 {
		t.Errorf("%d probes within 10 ms, want at most 4 (the FNV hash gave 101)", n)
	}
}

func TestIPPhaseIsStableAndInRange(t *testing.T) {
	for _, ip := range []string{"0.0.0.0", "10.130.17.102", "255.255.255.255", "::ffff:10.130.17.102", "2001:db8::1", "not-an-ip"} {
		p := ipPhase(ip)
		if p < 0 || p >= 1 || p != ipPhase(ip) {
			t.Errorf("ipPhase(%q) = %v, want a stable value in [0, 1)", ip, p)
		}
	}
	if ipPhase("::ffff:10.130.17.102") != ipPhase("10.130.17.102") {
		t.Error("an IPv4-mapped IPv6 address must get the slot of its IPv4 address")
	}
	// Other targets: adjacent addresses must not share a slot either
	if d := ipPhase("2001:db8::1") - ipPhase("2001:db8::2"); d > -0.01 && d < 0.01 {
		t.Errorf("adjacent IPv6 addresses are only %.5f intervals apart", d)
	}
}

// By default a DOWN host keeps its normal interval, so a recovery is found within one
// interval and the probe data has no gaps during an outage.
func TestDefaultConfigKeepsDownHostsOnTheirInterval(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.DownProbeInterval != 0 {
		t.Fatalf("expected the down-probe back-off to be off by default, got %v", cfg.DownProbeInterval)
	}
	e := NewEngine(cfg)
	since := time.Now().Add(-time.Hour)
	h := &HostState{IP: "10.0.0.1", Status: StatusDown, ConsecutiveFails: 60, LastStateChange: &since}
	if got := e.probeIntervalUnsafe(h); got != cfg.Interval {
		t.Fatalf("DOWN host for an hour: got interval %v, want %v", got, cfg.Interval)
	}
}

func TestProbeIntervalBackoffForLongDownHosts(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Interval = 60 * time.Second
	cfg.DownProbeInterval = 5 * time.Minute
	e := NewEngine(cfg)

	longAgo := time.Now().Add(-10 * time.Minute)
	recently := time.Now().Add(-1 * time.Minute)
	cases := []struct {
		host *HostState
		want time.Duration
		desc string
	}{
		{&HostState{IP: "10.0.0.1", Status: StatusDown, ConsecutiveFails: 12, LastStateChange: &longAgo}, 5 * time.Minute, "DOWN for 10 minutes backs off"},
		{&HostState{IP: "10.0.0.2", Status: StatusDown, ConsecutiveFails: 2, LastStateChange: &recently}, 60 * time.Second, "DOWN for 1 minute keeps the normal interval"},
		{&HostState{IP: "10.0.0.4", Status: StatusDown, ConsecutiveSuccesses: 1, LastStateChange: &longAgo}, 60 * time.Second, "DOWN host whose last probe replied keeps the normal interval"},
		{&HostState{IP: "10.0.0.3", Status: StatusUp, LastStateChange: &longAgo}, 60 * time.Second, "UP host keeps the normal interval"},
	}
	for _, c := range cases {
		if got := e.probeIntervalUnsafe(c.host); got != c.want {
			t.Errorf("%s: got %v, want %v", c.desc, got, c.want)
		}
	}

	e.config.DownProbeInterval = 0
	if got := e.probeIntervalUnsafe(cases[0].host); got != 60*time.Second {
		t.Errorf("back-off disabled: got %v, want 60s", got)
	}
	e.config.DownProbeInterval = 30 * time.Second
	if got := e.probeIntervalUnsafe(cases[0].host); got != 60*time.Second {
		t.Errorf("down-probe interval shorter than the normal interval must not speed probing up: got %v", got)
	}
}

func TestScheduleProbesNewHostPromptly(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Interval = 30 * time.Second
	cfg.Timeout = 200 * time.Millisecond
	cfg.Concurrency = 4
	e := NewEngine(cfg)
	rec := newProbeRecorder(e)

	e.SetHosts(loopbackHosts(3, ""))
	e.Start()
	defer e.Stop()

	time.Sleep(500 * time.Millisecond)
	added := time.Now()
	hosts := loopbackHosts(3, "")
	hosts["127.0.0.50"] = &HostState{IP: "127.0.0.50", Status: StatusPending}
	e.SetHosts(hosts)

	deadline := added.Add(newHostSpread + 2*time.Second)
	for len(rec.get("127.0.0.50")) == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("host added while running was not probed within %v (interval %v)", newHostSpread+2*time.Second, cfg.Interval)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestScheduleIntervalChangeTakesEffectImmediately(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Interval = 30 * time.Second
	cfg.Timeout = 200 * time.Millisecond
	cfg.Concurrency = 4
	e := NewEngine(cfg)
	rec := newProbeRecorder(e)

	hosts := loopbackHosts(3, "")
	e.SetHosts(hosts)
	e.Start()
	defer e.Stop()

	time.Sleep(500 * time.Millisecond)
	changed := time.Now()
	cfg.Interval = 1 * time.Second
	e.UpdateConfig(cfg)
	time.Sleep(4 * time.Second)

	for ip := range hosts {
		n := 0
		for _, ts := range rec.get(ip) {
			if ts.After(changed) {
				n++
			}
		}
		if n < 3 {
			t.Errorf("%s: expected at least 3 probes in the 4s after switching to a 1s interval, got %d", ip, n)
		}
	}
}

func TestScheduleKeepsPerHostSpacingEven(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Interval = 1 * time.Second
	cfg.Timeout = 200 * time.Millisecond
	cfg.Concurrency = 4
	e := NewEngine(cfg)
	rec := newProbeRecorder(e)

	hosts := loopbackHosts(5, "")
	e.SetHosts(hosts)
	e.Start()
	time.Sleep(5500 * time.Millisecond)
	e.Stop()

	for ip := range hosts {
		ts := rec.get(ip)
		if len(ts) < 4 {
			t.Errorf("%s: expected at least 4 probes in 5.5s at a 1s interval, got %d", ip, len(ts))
			continue
		}
		for i := 1; i < len(ts); i++ {
			if gap := ts[i].Sub(ts[i-1]); gap < 800*time.Millisecond || gap > 1200*time.Millisecond {
				t.Errorf("%s: probe gap %v outside 0.8-1.2s for a 1s interval", ip, gap)
			}
		}
	}
}

func TestScheduleStopsProbingRemovedAndExcludedHosts(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Interval = 500 * time.Millisecond
	cfg.Timeout = 200 * time.Millisecond
	cfg.Concurrency = 4
	e := NewEngine(cfg)
	rec := newProbeRecorder(e)

	e.SetHosts(loopbackHosts(3, ""))
	e.Start()
	defer e.Stop()
	time.Sleep(1200 * time.Millisecond)

	// Remove 127.0.0.2 and exclude 127.0.0.3
	hosts := loopbackHosts(1, "")
	hosts["127.0.0.3"] = &HostState{IP: "127.0.0.3", Status: StatusExcluded, IsExcluded: true}
	e.SetHosts(hosts)
	time.Sleep(300 * time.Millisecond) // let probes already in flight finish
	before2, before3 := len(rec.get("127.0.0.2")), len(rec.get("127.0.0.3"))
	time.Sleep(1500 * time.Millisecond)

	if after := len(rec.get("127.0.0.2")); after != before2 {
		t.Errorf("removed host was probed %d more times", after-before2)
	}
	if after := len(rec.get("127.0.0.3")); after != before3 {
		t.Errorf("excluded host was probed %d more times", after-before3)
	}
	if len(rec.get("127.0.0.1")) < 4 {
		t.Errorf("remaining host should keep being probed, got %d probes", len(rec.get("127.0.0.1")))
	}
}

// Unreachable hosts hold a worker for the whole timeout. Their probes may use only part of
// the pool, so a host that answers keeps its interval during a large outage.
func TestScheduleFailingHostsCannotStarveHealthyHosts(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Interval = 1 * time.Second
	cfg.Timeout = 1 * time.Second
	cfg.Concurrency = 4
	e := NewEngine(cfg)
	rec := newProbeRecorder(e)

	hosts := map[string]*HostState{
		"127.0.0.1": {IP: "127.0.0.1", CIDR: "127.0.0.0/24", Status: StatusPending},
	}
	for i := 1; i <= 20; i++ {
		ip := fmt.Sprintf("192.0.2.%d", i) // TEST-NET-1: unreachable
		hosts[ip] = &HostState{IP: ip, CIDR: "192.0.2.0/24", Status: StatusPending}
	}
	e.SetHosts(hosts)
	e.Start()
	start := time.Now()
	time.Sleep(10 * time.Second)
	e.Stop()

	// After the first round every unreachable host is a failing host, capped below the pool size.
	var maxGap time.Duration
	ts := rec.get("127.0.0.1")
	for i := 1; i < len(ts); i++ {
		if ts[i-1].Sub(start) < 6*time.Second {
			continue
		}
		if gap := ts[i].Sub(ts[i-1]); gap > maxGap {
			maxGap = gap
		}
	}
	if maxGap == 0 {
		t.Fatalf("healthy host was not probed after warm-up (%d probes total)", len(ts))
	}
	t.Logf("healthy host: max probe gap after warm-up %v (interval %v)", maxGap, cfg.Interval)
	if maxGap > 1500*time.Millisecond {
		t.Errorf("healthy host probe gap reached %v with a 1s interval while unreachable hosts saturated the pool", maxGap)
	}
}

// applyProbe applies a probe result as probeAndApply does.
func applyProbe(e *Engine, ip string, success bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	h := e.hosts[ip]
	res := PingResult{IP: ip, Success: success, LatencyMs: 1, Error: "Request timeout"}
	if success {
		res.Error = ""
	}
	e.applyResult(h, res)
}

func TestRecoveryThreshold(t *testing.T) {
	cfg := DefaultConfig()
	cfg.FailThreshold = 2
	cfg.RecoveryThreshold = 3
	e := NewEngine(cfg)
	ip := "10.0.0.1"
	e.SetHosts(map[string]*HostState{ip: {IP: ip, Status: StatusPending}})

	applyProbe(e, ip, true)
	if h, _ := e.GetHost(ip); h.Status != StatusUp {
		t.Fatalf("a PENDING host must be UP after its first reply, got %s", h.Status)
	}
	applyProbe(e, ip, false)
	applyProbe(e, ip, false)
	if h, _ := e.GetHost(ip); h.Status != StatusDown {
		t.Fatalf("expected DOWN after 2 failures, got %s", h.Status)
	}
	// Intermittent replies do not end the outage
	for _, ok := range []bool{true, true, false, true, true} {
		applyProbe(e, ip, ok)
		if h, _ := e.GetHost(ip); h.Status != StatusDown {
			t.Fatalf("expected the host to stay DOWN before 3 replies in sequence, got %s", h.Status)
		}
	}
	applyProbe(e, ip, true) // third reply in sequence
	if h, _ := e.GetHost(ip); h.Status != StatusUp {
		t.Fatalf("expected UP after 3 replies in sequence, got %s", h.Status)
	}
}

func TestNormalizeConfigRecoveryThreshold(t *testing.T) {
	e := NewEngine(EngineConfig{})
	if e.config.RecoveryThreshold != 1 {
		t.Fatalf("expected a missing recovery threshold to default to 1, got %d", e.config.RecoveryThreshold)
	}
	e.UpdateConfig(EngineConfig{Interval: time.Second})
	if e.config.RecoveryThreshold != 1 || e.config.FailThreshold != 2 || e.config.Timeout <= 0 || e.config.HistorySize <= 0 {
		t.Fatalf("UpdateConfig must normalize the configuration, got %+v", e.config)
	}
}

// A target-list rebuild built before a status change must not overwrite the start of the
// outage that the status change set.
func TestStaleTargetListKeepsDownSince(t *testing.T) {
	e := NewEngine(DefaultConfig())
	ip := "10.0.0.1"
	e.SetHosts(map[string]*HostState{ip: {IP: ip, Status: StatusUp}})
	stale := map[string]*HostState{ip: {IP: ip, Status: StatusUp, Alias: "core"}}

	applyProbe(e, ip, false)
	applyProbe(e, ip, false)
	down, _ := e.GetHost(ip)
	e.SetTargetsAndIntervals(stale, nil)

	h, _ := e.GetHost(ip)
	if h.Status != StatusDown || h.DownSince == nil || h.DownSince != down.DownSince {
		t.Fatalf("expected DOWN with its start, got status=%s downSince=%v", h.Status, h.DownSince)
	}
	if h.Alias != "core" {
		t.Fatalf("expected the metadata of the new target list, got alias %q", h.Alias)
	}
	if s := e.GetSummary(); s.DownCount != 1 {
		t.Fatalf("expected 1 DOWN host in the summary, got %d", s.DownCount)
	}
}

// DownSince is set when a host becomes DOWN, stays while it is DOWN and ends with a
// recovery or an exclusion.
func TestDownSinceFollowsTheStatus(t *testing.T) {
	cfg := DefaultConfig()
	cfg.FailThreshold = 2
	cfg.RecoveryThreshold = 2
	e := NewEngine(cfg)
	ip := "10.0.0.1"
	e.SetHosts(map[string]*HostState{ip: {IP: ip, Status: StatusPending}})
	since := func() *time.Time {
		t.Helper()
		h, _ := e.GetHost(ip)
		down := e.DownSince()
		if (h.Status == StatusDown) != (h.DownSince != nil) || (h.DownSince != nil) != (len(down) == 1) {
			t.Fatalf("status %s, downSince %v, DownSince() %v", h.Status, h.DownSince, down)
		}
		if h.DownSince != nil && (!h.DownSince.Equal(*h.LastStateChange) || !down[ip].Equal(*h.DownSince)) {
			t.Fatalf("downSince %v, lastStateChange %v, DownSince() %v", h.DownSince, h.LastStateChange, down)
		}
		return h.DownSince
	}

	applyProbe(e, ip, false)
	if since() != nil {
		t.Fatal("DOWN after one failed probe")
	}
	before := time.Now()
	applyProbe(e, ip, false)
	start := since()
	if start == nil || start.Before(before) || start.After(time.Now()) {
		t.Fatalf("start of the outage %v", start)
	}
	// Failed probes and one reply (the threshold is 2) keep the start
	for _, reply := range []bool{false, true, false} {
		applyProbe(e, ip, reply)
		if since() != start {
			t.Fatal("the start of the outage changed")
		}
	}
	applyProbe(e, ip, true)
	applyProbe(e, ip, true)
	if since() != nil {
		t.Fatal("downSince after the recovery")
	}

	applyProbe(e, ip, false)
	applyProbe(e, ip, false)
	if next := since(); next == nil || next == start {
		t.Fatalf("expected a new start, got %v", next)
	}
	e.SetHosts(map[string]*HostState{ip: {IP: ip, Status: StatusExcluded, IsExcluded: true}})
	if since() != nil {
		t.Fatal("downSince of an excluded host")
	}
}

// A reader never sees a DOWN host without the start of its outage, or an UP host with one,
// while probes change the status.
func TestDownSinceIsConsistentWhileTheStatusChanges(t *testing.T) {
	cfg := DefaultConfig()
	cfg.FailThreshold = 1
	cfg.RecoveryThreshold = 1
	e := NewEngine(cfg)
	hosts := loopbackHosts(20, "127.0.0.0/24")
	var ips []string
	for ip := range hosts {
		ips = append(ips, ip)
	}
	e.SetHosts(hosts)

	stop := make(chan struct{})
	var writers, readers sync.WaitGroup
	for w := range 4 {
		writers.Add(1)
		go func() {
			defer writers.Done()
			for i := range 2000 {
				applyProbe(e, ips[(w+i)%len(ips)], i%2 == 0)
			}
		}()
	}
	var wrong atomic.Int64
	for range 4 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				for _, h := range e.GetAllHosts() {
					if (h.Status == StatusDown) != (h.DownSince != nil) {
						wrong.Add(1)
					}
				}
				e.DownSince()
				select {
				case <-stop:
					return
				default:
				}
			}
		}()
	}
	writers.Wait()
	close(stop)
	readers.Wait()
	if n := wrong.Load(); n > 0 {
		t.Fatalf("%d reads of a host whose downSince does not fit its status", n)
	}
}

func TestPingSingleDoesNotChangeExcludedHost(t *testing.T) {
	e := NewEngine(DefaultConfig())
	ip := "127.0.0.1"
	e.SetHosts(map[string]*HostState{ip: {IP: ip, Status: StatusExcluded, IsExcluded: true}})
	changed := false
	e.OnStateChange = func(*HostState, HostStatus, HostStatus) { changed = true }

	res := e.PingSingle(context.Background(), ip)
	h, _ := e.GetHost(ip)
	if h.Status != StatusExcluded || h.SentPackets != 0 || len(h.LatencyHistory) != 0 || changed {
		t.Fatalf("an excluded host must keep its state, got status=%s sent=%d history=%v changed=%v", h.Status, h.SentPackets, h.LatencyHistory, changed)
	}
	if res.IP != ip {
		t.Fatalf("expected the probe result to be returned, got %+v", res)
	}
}

func TestPingSingleIgnoresCancelledProbe(t *testing.T) {
	e := NewEngine(DefaultConfig())
	ip := "127.0.0.1"
	e.SetHosts(map[string]*HostState{ip: {IP: ip, Status: StatusUp}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e.PingSingle(ctx, ip)
	if h, _ := e.GetHost(ip); h.SentPackets != 0 || h.ConsecutiveFails != 0 {
		t.Fatalf("a cancelled probe must not count as a failure, got sent=%d fails=%d", h.SentPackets, h.ConsecutiveFails)
	}
}

func TestStatusMapAndFillLatencyHistory(t *testing.T) {
	e := NewEngine(DefaultConfig())
	e.SetHosts(map[string]*HostState{"10.0.0.1": {IP: "10.0.0.1", Status: StatusPending}})
	applyProbe(e, "10.0.0.1", true)
	if m := e.GetStatusMap(); m["10.0.0.1"] != StatusUp {
		t.Fatalf("unexpected status map %v", m)
	}
	lite := e.GetAllHostsLite()
	e.FillLatencyHistory(lite)
	if len(lite) != 1 || len(lite[0].LatencyHistory) != 1 {
		t.Fatalf("expected the history to be filled, got %+v", lite)
	}
	if !e.SetHostMeta("10.0.0.1", "core", "rack 4") || e.SetHostMeta("10.9.9.9", "x", "") {
		t.Fatal("SetHostMeta must report whether the host is monitored")
	}
	if h, _ := e.GetHost("10.0.0.1"); h.Alias != "core" || h.Notes != "rack 4" {
		t.Fatalf("unexpected metadata %q %q", h.Alias, h.Notes)
	}
}

func TestStatsCountProbesAndScheduleLag(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Interval = 500 * time.Millisecond
	e := NewEngine(cfg)
	e.SetHosts(map[string]*HostState{"127.0.0.1": {IP: "127.0.0.1", Status: StatusPending}})
	if s := e.Stats(); s.Running {
		t.Fatal("expected a stopped engine before Start")
	}
	e.Start()
	deadline := time.Now().Add(5 * time.Second)
	for e.Stats().ProbesTotal == 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	s := e.Stats()
	if !s.Running || s.ProbesTotal == 0 || s.LastProbe.IsZero() || s.ScheduledHosts != 1 || s.Workers == 0 {
		t.Fatalf("unexpected stats after the first probe: %+v", s)
	}

	e.Stop()
	if s := e.Stats(); s.Running || s.BusyWorkers != 0 {
		t.Fatalf("expected a stopped engine without busy workers, got %+v", s)
	}

	// A probe that is overdue by one minute shows as schedule lag. The engine is stopped: a
	// dispatcher that runs can take the probe out of the queue before Stats reads it.
	e.mu.Lock()
	e.schedPushUnsafe(&schedEntry{ip: "10.0.0.99", due: e.mono() - time.Minute, index: -1})
	e.mu.Unlock()
	if lag := e.Stats().HealthyLag; lag < 59*time.Second || lag > 90*time.Second {
		t.Fatalf("expected about 60 s of schedule lag, got %v", lag)
	}
}

// fakeProber returns the same result for every probe.
type fakeProber struct{ res PingResult }

func (f *fakeProber) Probe(_ context.Context, ip string, _ time.Duration) PingResult {
	r := f.res
	r.IP = ip
	return r
}
func (f *fakeProber) Mode() string       { return "fake" }
func (f *fakeProber) Stats() ProberStats { return ProberStats{Mode: "fake"} }
func (f *fakeProber) Close()             {}

// A probe that fails because of this machine says nothing about the host.
func TestLocalErrorIsNotPacketLoss(t *testing.T) {
	e := NewEngine(DefaultConfig())
	e.prober = &fakeProber{res: PingResult{Error: "no buffer space available", LocalError: true}}
	ip := "10.0.0.1"
	e.SetHosts(map[string]*HostState{ip: {IP: ip, Status: StatusUp}})
	recorded := 0
	e.OnProbeRecorded = func(string, string, string, float64, bool, time.Time) { recorded++ }

	e.mu.Lock()
	e.inFlight = 1
	e.mu.Unlock()
	e.probeAndApply(probeJob{ip: ip})
	e.PingSingle(context.Background(), ip)

	h, _ := e.GetHost(ip)
	if h.Status != StatusUp || h.SentPackets != 0 || h.ConsecutiveFails != 0 || len(h.LatencyHistory) != 0 || recorded != 0 {
		t.Fatalf("a local error must not change the host, got status=%s sent=%d fails=%d history=%v recorded=%d",
			h.Status, h.SentPackets, h.ConsecutiveFails, h.LatencyHistory, recorded)
	}
	if e.localErrorsTotal.Load() != 2 || e.probesTotal.Load() != 0 || e.failuresTotal.Load() != 0 {
		t.Fatalf("expected 2 local errors and no counted probes, got local=%d probes=%d failures=%d",
			e.localErrorsTotal.Load(), e.probesTotal.Load(), e.failuresTotal.Load())
	}
}

// A host restored as DOWN after a restart is probed within its normal interval, not after
// the down-probe interval.
func TestFirstProbeAfterStartUsesNormalInterval(t *testing.T) {
	cfg := DefaultConfig() // 60 s interval
	cfg.DownProbeInterval = 5 * time.Minute
	e := NewEngine(cfg)
	e.prober = &fakeProber{res: PingResult{Error: "Request timeout"}}
	since := time.Now().Add(-time.Hour)
	ip := "10.0.0.1"
	e.SetHosts(map[string]*HostState{ip: {IP: ip, Status: StatusDown, ConsecutiveFails: 2, LastStateChange: &since}})
	e.Start()
	defer e.Stop()

	e.mu.Lock()
	ent := e.sched[ip]
	wait, iv := ent.due-e.mono(), ent.iv
	e.mu.Unlock()
	if iv != cfg.DownProbeInterval {
		t.Fatalf("expected the down-probe interval from the second probe on, got %v", iv)
	}
	if wait > cfg.Interval {
		t.Fatalf("first probe in %v, expected within the normal interval %v", wait, cfg.Interval)
	}
}

// TestConfirmationProbe follows the schedule of one host through probe results.
func TestConfirmationProbe(t *testing.T) {
	setup := func(cfg EngineConfig) (*Engine, func(success bool) (time.Duration, HostStatus)) {
		e := NewEngine(cfg)
		ip := "10.0.0.1"
		e.SetHosts(map[string]*HostState{ip: {IP: ip, Status: StatusUp}})
		e.mu.Lock()
		e.schedAddUnsafe(e.hosts[ip], true)
		e.mu.Unlock()
		// complete applies a probe result as probeAndApply does and returns the time until
		// the next probe of the host
		complete := func(success bool) (time.Duration, HostStatus) {
			e.mu.Lock()
			defer e.mu.Unlock()
			ent := e.sched[ip]
			if ent.index >= 0 {
				heap.Remove(e.queueFor(ent), ent.index)
			}
			ent.inFlight = true
			h := e.hosts[ip]
			e.applyResult(h, PingResult{IP: ip, Success: success, LatencyMs: 1, Error: "Request timeout"})
			e.schedDoneUnsafe(ip, h)
			return e.sched[ip].due - e.mono(), h.Status
		}
		return e, complete
	}
	onGrid := func(t *testing.T, wait, iv time.Duration) {
		t.Helper()
		if wait < iv/2-time.Second || wait > iv*3/2 {
			t.Fatalf("expected the next probe on the slot grid (%v to %v away), got %v", iv/2, iv*3/2, wait)
		}
	}

	cfg := DefaultConfig() // 60 s interval, 10 s confirmation, 2 failures for DOWN
	t.Run("outage", func(t *testing.T) {
		_, complete := setup(cfg)
		wait, st := complete(false)
		if st != StatusUp || wait > cfg.ConfirmDelay || wait < cfg.ConfirmDelay-time.Second {
			t.Fatalf("after the first failure expected UP and a probe in %v, got %s in %v", cfg.ConfirmDelay, st, wait)
		}
		wait, st = complete(false)
		if st != StatusDown {
			t.Fatalf("expected DOWN after the confirmation probe failed, got %s", st)
		}
		onGrid(t, wait, cfg.Interval)
	})
	t.Run("single lost probe", func(t *testing.T) {
		_, complete := setup(cfg)
		complete(false)
		wait, st := complete(true)
		if st != StatusUp {
			t.Fatalf("expected UP, got %s", st)
		}
		onGrid(t, wait, cfg.Interval)
	})
	t.Run("disabled", func(t *testing.T) {
		c := cfg
		c.ConfirmDelay = 0
		_, complete := setup(c)
		wait, _ := complete(false)
		onGrid(t, wait, c.Interval)
	})
	t.Run("interval shorter than the delay", func(t *testing.T) {
		c := cfg
		c.Interval = 5 * time.Second
		_, complete := setup(c)
		wait, _ := complete(false)
		onGrid(t, wait, c.Interval)
	})
}

// timeoutProber waits for the whole timeout of each probe and fails it, like a host that does
// not reply. It records when each probe starts and the timeout it got.
type timeoutProber struct {
	mu       sync.Mutex
	starts   []time.Time
	timeouts []time.Duration
}

func (p *timeoutProber) Probe(ctx context.Context, ip string, timeout time.Duration) PingResult {
	p.mu.Lock()
	p.starts = append(p.starts, time.Now())
	p.timeouts = append(p.timeouts, timeout)
	p.mu.Unlock()
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
	return PingResult{IP: ip, Error: "Request timeout", Timestamp: time.Now()}
}
func (p *timeoutProber) Mode() string       { return "fake" }
func (p *timeoutProber) Stats() ProberStats { return ProberStats{Mode: "fake"} }
func (p *timeoutProber) Close()             {}

// A host that does not reply is probed at its interval also when the configured timeout is as
// long as the interval or longer: the timeout is limited to a part of the interval, and the
// next slot counts from the dispatch, not from the end of the probe.
func TestFailingHostKeepsIntervalWithLongTimeout(t *testing.T) {
	const iv = minProbeInterval
	for _, timeout := range []time.Duration{iv / 2, iv, 2 * iv} {
		t.Run(timeout.String(), func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Interval, cfg.Timeout = iv, timeout
			cfg.ConfirmDelay, cfg.DownProbeInterval = 0, 0
			e := NewEngine(cfg)
			p := &timeoutProber{}
			e.prober = p
			ip := "10.0.0.1"
			e.SetHosts(map[string]*HostState{ip: {IP: ip, CIDR: "10.0.0.0/24", Status: StatusUp}})
			e.Start()
			time.Sleep(10*iv + iv/2)
			e.Stop()

			p.mu.Lock()
			defer p.mu.Unlock()
			if n := len(p.starts); n < 8 {
				t.Fatalf("expected about 10 probes in 10 intervals, got %d", n)
			}
			for i := 1; i < len(p.starts); i++ {
				if gap := p.starts[i].Sub(p.starts[i-1]); gap > iv*5/4 {
					t.Fatalf("probe %d started %v after the one before, expected about %v", i, gap, iv)
				}
			}
			want := probeTimeout(timeout, iv)
			for _, got := range p.timeouts {
				if got != want || got > iv {
					t.Fatalf("expected a probe timeout of %v, got %v", want, got)
				}
			}
		})
	}
}

func TestProbeTimeoutLimit(t *testing.T) {
	cases := []struct{ timeout, interval, want time.Duration }{
		{time.Second, 60 * time.Second, time.Second},
		{time.Second, time.Second, 900 * time.Millisecond},
		{2 * time.Second, time.Second, 900 * time.Millisecond},
		{500 * time.Millisecond, time.Second, 500 * time.Millisecond},
		{30 * time.Second, 5 * time.Minute, 30 * time.Second},
	}
	for _, c := range cases {
		if got := probeTimeout(c.timeout, c.interval); got != c.want {
			t.Errorf("probeTimeout(%v, %v) = %v, want %v", c.timeout, c.interval, got, c.want)
		}
	}
}

// A sample carries the send time of its probe, also when the probe waited for its timeout,
// and the store waits for the longest timeout before it rolls a minute up.
func TestSampleCarriesSendTime(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Timeout = 300 * time.Millisecond
	e := NewEngine(cfg)
	p := &timeoutProber{}
	e.prober = p
	ip := "10.0.0.1"
	e.SetHosts(map[string]*HostState{ip: {IP: ip, Status: StatusUp}})
	var recorded time.Time
	e.OnProbeRecorded = func(_, _, _ string, _ float64, _ bool, ts time.Time) { recorded = ts }

	e.mu.Lock()
	e.inFlight = 1
	e.mu.Unlock()
	before := time.Now()
	e.probeAndApply(probeJob{ip: ip, timeout: cfg.Timeout})

	if recorded.Before(before) || recorded.After(p.starts[0]) {
		t.Fatalf("expected the send time (%v to %v), got %v", before, p.starts[0], recorded)
	}
	samples := e.GetTimeseriesStore().GetRecentRawSamples(ip, 1)
	if len(samples) != 1 || samples[0].Timestamp.UnixNano() != recorded.UnixNano() {
		t.Fatalf("expected the raw sample at the send time %v, got %+v", recorded, samples)
	}

	if g := e.GetTimeseriesStore().RollupGrace(); g != cfg.Timeout+time.Second {
		t.Fatalf("expected a rollup grace of timeout + 1 s, got %v", g)
	}
	cfg.Timeout = 5 * time.Second
	e.UpdateConfig(cfg)
	if g := e.GetTimeseriesStore().RollupGrace(); g != 6*time.Second {
		t.Fatalf("expected the rollup grace to follow the timeout, got %v", g)
	}
}

func TestEngineUpdateConfigConcurrentWithStop(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Concurrency = 8
	for iter := 0; iter < 20; iter++ {
		e := NewEngine(cfg)
		e.prober = &timeoutProber{}
		e.Start()

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			next := cfg
			next.Concurrency = 16
			e.UpdateConfig(next)
		}()
		go func() {
			defer wg.Done()
			e.Stop()
		}()
		wg.Wait()
		e.Stop()
	}
}
