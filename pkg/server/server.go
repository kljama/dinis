package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"dinis/pkg/alerts"
	"dinis/pkg/influxdb"
	"dinis/pkg/network"
	"dinis/pkg/pinger"
	"dinis/pkg/store"
	"dinis/pkg/timeseries"
)

//go:embed web_dist/*
var embeddedAssets embed.FS

// DiscoveryStatus tracks the progress and results of discovery sweeps.
type DiscoveryStatus struct {
	IsScanning          bool       `json:"isScanning"`
	LastRun             *time.Time `json:"lastRun"`
	NextRun             *time.Time `json:"nextRun"`
	LastScannedCount    int        `json:"lastScannedCount"`
	LastDiscoveredCount int        `json:"lastDiscoveredCount"`
	SubnetCapacity      int        `json:"subnetCapacity"`
	IntervalMin         int        `json:"intervalMin"`
}

const (
	defaultMaxSSEClients       = 256
	discoveryRateLimitInterval = 30 * time.Second
	streamTicketTTL            = 30 * time.Second
	snapshotCacheTTL           = 1 * time.Second
	alertSaveInterval          = 5 * time.Second
)

// Coordinator orchestrates between Storage, CIDR Engine, ICMP Engine, and Alert Manager.
type Coordinator struct {
	// rebuildMu is held for each change of the configuration, of the targets or of the
	// metadata of the hosts while DINIS runs, from the first read of the store that the change
	// depends on to the end of the change (see changeTargets). There are two exceptions. The
	// times of the last replies are saved without it. A sweep reads the CIDRs and probes
	// without it, and looks for the CIDRs of its hosts again when it holds it (see
	// saveSweep). Never read the body of a request while you hold it: a slow client would
	// stop all changes.
	rebuildMu   sync.Mutex
	store       *store.Store
	pinger      *pinger.Engine
	alerts      *alerts.Manager
	broadcastMu sync.Mutex
	clientsMu   sync.RWMutex
	sseClients  map[chan []byte]bool
	sseByClient map[string]int // open streams of each client (clientKey), guarded by clientsMu
	streamsDone bool           // CloseStreams ran: no new SSE streams
	stopChan    chan struct{}
	stopOnce    sync.Once
	wg          sync.WaitGroup

	discMu          sync.RWMutex
	discoveryStatus DiscoveryStatus

	discoveryLastTriggered time.Time // rate-limit manual discovery
	maxSSEClients          int

	// Discovery queue (guarded by discMu). Sweeps requested while one runs are queued and
	// run when it finishes; a queued full sweep covers queued single CIDRs.
	discRunnerActive bool
	discPendingAll   bool
	discPending      map[string]bool
	lastFullSweep    time.Time // periodic sweeps are scheduled from the last full sweep

	alertsSavedVersion atomic.Uint64 // alert manager version last written to disk

	// Errors that can come many times while DINIS cannot write its files or read InfluxDB
	requestSaveErrors repeatedError // changes of requests (writeSaveError)
	alertSaveErrors   repeatedError // the alert state (saveAlertState)
	historyErrors     repeatedError // the history from InfluxDB (writeHistoryError)

	// Short-lived cache of expensive full-snapshot API responses (matrix, outliers).
	// snapGen invalidates entries lock-free so probe workers never block on snapshot builds.
	snapMu     sync.Mutex
	snapCache  map[string]cachedSnapshot
	snapFlight map[string]*snapCall
	snapGen    atomic.Uint64

	// Bounded FIFO dispatcher for alert SSE broadcasts (avoids unbounded goroutines on bursts)
	alertEvMu       sync.Mutex
	alertEvQueue    []sseEvent
	alertEvRunning  bool
	alertEvOverflow bool

	// Optional InfluxDB export (SetInfluxDB). With a querier, history windows over 2 hours
	// come from InfluxDB.
	influxWriter  *influxdb.Writer
	influxQuery   *influxdb.Querier
	retentionDays int
	histMu        sync.Mutex
	histCache     map[string]cachedHistory

	startedAt time.Time
}

type cachedSnapshot struct {
	body    []byte
	expires time.Time
	gen     uint64
}

type snapCall struct {
	done chan struct{}
	gen  uint64 // snapGen at the start
	body []byte
	err  error
}

type sseEvent struct {
	eventType string
	data      interface{}
}

const (
	maxSnapshotCacheEntries = 64
	maxAlertBroadcastQueue  = 256
)

// NewCoordinator creates and wires the entire monitoring subsystem.
func NewCoordinator(st *store.Store) *Coordinator {
	settings := savedSettingsInRange(st)
	removeIPv6Targets(st)
	cfg := engineConfig(settings)

	p := pinger.NewEngine(cfg)
	altMgr := alerts.NewManager(500)

	// Restore alerts, acknowledgements and history from the previous run
	var savedAlerts alerts.State
	if ok, err := st.LoadAlertState(&savedAlerts); err != nil {
		log.Printf("[DINIS] Warning: could not restore alert state: %v", err)
	} else if ok {
		altMgr.ImportState(savedAlerts)
		log.Printf("[DINIS] Restored %d active alerts and %d resolved alerts", len(savedAlerts.Active), len(savedAlerts.History))
	}

	c := &Coordinator{
		store:         st,
		pinger:        p,
		alerts:        altMgr,
		sseClients:    make(map[chan []byte]bool),
		sseByClient:   make(map[string]int),
		stopChan:      make(chan struct{}),
		maxSSEClients: defaultMaxSSEClients,
		snapCache:     make(map[string]cachedSnapshot),
		snapFlight:    make(map[string]*snapCall),
		histCache:     make(map[string]cachedHistory),
		discPending:   make(map[string]bool),
		discoveryStatus: DiscoveryStatus{
			IntervalMin: settings.DiscoveryIntervalMin,
		},
	}
	c.alertsSavedVersion.Store(altMgr.Version())

	// Wire engine callbacks. BeforeStateChange already updates alerts and host state
	// atomically under the engine lock, so OnStateChange only invalidates caches and
	// broadcasts the event without mutating live alert state out-of-lock.
	p.BeforeStateChange = c.handleBeforeStateChange
	p.OnStateChange = c.handleEngineStateChange
	p.OnHostUpdated = c.handleHostUpdated

	// Wire alert manager callbacks via bounded FIFO dispatcher to decouple from engine lock.
	// The snapshots become invalid before the event, as in handleEngineStateChange.
	altMgr.OnAlertTriggered = func(a *alerts.Alert) {
		c.invalidateSnapshots()
		c.enqueueAlertBroadcast("alert_fired", a)
	}
	altMgr.OnAlertAcknowledged = func(a *alerts.Alert) {
		c.invalidateSnapshots()
		c.enqueueAlertBroadcast("alert_acknowledged", a)
	}
	altMgr.OnAlertResolved = func(a *alerts.Alert) {
		c.invalidateSnapshots()
		c.enqueueAlertBroadcast("alert_resolved", a)
	}

	// Initial sync of hosts from storage
	c.RebuildTargetList()

	return c
}

// SetInfluxDB connects the InfluxDB export: w for health checks and metrics, q (optional) for
// history windows over 2 hours. With q, the in-memory hour history is not kept. Call it before
// Start.
func (c *Coordinator) SetInfluxDB(w *influxdb.Writer, q *influxdb.Querier, retentionDays int) {
	c.influxWriter = w
	c.influxQuery = q
	c.retentionDays = retentionDays
	if q != nil {
		c.pinger.GetTimeseriesStore().SetHourHistory(false)
	}
}

// Start begins background monitoring and heartbeat routines.
func (c *Coordinator) Start() {
	c.startedAt = time.Now()
	logHistoryMemory(c.store.GetSettings().MaxMetricHosts, c.pinger.GetTimeseriesStore().Stats().HourHistory)
	logProbeMode(c.pinger.ProbeMode())
	c.pinger.Start()
	c.wg.Add(4)
	go func() {
		defer c.wg.Done()
		c.lastReplyLoop()
	}()
	go func() {
		defer c.wg.Done()
		c.heartbeatLoop()
	}()
	go func() {
		defer c.wg.Done()
		c.discoveryLoop()
	}()
	go func() {
		defer c.wg.Done()
		c.alertPersistLoop()
	}()
}

// logProbeMode logs how DINIS sends probes.
func logProbeMode(mode string) {
	switch mode {
	case pinger.ModePingSocket:
		log.Printf("[DINIS] ICMP probes use an unprivileged ping socket")
	case pinger.ModeRawSocket:
		log.Printf("[DINIS] ICMP probes use a raw socket (net.ipv4.ping_group_range does not allow ping sockets)")
	case pinger.ModePingCommand:
		log.Printf("[DINIS] Warning: no ICMP socket is allowed, so each probe runs the ping command. This is slow and only for small installations; refer to \"Permission for ICMP sockets\" in the README")
	default:
		log.Printf("[DINIS] Warning: the ICMP socket could not be opened; each probe tries again")
	}
}

// Stop gracefully terminates all subsystems and persists all state.
func (c *Coordinator) Stop() {
	c.stopOnce.Do(func() {
		close(c.stopChan)
		c.wg.Wait()
		c.pinger.Stop()
		c.saveAlertState() // final state, after the last probe results are in
		c.saveLastReplies()
		c.requestSaveErrors.flush()
		c.alertSaveErrors.flush()
		c.historyErrors.flush()
		c.CloseStreams()
	})
}

// CloseStreams ends all open SSE streams and refuses new ones. An SSE stream does not end by
// itself, and http.Server.Shutdown waits for active requests: register this function with
// RegisterOnShutdown, so a shutdown does not wait for open dashboards.
func (c *Coordinator) CloseStreams() {
	c.clientsMu.Lock()
	defer c.clientsMu.Unlock()
	c.streamsDone = true
	for ch := range c.sseClients {
		delete(c.sseClients, ch)
		close(ch)
	}
}

// lastReplySaveInterval is how often the last reply time of each host is saved.
const lastReplySaveInterval = 5 * time.Minute

// lastReplyLoop saves the last reply time of the hosts, so that it survives a restart.
func (c *Coordinator) lastReplyLoop() {
	ticker := time.NewTicker(lastReplySaveInterval)
	defer ticker.Stop()
	for {
		select {
		case <-c.stopChan:
			return
		case <-ticker.C:
			c.saveLastReplies()
		}
	}
}

// saveLastReplies writes the last reply time of each host to the data file.
func (c *Coordinator) saveLastReplies() {
	replies := make(map[string]time.Time)
	for _, h := range c.pinger.GetAllHostsLite() {
		if h.LastSeen != nil {
			replies[h.IP] = *h.LastSeen
		}
	}
	if _, err := c.store.UpdateLastReplies(replies); err != nil {
		log.Printf("[DINIS] Error saving last reply times: %v", err)
	}
}

// logHistoryMemory logs how much memory the latency history can use.
func logHistoryMemory(maxHosts int, hourHistory bool) {
	mb := timeseries.EstimateMemoryMB(maxHosts, hourHistory)
	if mb > 4096 {
		log.Printf("[TIMESERIES] Warning: the latency history of %d hosts can use up to about %d MB of memory. Lower maxMetricHosts if the system has less memory.", maxHosts, mb)
		return
	}
	log.Printf("[TIMESERIES] The latency history of up to %d hosts can use up to about %d MB of memory", maxHosts, mb)
}

// SetProbeExporter registers a callback that is invoked for every ICMP probe result,
// enabling export to external stores such as InfluxDB.
func (c *Coordinator) SetProbeExporter(fn func(ip, alias, subnet string, latencyMs float64, success bool, ts time.Time)) {
	c.pinger.OnProbeRecorded = fn
}

// RebuildTargetList recalculates the list of active target hosts based on discovered hosts, configured CIDRs, and exclusions.
func (c *Coordinator) RebuildTargetList() {
	c.rebuildMu.Lock()
	defer c.rebuildMu.Unlock()
	c.rebuildTargetListUnsafe()
}

// changeTargets runs change, which reads and changes the CIDRs, the exclusion rules or the
// enrolled hosts in the store, and then rebuilds the target list. No other change and no
// rebuild runs at the same time (see rebuildMu), so the data that change reads stays valid
// until it saves. Only the time of the last reply of a host can change. If change returns an
// error, there is no rebuild. change must not call a function that takes rebuildMu.
func (c *Coordinator) changeTargets(change func() error) error {
	c.rebuildMu.Lock()
	defer c.rebuildMu.Unlock()
	if err := change(); err != nil {
		return err
	}
	c.rebuildTargetListUnsafe()
	return nil
}

