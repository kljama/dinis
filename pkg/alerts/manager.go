package alerts

import (
	"cmp"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
)

// AlertState represents the status of an alert.
type AlertState string

const (
	AlertStateFiring       AlertState = "FIRING"
	AlertStateAcknowledged AlertState = "ACKNOWLEDGED"
	AlertStateResolved     AlertState = "RESOLVED"
)

// Reasons why an alert was resolved.
const (
	ResolveRecovered = "recovered" // the host replied again
	ResolveExcluded  = "excluded"  // an exclusion rule now covers the host
	ResolveRemoved   = "removed"   // the host is no longer monitored (CIDR deleted or disabled, host un-enrolled)
)

// DefaultMaxHistoryPerHost is how many resolved alerts of one host the history keeps, so a
// single flapping host cannot push the incidents of all other hosts out of the history.
const DefaultMaxHistoryPerHost = 20

// Alert represents an incident for an unreachable IP.
type Alert struct {
	ID             string     `json:"id"`
	IP             string     `json:"ip"`
	Alias          string     `json:"alias"`
	CIDR           string     `json:"cidr"`
	State          AlertState `json:"state"`
	StartedAt      time.Time  `json:"startedAt"`
	ResolvedAt     *time.Time `json:"resolvedAt,omitempty"`
	DurationSec    int64      `json:"durationSec"`
	LastError      string     `json:"lastError"`
	Acknowledged   bool       `json:"acknowledged"`
	AcknowledgedBy string     `json:"acknowledgedBy,omitempty"`
	AcknowledgedAt *time.Time `json:"acknowledgedAt,omitempty"`
	AckNote        string     `json:"ackNote,omitempty"`
	ResolveReason  string     `json:"resolveReason,omitempty"`
}

// Manager manages active alerts, acknowledgements, and incident history.
type Manager struct {
	mu           sync.RWMutex
	activeAlerts map[string]*Alert // IP -> Alert
	history      []*Alert          // resolved alerts, oldest first
	maxHistory   int
	maxPerHost   int
	version      uint64 // incremented on every change, so callers can tell when to persist
	seq          uint64 // monotonic suffix for unique alert IDs within the same second

	OnAlertTriggered    func(alert *Alert)
	OnAlertAcknowledged func(alert *Alert)
	OnAlertResolved     func(alert *Alert)
}

// NewManager creates a new Alert Manager.
func NewManager(maxHistory int) *Manager {
	if maxHistory <= 0 {
		maxHistory = 500
	}
	return &Manager{
		activeAlerts: make(map[string]*Alert),
		history:      make([]*Alert, 0, maxHistory),
		maxHistory:   maxHistory,
		maxPerHost:   DefaultMaxHistoryPerHost,
	}
}

// pushHistory appends a resolved alert. It drops the oldest entry of the same host when that
// host already has maxPerHost entries, and the oldest entry overall when the history is full.
func (m *Manager) pushHistory(alert *Alert) {
	if m.maxPerHost > 0 {
		n, oldest := 0, -1
		for i, a := range m.history {
			if a.IP == alert.IP {
				if oldest < 0 {
					oldest = i
				}
				n++
			}
		}
		if n >= m.maxPerHost {
			m.history = append(m.history[:oldest], m.history[oldest+1:]...)
		}
	}
	if len(m.history) >= m.maxHistory {
		copy(m.history, m.history[1:])
		m.history = m.history[:len(m.history)-1]
	}
	m.history = append(m.history, alert)
}

func durationSec(now, startedAt time.Time) int64 {
	if startedAt.IsZero() {
		return 0
	}
	d := int64(now.Sub(startedAt).Seconds())
	if d < 0 {
		return 0
	}
	return d
}

// Trigger creates or updates an alert when an IP becomes unreachable.
func (m *Manager) Trigger(ip, alias, cidr, lastErr string) *Alert {
	m.mu.Lock()

	now := time.Now()
	if existing, exists := m.activeAlerts[ip]; exists {
		existing.LastError = lastErr
		existing.DurationSec = durationSec(now, existing.StartedAt)
		if alias != "" {
			existing.Alias = alias
		}
		if cidr != "" {
			existing.CIDR = cidr
		}
		m.version++
		cpy := *existing
		m.mu.Unlock()
		return &cpy
	}

	m.seq++
	id := fmt.Sprintf("alt-%s-%d-%d", ip, now.Unix(), m.seq)
	alert := &Alert{
		ID:           id,
		IP:           ip,
		Alias:        alias,
		CIDR:         cidr,
		State:        AlertStateFiring,
		StartedAt:    now,
		LastError:    lastErr,
		Acknowledged: false,
	}

	m.activeAlerts[ip] = alert
	m.version++
	cpy := *alert
	cb := m.OnAlertTriggered
	m.mu.Unlock()

	if cb != nil {
		cb(&cpy)
	}

	return &cpy
}