// rebuildTargetListUnsafe is RebuildTargetList for a caller that holds rebuildMu.
func (c *Coordinator) rebuildTargetListUnsafe() {
	cidrs := c.store.GetCIDRs()
	exclusions := c.store.GetExclusions()
	discovered := c.store.GetDiscoveredHosts()
	allMeta := c.store.GetAllHostMeta()
	failThreshold := c.store.GetSettings().FailThreshold

	matcher := network.NewExclusionMatcher()
	for _, excl := range exclusions {
		if excl.Enabled {
			if err := matcher.AddExclusion(excl.Rule, excl.Reason); err != nil {
				log.Printf("[DINIS] Warning: invalid exclusion rule %q in store: %v", excl.Rule, err)
			}
		}
	}

	allConfiguredCIDRs := make(map[string]bool)
	validCIDRs := make(map[string]bool)
	cidrMap := make(map[string]*network.CIDRInfo)
	totalCapacity := 0
	var newStaticHosts []store.DiscoveredHost

	// IPs of single-IP CIDR targets that are disabled. Their static entries are kept
	// (so re-enabling restores them) but they are not monitored.
	disabledSingleIPs := make(map[string]bool)

	for _, cfg := range cidrs {
		allConfiguredCIDRs[cfg.CIDR] = true
		info, err := network.ParseCIDR(cfg.CIDR, cfg.IncludeNetAndBcast)
		if err != nil {
			continue
		}
		if !cfg.Enabled {
			if info.TotalHosts == 1 {
				disabledSingleIPs[info.IPs[0]] = true
			}
			continue
		}
		validCIDRs[cfg.CIDR] = true
		cidrMap[cfg.CIDR] = info
		totalCapacity += info.TotalHosts

		// Single IP targets (/32 or 1 host) are automatically treated as static targets
		if info.TotalHosts == 1 {
			ip := info.IPs[0]
			if _, exists := discovered[ip]; !exists {
				now := time.Now()
				discHost := store.DiscoveredHost{
					IP:             ip,
					CIDR:           cfg.CIDR,
					DiscoveredAt:   now,
					LastDiscovered: now,
					IsStatic:       true,
				}
				newStaticHosts = append(newStaticHosts, discHost)
				discovered[ip] = discHost
			}
		}
	}

	// Batch persist any newly created single-host targets
	if len(newStaticHosts) > 0 {
		if err := c.store.AddOrUpdateDiscoveredHostsBatch(newStaticHosts); err != nil {
			log.Printf("[DINIS] Error persisting static targets to disk: %v", err)
		}
	}

	// Prune discovered hosts no longer covered by any configured CIDR (preserves IsStatic
	// hosts, disabled CIDRs, and hosts still covered by a remaining overlapping CIDR).
	allIndex := newCIDRIndexAll(cidrs)
	if err := c.store.PruneDiscoveredHostsFunc(func(h store.DiscoveredHost) bool {
		return h.IsStatic || allConfiguredCIDRs[h.CIDR] || allIndex.lookup(h.IP) != ""
	}); err != nil {
		log.Printf("[DINIS] Error pruning unmanaged discovered hosts from disk: %v", err)
	}

	index := newCIDRIndex(cidrs)
	descriptions := make(map[string]string, len(cidrs))
	for _, cfg := range cidrs {
		if _, ok := descriptions[cfg.CIDR]; !ok && cfg.Description != "" {
			descriptions[cfg.CIDR] = cfg.Description
		}
	}

	// One snapshot each, instead of a locked lookup for every host
	statuses := c.pinger.GetStatusMap()
	activeAlerts := c.alerts.GetActiveAlertsMap()

	hostMap := make(map[string]*pinger.HostState, len(discovered))

	for ip, disc := range discovered {
		// Best matching enabled CIDR for this IP (longest prefix)
		matchedCIDR := index.lookup(ip)

		// If the host is not static and doesn't belong to any valid enabled CIDR, skip it
		if !disc.IsStatic && matchedCIDR == "" && !validCIDRs[disc.CIDR] {
			continue
		}
		// A disabled single-IP target is not monitored unless another enabled CIDR covers it
		if disabledSingleIPs[ip] && matchedCIDR == "" {
			continue
		}

		hostCIDR := matchedCIDR
		if hostCIDR == "" {
			if disc.CIDR != "" && disc.CIDR != "Static" {
				hostCIDR = disc.CIDR
			} else {
				hostCIDR = singleHostCIDR(ip)
			}
		}

		matched, rule, reason := matcher.Matches(ip)
		meta := allMeta[ip]
		alias := meta.Alias
		if alias == "" {
			alias = descriptions[hostCIDR]
		}

		status := pinger.StatusPending
		existingStatus, inEngine := statuses[ip]
		if matched {
			status = pinger.StatusExcluded
		} else if inEngine {
			// Retain existing live status (e.g. UP, DOWN) across rebuilds
			status = existingStatus
		}
		var consecutiveFails int
		var lastStateChange *time.Time

		activeAlert, hasAlert := activeAlerts[ip]
		alertActive := false
		alertID := ""
		alertAck := false
		alertAckBy := ""
		alertAckNote := ""
		var alertAckAt *time.Time
		var alertStartedAt *time.Time

		if hasAlert && !matched {
			alertActive = true
			alertID = activeAlert.ID
			alertAck = activeAlert.Acknowledged
			alertAckBy = activeAlert.AcknowledgedBy
			alertAckNote = activeAlert.AckNote
			alertAckAt = activeAlert.AcknowledgedAt
			alertStartedAt = &activeAlert.StartedAt
			c.alerts.UpdateAlertMetadata(ip, alias, hostCIDR)

			if !inEngine {
				// Alert restored after a restart: the host stays DOWN until a probe shows
				// otherwise, so the outage keeps its alert, start time and acknowledgement.
				status = pinger.StatusDown
				consecutiveFails = failThreshold
				startedAt := activeAlert.StartedAt
				lastStateChange = &startedAt
			}
		}

		discAt := disc.DiscoveredAt
		lastDisc := disc.LastDiscovered
		var lastSeen *time.Time // used only for hosts new to the engine (restart)
		if disc.LastReply != nil {
			t := *disc.LastReply
			lastSeen = &t
		}

		hostMap[ip] = &pinger.HostState{
			IP:                ip,
			Alias:             alias,
			Notes:             meta.Notes,
			CIDR:              hostCIDR,
			Status:            status,
			ConsecutiveFails:  consecutiveFails,
			LastStateChange:   lastStateChange,
			IsExcluded:        matched,
			ExclusionReason:   reason,
			ExclusionRule:     rule,
			DiscoveredAt:      &discAt,
			LastDiscovered:    &lastDisc,
			LastSeen:          lastSeen,
			IsStatic:          disc.IsStatic,
			AlertActive:       alertActive,
			AlertID:           alertID,
			AlertAcknowledged: alertAck,
			AlertAckBy:        alertAckBy,
			AlertAckNote:      alertAckNote,
			AlertAckAt:        alertAckAt,
			AlertStartedAt:    alertStartedAt,
			LatencyHistory:    make([]float64, 0, 25),
		}
	}

	subnetIntervals := make(map[string]time.Duration)
	for _, cfg := range cidrs {
		if cfg.Enabled && cfg.IntervalSec > 0 {
			d := time.Duration(cfg.IntervalSec * float64(time.Second))
			if d < 500*time.Millisecond {
				d = 500 * time.Millisecond
			}
			subnetIntervals[cfg.CIDR] = d
		}
	}

	// Update engine targets BEFORE resolving alerts so no in-flight probe for a removed or
	// newly excluded host can trigger an orphaned alert after ResolveIf runs.
	c.pinger.SetTargetsAndIntervals(hostMap, subnetIntervals)
	c.pinger.Wake()

	// Close the alerts of hosts that are no longer monitored or are now excluded
	c.alerts.ResolveIf(func(a *alerts.Alert) bool {
		_, exists := hostMap[a.IP]
		return !exists
	}, alerts.ResolveRemoved)
	c.alerts.ResolveIf(func(a *alerts.Alert) bool {
		h, exists := hostMap[a.IP]
		return exists && h.IsExcluded
	}, alerts.ResolveExcluded)

	c.discMu.Lock()
	c.discoveryStatus.SubnetCapacity = totalCapacity
	c.discoveryStatus.LastDiscoveredCount = len(discovered)
	c.discMu.Unlock()

	c.invalidateSnapshots()
}

// cachedSnapshotJSON returns the JSON encoding of build(), reusing a cached body for
// up to snapshotCacheTTL. Concurrent callers for the same key share one computation, and
// snapshot invalidation is lock-free so probe workers never block on snapshot builds.
func (c *Coordinator) cachedSnapshotJSON(key string, build func() interface{}) ([]byte, error) {
	now := time.Now()
	gen := c.snapGen.Load()

	c.snapMu.Lock()
	if entry, ok := c.snapCache[key]; ok && entry.gen == gen && now.Before(entry.expires) {
		c.snapMu.Unlock()
		return entry.body, nil
	}
	if call, ok := c.snapFlight[key]; ok && call.gen == gen {
		c.snapMu.Unlock()
		<-call.done
		return call.body, call.err
	}
	// A computation that started before the last change is not for this caller
	call := &snapCall{done: make(chan struct{}), gen: gen}
	c.snapFlight[key] = call
	c.snapMu.Unlock()

	body, err := json.Marshal(build())
	if err == nil {
		body = append(body, '\n')
	}
	call.body, call.err = body, err

	c.snapMu.Lock()
	if c.snapFlight[key] == call {
		delete(c.snapFlight, key)
	}
	if err == nil && c.snapGen.Load() == gen {
		if len(c.snapCache) >= maxSnapshotCacheEntries {
			clear(c.snapCache)
		}
		c.snapCache[key] = cachedSnapshot{body: body, expires: time.Now().Add(snapshotCacheTTL), gen: gen}
	}
	c.snapMu.Unlock()
	close(call.done)
	return body, err
}

// invalidateSnapshots drops cached snapshot responses after target, alert or state changes.
func (c *Coordinator) invalidateSnapshots() {
	c.snapGen.Add(1)
}

func (c *Coordinator) enqueueAlertBroadcast(eventType string, data interface{}) {
	c.clientsMu.RLock()
	hasClients := len(c.sseClients) > 0
	c.clientsMu.RUnlock()
	if !hasClients {
		return
	}

	c.alertEvMu.Lock()
	if len(c.alertEvQueue) < maxAlertBroadcastQueue {
		c.alertEvQueue = append(c.alertEvQueue, sseEvent{eventType: eventType, data: data})
	} else if !c.alertEvOverflow {
		c.alertEvOverflow = true
		c.alertEvQueue = append(c.alertEvQueue, sseEvent{
			eventType: "desync",
			data:      map[string]string{"reason": "alert_burst", "message": "High alert volume; refresh required"},
		})
	}
	if !c.alertEvRunning {
		c.alertEvRunning = true
		go c.drainAlertBroadcasts()
	}
	c.alertEvMu.Unlock()
}

func (c *Coordinator) drainAlertBroadcasts() {
	for {
		c.alertEvMu.Lock()
		if len(c.alertEvQueue) == 0 {
			c.alertEvRunning = false
			c.alertEvOverflow = false
			c.alertEvMu.Unlock()
			return
		}
		batch := c.alertEvQueue
		c.alertEvQueue = nil
		c.alertEvOverflow = false
		c.alertEvMu.Unlock()

		for _, ev := range batch {
			c.broadcastEvent(ev.eventType, ev.data)
		}
	}
}

// removeIPv6Targets removes the IPv6 targets that an earlier version accepted. DINIS cannot
// probe them: each of them had the status DOWN and an alert that never ended. The next
// rebuild of the target list closes these alerts. The log has the description of a CIDR,
// because it is deleted with the entry.
func removeIPv6Targets(st *store.Store) {
	cidrs, hosts, err := st.RemoveTargets(network.IsIPv6)
	for _, c := range cidrs {
		log.Printf("[DINIS] Removed the CIDR %s (description %q): DINIS monitors only IPv4 addresses", c.CIDR, c.Description)
	}
	for _, ip := range hosts {
		log.Printf("[DINIS] Removed the host %s: DINIS monitors only IPv4 addresses", ip)
	}
	if err != nil {
		log.Printf("[DINIS] Error saving the targets without IPv6: %v", err)
	}
}

func singleHostCIDR(ip string) string {
	return ip + "/32"
}

// cidrIndex finds the longest CIDR that contains an IP. IPv4 CIDRs are kept in one
// map per prefix length, so a lookup costs one map access per prefix length in use instead
// of one test per CIDR.
type cidrIndex struct {
	prefixes []int                     // IPv4 prefix lengths in use, longest first
	v4       map[int]map[uint32]string // prefix length -> network address -> CIDR
	other    []*net.IPNet              // CIDRs in the IPv6 form (::ffff:192.0.2.1/128), tested one by one
	otherStr []string
}

func newCIDRIndex(cidrs []store.CIDRConfig) *cidrIndex {
	return buildCIDRIndex(cidrs, true)
}

func newCIDRIndexAll(cidrs []store.CIDRConfig) *cidrIndex {
	return buildCIDRIndex(cidrs, false)
}

func buildCIDRIndex(cidrs []store.CIDRConfig, enabledOnly bool) *cidrIndex {
	idx := &cidrIndex{v4: make(map[int]map[uint32]string)}
	for _, cfg := range cidrs {
		if enabledOnly && !cfg.Enabled {
			continue
		}
		_, ipNet, err := net.ParseCIDR(cfg.CIDR)
		if err != nil || ipNet == nil {
			continue
		}
		ones, bits := ipNet.Mask.Size()
		v4 := ipNet.IP.To4()
		if bits != 32 || v4 == nil {
			idx.other = append(idx.other, ipNet)
			idx.otherStr = append(idx.otherStr, cfg.CIDR)
			continue
		}
		m, ok := idx.v4[ones]
		if !ok {
			m = make(map[uint32]string)
			idx.v4[ones] = m
			idx.prefixes = append(idx.prefixes, ones)
		}
		if _, dup := m[binary.BigEndian.Uint32(v4)]; !dup {
			m[binary.BigEndian.Uint32(v4)] = cfg.CIDR
		}
	}
	sort.Sort(sort.Reverse(sort.IntSlice(idx.prefixes)))
	return idx
}

// lookup returns the longest enabled CIDR that contains ip, or "".
func (idx *cidrIndex) lookup(ip string) string {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return ""
	}
	if v4 := parsed.To4(); v4 != nil {
		n := binary.BigEndian.Uint32(v4)
		for _, pl := range idx.prefixes {
			var mask uint32
			if pl > 0 {
				mask = ^uint32(0) << (32 - pl)
			}
			if cidr, ok := idx.v4[pl][n&mask]; ok {
				return cidr
			}
		}
	}
	best, bestLen := "", -1
	for i, n := range idx.other {
		if ones, _ := n.Mask.Size(); ones > bestLen && n.Contains(parsed) {
			best, bestLen = idx.otherStr[i], ones
		}
	}
	return best
}

// errHostNotMonitored is the error for a host that DINIS does not monitor.
var errHostNotMonitored = errors.New("host not found")

// UpdateHostMeta saves the alias and notes of a monitored host and applies them to the host
// and its active alert, without rebuilding the target list. It returns the host with the new
// values. For a host that DINIS does not monitor, it saves nothing and returns
// errHostNotMonitored.
func (c *Coordinator) UpdateHostMeta(ip, alias, notes string) (*pinger.HostState, error) {
	// Serialize with RebuildTargetList, so a rebuild cannot apply older metadata afterwards.
	// Only a rebuild removes a host, so the host stays monitored until this function returns.
	c.rebuildMu.Lock()
	defer c.rebuildMu.Unlock()

	if _, ok := c.pinger.GetHost(ip); !ok {
		return nil, errHostNotMonitored
	}
	if err := c.store.SetHostMeta(store.HostMeta{IP: ip, Alias: alias, Notes: notes}); err != nil {
		return nil, err
	}
	c.applyHostMetaUnsafe([]store.HostMeta{{IP: ip, Alias: alias, Notes: notes}})
	h, ok := c.pinger.GetHost(ip)
	if !ok {
		return nil, errHostNotMonitored
	}
	return h, nil
}

// applyHostMetaUnsafe applies saved metadata to the monitored hosts and their active alerts.
// A host without an alias shows the description of its CIDR. The caller holds rebuildMu.
func (c *Coordinator) applyHostMetaUnsafe(metas []store.HostMeta) {
	descriptions := make(map[string]string)
	for _, cfg := range c.store.GetCIDRs() {
		if _, ok := descriptions[cfg.CIDR]; !ok && cfg.Description != "" {
			descriptions[cfg.CIDR] = cfg.Description
		}
	}
	for _, m := range metas {
		h, ok := c.pinger.GetHost(m.IP)
		if !ok {
			continue // not monitored: RebuildTargetList applies the metadata when it is
		}
		effective := m.Alias
		if effective == "" {
			effective = descriptions[h.CIDR]
		}
		c.pinger.SetHostMeta(m.IP, effective, m.Notes)
		c.alerts.UpdateAlertMetadata(m.IP, effective, h.CIDR)
	}
	c.invalidateSnapshots()
}

// errSingleIPTarget is the error for a host that a single-IP CIDR makes a target.
var errSingleIPTarget = errors.New("a single-IP CIDR has the host")

// singleIPTargetCIDR returns the enabled CIDR entry that targets exactly ip (for example
// 10.1.2.3/32), or "".
func (c *Coordinator) singleIPTargetCIDR(ip string) string {
	for _, cfg := range c.store.GetCIDRs() {
		if !cfg.Enabled {
			continue
		}
		if info, err := network.ParseCIDR(cfg.CIDR, cfg.IncludeNetAndBcast); err == nil && info.TotalHosts == 1 && info.IPs[0] == ip {
			return cfg.CIDR
		}
	}
	return ""
}

// DeleteCIDR removes a CIDR configuration and stops monitoring the hosts it enrolled.
// Hosts discovered in the range are pruned by RebuildTargetList unless another configured
// CIDR covers them. A single-IP CIDR's target is stored as a static host (which survives
// pruning), so it is removed here if no remaining configured CIDR covers that IP.
// Hosts promoted within a larger range are kept. It returns store.ErrNotFound if DINIS does
// not have the CIDR.
func (c *Coordinator) DeleteCIDR(cidr string) error {
	return c.changeTargets(func() error { return c.deleteCIDRUnsafe(cidr) })
}

// deleteCIDRUnsafe is the change of the store for DeleteCIDR. The caller holds rebuildMu.
func (c *Coordinator) deleteCIDRUnsafe(cidr string) error {
	targetCIDR := strings.TrimSpace(cidr)
	singleIP := ""
	canonical := ""
	if info, err := network.ParseCIDR(targetCIDR, false); err == nil {
		canonical = info.CIDR
		if info.TotalHosts == 1 {
			singleIP = info.IPs[0]
		}
	}

	existing := c.store.GetCIDRs()
	matchedKey := ""
	for _, cfg := range existing {
		if cfg.CIDR == targetCIDR {
			matchedKey = cfg.CIDR
			break
		}
	}
	if matchedKey == "" && canonical != "" {
		for _, cfg := range existing {
			if cfg.CIDR == canonical {
				matchedKey = cfg.CIDR
				break
			}
		}
	}
	if matchedKey == "" {
		return store.ErrNotFound
	}

	// The CIDR and its static host go in one save. With two saves, a failure of the second
	// one left the host as a static target of a CIDR that was deleted.
	var removeHosts []string
	if singleIP != "" {
		remaining := make([]store.CIDRConfig, 0, len(existing))
		for _, cfg := range existing {
			if cfg.CIDR != matchedKey {
				remaining = append(remaining, cfg)
			}
		}
		if newCIDRIndexAll(remaining).lookup(singleIP) == "" {
			if h, ok := c.store.GetDiscoveredHost(singleIP); ok && h.IsStatic {
				removeHosts = []string{singleIP}
			}
		}
	}
	return c.store.DeleteCIDRAndHosts(matchedKey, removeHosts)
}

// RunDiscovery runs a discovery sweep synchronously, of all enabled CIDRs or only
// specificCIDR, followed by any sweeps requested while it ran. It fails if a sweep is
// already running.
func (c *Coordinator) RunDiscovery(specificCIDR string) (int, int, error) {
	c.discMu.Lock()
	if c.discRunnerActive {
		c.discMu.Unlock()
		return 0, 0, fmt.Errorf("discovery scan is already running")
	}
	c.discRunnerActive = true
	c.discoveryStatus.IsScanning = true
	c.discMu.Unlock()

	var only []string
	if specificCIDR != "" {
		only = []string{specificCIDR}
	}
	online, newCount, aborted := c.runSweep(specificCIDR == "", only)
	if aborted {
		c.endDiscovery()
	} else {
		c.runQueuedDiscovery()
	}
	return online, newCount, nil
}

// RequestDiscovery asks for a sweep of one CIDR, or of all enabled CIDRs if cidr is empty.
// If a sweep is already running, the request is queued and runs when that sweep finishes.
// accepted is false only while the coordinator shuts down.
func (c *Coordinator) RequestDiscovery(cidr string) (accepted, queued bool) {
	c.discMu.Lock()
	select {
	case <-c.stopChan:
		c.discMu.Unlock()
		return false, false
	default:
	}
	if cidr == "" {
		c.discPendingAll = true
	} else {
		c.discPending[cidr] = true
	}
	c.discoveryStatus.IsScanning = true
	if c.discRunnerActive {
		c.discMu.Unlock()
		return true, true
	}
	c.discRunnerActive = true
	c.wg.Add(1)
	c.discMu.Unlock()

	go func() {
		defer c.wg.Done()
		c.runQueuedDiscovery()
	}()
	return true, false
}

// TriggerDiscovery requests a sweep asynchronously (see RequestDiscovery). Returns false if
// the server is shutting down.
func (c *Coordinator) TriggerDiscovery(specificCIDR string) bool {
	accepted, _ := c.RequestDiscovery(specificCIDR)
	return accepted
}

// runQueuedDiscovery runs queued sweeps until none are left, then marks discovery idle.
func (c *Coordinator) runQueuedDiscovery() {
	for {
		c.discMu.Lock()
		all := c.discPendingAll
		var only []string
		if !all {
			for cidr := range c.discPending {
				only = append(only, cidr)
			}
			sort.Strings(only)
		}
		c.discPendingAll = false
		c.discPending = make(map[string]bool)
		if !all && len(only) == 0 {
			c.discRunnerActive = false
			c.discoveryStatus.IsScanning = false
			c.discMu.Unlock()
			return
		}
		c.discMu.Unlock()

		if _, _, aborted := c.runSweep(all, only); aborted {
			c.endDiscovery()
			return
		}
	}
}

// endDiscovery marks discovery idle and drops queued sweeps (used when shutting down).
func (c *Coordinator) endDiscovery() {
	c.discMu.Lock()
	c.discRunnerActive = false
	c.discoveryStatus.IsScanning = false
	c.discPendingAll = false
	c.discPending = make(map[string]bool)
	c.discMu.Unlock()
}

// sweepDoneHook runs after a sweep's probes and before its result is recorded. Tests use it
// to change settings while a sweep runs.
var sweepDoneHook func()

// sweepProbedHook runs after the last probe of a sweep and before DINIS saves the hosts.
// Tests use it.
var sweepProbedHook func()

// saveSweep saves the hosts that a sweep found, with one write of the data file, and
// rebuilds the target list, so DINIS monitors new hosts immediately. The CIDRs can change
// during the sweep, so saveSweep sets the CIDR of each host: the longest one that contains
// it now. It does not save a host that no CIDR contains. A sweep that the stop of DINIS
// ended saves its hosts too, but needs no rebuild.
func (c *Coordinator) saveSweep(found []store.DiscoveredHost, aborted bool) {
	c.rebuildMu.Lock()
	defer c.rebuildMu.Unlock()

	index := newCIDRIndexAll(c.store.GetCIDRs())
	hosts := make([]store.DiscoveredHost, 0, len(found))
	for _, h := range found {
		if h.CIDR = index.lookup(h.IP); h.CIDR != "" {
			hosts = append(hosts, h)
		}
	}

	if len(hosts) > 0 {
		if err := c.store.AddOrUpdateDiscoveredHostsBatch(hosts); err != nil {
			log.Printf("[DINIS] Error persisting discovered hosts batch to disk: %v", err)
		}
	}
	if !aborted {
		c.rebuildTargetListUnsafe()
	}
}

// updateNextRunUnsafe sets NextRun from the last full sweep. Caller holds discMu.
func (c *Coordinator) updateNextRunUnsafe(intervalMin int) {
	if intervalMin <= 0 || c.lastFullSweep.IsZero() {
		c.discoveryStatus.NextRun = nil
		return
	}
	next := c.lastFullSweep.Add(discoveryInterval(intervalMin))
	c.discoveryStatus.NextRun = &next
}

// runSweep probes every address of the selected CIDRs once and enrolls the hosts that
// answer: every enabled CIDR if all is set, otherwise only those listed in only. It reports
// aborted if the coordinator stopped during the sweep.
func (c *Coordinator) runSweep(all bool, only []string) (discoveredOnline, newDiscovered int, aborted bool) {
	selected := make(map[string]bool, len(only))
	for _, cidr := range only {
		selected[cidr] = true
	}

	c.broadcastEvent("discovery_started", map[string]interface{}{
		"cidrs":     only,
		"timestamp": time.Now(),
	})

	cidrs := c.store.GetCIDRs()
	exclusions := c.store.GetExclusions()

	matcher := network.NewExclusionMatcher()
	for _, excl := range exclusions {
		if excl.Enabled {
			_ = matcher.AddExclusion(excl.Rule, excl.Reason)
		}
	}

	var targets []string
	seenTarget := make(map[string]bool)

	for _, cfg := range cidrs {
		if !cfg.Enabled {
			continue
		}
		if !all && !selected[cfg.CIDR] {
			continue
		}

		info, err := network.ParseCIDR(cfg.CIDR, cfg.IncludeNetAndBcast)
		if err != nil {
			continue
		}

		for _, ip := range info.IPs {
			if matched, _, _ := matcher.Matches(ip); matched {
				continue
			}
			// Two CIDRs can contain the same address: probe it once. saveSweep finds the CIDR
			// of each host.
			if !seenTarget[ip] {
				seenTarget[ip] = true
				targets = append(targets, ip)
			}
		}
	}

	settings := c.store.GetSettings()
	if len(targets) > 0 {
		prober := pinger.NewSingleProber()
		defer prober.Close()
		concurrency := settings.Concurrency
		if concurrency <= 0 || concurrency > maxDiscoveryConcurrency {
			concurrency = maxDiscoveryConcurrency
		}
		if concurrency > len(targets) {
			concurrency = len(targets)
		}

		timeout := time.Duration(settings.TimeoutMs) * time.Millisecond
		timeout = min(max(timeout, discoveryMinTimeout), discoveryMaxTimeout)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		go func() {
			select {
			case <-c.stopChan:
				cancel()
			case <-ctx.Done():
			}
		}()

		workChan := make(chan string, concurrency*2)
		var discoveredMu sync.Mutex
		discoveredOnline, newDiscovered = 0, 0
		existingDiscovered := c.store.GetDiscoveredHosts()
		var discoveredBatch []store.DiscoveredHost

		var wg sync.WaitGroup
		wg.Add(concurrency)

		for w := 0; w < concurrency; w++ {
			go func() {
				defer wg.Done()
				for {
					select {
					case <-ctx.Done():
						return
					case ip, ok := <-workChan:
						if !ok {
							return
						}
						res := prober.Probe(ctx, ip, timeout)
						if !res.Success && ctx.Err() == nil {
							// One more probe: a single lost packet would hide the host
							// until the next sweep
							res = prober.Probe(ctx, ip, timeout)
						}
						if res.Success {
							now := time.Now()
							discoveredMu.Lock()
							discoveredOnline++
							if _, exists := existingDiscovered[ip]; !exists {
								newDiscovered++
							}
							// The store keeps IsStatic and DiscoveredAt of a host that it
							// has. Do not take them from existingDiscovered: an operator can
							// remove a static host during the sweep, and it would then come
							// back as a static host.
							discoveredBatch = append(discoveredBatch, store.DiscoveredHost{
								IP:             ip,
								DiscoveredAt:   now,
								LastDiscovered: now,
							})
							discoveredMu.Unlock()
						}
					}
				}
			}()
		}

		// Paced discovery feeder: slight spacing to prevent ARP / NIC bursts on large ranges
		var discPace time.Duration
		if len(targets) > 50 {
			// Space discovery across ~2 to 5 seconds depending on range size
			discPace = (3 * time.Second) / time.Duration(len(targets))
			if discPace > 20*time.Millisecond {
				discPace = 20 * time.Millisecond
			}
		}

		var paceTimer *time.Timer
		if discPace > 0 {
			paceTimer = time.NewTimer(discPace)
			defer paceTimer.Stop()
		}

		aborted = false
	feeder:
		for _, t := range targets {
			select {
			case <-ctx.Done():
				aborted = true
				break feeder
			case workChan <- t:
			}

			if paceTimer != nil {
				if !paceTimer.Stop() {
					select {
					case <-paceTimer.C:
					default:
					}
				}
				paceTimer.Reset(discPace)
				select {
				case <-ctx.Done():
					aborted = true
					break feeder
				case <-paceTimer.C:
				}
			}
		}
		close(workChan)

		wg.Wait()

		if sweepProbedHook != nil {
			sweepProbedHook()
		}

		c.saveSweep(discoveredBatch, aborted)
		if aborted {
			return discoveredOnline, newDiscovered, true
		}
		c.pinger.TriggerSweep()
	}

	if sweepDoneHook != nil {
		sweepDoneHook()
	}

	now := time.Now()
	c.discMu.Lock()
	c.discoveryStatus.LastRun = &now
	if all {
		c.lastFullSweep = now
	}
	// Not settings.DiscoveryIntervalMin: that copy is from the sweep start, and a settings
	// change during the sweep has already set IntervalMin (under discMu) to the new value.
	c.updateNextRunUnsafe(c.discoveryStatus.IntervalMin)
	c.discoveryStatus.LastScannedCount = len(targets)
	c.discoveryStatus.LastDiscoveredCount = len(c.store.GetDiscoveredHosts())
	// Still "scanning" while more sweeps are queued
	c.discoveryStatus.IsScanning = c.discPendingAll || len(c.discPending) > 0
	statusCpy := c.discoveryStatus
	c.discMu.Unlock()

	c.broadcastEvent("discovery_completed", map[string]interface{}{
		"status":           statusCpy,
		"discoveredOnline": discoveredOnline,
		"newDiscovered":    newDiscovered,
		"scannedCount":     len(targets),
	})

	return discoveredOnline, newDiscovered, false
}

// GetDiscoveryStatus returns a copy of current discovery status.
func (c *Coordinator) GetDiscoveryStatus() DiscoveryStatus {
	c.discMu.RLock()
	defer c.discMu.RUnlock()
	return c.discoveryStatus
}

func (c *Coordinator) discoveryLoop() {
	// Initial discovery sweep 5s after startup, to avoid colliding with the first probes.
	// If a sweep is already running by then, it is queued behind it.
	select {
	case <-c.stopChan:
		return
	case <-time.After(5 * time.Second):
	}
	if c.store.GetSettings().AutoDiscovery {
		c.RequestDiscovery("")
	}

	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-c.stopChan:
			return
		case <-ticker.C:
			s := c.store.GetSettings()
			if s.DiscoveryIntervalMin <= 0 {
				continue
			}

			c.discMu.RLock()
			lastFull := c.lastFullSweep
			busy := c.discRunnerActive
			c.discMu.RUnlock()

			if busy {
				continue
			}

			// Counted from the last full sweep: single-CIDR sweeps don't postpone it
			if lastFull.IsZero() || time.Since(lastFull) >= discoveryInterval(s.DiscoveryIntervalMin) {
				c.RequestDiscovery("")
			}
		}
	}
}

// alertPersistLoop saves alert state while it changes, at most every alertSaveInterval.
func (c *Coordinator) alertPersistLoop() {
	ticker := time.NewTicker(alertSaveInterval)
	defer ticker.Stop()
	for {
		select {
		case <-c.stopChan:
			return
		case <-ticker.C:
			c.saveAlertState()
		}
	}
}