// Acknowledge marks an alert as acknowledged by an operator with an optional note.
func (m *Manager) Acknowledge(ipOrID, ackBy, note string) (*Alert, error) {
	m.mu.Lock()

	var target *Alert
	if a, exists := m.activeAlerts[ipOrID]; exists {
		target = a
	} else {
		for _, a := range m.activeAlerts {
			if a.ID == ipOrID {
				target = a
				break
			}
		}
	}

	if target == nil {
		m.mu.Unlock()
		return nil, fmt.Errorf("active alert for %q not found", ipOrID)
	}

	now := time.Now()
	if ackBy == "" {
		ackBy = "Operator"
	}

	target.Acknowledged = true
	target.AcknowledgedBy = ackBy
	target.AcknowledgedAt = &now
	target.AckNote = note
	target.State = AlertStateAcknowledged
	target.DurationSec = durationSec(now, target.StartedAt)
	m.version++

	cpy := *target
	cb := m.OnAlertAcknowledged
	m.mu.Unlock()

	if cb != nil {
		cb(&cpy)
	}

	return &cpy, nil
}

// AcknowledgeAll acknowledges all currently firing unacknowledged alerts.
func (m *Manager) AcknowledgeAll(ackBy, note string) []*Alert {
	m.mu.Lock()

	now := time.Now()
	if ackBy == "" {
		ackBy = "Operator"
	}

	var acknowledged []*Alert
	for _, target := range m.activeAlerts {
		if !target.Acknowledged {
			target.Acknowledged = true
			target.AcknowledgedBy = ackBy
			target.AcknowledgedAt = &now
			target.AckNote = note
			target.State = AlertStateAcknowledged
			target.DurationSec = durationSec(now, target.StartedAt)

			cpy := *target
			acknowledged = append(acknowledged, &cpy)
		}
	}
	if len(acknowledged) > 0 {
		m.version++
	}
	cb := m.OnAlertAcknowledged
	m.mu.Unlock()

	if cb != nil {
		for _, a := range acknowledged {
			cb(a)
		}
	}

	return acknowledged
}

// Resolve closes the alert of a host with the given reason (see ResolveRecovered etc.) and
// moves it to history.
func (m *Manager) Resolve(ip, reason string) (*Alert, bool) {
	m.mu.Lock()

	alert, exists := m.activeAlerts[ip]
	if !exists {
		m.mu.Unlock()
		return nil, false
	}

	delete(m.activeAlerts, ip)
	now := time.Now()
	alert.ResolvedAt = &now
	alert.State = AlertStateResolved
	alert.ResolveReason = reason
	alert.DurationSec = durationSec(now, alert.StartedAt)

	m.pushHistory(alert)
	m.version++

	cpy := *alert
	cb := m.OnAlertResolved
	m.mu.Unlock()

	if cb != nil {
		cb(&cpy)
	}

	return &cpy, true
}

// ResolveIf resolves, with the given reason, every active alert that matches predicate.
func (m *Manager) ResolveIf(predicate func(a *Alert) bool, reason string) []*Alert {
	m.mu.Lock()

	var resolved []*Alert
	now := time.Now()

	for ip, alert := range m.activeAlerts {
		if predicate(alert) {
			delete(m.activeAlerts, ip)
			alert.ResolvedAt = &now
			alert.State = AlertStateResolved
			alert.ResolveReason = reason
			alert.DurationSec = durationSec(now, alert.StartedAt)

			m.pushHistory(alert)

			cpy := *alert
			resolved = append(resolved, &cpy)
		}
	}
	if len(resolved) > 0 {
		m.version++
	}
	cb := m.OnAlertResolved
	m.mu.Unlock()

	if cb != nil {
		for _, a := range resolved {
			cb(a)
		}
	}

	return resolved
}