// saveAlertState writes active alerts and history to disk if they changed since the last save.
// After a save that failed, the next call tries again: the error can come each alertSaveInterval.
func (c *Coordinator) saveAlertState() {
	v := c.alerts.Version()
	if v == c.alertsSavedVersion.Load() {
		return
	}
	if err := c.store.SaveAlertState(c.alerts.ExportState()); err != nil {
		c.alertSaveErrors.log(fmt.Sprintf("Error saving alert state: %v", err))
		return
	}
	c.alertsSavedVersion.Store(v)
}

func (c *Coordinator) handleBeforeStateChange(h *pinger.HostState, oldStatus, newStatus pinger.HostStatus) {
	switch newStatus {
	case pinger.StatusDown:
		alt := c.alerts.Trigger(h.IP, h.Alias, h.CIDR, h.LastError)
		h.AlertActive = true
		h.AlertID = alt.ID
		h.AlertAcknowledged = alt.Acknowledged
		h.AlertAckBy = alt.AcknowledgedBy
		h.AlertAckNote = alt.AckNote
		h.AlertAckAt = alt.AcknowledgedAt
		h.AlertStartedAt = &alt.StartedAt
	case pinger.StatusUp, pinger.StatusExcluded:
		reason := alerts.ResolveRecovered
		if newStatus == pinger.StatusExcluded {
			reason = alerts.ResolveExcluded
		}
		c.alerts.Resolve(h.IP, reason)
		h.AlertActive = false
		h.AlertAcknowledged = false
		h.AlertID = ""
		h.AlertAckBy = ""
		h.AlertAckNote = ""
		h.AlertAckAt = nil
		h.AlertStartedAt = nil
	}
}

func (c *Coordinator) hasActiveAlert(ip string) bool {
	_, exists := c.alerts.GetAlertForIP(ip)
	return exists
}

func (c *Coordinator) handleEngineStateChange(h *pinger.HostState, oldStatus, newStatus pinger.HostStatus) {
	// Before the event: a client requests the new state when it gets the event
	c.invalidateSnapshots()
	c.broadcastEvent("host_state_change", map[string]interface{}{
		"host":      h,
		"oldStatus": oldStatus,
		"newStatus": newStatus,
	})
}

func (c *Coordinator) handleStateChange(h *pinger.HostState, oldStatus, newStatus pinger.HostStatus) {
	// Standalone entry point (used by manual calls/tests outside the engine probe cycle):
	// synchronize alert manager and engine host state before broadcasting.
	if (newStatus == pinger.StatusDown && !h.AlertActive) || ((newStatus == pinger.StatusUp || newStatus == pinger.StatusExcluded) && (h.AlertActive || c.hasActiveAlert(h.IP))) {
		c.handleBeforeStateChange(h, oldStatus, newStatus)
		c.pinger.SetHostAlertState(h.IP, h.AlertActive, h.AlertID, h.AlertAcknowledged, h.AlertAckBy, h.AlertAckNote, h.AlertAckAt, h.AlertStartedAt)
	}

	c.handleEngineStateChange(h, oldStatus, newStatus)
}

func (c *Coordinator) handleHostUpdated(h *pinger.HostState) {
	// Per-packet SSE broadcasting is decoupled to enable 20,000+ host scalability.
	// State transitions and associated alert lifecycle are handled authoritatively via handleStateChange.
	// Aggregated metrics are broadcasted at 1s cadence via heartbeatLoop.
}

func (c *Coordinator) broadcastEvent(eventType string, data interface{}) {
	c.clientsMu.RLock()
	if len(c.sseClients) == 0 {
		c.clientsMu.RUnlock()
		return
	}
	c.clientsMu.RUnlock()

	payload, err := json.Marshal(data)
	if err != nil {
		return
	}

	msg := fmt.Sprintf("event: %s\ndata: %s\n\n", eventType, string(payload))
	msgBytes := []byte(msg)

	c.broadcastMu.Lock()
	defer c.broadcastMu.Unlock()

	c.clientsMu.RLock()
	defer c.clientsMu.RUnlock()

	desyncMsg := []byte("event: desync\ndata: {\"reason\":\"buffer_overflow\",\"message\":\"Client fell behind; refresh required\"}\n\n")

	for ch := range c.sseClients {
		select {
		case ch <- msgBytes:
		default:
			// Client channel is full/slow. Drain stale queued messages until channel is empty.
		drainLoop:
			for {
				select {
				case <-ch:
				default:
					break drainLoop
				}
			}
			// Queue a single desync event so the client knows it fell behind and needs a full state refresh.
			select {
			case ch <- desyncMsg:
			default:
			}
		}
	}
}

func (c *Coordinator) heartbeatLoop() {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	keepaliveCounter := 0

	for {
		select {
		case <-c.stopChan:
			return
		case <-ticker.C:
			// Emit live system summary update every 1 second if SSE clients are connected
			c.clientsMu.RLock()
			hasClients := len(c.sseClients) > 0
			c.clientsMu.RUnlock()

			if hasClients {
				summary := c.pinger.GetSummary()
				c.discMu.RLock()
				summary.SubnetCapacity = c.discoveryStatus.SubnetCapacity
				c.discMu.RUnlock()
				c.broadcastEvent("summary_update", summary)
			}

			// Emit keepalive comment every 15 seconds to prevent proxy timeout
			keepaliveCounter++
			if keepaliveCounter >= 15 {
				keepaliveCounter = 0
				pingMsg := []byte(": keepalive\n\n")
				c.broadcastMu.Lock()
				c.clientsMu.RLock()
				for ch := range c.sseClients {
					select {
					case ch <- pingMsg:
					default:
					}
				}
				c.clientsMu.RUnlock()
				c.broadcastMu.Unlock()
			}
		}
	}
}

// Server holds the HTTP handler routing.
type Server struct {
	coord             *Coordinator
	mux               *http.ServeMux
	distFS            http.FileSystem
	staticPath        string // If provided, serves live directory instead of embedded
	allowedOrigins    []string
	allowedHosts      []string
	allowedClientIPs  []net.IP
	allowedClientNets []*net.IPNet
	trustedProxyIPs   []net.IP
	trustedProxyNets  []*net.IPNet
	apiToken          string
	crossOrigin       http.CrossOriginProtection // finds browser requests from another origin
	manualPingMu      sync.Mutex
	manualPingLast    map[string]time.Time
	builtInETags      map[string]string // path of a built-in file -> ETag; does not change
	builtInPage       []byte            // index.html with the URLs of this version; does not change
	ticketMu          sync.Mutex
	streamTickets     map[string]time.Time // single-use SSE ticket -> expiry
	version           string               // reported by /metrics
	largeRequests     *requestLimit
	slowClientTimeout time.Duration
	bodyTimeout       time.Duration
}

// SetVersion sets the version that /metrics reports.
func (s *Server) SetVersion(v string) {
	s.version = v
}

// NewServer creates a new HTTP server routing all REST APIs and web dashboard assets.
func NewServer(coord *Coordinator, staticDir string) *Server {
	s := &Server{
		coord:          coord,
		mux:            http.NewServeMux(),
		staticPath:     staticDir,
		manualPingLast: make(map[string]time.Time),
		streamTickets:  make(map[string]time.Time),
		largeRequests:  newRequestLimit(maxLargeRequests, maxLargeRequestsPerClient, maxLargeWaitingPerClient, largeRequestWait),

		slowClientTimeout: slowClientTimeout,
		bodyTimeout:       requestBodyTimeout,
	}

	if staticDir != "" {
		s.distFS = http.Dir(staticDir)
	} else {
		sub, err := fs.Sub(embeddedAssets, "web_dist")
		if err == nil {
			s.distFS = http.FS(sub)
			s.builtInETags, err = builtInETags(sub)
		}
		if err == nil {
			s.builtInPage, err = builtInPage(sub, s.builtInETags)
		}
		if err != nil {
			log.Printf("[DINIS] Cannot read the built-in dashboard: %v", err)
		}
	}

	s.routes()
	return s
}

// SetAllowedOrigins configures explicit CORS allowed origins.
func (s *Server) SetAllowedOrigins(origins []string) {
	s.allowedOrigins = origins
}

// SetAllowedHosts configures explicit allowed Host header values for DNS rebinding protection.
// A list with no item turns the filter off. A list with only empty items keeps the filter
// on: DINIS then accepts only the loopback names. So a caller that removes the empty items
// must not call it with the empty result of a value that was set. main stops the start for
// such a value.
func (s *Server) SetAllowedHosts(hosts []string) {
	s.allowedHosts = hosts
}

// parseIPRules parses a list of IP addresses and CIDRs. It ignores an empty item. Each other
// item must be valid: an access list that loses an item without a message can become an
// empty list, and an empty client IP filter accepts all clients.
func parseIPRules(rules []string) ([]net.IP, []*net.IPNet, error) {
	var ips []net.IP
	var nets []*net.IPNet

	for _, rule := range rules {
		rule = strings.TrimSpace(rule)
		if rule == "" {
			continue
		}
		if strings.Contains(rule, "/") {
			_, ipNet, err := net.ParseCIDR(rule)
			if err != nil {
				return nil, nil, fmt.Errorf("%q is not a valid CIDR", rule)
			}
			nets = append(nets, ipNet)
			continue
		}
		ip := net.ParseIP(rule)
		if ip == nil {
			return nil, nil, fmt.Errorf("%q is not a valid IP address or CIDR", rule)
		}
		ips = append(ips, ip)
	}
	return ips, nets, nil
}

// clientIPRules parses the list of a client IP filter. A list that has items must give a
// rule: a filter with no rule accepts all clients. So a list with only empty items is an
// error. No list (nil) is a filter that is not set.
func clientIPRules(rules []string) ([]net.IP, []*net.IPNet, error) {
	ips, nets, err := parseIPRules(rules)
	if err != nil {
		return nil, nil, err
	}
	if len(rules) > 0 && len(ips) == 0 && len(nets) == 0 {
		return nil, nil, errors.New("the list has no IP address and no CIDR")
	}
	return ips, nets, nil
}

// SetAllowedClientIPs configures an IP filter whitelist (individual IPs or CIDR subnets).
// If an item is not valid, or if the list has only empty items, it returns an error and
// does not change the filter.
func (s *Server) SetAllowedClientIPs(rules []string) error {
	ips, nets, err := clientIPRules(rules)
	if err != nil {
		return err
	}
	s.allowedClientIPs = ips
	s.allowedClientNets = nets
	return nil
}

// CheckAllowedClientIPs returns an error if SetAllowedClientIPs refuses the list.
// main uses it to refuse the start before DINIS opens the data file.
func CheckAllowedClientIPs(rules []string) error {
	_, _, err := clientIPRules(rules)
	return err
}

// CheckTrustedProxies returns an error if an item of a list of trusted proxies is not valid.
func CheckTrustedProxies(rules []string) error {
	_, _, err := parseIPRules(expandProxyPresets(rules))
	return err
}

// expandProxyPresets replaces the presets "docker" and "private" with their address ranges.
func expandProxyPresets(rules []string) []string {
	var expanded []string
	for _, rule := range rules {
		rule = strings.TrimSpace(rule)
		if strings.EqualFold(rule, "docker") || strings.EqualFold(rule, "private") {
			expanded = append(expanded,
				"127.0.0.0/8",    // IPv4 Loopback
				"::1/128",        // IPv6 Loopback
				"10.0.0.0/8",     // RFC 1918 Class A
				"172.16.0.0/12",  // RFC 1918 Class B (includes Docker default bridges 172.17.0.0/16 - 172.31.0.0/16)
				"192.168.0.0/16", // RFC 1918 Class C
				"fc00::/7",       // IPv6 Unique Local Addresses
			)
			continue
		}
		expanded = append(expanded, rule)
	}
	return expanded
}

// SetTrustedProxies configures reverse proxy IPs/CIDRs that are permitted to provide X-Forwarded-For, X-Real-IP, and X-Forwarded-Host.
// It accepts individual IPs (e.g. "127.0.0.1"), CIDR ranges (e.g. "172.16.0.0/12"), or the preset "docker" / "private".
// If an item is not valid, it returns an error and does not change the list.
func (s *Server) SetTrustedProxies(rules []string) error {
	ips, nets, err := parseIPRules(expandProxyPresets(rules))
	if err != nil {
		return err
	}
	s.trustedProxyIPs = ips
	s.trustedProxyNets = nets
	return nil
}

func (s *Server) isTrustedProxy(remoteIP net.IP) bool {
	if remoteIP == nil {
		return false
	}
	for _, ip := range s.trustedProxyIPs {
		if remoteIP.Equal(ip) {
			return true
		}
	}
	for _, ipNet := range s.trustedProxyNets {
		if ipNet.Contains(remoteIP) {
			return true
		}
	}
	return false
}

// getClientIP returns the address of the client. It uses X-Forwarded-For or X-Real-IP only if the
// request comes from a trusted proxy.
//
// The client can send these headers too, and a proxy can add its value to the line of the client
// or add a line. So only the items at the end are from the trusted proxies: DINIS reads all lines
// from the end, and it stops at the first item that is not the address of a trusted proxy.
//
// The result is nil if this item is not an address (for example "unknown"). DINIS then does not
// know the client: the items before can be false, and the filter permits the address of a proxy
// on the same system (loopback).
func (s *Server) getClientIP(r *http.Request) net.IP {
	host := r.RemoteAddr
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		host = h
	}

	client := net.ParseIP(host)
	if client == nil || !s.isTrustedProxy(client) {
		return client
	}

	// X-Real-IP only if X-Forwarded-For has no item
	for _, header := range []string{"X-Forwarded-For", "X-Real-IP"} {
		found := false
		items := strings.Split(strings.Join(r.Header.Values(header), ","), ",")
		for _, item := range slices.Backward(items) {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			found = true
			client = parseForwardedIP(item)
			if client == nil || !s.isTrustedProxy(client) {
				return client
			}
		}
		if found {
			return client // all are trusted proxies: the first one
		}
	}
	return client
}

// parseForwardedIP reads an address from a header of a proxy, or returns nil. Some proxies add
// the port, and an IPv6 address can be in brackets.
func parseForwardedIP(v string) net.IP {
	if h, _, err := net.SplitHostPort(v); err == nil {
		v = h
	} else if strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") {
		v = v[1 : len(v)-1]
	}
	return net.ParseIP(v)
}

func (s *Server) isAllowedClientIP(r *http.Request) bool {
	if len(s.allowedClientIPs) == 0 && len(s.allowedClientNets) == 0 {
		return true
	}

	clientIP := s.getClientIP(r)
	if clientIP == nil {
		return false
	}

	// Always allow loopback access
	if clientIP.IsLoopback() {
		return true
	}

	for _, ip := range s.allowedClientIPs {
		if clientIP.Equal(ip) {
			return true
		}
	}

	for _, ipNet := range s.allowedClientNets {
		if ipNet.Contains(clientIP) {
			return true
		}
	}

	return false
}

// SetAPIToken configures an optional authentication token required on API endpoints.
func (s *Server) SetAPIToken(token string) {
	s.apiToken = token
}

func (s *Server) isAllowedHostName(reqHost string) bool {
	if len(s.allowedHosts) == 0 {
		return true
	}
	if reqHost == "" {
		return false
	}
	hostName := reqHost
	if h, _, err := net.SplitHostPort(reqHost); err == nil {
		hostName = h
	}

	// Always allow loopback
	if hostName == "localhost" || hostName == "127.0.0.1" || hostName == "::1" {
		return true
	}

	// Check against explicitly configured allowed hosts
	for _, ah := range s.allowedHosts {
		if strings.TrimSpace(ah) == "" {
			// An empty item is not a host. It must not be equal to the empty host name of a
			// Host header such as ":8080". main removes the empty items of -allowed-hosts,
			// so this is for another caller of SetAllowedHosts.
			continue
		}
		if ah == "*" || strings.EqualFold(ah, reqHost) || strings.EqualFold(ah, hostName) {
			return true
		}
	}

	return false
}

// requestHost returns the host that the client used for the request, with the port if the
// client sent one. This is the Host header. Behind a trusted proxy that sends the original
// host in X-Forwarded-Host, it is the first value of that header.
func (s *Server) requestHost(r *http.Request) string {
	reqHost := r.Host
	host := r.RemoteAddr
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		host = h
	}
	if remoteIP := net.ParseIP(host); remoteIP != nil && s.isTrustedProxy(remoteIP) {
		// An empty value does not replace the Host header
		if xfh := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Host"), ",")[0]); xfh != "" {
			reqHost = xfh
		}
	}
	return reqHost
}

func (s *Server) isAllowedHost(r *http.Request) bool {
	if len(s.allowedHosts) == 0 {
		return true
	}
	return s.isAllowedHostName(s.requestHost(r))
}

// isTrustedOrigin reports if origin is in the list of allowed origins, or if it is a page on
// localhost. A trusted origin gets the CORS headers, and its pages can change data.
func (s *Server) isTrustedOrigin(origin string) bool {
	if origin == "" {
		return false
	}

	for _, ao := range s.allowedOrigins {
		if ao == "*" || strings.EqualFold(ao, origin) {
			return true
		}
	}

	u, err := url.Parse(origin)
	if err != nil {
		return false
	}

	// Allow localhost / 127.0.0.1 / [::1] on any port for local browser administration
	hostname := u.Hostname()
	return hostname == "localhost" || hostname == "127.0.0.1" || hostname == "::1"
}

func (s *Server) isAllowedOrigin(origin, reqHost string) bool {
	if origin == "" {
		return false
	}
	if s.isTrustedOrigin(origin) {
		return true
	}

	// The origin is the host of the request (same host and port).
	// If allowed hosts are configured, enforce that reqHost is in the allowed list.
	if sameOriginHost(origin, reqHost) {
		if len(s.allowedHosts) > 0 && !s.isAllowedHostName(reqHost) {
			return false
		}
		return true
	}

	return false
}

// sameOriginHost reports if the host of the origin is the host of the request. The two can
// have a different form: a host name has no case, and each of them can be with or without
// the default port of the scheme of the origin.
//
// The origin must have the form that a browser sends for a web page: http://host or
// https://host, with or without a port, and nothing more.
func sameOriginHost(origin, reqHost string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || reqHost == "" {
		return false
	}
	// An origin is the scheme and the host only. This refuses a user name, a path, a query
	// and a fragment, also an empty one ("http://host?" and "http://host#"). It also refuses
	// a percent escape in the host: url.Parse decodes it, and the Origin of a browser has
	// none.
	if !strings.EqualFold(origin, u.Scheme+"://"+u.Host) {
		return false
	}
	defaultPort := ""
	switch u.Scheme { // url.Parse changes the scheme to lower case
	case "http":
		defaultPort = "80"
	case "https":
		defaultPort = "443"
	default:
		return false
	}
	originName, originPort := splitHostPort(u.Host, defaultPort)
	reqName, reqPort := splitHostPort(reqHost, defaultPort)
	return originPort == reqPort && strings.EqualFold(originName, reqName)
}

// splitHostPort returns the host and the port of hostport. If hostport has no port, the
// port is defaultPort.
func splitHostPort(hostport, defaultPort string) (host, port string) {
	if h, p, err := net.SplitHostPort(hostport); err == nil {
		if p == "" {
			p = defaultPort
		}
		return h, p
	}
	// No port. An IPv6 address without a port can be in brackets.
	if strings.HasPrefix(hostport, "[") && strings.HasSuffix(hostport, "]") {
		hostport = hostport[1 : len(hostport)-1]
	}
	return hostport, defaultPort
}

// isCrossSiteWrite reports if a browser sent this request from a page of another origin,
// the request can change data, and the origin is not trusted. Such a request is a cross-site
// request forgery: the page uses the network access of the operator, who did not ask for
// the change. Without this check, DINIS only left out the CORS headers and handled the
// request, and a form post needs no CORS preflight.
//
// A browser marks the origin of a request with the Sec-Fetch-Site header. A browser does not
// send that header to a plain HTTP address, and an old browser never sends it. Then the
// check compares the Origin header with the host of the request. A request with none of
// these headers does not come from a browser, and DINIS accepts it.
func (s *Server) isCrossSiteWrite(r *http.Request, reqHost string) bool {
	check := r
	if reqHost != r.Host {
		// Behind a trusted proxy: compare the Origin with the host that the browser used
		check = r.WithContext(r.Context())
		check.Host = reqHost
	}
	if s.crossOrigin.Check(check) == nil {
		return false
	}
	origin := r.Header.Get("Origin")
	// Without Sec-Fetch-Site, the check compared the Origin with the host as text. The same
	// host can have another form, for example from a proxy (see sameOriginHost). With
	// Sec-Fetch-Site, the browser made the decision, and DINIS does not compare the hosts.
	if r.Header.Get("Sec-Fetch-Site") == "" && sameOriginHost(origin, reqHost) {
		return false
	}
	return !s.isTrustedOrigin(origin)
}

// maxRequestBodyBytes limits incoming request JSON bodies to 1 MB to prevent memory exhaustion DoS attacks.
const maxRequestBodyBytes = 1 << 20 // 1 MB (1,048,576 bytes)

// maxImportBodyBytes limits CSV and configuration imports (a CSV of 65,536 hosts with notes).
const maxImportBodyBytes = 16 << 20

// maxPaginationLimit defines the maximum allowable limit parameter for paged endpoints.
const maxPaginationLimit = 500

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// The time for the body starts here and not at the start of the connection: a browser can
	// open a connection some seconds before it sends the request
	s.limitTime(w, r)
	// After the handler, net/http sends a small answer or the last part of a large one. It can also
	// read the rest of the body: the read limit from above still applies to this.
	defer s.limitWriteTime(w)
	// Standard Security Headers
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	// The Referer header of a browser then has at most the origin of the page, not its query string
	w.Header().Set("Referrer-Policy", "strict-origin")

	// Public health check for Docker and Kubernetes: no authentication, no client filters
	if r.URL.Path == "/health" || r.URL.Path == "/api/health" {
		s.handleHealth(w, r)
		return
	}

	// Validate client IP filter if configured
	if !s.isAllowedClientIP(r) {
		http.Error(w, "Forbidden: Client IP not allowed", http.StatusForbidden)
		return
	}

	// Validate Host header if allowed hosts are configured (protects against DNS rebinding attacks)
	if len(s.allowedHosts) > 0 && !s.isAllowedHost(r) {
		http.Error(w, "Forbidden: Invalid Host header", http.StatusForbidden)
		return
	}

	// Refuse a request that changes data if a browser sends it from a page of another origin
	// (cross-site request forgery)
	reqHost := s.requestHost(r)
	if s.isCrossSiteWrite(r, reqHost) {
		writeError(w, http.StatusForbidden, "Forbidden: a browser sent this request from a page of another origin. To accept the origin, add it to the allowed origins (-allowed-origins).")
		return
	}

	// CORS headers and preflight. They come before the token check: a browser sends the
	// preflight without the token, and a page can read a 401 response only with these headers.
	// Only an allowed origin gets the headers, so each response depends on the Origin header:
	// a cache must not give a response for one origin to a page of another origin.
	w.Header().Add("Vary", "Origin")
	origin := r.Header.Get("Origin")
	if origin != "" {
		if s.isAllowedOrigin(origin, reqHost) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-API-Key")
		} else if r.Method == http.MethodOptions {
			http.Error(w, "Forbidden: CORS origin not allowed", http.StatusForbidden)
			return
		}
	}

	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}

	// Validate API token if configured. Tokens are only accepted in headers so they never
	// end up in URLs or access logs; the SSE stream (EventSource cannot set headers)
	// authenticates with a short-lived single-use ticket instead.
	if s.apiToken != "" && (strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/metrics") {
		token := ""
		authHeader := r.Header.Get("Authorization")
		if strings.HasPrefix(authHeader, "Bearer ") {
			token = strings.TrimPrefix(authHeader, "Bearer ")
		} else if apiKey := r.Header.Get("X-API-Key"); apiKey != "" {
			token = apiKey
		}

		authorized := token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(s.apiToken)) == 1
		if !authorized && token == "" && r.URL.Path == "/api/stream" {
			authorized = s.consumeStreamTicket(r.URL.Query().Get("ticket"))
		}
		if !authorized {
			writeError(w, http.StatusUnauthorized, "Unauthorized: invalid or missing API token")
			return
		}
	}

	// Limit request body size across all incoming HTTP requests to prevent memory exhaustion attacks
	if r.Body != nil {
		limit := int64(maxRequestBodyBytes)
		if r.URL.Path == "/api/hosts/import" || r.URL.Path == "/api/config" || r.URL.Path == "/api/config/preview" {
			limit = maxImportBodyBytes
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
	}

	s.serveWithTimeout(w, r)
}

func (s *Server) routes() {
	// SSE Real-time Stream
	s.mux.HandleFunc("/api/stream", s.handleSSE)
	s.mux.HandleFunc("/api/stream/ticket", s.handleStreamTicket)

	// Discovery
	s.mux.HandleFunc("/api/discovery/status", s.handleDiscoveryStatus)
	s.mux.HandleFunc("/api/discovery/run", s.handleDiscoveryRun)

	// Summary & Stats
	s.mux.HandleFunc("/api/summary", s.handleGetSummary)

	// Hosts
	s.mux.HandleFunc("/api/hosts", s.largeRequest(s.handleHosts))
	s.mux.HandleFunc("/api/hosts/", s.handleHostDetailOrAction)

	// Subnet Matrix & Heatmap
	s.mux.HandleFunc("/api/subnets/matrix", s.handleSubnetsMatrix)

	// Outlier & degraded host queue
	s.mux.HandleFunc("/api/outliers", s.handleOutliers)

	// CIDRs
	s.mux.HandleFunc("/api/cidrs", s.handleCIDRs)

	// Exclusions
	s.mux.HandleFunc("/api/exclusions", s.handleExclusions)

	// Alerts
	s.mux.HandleFunc("/api/alerts", s.handleAlerts)
	s.mux.HandleFunc("/api/alerts/history", s.handleAlertHistory)
	s.mux.HandleFunc("/api/alerts/acknowledge", s.handleAlertAcknowledge)
	s.mux.HandleFunc("/api/alerts/acknowledge-all", s.handleAlertAcknowledgeAll)

	// Settings
	s.mux.HandleFunc("/api/settings", s.handleSettings)

	// Transfer: hosts as CSV, configuration as JSON
	s.mux.HandleFunc("/api/hosts/export", s.largeRequest(s.handleHostsExport))
	s.mux.HandleFunc("/api/hosts/import", s.largeRequest(s.handleHostsImport))
	s.mux.HandleFunc("/api/config", s.largeRequest(s.handleConfig))
	s.mux.HandleFunc("/api/config/preview", s.largeRequest(s.handleConfigPreview))

	// Prometheus metrics
	s.mux.HandleFunc("/metrics", s.handleMetrics)

	// Static UI assets
	if s.distFS != nil {
		files := s.cacheControlMiddleware(http.FileServer(s.distFS))
		if s.staticPath == "" {
			// The page in a directory of the operator can need files of other sites
			files = dashboardPolicyMiddleware(files)
		}
		s.mux.Handle("/", files)
	} else {
		s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<h1>DINIS ICMP Monitor Running</h1>"))
		})
	}
}

func (s *Server) allowManualPing(ip string) bool {
	s.manualPingMu.Lock()
	defer s.manualPingMu.Unlock()

	now := time.Now()
	if last, exists := s.manualPingLast[ip]; exists {
		if now.Sub(last) < 1*time.Second {
			return false
		}
	}

	s.manualPingLast[ip] = now

	// Periodic cleanup to avoid unbounded memory growth
	if len(s.manualPingLast) > 1000 {
		cutoff := now.Add(-5 * time.Minute)
		for k, t := range s.manualPingLast {
			if t.Before(cutoff) {
				delete(s.manualPingLast, k)
			}
		}
	}

	return true
}

// hasCacheTime tells if a browser can keep a built-in file for one day. After that, it asks DINIS
// with the ETag of the file.
func hasCacheTime(path string) bool {
	switch filepath.Ext(path) {
	case ".js", ".css", ".svg", ".png", ".ico", ".woff2":
		return true
	}
	return false
}

// builtInETags returns the ETag of each built-in file with a cache time. The files are a part
// of the program and cannot change, so DINIS makes the ETags one time, at the start.
func builtInETags(files fs.FS) (map[string]string, error) {
	etags := make(map[string]string)
	err := fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !hasCacheTime(name) {
			return err
		}
		content, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(content)
		etags["/"+name] = fmt.Sprintf(`W/"%x"`, sum[:16])
		return nil
	})
	return etags, err
}

// urlVersion returns the part of the ETag of a built-in file that is in its URL.
func urlVersion(etag string) string {
	return etag[len(`W/"`):][:16]
}

// builtInPage returns index.html with a part of the ETag in the URL of each built-in file that
// it loads (app.js?v=...). A browser can keep these files for one day. With the same URL in each
// version, it used the old app.js with the new page after an update.
func builtInPage(files fs.FS, etags map[string]string) ([]byte, error) {
	page, err := fs.ReadFile(files, "index.html")
	if err != nil {
		return nil, err
	}
	for path, etag := range etags {
		name, version := path[1:], urlVersion(etag)
		for _, attribute := range []string{"src", "href"} {
			page = bytes.ReplaceAll(page, fmt.Appendf(nil, ` %s="%s"`, attribute, name), fmt.Appendf(nil, ` %s="%s?v=%s"`, attribute, name, version))
		}
	}
	return page, nil
}

// assetETag returns the ETag of a file, or "" if there is no such file. It keeps nothing for a
// path of a request: a client can ask for any number of files that do not exist.
//
// The files of the operator (-static) can change while DINIS runs, so their ETag has the time
// of the last change and the size.
func (s *Server) assetETag(path string) string {
	if s.staticPath == "" {
		return s.builtInETags[path]
	}
	f, err := s.distFS.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return ""
	}
	return fmt.Sprintf(`W/"%x-%x"`, info.ModTime().UnixNano(), info.Size())
}