// GetActiveAlerts returns all currently active (firing or acknowledged) alerts: the newest
// first, and alerts that started at the same time in the order of their addresses.
func (m *Manager) GetActiveAlerts() []*Alert {
	m.mu.RLock()
	now := time.Now()
	res := make([]*Alert, 0, len(m.activeAlerts))
	for _, a := range m.activeAlerts {
		cpy := *a
		cpy.DurationSec = durationSec(now, a.StartedAt)
		cpy.LastError = strings.Clone(a.LastError) // TEMPORARY: one allocation more
		res = append(res, &cpy)
	}
	m.mu.RUnlock()

	slices.SortFunc(res, func(a, b *Alert) int {
		// Round(0) removes the monotonic clock. Alerts from the data file do not have it, and
		// with two different clocks the order can be a circle after a change of the system time.
		if c := b.StartedAt.Round(0).Compare(a.StartedAt.Round(0)); c != 0 {
			return c
		}
		// An address that is not valid gives the zero Addr, which is before all others
		ipA, _ := netip.ParseAddr(a.IP)
		ipB, _ := netip.ParseAddr(b.IP)
		return cmp.Or(ipA.Compare(ipB), strings.Compare(a.IP, b.IP))
	})
	return res
}

// GetActiveAlertsMap returns a map of IP -> Alert copy for all currently active alerts.
func (m *Manager) GetActiveAlertsMap() map[string]*Alert {
	m.mu.RLock()
	defer m.mu.RUnlock()

	now := time.Now()
	res := make(map[string]*Alert, len(m.activeAlerts))
	for ip, a := range m.activeAlerts {
		cpy := *a
		cpy.DurationSec = durationSec(now, a.StartedAt)
		res[ip] = &cpy
	}
	return res
}

// GetAlertHistory returns historical resolved alerts, ordered newest to oldest.
func (m *Manager) GetAlertHistory(limit int) []*Alert {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if limit <= 0 || limit > len(m.history) {
		limit = len(m.history)
	}

	res := make([]*Alert, 0, limit)
	for i := len(m.history) - 1; i >= len(m.history)-limit; i-- {
		cpy := *m.history[i]
		res = append(res, &cpy)
	}
	return res
}

// GetAlertForIP checks if an active alert exists for the given IP.
func (m *Manager) GetAlertForIP(ip string) (*Alert, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	a, ok := m.activeAlerts[ip]
	if !ok {
		return nil, false
	}
	cpy := *a
	cpy.DurationSec = durationSec(time.Now(), a.StartedAt)
	return &cpy, true
}

// UpdateAlertMetadata synchronizes alias and CIDR on an active alert. Passing an empty alias
// clears the alias on the active alert.
func (m *Manager) UpdateAlertMetadata(ip, alias, cidr string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	if existing, exists := m.activeAlerts[ip]; exists {
		if existing.Alias != alias || (cidr != "" && existing.CIDR != cidr) {
			m.version++
		}
		existing.Alias = alias
		if cidr != "" {
			existing.CIDR = cidr
		}
		return true
	}
	return false
}

// State is the serializable form of a manager's alerts, used to keep them across restarts.
type State struct {
	Active  []Alert `json:"active"`
	History []Alert `json:"history"` // oldest first
}

// Version returns a counter that changes whenever alerts or history change.
func (m *Manager) Version() uint64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.version
}

// ExportState returns a copy of all active alerts and the resolved history.
func (m *Manager) ExportState() State {
	m.mu.RLock()
	defer m.mu.RUnlock()

	st := State{
		Active:  make([]Alert, 0, len(m.activeAlerts)),
		History: make([]Alert, 0, len(m.history)),
	}
	for _, a := range m.activeAlerts {
		st.Active = append(st.Active, *a)
	}
	for _, a := range m.history {
		st.History = append(st.History, *a)
	}
	return st
}

// ImportState replaces the manager's alerts with a previously exported state. Callbacks are
// not invoked. The history limits (total and per host) apply as for new entries.
func (m *Manager) ImportState(st State) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.activeAlerts = make(map[string]*Alert, len(st.Active))
	for i := range st.Active {
		a := st.Active[i]
		if a.IP == "" {
			continue
		}
		m.activeAlerts[a.IP] = &a
	}

	m.history = make([]*Alert, 0, m.maxHistory)
	for i := range st.History {
		a := st.History[i]
		m.pushHistory(&a)
	}
	m.version++
}