// dashboardPolicy is the Content-Security-Policy of the built-in dashboard. The page loads files
// and opens connections only to its own origin, and the browser runs only script files of that
// origin. A script in the HTML code cannot run: such a script can get into the page through a
// fault, and the API token is in the storage of the browser, where each script of the page can
// read it. Behind a proxy, the origin is the address of the proxy, so a script file that the
// proxy itself serves there can run.
//
// 'unsafe-inline' is only for styles: the HTML code of the dashboard has style attributes. The
// scripts read all forms, so the browser itself sends none (form-action).
const dashboardPolicy = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"

// dashboardPolicyMiddleware adds the Content-Security-Policy to each file of the built-in
// dashboard.
func dashboardPolicyMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", dashboardPolicy)
		next.ServeHTTP(w, r)
	})
}

func (s *Server) cacheControlMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if path == "/" || path == "/index.html" {
			w.Header().Set("Cache-Control", "no-cache, must-revalidate")
			w.Header().Set("Pragma", "no-cache")
			w.Header().Set("Expires", "0")
			if path == "/" && s.builtInPage != nil {
				http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(s.builtInPage))
				return
			}
			next.ServeHTTP(w, r)
			return
		}

		// The file server compares the ETag with If-None-Match and sends the 304 answer
		if s.staticPath != "" {
			// A file of the operator can change, and its URL does not: the browser must ask each time
			if strings.HasSuffix(path, "/") {
				path += "index.html"
			}
			if etag := s.assetETag(path); etag != "" {
				w.Header().Set("Cache-Control", "no-cache")
				w.Header().Set("ETag", etag)
			}
		} else if etag := s.assetETag(path); etag != "" {
			cache := "public, max-age=86400, must-revalidate"
			if v := r.URL.Query().Get("v"); v != "" && v != urlVersion(etag) {
				cache = "no-cache" // the page of a different version, for example during an update
			}
			w.Header().Set("Cache-Control", cache)
			w.Header().Set("ETag", etag)
		}

		next.ServeHTTP(w, r)
	})
}

// JSON Helpers
func writeJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeJSONBytes(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// queryNumber returns the number in the query parameter name (page, limit): a whole number,
// 1 or more. A parameter that is not in the request or that has no value gives fallback. For
// each other value, queryNumber sends the answer 400 and returns false.
func queryNumber(w http.ResponseWriter, r *http.Request, name string, fallback int) (int, bool) {
	value := r.URL.Query().Get(name)
	if value == "" {
		return fallback, true
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("The query parameter %s must be a whole number from 1 to %d", name, math.MaxInt))
		return 0, false
	}
	return n, true
}

// queryLimit returns the query parameter limit (queryNumber). A number over the maximum
// gives the maximum.
func queryLimit(w http.ResponseWriter, r *http.Request, fallback int) (int, bool) {
	limit, ok := queryNumber(w, r, "limit", fallback)
	return min(limit, maxPaginationLimit), ok
}

// saveErrorAnswer returns the text of the 500 answer for a change that DINIS cannot save.
// The text of a save error has the path of the data file, and a client of the API does not
// get it. The answer has only the error of the operating system (for example "no space left
// on device"): that is a fixed text of the system, and it tells the operator what to
// correct. writeSaveError writes the full error to the log.
func saveErrorAnswer(err error) string {
	cause := ""
	var errno syscall.Errno
	if errors.As(err, &errno) {
		cause = " (" + errno.Error() + ")"
	}
	return "DINIS cannot save the change" + cause + ", and it did not make the change. Refer to the log of DINIS."
}

// maxLoggedPathLen is the maximum length of the path of a request in a line of the log, in
// bytes. The longest path of the API has fewer than 100 bytes.
const maxLoggedPathLen = 200

// loggedPath returns the path of a request for a line of the log: in quotes, and only its
// first maxLoggedPathLen bytes. A client decides the content and the length of a path: the
// handler of /api/hosts/ does not look at the text after the action. In quotes, a line
// break of the path cannot start a new line in the log. With the maximum, one request
// cannot write a long text to the log: the result has a maximum of 4*maxLoggedPathLen+5
// bytes, because a byte that is not part of a printable character can become 4 characters
// in quotes.
func loggedPath(r *http.Request) string {
	path := r.URL.Path
	if len(path) <= maxLoggedPathLen {
		return strconv.Quote(path)
	}
	return strconv.Quote(path[:maxLoggedPathLen]) + "..."
}

// writeSaveError answers a request whose change DINIS cannot save: 500 with the text of
// saveErrorAnswer. It also writes the request and the full error to the log, because the
// answer does not have the full error. The store makes a change of an operator only if it
// can save the change (changeUnsafe in pkg/store), so the two texts say that DINIS did not
// make the change. A client can send many such requests: the log gets a line for the first
// one, and then a maximum of one line each minute, with the number of the requests and the
// last one (repeatedError). The log does not have the requests between these two.
func (s *Server) writeSaveError(w http.ResponseWriter, r *http.Request, err error) {
	s.coord.requestSaveErrors.log(fmt.Sprintf("Cannot save the change of the request %s %s: %v. DINIS did not make the change.", r.Method, loggedPath(r), err))
	writeError(w, http.StatusInternalServerError, saveErrorAnswer(err))
}

// errDataAfterJSONValue is the error for a request body with data after its JSON value.
var errDataAfterJSONValue = errors.New("the body has data after the JSON value")

// decodeOneJSONValue decodes a request body into v. The body must be one JSON value: only
// white space can come after it. DINIS does not use a body that it cannot read in full, and
// the size limit of the request applies to the full body.
func decodeOneJSONValue(body io.Reader, v interface{}) error {
	dec := json.NewDecoder(body)
	if err := dec.Decode(v); err != nil {
		return err
	}
	var more json.RawMessage
	if err := dec.Decode(&more); err == nil {
		return errDataAfterJSONValue
	} else if !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

// decodeJSON decodes a JSON request body.
func decodeJSON(r *http.Request, v interface{}) error {
	if r.Body == nil {
		return fmt.Errorf("empty request body")
	}
	return decodeOneJSONValue(r.Body, v)
}

// decodeOptionalJSON decodes the request body into v. The body is optional: without a body,
// and with a body that is empty or only white space, v keeps its values. Each other body
// must be one JSON value (see decodeOneJSONValue).
func decodeOptionalJSON(r *http.Request, v interface{}) error {
	if r.Body == nil {
		return nil
	}
	if err := decodeOneJSONValue(r.Body, v); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func writeDecodeError(w http.ResponseWriter, err error) {
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		// The limit is not the same for all endpoints (see ServeHTTP)
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("Request body exceeds %d byte limit", maxBytesErr.Limit))
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Invalid JSON payload: %v", err))
		return
	}
	writeError(w, http.StatusBadRequest, "Invalid JSON payload")
}

// SSE Handler
func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	clientChan := make(chan []byte, 100)

	client := s.clientKey(r)
	s.coord.clientsMu.Lock()
	if s.coord.streamsDone {
		s.coord.clientsMu.Unlock()
		http.Error(w, "Server is shutting down", http.StatusServiceUnavailable)
		return
	}
	if len(s.coord.sseClients) >= s.coord.maxSSEClients {
		s.coord.clientsMu.Unlock()
		http.Error(w, "Too many SSE clients", http.StatusServiceUnavailable)
		return
	}
	if s.coord.sseByClient[client] >= maxStreamsPerClient {
		s.coord.clientsMu.Unlock()
		http.Error(w, "Too many event streams of this client", http.StatusTooManyRequests)
		return
	}
	s.coord.sseClients[clientChan] = true
	s.coord.sseByClient[client]++
	s.coord.clientsMu.Unlock()

	defer func() {
		s.coord.clientsMu.Lock()
		if _, ok := s.coord.sseClients[clientChan]; ok {
			delete(s.coord.sseClients, clientChan)
			close(clientChan)
		}
		if s.coord.sseByClient[client]--; s.coord.sseByClient[client] == 0 {
			delete(s.coord.sseByClient, client)
		}
		s.coord.clientsMu.Unlock()
	}()

	// Send initial greeting / sync state
	summary := s.coord.pinger.GetSummary()
	s.coord.discMu.RLock()
	summary.SubnetCapacity = s.coord.discoveryStatus.SubnetCapacity
	s.coord.discMu.RUnlock()
	sumBytes, _ := json.Marshal(summary)
	_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, _ = fmt.Fprintf(w, "event: summary_update\ndata: %s\n\n", string(sumBytes))
	flusher.Flush()
	// The stream is open and has no end: remove the write limit. Do not remove the read limit:
	// net/http does this when the body is complete, and if not, it reads the body after the stream.
	_ = rc.SetWriteDeadline(time.Time{})

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, open := <-clientChan:
			if !open {
				return
			}
			_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
			_, err := w.Write(msg)
			if err != nil {
				return
			}
			flusher.Flush()
			_ = rc.SetWriteDeadline(time.Time{})
		}
	}
}

// issueStreamTicket creates a single-use ticket that authorizes one /api/stream connection.
func (s *Server) issueStreamTicket() (string, error) {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	ticket := hex.EncodeToString(buf[:])

	now := time.Now()
	s.ticketMu.Lock()
	defer s.ticketMu.Unlock()
	for t, exp := range s.streamTickets {
		if now.After(exp) {
			delete(s.streamTickets, t)
		}
	}
	s.streamTickets[ticket] = now.Add(streamTicketTTL)
	return ticket, nil
}

// consumeStreamTicket validates and invalidates a stream ticket.
func (s *Server) consumeStreamTicket(ticket string) bool {
	if ticket == "" {
		return false
	}
	s.ticketMu.Lock()
	defer s.ticketMu.Unlock()
	exp, ok := s.streamTickets[ticket]
	if !ok {
		return false
	}
	delete(s.streamTickets, ticket)
	return time.Now().Before(exp)
}

func (s *Server) handleStreamTicket(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	ticket, err := s.issueStreamTicket()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to issue stream ticket")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ticket":       ticket,
		"expiresInSec": int(streamTicketTTL.Seconds()),
	})
}

func (s *Server) handleDiscoveryStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	status := s.coord.GetDiscoveryStatus()
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) handleDiscoveryRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	// The body is optional. DINIS reads it before the rate limit: a request with a body that
	// DINIS cannot read starts no sweep. Before, such a request started a sweep of all CIDRs.
	var req struct {
		CIDR string `json:"cidr"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}

	// Rate-limit: allow at most one manual discovery trigger per interval
	s.coord.discMu.Lock()
	if time.Since(s.coord.discoveryLastTriggered) < discoveryRateLimitInterval {
		s.coord.discMu.Unlock()
		writeError(w, http.StatusTooManyRequests, "Discovery rate limited. Try again later.")
		return
	}
	s.coord.discoveryLastTriggered = time.Now()
	s.coord.discMu.Unlock()

	accepted, queued := s.coord.RequestDiscovery(req.CIDR)
	if !accepted {
		writeError(w, http.StatusServiceUnavailable, "Server is shutting down")
		return
	}
	if queued {
		writeJSON(w, http.StatusAccepted, map[string]interface{}{
			"message": "A discovery sweep is already running; this one is queued and starts when it finishes",
			"queued":  true,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"message": "Discovery sweep initiated",
	})
}

func (s *Server) handleGetSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	summary := s.coord.pinger.GetSummary()
	discStatus := s.coord.GetDiscoveryStatus()
	summary.SubnetCapacity = discStatus.SubnetCapacity
	writeJSON(w, http.StatusOK, summary)
}

func ipToUint32(ipStr string) uint32 {
	ip := net.ParseIP(ipStr).To4()
	if ip == nil {
		return 0
	}
	return binary.BigEndian.Uint32(ip)
}

func getStatusWeight(h *pinger.HostState) int {
	if h.IsExcluded || h.Status == pinger.StatusExcluded {
		return 5
	}
	if h.Status == pinger.StatusDown {
		if h.AlertAcknowledged {
			return 2
		}
		return 1
	}
	if h.Status == pinger.StatusUp {
		return 3
	}
	if h.Status == pinger.StatusPending {
		return 4
	}
	return 6
}

func (s *Server) handleHosts(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	page, ok := queryNumber(w, r, "page", 1)
	if !ok {
		return
	}
	limit, ok := queryLimit(w, r, 50)
	if !ok {
		return
	}
	pageStr := r.URL.Query().Get("page")
	limitStr := r.URL.Query().Get("limit")
	search := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("search")))
	status := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
	sortField := r.URL.Query().Get("sort")
	lightweight := r.URL.Query().Get("lightweight") == "true"

	var allHosts []*pinger.HostState
	if lightweight {
		allHosts = s.coord.pinger.GetAllHostsLite()
	} else {
		allHosts = s.coord.pinger.GetAllHosts()
	}

	// If no query parameters, maintain legacy response format (raw slice) for backward compatibility
	if pageStr == "" && limitStr == "" && search == "" && status == "" && sortField == "" {
		writeJSON(w, http.StatusOK, allHosts)
		return
	}

	filtered := []*pinger.HostState{} // not nil: a page with no hosts has [] and not null
	for _, h := range allHosts {
		// Search filter
		if search != "" {
			matchIP := strings.Contains(strings.ToLower(h.IP), search)
			matchAlias := strings.Contains(strings.ToLower(h.Alias), search)
			matchCIDR := strings.Contains(strings.ToLower(h.CIDR), search)
			matchExcl := strings.Contains(strings.ToLower(h.ExclusionReason), search)
			matchNotes := strings.Contains(strings.ToLower(h.Notes), search)
			if !matchIP && !matchAlias && !matchCIDR && !matchExcl && !matchNotes {
				continue
			}
		}

		// Status filter
		if status != "" && status != "all" {
			switch status {
			case "down":
				if h.Status != pinger.StatusDown || h.AlertAcknowledged || h.IsExcluded {
					continue
				}
			case "ack":
				if h.Status != pinger.StatusDown || !h.AlertAcknowledged || h.IsExcluded {
					continue
				}
			case "up":
				if h.Status != pinger.StatusUp || h.IsExcluded {
					continue
				}
			case "pending":
				if h.Status != pinger.StatusPending || h.IsExcluded {
					continue
				}
			case "excluded":
				if !h.IsExcluded && h.Status != pinger.StatusExcluded {
					continue
				}
			default:
				if string(h.Status) != strings.ToUpper(status) {
					continue
				}
			}
		}

		filtered = append(filtered, h)
	}

	// Sort, also without a "sort" parameter: the hosts come from a map, and without an order
	// each page is a part of a different list. Each IP is parsed once, not in every comparison.
	type sortItem struct {
		h  *pinger.HostState
		ip uint32
		w  int
	}
	items := make([]sortItem, len(filtered))
	for i, h := range filtered {
		items[i] = sortItem{h: h, ip: ipToUint32(h.IP), w: getStatusWeight(h)}
	}
	cmpIP := func(a, b sortItem) bool {
		if a.ip != b.ip {
			return a.ip < b.ip
		}
		return a.h.IP < b.h.IP
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		switch sortField {
		case "ip-asc":
			return cmpIP(a, b)
		case "ip-desc":
			if a.ip != b.ip {
				return a.ip > b.ip
			}
			return a.h.IP > b.h.IP
		case "status":
			if a.w != b.w {
				return a.w < b.w
			}
			return cmpIP(a, b)
		case "latency-desc":
			hasA := a.h.Status == pinger.StatusUp && a.h.LatencyMs > 0
			hasB := b.h.Status == pinger.StatusUp && b.h.LatencyMs > 0
			if hasA != hasB {
				return hasA
			}
			if hasA && a.h.LatencyMs != b.h.LatencyMs {
				return a.h.LatencyMs > b.h.LatencyMs
			}
			return cmpIP(a, b)
		case "latency-asc":
			hasA := a.h.Status == pinger.StatusUp && a.h.LatencyMs > 0
			hasB := b.h.Status == pinger.StatusUp && b.h.LatencyMs > 0
			if hasA != hasB {
				return hasA
			}
			if hasA && a.h.LatencyMs != b.h.LatencyMs {
				return a.h.LatencyMs < b.h.LatencyMs
			}
			return cmpIP(a, b)
		case "loss":
			if a.h.PacketLoss != b.h.PacketLoss {
				return a.h.PacketLoss > b.h.PacketLoss
			}
			return cmpIP(a, b)
		default:
			return cmpIP(a, b)
		}
	})
	for i := range items {
		filtered[i] = items[i].h
	}

	total := len(filtered)

	// A page after the last page is empty. The comparison comes before the multiplication:
	// with a very large page number, (page-1)*limit overflows to 0 or to a negative number.
	start := total
	if page-1 <= total/limit {
		start = min((page-1)*limit, total)
	}
	end := min(start+limit, total)

	pagedHosts := filtered[start:end]
	if lightweight {
		// The snapshot has no latency history; add it for the hosts of this page only
		s.coord.pinger.FillLatencyHistory(pagedHosts)
	}
	totalPages := 0
	if limit > 0 {
		totalPages = (total + limit - 1) / limit
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"total":      total,
		"page":       page,
		"limit":      limit,
		"totalPages": totalPages,
		"hosts":      pagedHosts,
	})
}

func getSubnetGroupKeyAndParent(h *pinger.HostState) (subnetKey string, parentCIDR string) {
	cidr := strings.TrimSpace(h.CIDR)
	if cidr == "" || cidr == "Static" {
		return singleHostCIDR(h.IP), cidr
	}

	_, ipNet, err := net.ParseCIDR(cidr)
	if err != nil || ipNet == nil {
		return cidr, cidr
	}

	ones, _ := ipNet.Mask.Size()
	// If prefix length is 24 or more (e.g. /24, /28, /29, /30, /32), preserve exact subnet
	if ones >= 24 {
		return cidr, cidr
	}

	// For large CIDRs (/16, /20, /22), group by /24 sub-blocks
	ip4 := net.ParseIP(h.IP).To4()
	if ip4 != nil {
		return fmt.Sprintf("%d.%d.%d.0/24", ip4[0], ip4[1], ip4[2]), cidr
	}
	return cidr, cidr
}

func (s *Server) handleSubnetsMatrix(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	body, err := s.coord.cachedSnapshotJSON("matrix", func() interface{} { return s.buildSubnetsMatrix() })
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSONBytes(w, http.StatusOK, body)
}

func (s *Server) buildSubnetsMatrix() []timeseries.SubnetMatrixBlock {
	hosts := s.coord.pinger.GetAllHostsLite()
	hostsBySubnet := make(map[string][]timeseries.SubnetMatrixCell)
	subnetParentMap := make(map[string]string)

	for _, h := range hosts {
		parsedIP := net.ParseIP(h.IP).To4()
		hostIdx := 0
		if parsedIP != nil {
			hostIdx = int(parsedIP[3])
		}

		subnetKey, parentCIDR := getSubnetGroupKeyAndParent(h)
		if _, exists := subnetParentMap[subnetKey]; !exists && parentCIDR != "" {
			subnetParentMap[subnetKey] = parentCIDR
		}

		cell := timeseries.SubnetMatrixCell{
			IP:            h.IP,
			HostIndex:     hostIdx,
			Status:        string(h.Status),
			LatencyMs:     h.LatencyMs,
			PacketLossPct: h.PacketLoss,
			AlertActive:   h.AlertActive,
			AlertAck:      h.AlertAcknowledged,
			Alias:         h.Alias,
		}
		hostsBySubnet[subnetKey] = append(hostsBySubnet[subnetKey], cell)
	}

	matrix := timeseries.GenerateSubnetMatrix(hostsBySubnet)

	// Enrich matrix blocks with parent CIDR and inherited interval metadata
	cidrs := s.coord.store.GetCIDRs()
	cidrMap := make(map[string]store.CIDRConfig, len(cidrs))
	for _, c := range cidrs {
		cidrMap[c.CIDR] = c
	}

	settings := s.coord.store.GetSettings()
	defaultSec := settings.IntervalSec
	if defaultSec <= 0 {
		defaultSec = 60.0
	}

	for i := range matrix {
		parentCIDR, ok := subnetParentMap[matrix[i].CIDR]
		if !ok || parentCIDR == "" {
			parentCIDR = matrix[i].CIDR
		}
		matrix[i].ParentCIDR = parentCIDR

		if cfg, exists := cidrMap[parentCIDR]; exists {
			matrix[i].ParentDescription = cfg.Description
			if cfg.IntervalSec > 0 {
				matrix[i].IntervalSec = cfg.IntervalSec
				matrix[i].IsCustomInterval = true
			} else {
				matrix[i].IntervalSec = defaultSec
				matrix[i].IsCustomInterval = false
			}
		} else {
			matrix[i].IntervalSec = defaultSec
			matrix[i].IsCustomInterval = false
		}
	}

	return matrix
}

func (s *Server) handleOutliers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	tsStore := s.coord.pinger.GetTimeseriesStore()
	limit, ok := queryLimit(w, r, 50)
	if !ok {
		return
	}

	body, err := s.coord.cachedSnapshotJSON("outliers:"+strconv.Itoa(limit), func() interface{} {
		// One engine snapshot instead of a locked GetHost copy per candidate host
		hosts := s.coord.pinger.GetAllHostsLite()
		byIP := make(map[string]*pinger.HostState, len(hosts))
		for _, h := range hosts {
			byIP[h.IP] = h
		}
		outliers := tsStore.GetTopOutliers(limit, func(ip string) (bool, string, string) {
			if h, ok := byIP[ip]; ok && !h.IsExcluded {
				return true, h.CIDR, h.Alias
			}
			return false, "", ""
		})
		if outliers == nil {
			outliers = []timeseries.OutlierHost{}
		}
		return outliers
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSONBytes(w, http.StatusOK, body)
}

func (s *Server) handleHostDetailOrAction(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/hosts/")
	parts := strings.Split(path, "/")
	ip := parts[0]

	if ip == "" {
		writeError(w, http.StatusBadRequest, "Missing IP address")
		return
	}

	parsedIP := net.ParseIP(ip)
	if parsedIP == nil {
		writeError(w, http.StatusBadRequest, "Invalid IP address")
		return
	}
	ip = parsedIP.String()

	if len(parts) == 1 {
		// GET /api/hosts/{ip}
		if r.Method == http.MethodGet {
			h, ok := s.coord.pinger.GetHost(ip)
			if !ok {
				writeError(w, http.StatusNotFound, "Host not found")
				return
			}
			writeJSON(w, http.StatusOK, h)
			return
		}
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	action := parts[1]
	switch action {
	case "history":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
			return
		}
		windowStr := r.URL.Query().Get("window")
		windowDur := 1 * time.Hour
		if windowStr != "" {
			d, err := time.ParseDuration(windowStr)
			if err != nil || d <= 0 {
				writeError(w, http.StatusBadRequest, "The query parameter window must be a duration of more than 0, for example 30m, 24h, or 168h for 7 days (there is no unit for days)")
				return
			}
			windowDur = d
		}
		if windowDur > 2*time.Hour && s.coord.influxQuery != nil {
			if maxWindow := s.coord.maxHistoryWindow(); windowDur > maxWindow {
				windowDur = maxWindow
			}
			history, err := s.coord.influxHistory(r.Context(), ip, windowDur)
			if err != nil {
				s.writeHistoryError(w, r, ip, windowDur, err)
				return
			}
			writeJSON(w, http.StatusOK, history)
			return
		}
		history := s.coord.pinger.GetTimeseriesStore().GetHostHistory(ip, windowDur)
		if history == nil {
			history = []timeseries.RollupPoint{} // an empty JSON array, not null
		}
		writeJSON(w, http.StatusOK, history)

	case "ping":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
			return
		}
		if !s.allowManualPing(ip) {
			writeError(w, http.StatusTooManyRequests, "Rate limit exceeded: manual ping allows at most 1 probe per second per host")
			return
		}
		res := s.coord.pinger.PingSingle(r.Context(), ip)
		writeJSON(w, http.StatusOK, res)

	case "enrollment":
		if r.Method != http.MethodDelete {
			writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
			return
		}
		// The rebuild stops monitoring the host and closes its alert (reason "removed")
		cidr := ""
		err := s.coord.changeTargets(func() error {
			// A single-IP CIDR entry would enroll the host again at once
			if cidr = s.coord.singleIPTargetCIDR(ip); cidr != "" {
				return errSingleIPTarget
			}
			return s.coord.store.RemoveDiscoveredHost(ip)
		})
		if err != nil {
			if errors.Is(err, errSingleIPTarget) {
				writeError(w, http.StatusConflict, fmt.Sprintf("%s is monitored through the CIDR entry %s. To stop monitoring it, delete or disable that entry.", ip, cidr))
				return
			}
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusNotFound, fmt.Sprintf("No monitored host %s", ip))
				return
			}
			s.writeSaveError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"message": "Host un-enrolled from active monitoring"})

	case "promote":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
			return
		}

		if network.IsIPv6(ip) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("DINIS monitors only IPv4 addresses, and %s is IPv6", ip))
			return
		}

		err := s.coord.changeTargets(func() error {
			now := time.Now()
			cidr := singleHostCIDR(ip)
			discovered := s.coord.store.GetDiscoveredHosts()
			discAt := now
			if existing, ok := discovered[ip]; ok {
				if existing.CIDR != "" && existing.CIDR != "Static" {
					cidr = existing.CIDR
				}
				if !existing.DiscoveredAt.IsZero() {
					discAt = existing.DiscoveredAt
				}
			} else {
				cidrs := s.coord.store.GetCIDRs()
				maxPrefix := -1
				for _, c := range cidrs {
					if !c.Enabled {
						continue
					}
					_, ipNet, err := net.ParseCIDR(c.CIDR)
					if err == nil && ipNet.Contains(parsedIP) {
						ones, _ := ipNet.Mask.Size()
						if ones > maxPrefix {
							maxPrefix = ones
							cidr = c.CIDR
						}
					}
				}
			}

			return s.coord.store.AddOrUpdateDiscoveredHost(store.DiscoveredHost{
				IP:             ip,
				CIDR:           cidr,
				DiscoveredAt:   discAt,
				LastDiscovered: now,
				IsStatic:       true,
			})
		})
		if err != nil {
			s.writeSaveError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"message": "Host promoted to static monitored target"})

	case "meta":
		if r.Method != http.MethodPut && r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
			return
		}
		var req struct {
			Alias string `json:"alias"`
			Notes string `json:"notes"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeDecodeError(w, err)
			return
		}
		alias, err := checkName("the alias is", req.Alias)
		if err != nil {
			writeTextError(w, err)
			return
		}
		if err := checkText("the notes are", req.Notes); err != nil {
			writeTextError(w, err)
			return
		}

		h, err := s.coord.UpdateHostMeta(ip, alias, req.Notes)
		if errors.Is(err, errHostNotMonitored) {
			writeError(w, http.StatusNotFound, "Host not found")
			return
		}
		if err != nil {
			s.writeSaveError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, h)

	default:
		writeError(w, http.StatusNotFound, "Unknown host subaction")
	}
}

func (s *Server) handleCIDRs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cidrs := s.coord.store.GetCIDRs()
		writeJSON(w, http.StatusOK, cidrs)

	case http.MethodPost:
		var req struct {
			CIDR               string   `json:"cidr"`
			Description        string   `json:"description"`
			Enabled            *bool    `json:"enabled"`
			IncludeNetAndBcast bool     `json:"includeNetAndBcast"`
			IntervalSec        *float64 `json:"intervalSec"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeDecodeError(w, err)
			return
		}

		// Validate CIDR
		info, err := network.ParseCIDR(req.CIDR, req.IncludeNetAndBcast)
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("Invalid CIDR: %v", err))
			return
		}
		description, err := checkName("the description is", req.Description)
		if err != nil {
			writeTextError(w, err)
			return
		}

		enabled := true
		if req.Enabled != nil {
			enabled = *req.Enabled
		}

		var intervalSec float64
		if req.IntervalSec != nil {
			intervalSec = clampCIDRInterval(*req.IntervalSec)
		}

		cidrCfg := store.CIDRConfig{
			CIDR:               info.CIDR,
			Description:        description,
			Enabled:            enabled,
			IncludeNetAndBcast: req.IncludeNetAndBcast,
			IntervalSec:        intervalSec,
			CreatedAt:          time.Now(),
		}

		if err := s.coord.changeTargets(func() error { return s.coord.store.AddOrUpdateCIDR(cidrCfg) }); err != nil {
			s.writeSaveError(w, r, err)
			return
		}

		// Trigger background discovery for this new CIDR to find active online hosts
		settings := s.coord.store.GetSettings()
		if settings.AutoDiscovery {
			s.coord.TriggerDiscovery(cidrCfg.CIDR)
		}

		writeJSON(w, http.StatusOK, map[string]interface{}{
			"cidr":       cidrCfg,
			"totalHosts": info.TotalHosts,
		})

	case http.MethodPut:
		var req struct {
			CIDR               string   `json:"cidr"`
			Description        *string  `json:"description"`
			Enabled            *bool    `json:"enabled"`
			IncludeNetAndBcast *bool    `json:"includeNetAndBcast"`
			IntervalSec        *float64 `json:"intervalSec"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeDecodeError(w, err)
			return
		}

		if req.CIDR == "" {
			writeError(w, http.StatusBadRequest, "Missing CIDR parameter")
			return
		}

		description := ""
		if req.Description != nil {
			var err error
			if description, err = checkName("the description is", *req.Description); err != nil {
				writeTextError(w, err)
				return
			}
		}

		var targetCfg store.CIDRConfig
		err := s.coord.changeTargets(func() error {
			cidrs := s.coord.store.GetCIDRs()
			i := slices.IndexFunc(cidrs, func(c store.CIDRConfig) bool { return c.CIDR == req.CIDR })
			if i < 0 {
				return store.ErrNotFound
			}
			targetCfg = cidrs[i]
			if req.Description != nil {
				targetCfg.Description = description
			}
			if req.Enabled != nil {
				targetCfg.Enabled = *req.Enabled
			}
			if req.IncludeNetAndBcast != nil {
				targetCfg.IncludeNetAndBcast = *req.IncludeNetAndBcast
			}
			if req.IntervalSec != nil {
				targetCfg.IntervalSec = clampCIDRInterval(*req.IntervalSec)
			}
			return s.coord.store.AddOrUpdateCIDR(targetCfg)
		})
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusNotFound, "CIDR not found")
				return
			}
			s.writeSaveError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, targetCfg)

	case http.MethodDelete:
		cidr := r.URL.Query().Get("cidr")
		if cidr == "" {
			// The CIDR can be in an optional body
			var body struct {
				CIDR string `json:"cidr"`
			}
			if err := decodeOptionalJSON(r, &body); err != nil {
				writeDecodeError(w, err)
				return
			}
			cidr = body.CIDR
		}
		if cidr == "" {
			writeError(w, http.StatusBadRequest, "Missing cidr parameter")
			return
		}

		if err := s.coord.DeleteCIDR(cidr); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusNotFound, fmt.Sprintf("No CIDR %q", cidr))
				return
			}
			s.writeSaveError(w, r, err)
			return
		}

		writeJSON(w, http.StatusOK, map[string]string{"message": "CIDR deleted successfully"})

	default:
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

func (s *Server) handleExclusions(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		excls := s.coord.store.GetExclusions()
		writeJSON(w, http.StatusOK, excls)

	case http.MethodPost:
		var req struct {
			Rule    string `json:"rule"`
			Reason  string `json:"reason"`
			Enabled *bool  `json:"enabled"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeDecodeError(w, err)
			return
		}

		req.Rule = strings.TrimSpace(req.Rule)
		if req.Rule == "" {
			writeError(w, http.StatusBadRequest, "Rule is required")
			return
		}
		if err := checkText("the reason is", req.Reason); err != nil {
			writeTextError(w, err)
			return
		}

		// Validate rule
		matcher := network.NewExclusionMatcher()
		if err := matcher.AddExclusion(req.Rule, req.Reason); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("Invalid exclusion rule: %v", err))
			return
		}

		enabled := true
		if req.Enabled != nil {
			enabled = *req.Enabled
		}

		exclCfg := store.ExclusionConfig{
			Rule:      req.Rule,
			Reason:    req.Reason,
			Enabled:   enabled,
			CreatedAt: time.Now(),
		}

		if err := s.coord.changeTargets(func() error { return s.coord.store.AddOrUpdateExclusion(exclCfg) }); err != nil {
			s.writeSaveError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, exclCfg)

	case http.MethodDelete:
		rule := r.URL.Query().Get("rule")
		if rule == "" {
			// The rule can be in an optional body
			var body struct {
				Rule string `json:"rule"`
			}
			if err := decodeOptionalJSON(r, &body); err != nil {
				writeDecodeError(w, err)
				return
			}
			rule = body.Rule
		}
		if rule == "" {
			writeError(w, http.StatusBadRequest, "Missing rule parameter")
			return
		}

		if err := s.coord.changeTargets(func() error { return s.coord.store.DeleteExclusion(rule) }); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusNotFound, fmt.Sprintf("No exclusion rule %q", rule))
				return
			}
			s.writeSaveError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"message": "Exclusion removed successfully"})

	default:
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

func (s *Server) handleAlerts(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	// One body for all clients: with many hosts DOWN, the list is large
	body, err := s.coord.cachedSnapshotJSON("alerts", func() interface{} { return s.coord.alerts.GetActiveAlerts() })
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSONBytes(w, http.StatusOK, body)
}

func (s *Server) handleAlertHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	limit, ok := queryLimit(w, r, 100)
	if !ok {
		return
	}
	history := s.coord.alerts.GetAlertHistory(limit)
	writeJSON(w, http.StatusOK, history)
}

func (s *Server) handleAlertAcknowledge(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	var req struct {
		IP    string `json:"ip"`
		ID    string `json:"id"`
		AckBy string `json:"ackBy"`
		Note  string `json:"note"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}

	target := req.IP
	if target == "" {
		target = req.ID
	}
	if target == "" {
		writeError(w, http.StatusBadRequest, "Target IP or alert ID required")
		return
	}
	ackBy, err := checkAcknowledgement(req.AckBy, req.Note)
	if err != nil {
		writeTextError(w, err)
		return
	}

	alert, err := s.coord.alerts.Acknowledge(target, ackBy, req.Note)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	// Update host state in pinger engine only if the host is still DOWN with this alert ID
	s.coord.pinger.SetHostAlertAck(alert.IP, alert.ID, alert.AcknowledgedBy, alert.AckNote, alert.AcknowledgedAt)
	s.coord.invalidateSnapshots()

	writeJSON(w, http.StatusOK, alert)
}

func (s *Server) handleAlertAcknowledgeAll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	var req struct {
		AckBy string `json:"ackBy"`
		Note  string `json:"note"`
	}
	// The body is optional. With a body that DINIS cannot read, DINIS acknowledges nothing.
	// Before, DINIS ignored such a body and acknowledged all alerts with the default name.
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	ackBy, err := checkAcknowledgement(req.AckBy, req.Note)
	if err != nil {
		writeTextError(w, err)
		return
	}

	ackAlerts := s.coord.alerts.AcknowledgeAll(ackBy, req.Note)
	for _, a := range ackAlerts {
		s.coord.pinger.SetHostAlertAck(a.IP, a.ID, a.AcknowledgedBy, a.AckNote, a.AcknowledgedAt)
	}
	s.coord.invalidateSnapshots()

	writeJSON(w, http.StatusOK, ackAlerts)
}

const (
	// maxConcurrency is the largest number of probe workers.
	maxConcurrency = 10000
	// The setting maxMetricHosts (the hosts with a latency history): its range and its
	// default.
	metricHostsMin     = 500
	metricHostsMax     = 500000
	metricHostsDefault = 10000
	// A discovery probe waits for the probe timeout setting, but at least discoveryMinTimeout
	// and at most discoveryMaxTimeout: most addresses of a sweep do not reply, so a long
	// timeout would make a sweep of a large range take hours.
	discoveryMinTimeout = 750 * time.Millisecond
	discoveryMaxTimeout = 2 * time.Second
	// maxDiscoveryConcurrency limits the parallel probes of a discovery sweep. Most of them go
	// to unused addresses; each creates an ARP and a conntrack entry, so more would only fill
	// these kernel tables faster.
	maxDiscoveryConcurrency = 256
	// maxDiscoveryIntervalMin is the longest time between two automatic discovery sweeps
	// (365 days).
	maxDiscoveryIntervalMin = 365 * 24 * 60
)

// discoveryInterval converts the discoveryIntervalMin setting to a duration. It limits the
// value: above about 292 years the multiplication overflows time.Duration to a negative
// number. Then the next run was in the past, and a full sweep started each minute.
func discoveryInterval(intervalMin int) time.Duration {
	if intervalMin > maxDiscoveryIntervalMin {
		intervalMin = maxDiscoveryIntervalMin
	}
	return time.Duration(intervalMin) * time.Minute
}

// normalizeSettings brings each setting into its valid range. Zero or negative values of
// timeoutMs, failThreshold, concurrency and maxMetricHosts become the default.
func normalizeSettings(req store.AppSettings) store.AppSettings {
	if req.IntervalSec < 0.5 {
		req.IntervalSec = 0.5
	}
	if req.IntervalSec > 3600 {
		req.IntervalSec = 3600
	}
	if req.TimeoutMs <= 0 {
		req.TimeoutMs = 1000
	}
	if req.TimeoutMs > 30000 {
		req.TimeoutMs = 30000
	}
	if req.FailThreshold <= 0 {
		req.FailThreshold = 2
	}
	if req.FailThreshold > 100 {
		req.FailThreshold = 100
	}
	if req.RecoveryThreshold <= 0 {
		req.RecoveryThreshold = 1
	}
	if req.RecoveryThreshold > 100 {
		req.RecoveryThreshold = 100
	}
	if req.Concurrency <= 0 {
		req.Concurrency = pinger.DefaultConcurrency
	}
	if req.Concurrency > maxConcurrency {
		req.Concurrency = maxConcurrency
	}
	if req.DiscoveryIntervalMin < 0 {
		req.DiscoveryIntervalMin = 0
	}
	if req.DiscoveryIntervalMin > maxDiscoveryIntervalMin {
		req.DiscoveryIntervalMin = maxDiscoveryIntervalMin
	}
	req.MaxMetricHosts = metricHostsLimit(req.MaxMetricHosts)
	if req.DownProbeIntervalSec < 0 {
		req.DownProbeIntervalSec = 0
	}
	if req.DownProbeIntervalSec > 86400 {
		req.DownProbeIntervalSec = 86400
	}
	if req.ConfirmProbeSec < 0 {
		req.ConfirmProbeSec = 0
	}
	if req.ConfirmProbeSec > 3600 {
		req.ConfirmProbeSec = 3600
	}
	return req
}

// metricHostsLimit brings a value of the setting maxMetricHosts into its range. Zero or a
// negative value gives the default.
func metricHostsLimit(n int) int {
	switch {
	case n <= 0:
		return metricHostsDefault
	case n < metricHostsMin:
		return metricHostsMin
	case n > metricHostsMax:
		return metricHostsMax
	}
	return n
}

// savedSettingsInRange returns the saved settings, each one in its valid range. A setting
// in the data file can be outside its range: an operator changed the file, or an older
// version of DINIS saved the value of the flag -max-metric-hosts as it was. DINIS uses the
// nearest value in the range, and it puts that value in the store and in the data file.
// Then the API gives the settings that DINIS uses, and the code that reads a setting from
// the store gets the value that the engine has.
//
// The settings in their ranges apply to this run also if DINIS cannot save them.
func savedSettingsInRange(st *store.Store) store.AppSettings {
	saved := st.GetSettings()
	settings := normalizeSettings(saved)
	if settings == saved {
		return settings
	}
	for _, change := range settingsDiff(saved, settings) {
		log.Printf("[DINIS] A saved setting is outside its range. DINIS uses the nearest value in the range: %s", change)
	}
	if err := st.OverrideSettings(settings); err != nil {
		log.Printf("[DINIS] Cannot save the settings in their ranges: %v. They apply to this run.", err)
	}
	return settings
}

// OverrideMaxMetricHosts makes the value of the flag -max-metric-hosts the saved setting
// maxMetricHosts. main calls it before NewCoordinator. Zero is the default of the flag: it
// keeps the saved setting. A negative value is not a number of hosts: it also keeps the
// saved setting, and the log says it. As for each setting, a value outside the range becomes
// the nearest value in the range, and the log then gives the two values. The limit applies
// to this run also if DINIS cannot save it.
func OverrideMaxMetricHosts(st *store.Store, flagValue int) {
	if flagValue == 0 {
		return
	}
	if flagValue < 0 {
		log.Printf("[DINIS] -max-metric-hosts %d is not a number of hosts. DINIS keeps the saved setting.", flagValue)
		return
	}
	limit := metricHostsLimit(flagValue)
	if limit != flagValue {
		log.Printf("[DINIS] -max-metric-hosts %d is outside the range of maxMetricHosts (%d to %d). DINIS uses %d.", flagValue, metricHostsMin, metricHostsMax, limit)
	}
	settings := st.GetSettings()
	if settings.MaxMetricHosts == limit {
		return
	}
	settings.MaxMetricHosts = limit
	if err := st.OverrideSettings(settings); err != nil {
		log.Printf("[DINIS] Cannot save the setting of -max-metric-hosts (%d): %v. The flag applies to this run.", limit, err)
	}
}

// applySettings saves normalized settings and applies them to the running engine. The target
// list does not depend on them.
func (c *Coordinator) applySettings(req store.AppSettings) error {
	c.rebuildMu.Lock()
	defer c.rebuildMu.Unlock()
	return c.applySettingsUnsafe(req)
}

// editSettings decodes body onto the current settings, so the fields that body does not have
// keep their values, and applies the result. It returns the new settings. badBody tells that
// the error is from body, and not from the save.
func (c *Coordinator) editSettings(body []byte) (settings store.AppSettings, badBody bool, err error) {
	c.rebuildMu.Lock()
	defer c.rebuildMu.Unlock()
	settings = c.store.GetSettings()
	if err := json.Unmarshal(body, &settings); err != nil {
		return settings, true, err
	}
	settings = normalizeSettings(settings)
	return settings, false, c.applySettingsUnsafe(settings)
}

// applySettingsUnsafe is applySettings for a caller that holds rebuildMu.
func (c *Coordinator) applySettingsUnsafe(req store.AppSettings) error {
	previousMaxHosts := c.store.GetSettings().MaxMetricHosts
	if err := c.store.UpdateSettings(req); err != nil {
		return err
	}
	c.applyEngineSettings(req, previousMaxHosts)
	return nil
}

// engineConfig converts the settings into the configuration of the probe engine.
func engineConfig(s store.AppSettings) pinger.EngineConfig {
	return pinger.EngineConfig{
		Interval:          time.Duration(s.IntervalSec * float64(time.Second)),
		Timeout:           time.Duration(s.TimeoutMs) * time.Millisecond,
		Concurrency:       s.Concurrency,
		FailThreshold:     s.FailThreshold,
		RecoveryThreshold: s.RecoveryThreshold,
		HistorySize:       25,
		MaxMetricHosts:    s.MaxMetricHosts,
		DownProbeInterval: time.Duration(s.DownProbeIntervalSec) * time.Second,
		ConfirmDelay:      time.Duration(s.ConfirmProbeSec) * time.Second,
	}
}

// applyEngineSettings applies saved settings to the engine and the discovery schedule.
func (c *Coordinator) applyEngineSettings(req store.AppSettings, previousMaxHosts int) {
	if req.MaxMetricHosts != previousMaxHosts {
		logHistoryMemory(req.MaxMetricHosts, c.pinger.GetTimeseriesStore().Stats().HourHistory)
	}
	c.pinger.UpdateConfig(engineConfig(req))
	c.invalidateSnapshots()

	c.discMu.Lock()
	c.discoveryStatus.IntervalMin = req.DiscoveryIntervalMin
	c.updateNextRunUnsafe(req.DiscoveryIntervalMin)
	c.discMu.Unlock()
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		settings := s.coord.store.GetSettings()
		writeJSON(w, http.StatusOK, settings)

	case http.MethodPut, http.MethodPost:
		// Read the full body first, and then take the current settings (see rebuildMu)
		var body json.RawMessage
		if err := decodeJSON(r, &body); err != nil {
			writeDecodeError(w, err)
			return
		}
		settings, badBody, err := s.coord.editSettings(body)
		if badBody {
			writeDecodeError(w, err)
			return
		}
		if err != nil {
			s.writeSaveError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, settings)

	default:
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}
