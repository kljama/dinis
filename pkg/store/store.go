package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ErrNotFound reports that the entry to change or delete does not exist.
var ErrNotFound = errors.New("not found")

// CIDRConfig represents a configured CIDR block to monitor.
type CIDRConfig struct {
	CIDR               string    `json:"cidr"`
	Description        string    `json:"description"`
	Enabled            bool      `json:"enabled"`
	IncludeNetAndBcast bool      `json:"includeNetAndBcast"`
	IntervalSec        float64   `json:"intervalSec,omitempty"` // 0 disables override (inherits global default)
	CreatedAt          time.Time `json:"createdAt"`
}

// ExclusionConfig represents a host or subnet to exclude from monitoring.
type ExclusionConfig struct {
	Rule      string    `json:"rule"` // IP or CIDR
	Reason    string    `json:"reason"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"createdAt"`
}

// HostMeta represents user-defined metadata for a specific host IP.
type HostMeta struct {
	IP        string    `json:"ip"`
	Alias     string    `json:"alias"`
	Notes     string    `json:"notes"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// DiscoveredHost represents a dynamically discovered active endpoint under an enrolled CIDR.
type DiscoveredHost struct {
	IP             string    `json:"ip"`
	CIDR           string    `json:"cidr"`
	DiscoveredAt   time.Time `json:"discoveredAt"`
	LastDiscovered time.Time `json:"lastDiscovered"`
	IsStatic       bool      `json:"isStatic"`
	// LastReply is the time of the last reply to a probe, saved periodically so that it
	// survives a restart.
	LastReply *time.Time `json:"lastReply,omitempty"`
}

// AppSettings holds dynamic configuration tunable via Web UI settings modal.
type AppSettings struct {
	DiscoveryIntervalMin int     `json:"discoveryIntervalMin"` // 0 disables auto-discovery
	IntervalSec          float64 `json:"intervalSec"`
	TimeoutMs            int     `json:"timeoutMs"`
	FailThreshold        int     `json:"failThreshold"`
	// RecoveryThreshold is the number of successful probes in sequence that a DOWN host needs
	// to be UP again. Values above 1 stop a host with intermittent loss from flapping.
	RecoveryThreshold int  `json:"recoveryThreshold"`
	Concurrency       int  `json:"concurrency"`
	MaxMetricHosts    int  `json:"maxMetricHosts"` // Capacity limit for time-series metric retention
	AutoDiscovery     bool `json:"autoDiscovery"`
	// DownProbeIntervalSec: hosts DOWN for at least this long are probed this often (if longer
	// than their normal interval). 0 probes DOWN hosts at their normal interval.
	DownProbeIntervalSec int `json:"downProbeIntervalSec"`
	// ConfirmProbeSec: after a failed probe of a host that is not DOWN, the host is probed
	// again after this many seconds instead of at its next interval. 0 disables it.
	ConfirmProbeSec int `json:"confirmProbeSec"`
}

// DefaultSettings returns safe production defaults.
func DefaultSettings() AppSettings {
	return AppSettings{
		DiscoveryIntervalMin: 240, // 4 hours
		IntervalSec:          60,  // 60s ping cycle
		TimeoutMs:            1000,
		FailThreshold:        2,
		RecoveryThreshold:    2,
		Concurrency:          1000,
		MaxMetricHosts:       10000,
		AutoDiscovery:        true,
		DownProbeIntervalSec: 0, // DOWN hosts keep their normal interval
		ConfirmProbeSec:      10,
	}
}

// SchemaVersion is the version of the data file and of the settings in a configuration file.
// Each version that changes a default is a step in MigrateSettings:
//   - Version 1 raised the default concurrency from 100 to 1000.
//   - Version 2 turned off the down-probe back-off (default 300 s -> 0), so DOWN hosts keep
//     their probe rate and a recovery is found within one interval.
const SchemaVersion = 2

// MigrateSettings updates settings that were written by an older version (fromVersion): a
// setting that still has the default of that version gets the current default. A value that
// is not the old default was set by an operator and stays. has reports whether the source
// holds a setting (by its JSON name); a setting that the source does not hold is not changed.
// It returns the JSON names of the changed settings.
func MigrateSettings(s *AppSettings, fromVersion int, has func(key string) bool) []string {
	defaults := DefaultSettings()
	var changed []string
	if fromVersion < 1 && has("concurrency") && s.Concurrency == 100 {
		s.Concurrency = defaults.Concurrency
		changed = append(changed, "concurrency")
	}
	if fromVersion < 2 && has("downProbeIntervalSec") && s.DownProbeIntervalSec == 300 {
		s.DownProbeIntervalSec = defaults.DownProbeIntervalSec
		changed = append(changed, "downProbeIntervalSec")
	}
	return changed
}

// StoreData represents the root persisted JSON structure.
type StoreData struct {
	SchemaVersion   int                       `json:"schemaVersion"`
	CIDRs           []CIDRConfig              `json:"cidrs"`
	Exclusions      []ExclusionConfig         `json:"exclusions"`
	HostMeta        map[string]HostMeta       `json:"hostMeta"`
	DiscoveredHosts map[string]DiscoveredHost `json:"discoveredHosts"`
	Settings        AppSettings               `json:"settings"`
}

// Store manages thread-safe atomic reading and writing of configuration.
type Store struct {
	mu       sync.RWMutex
	filePath string
	lockFile *os.File
	data     StoreData

	alertMu sync.Mutex // serializes writes of the alert state file
	downMu  sync.Mutex // serializes writes of the state file
}

// NewStore initializes or loads the persistent store from the specified file path.
// It acquires an OS advisory lock on <filePath>.lock to prevent multi-instance data corruption.
func NewStore(filePath string) (*Store, error) {
	dir := filepath.Dir(filePath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create directory %s: %w", dir, err)
	}

	lockPath := filePath + ".lock"
	lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("failed to open lock file %s: %w", lockPath, err)
	}

	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lf.Close()
		return nil, fmt.Errorf("cannot acquire lock on %s: database is locked by another running DINIS process", lockPath)
	}

	s := &Store{
		filePath: filePath,
		lockFile: lf,
		data: StoreData{
			CIDRs:           make([]CIDRConfig, 0),
			Exclusions:      make([]ExclusionConfig, 0),
			HostMeta:        make(map[string]HostMeta),
			DiscoveredHosts: make(map[string]DiscoveredHost),
			Settings:        DefaultSettings(),
			SchemaVersion:   SchemaVersion,
		},
	}

	if err := s.load(); err != nil {
		_ = s.Close()
		return nil, err
	}

	return s, nil
}

// Close unlocks and releases the file lock descriptor.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.lockFile != nil {
		_ = syscall.Flock(int(s.lockFile.Fd()), syscall.LOCK_UN)
		err := s.lockFile.Close()
		s.lockFile = nil
		return err
	}
	return nil
}

func (s *Store) load() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, err := os.Stat(s.filePath); os.IsNotExist(err) {
		// File does not exist yet; initialize default sample targets
		s.data.CIDRs = []CIDRConfig{
			{
				CIDR:        "127.0.0.1/32",
				Description: "Localhost loopback",
				Enabled:     true,
				CreatedAt:   time.Now(),
			},
			{
				CIDR:        "1.1.1.1/32",
				Description: "Cloudflare DNS",
				Enabled:     true,
				CreatedAt:   time.Now(),
			},
			{
				CIDR:        "8.8.8.8/32",
				Description: "Google DNS",
				Enabled:     true,
				CreatedAt:   time.Now(),
			},
		}
		return s.saveUnsafe()
	}

	raw, err := os.ReadFile(s.filePath)
	if err != nil {
		return fmt.Errorf("failed to read store file %s: %w", s.filePath, err)
	}

	// Decode on top of the defaults so settings added in newer versions get their default
	// value instead of zero when an older file is loaded.
	data := StoreData{Settings: DefaultSettings()}
	if err := json.Unmarshal(raw, &data); err != nil {
		return fmt.Errorf("failed to parse JSON from %s: %w", s.filePath, err)
	}

	if data.HostMeta == nil {
		data.HostMeta = make(map[string]HostMeta)
	}
	if data.DiscoveredHosts == nil {
		data.DiscoveredHosts = make(map[string]DiscoveredHost)
	}
	if data.CIDRs == nil {
		data.CIDRs = make([]CIDRConfig, 0)
	}
	if data.Exclusions == nil {
		data.Exclusions = make([]ExclusionConfig, 0)
	}
	defaults := DefaultSettings()
	if data.Settings.IntervalSec <= 0 {
		data.Settings.IntervalSec = defaults.IntervalSec
	}
	if data.Settings.TimeoutMs <= 0 {
		data.Settings.TimeoutMs = defaults.TimeoutMs
	}
	if data.Settings.FailThreshold <= 0 {
		data.Settings.FailThreshold = defaults.FailThreshold
	}
	if data.Settings.RecoveryThreshold <= 0 {
		data.Settings.RecoveryThreshold = defaults.RecoveryThreshold
	}
	if data.Settings.Concurrency <= 0 {
		data.Settings.Concurrency = defaults.Concurrency
	}
	if data.Settings.MaxMetricHosts <= 0 {
		data.Settings.MaxMetricHosts = defaults.MaxMetricHosts
	}
	// The next save writes the new version; until then this runs again at each start.
	// A setting that the file does not hold already has the current default here, so each
	// setting counts as present.
	if data.SchemaVersion < SchemaVersion {
		MigrateSettings(&data.Settings, data.SchemaVersion, func(string) bool { return true })
		data.SchemaVersion = SchemaVersion
	}

	s.data = data
	return nil
}

// saveUnsafe writes the data of the store to the data file. Caller must hold s.mu.
func (s *Store) saveUnsafe() error {
	return s.writeDataUnsafe(s.data)
}

// writeDataUnsafe writes d to the data file. Caller must hold s.mu.
func (s *Store) writeDataUnsafe(d StoreData) error {
	// Compact JSON serialization eliminates indentation overhead and cuts disk I/O by ~50%
	raw, err := json.Marshal(d)
	if err != nil {
		return fmt.Errorf("failed to encode store data: %w", err)
	}
	return writeFileAtomic(s.filePath, raw)
}

// clone returns a copy of the data that shares no slice and no map with d. The hosts of the
// copy share the LastReply pointers with the hosts of d. That is safe, because DINIS never
// changes the time behind such a pointer: UpdateLastReplies sets a new pointer.
func (d StoreData) clone() StoreData {
	c := d
	c.CIDRs = append(make([]CIDRConfig, 0, len(d.CIDRs)), d.CIDRs...)
	c.Exclusions = append(make([]ExclusionConfig, 0, len(d.Exclusions)), d.Exclusions...)
	c.HostMeta = make(map[string]HostMeta, len(d.HostMeta))
	for ip, m := range d.HostMeta {
		c.HostMeta[ip] = m
	}
	c.DiscoveredHosts = make(map[string]DiscoveredHost, len(d.DiscoveredHosts))
	for ip, h := range d.DiscoveredHosts {
		c.DiscoveredHosts[ip] = h
	}
	return c
}

// changeUnsafe makes a change of an operator: a change that a request to the API asks for.
// It applies change to a copy of the data and saves the copy. The copy becomes the data of
// the store only if the save works. So a change that DINIS cannot save has no effect, and
// the error that the request gets is true. Before, the change stayed in memory, and the
// next save that worked wrote it to the data file.
//
// If change returns an error, DINIS saves nothing and the data does not change.
// Caller must hold s.mu.
func (s *Store) changeUnsafe(change func(d *StoreData) error) error {
	next := s.data.clone()
	if err := change(&next); err != nil {
		return err
	}
	if err := s.writeDataUnsafe(next); err != nil {
		return err
	}
	s.data = next
	return nil
}

// writeFileAtomic writes data to a temporary file, syncs it and renames it over path, so a
// crash leaves either the old or the new content.
func writeFileAtomic(path string, raw []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("failed to create directory %s: %w", dir, err)
	}

	tmpFile := path + ".tmp"
	f, err := os.Create(tmpFile)
	if err != nil {
		return fmt.Errorf("failed to create tmp file: %w", err)
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		_ = os.Remove(tmpFile)
		return fmt.Errorf("failed to write tmp file: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		_ = os.Remove(tmpFile)
		return fmt.Errorf("failed to fsync tmp file: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpFile)
		return fmt.Errorf("failed to close tmp file: %w", err)
	}

	if err := os.Rename(tmpFile, path); err != nil {
		_ = os.Remove(tmpFile)
		return fmt.Errorf("failed to atomic rename tmp file: %w", err)
	}

	return nil
}

// AlertStatePath returns the file that holds alert state, next to the data file
// (data/dinis.json -> data/dinis.alerts.json).
func (s *Store) AlertStatePath() string {
	return strings.TrimSuffix(s.filePath, filepath.Ext(s.filePath)) + ".alerts.json"
}

// LoadAlertState decodes the saved alert state into v. It reports false if none has been
// saved yet.
func (s *Store) LoadAlertState(v interface{}) (bool, error) {
	raw, err := os.ReadFile(s.AlertStatePath())
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to read alert state %s: %w", s.AlertStatePath(), err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return false, fmt.Errorf("failed to parse alert state %s: %w", s.AlertStatePath(), err)
	}
	return true, nil
}

// SaveAlertState writes v as the alert state file. It does not touch the main data file.
func (s *Store) SaveAlertState(v interface{}) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("failed to encode alert state: %w", err)
	}
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	return writeFileAtomic(s.AlertStatePath(), raw)
}

// DownStatePath returns the file that holds the DOWN hosts, next to the data file
// (data/dinis.json -> data/dinis.state.json).
func (s *Store) DownStatePath() string {
	return strings.TrimSuffix(s.filePath, filepath.Ext(s.filePath)) + ".state.json"
}

// downState is the content of the state file.
type downState struct {
	DownSince map[string]time.Time `json:"downSince"` // IP -> start of the outage
}

// LoadDownState returns the DOWN hosts of the state file, with the start of each outage.
// found is false only if there is no state file.
func (s *Store) LoadDownState() (down map[string]time.Time, found bool, err error) {
	raw, err := os.ReadFile(s.DownStatePath())
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, fmt.Errorf("failed to read state file %s: %w", s.DownStatePath(), err)
	}
	var state downState
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, true, fmt.Errorf("failed to parse state file %s: %w", s.DownStatePath(), err)
	}
	return state.DownSince, true, nil
}

// SaveDownState writes the state file. It does not touch the main data file.
func (s *Store) SaveDownState(down map[string]time.Time) error {
	raw, err := json.Marshal(downState{DownSince: down})
	if err != nil {
		return fmt.Errorf("failed to encode state: %w", err)
	}
	s.downMu.Lock()
	defer s.downMu.Unlock()
	return writeFileAtomic(s.DownStatePath(), raw)
}

// maxOldAlertFileBytes is the largest alert file of DINIS 1.x that DINIS reads. The file
// of 100,000 DOWN hosts is much smaller.
const maxOldAlertFileBytes = 64 << 20

// LoadDownStateOfVersion1 returns the start of each outage from the alert file of DINIS
// 1.x (data/dinis.alerts.json): the start times of the active alerts. It returns nothing
// if there is no such file. It only reads the file: the operator can go back to DINIS 1.x.
func (s *Store) LoadDownStateOfVersion1() (map[string]time.Time, error) {
	path := strings.TrimSuffix(s.filePath, filepath.Ext(s.filePath)) + ".alerts.json"
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read %s: %w", path, err)
	}
	// Not a directory and not a pipe, which would block the start
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if info.Size() > maxOldAlertFileBytes {
		return nil, fmt.Errorf("%s is too large: %d bytes, the maximum is %d", path, info.Size(), maxOldAlertFileBytes)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read %s: %w", path, err)
	}
	var old struct {
		Active []struct {
			IP        string    `json:"ip"`
			StartedAt time.Time `json:"startedAt"`
		} `json:"active"`
	}
	if err := json.Unmarshal(raw, &old); err != nil {
		return nil, fmt.Errorf("failed to parse %s: %w", path, err)
	}
	down := make(map[string]time.Time, len(old.Active))
	for _, a := range old.Active {
		if a.IP != "" && !a.StartedAt.IsZero() {
			down[a.IP] = a.StartedAt
		}
	}
	return down, nil
}

// GetCIDRs returns all configured CIDRs.
func (s *Store) GetCIDRs() []CIDRConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	res := make([]CIDRConfig, len(s.data.CIDRs))
	copy(res, s.data.CIDRs)
	return res
}

// AddOrUpdateCIDR adds or updates a CIDR block. If DINIS cannot save the change, the store
// does not change.
func (s *Store) AddOrUpdateCIDR(c CIDRConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if c.IntervalSec < 0 {
		c.IntervalSec = 0
	} else if c.IntervalSec > 0 && c.IntervalSec < 0.5 {
		c.IntervalSec = 0.5
	} else if c.IntervalSec > 3600 {
		c.IntervalSec = 3600
	}

	return s.changeUnsafe(func(d *StoreData) error {
		for i, existing := range d.CIDRs {
			if existing.CIDR == c.CIDR {
				if !existing.CreatedAt.IsZero() {
					c.CreatedAt = existing.CreatedAt
				}
				d.CIDRs[i] = c
				return nil
			}
		}
		if c.CreatedAt.IsZero() {
			c.CreatedAt = time.Now()
		}
		d.CIDRs = append(d.CIDRs, c)
		return nil
	})
}

// DeleteCIDR deletes a CIDR configuration. It returns ErrNotFound if the CIDR is not there.
// If DINIS cannot save the change, the store does not change.
func (s *Store) DeleteCIDR(cidr string) error {
	return s.DeleteCIDRAndHosts(cidr, nil)
}

// DeleteCIDRAndHosts deletes a CIDR configuration and the enrolled hosts in removeHosts,
// and saves once. The target of a single-IP CIDR is a static host: the two go together, or
// not at all. It returns ErrNotFound if the CIDR is not there. If DINIS cannot save the
// change, the store does not change.
func (s *Store) DeleteCIDRAndHosts(cidr string, removeHosts []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.changeUnsafe(func(d *StoreData) error {
		newList := make([]CIDRConfig, 0, len(d.CIDRs))
		for _, c := range d.CIDRs {
			if c.CIDR != cidr {
				newList = append(newList, c)
			}
		}
		if len(newList) == len(d.CIDRs) {
			return ErrNotFound
		}
		d.CIDRs = newList
		for _, ip := range removeHosts {
			delete(d.DiscoveredHosts, ip)
		}
		return nil
	})
}

// GetExclusions returns all exclusions.
func (s *Store) GetExclusions() []ExclusionConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	res := make([]ExclusionConfig, len(s.data.Exclusions))
	copy(res, s.data.Exclusions)
	return res
}

// AddOrUpdateExclusion adds or updates an exclusion rule. If DINIS cannot save the change,
// the store does not change.
func (s *Store) AddOrUpdateExclusion(e ExclusionConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.changeUnsafe(func(d *StoreData) error {
		for i, existing := range d.Exclusions {
			if existing.Rule == e.Rule {
				if !existing.CreatedAt.IsZero() {
					e.CreatedAt = existing.CreatedAt
				}
				d.Exclusions[i] = e
				return nil
			}
		}
		if e.CreatedAt.IsZero() {
			e.CreatedAt = time.Now()
		}
		d.Exclusions = append(d.Exclusions, e)
		return nil
	})
}

// DeleteExclusion deletes an exclusion rule. It returns ErrNotFound if no rule matches. If
// DINIS cannot save the change, the store does not change.
func (s *Store) DeleteExclusion(rule string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.changeUnsafe(func(d *StoreData) error {
		newList := make([]ExclusionConfig, 0, len(d.Exclusions))
		for _, e := range d.Exclusions {
			if e.Rule != rule {
				newList = append(newList, e)
			}
		}
		if len(newList) == len(d.Exclusions) {
			return ErrNotFound
		}
		d.Exclusions = newList
		return nil
	})
}

// GetDiscoveredHosts returns all discovered and static hosts.
func (s *Store) GetDiscoveredHosts() map[string]DiscoveredHost {
	s.mu.RLock()
	defer s.mu.RUnlock()
	res := make(map[string]DiscoveredHost, len(s.data.DiscoveredHosts))
	for ip, h := range s.data.DiscoveredHosts {
		res[ip] = h
	}
	return res
}

// GetDiscoveredHost returns the discovered host entry for an IP.
func (s *Store) GetDiscoveredHost(ip string) (DiscoveredHost, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	h, ok := s.data.DiscoveredHosts[ip]
	return h, ok
}

// AddOrUpdateDiscoveredHost saves or updates one enrolled host. A request of an operator
// uses it (a host that the operator makes a static target). If DINIS cannot save the
// change, the store does not change.
func (s *Store) AddOrUpdateDiscoveredHost(h DiscoveredHost) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.changeUnsafe(func(d *StoreData) error {
		d.mergeDiscoveredHost(h)
		return nil
	})
}

// AddOrUpdateDiscoveredHostsBatch saves or updates multiple discovered host
// entries in a single atomic write. This avoids N separate JSON serializations
// and disk writes when processing large discovery sweeps.
//
// These hosts are state that DINIS found, not a change of an operator: no request gets the
// error. If the save fails, the hosts stay in memory, DINIS monitors them, and the next
// save that works writes them. The same is true for UpdateLastReplies and for
// PruneDiscoveredHostsFunc.
func (s *Store) AddOrUpdateDiscoveredHostsBatch(hosts []DiscoveredHost) error {
	if len(hosts) == 0 {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for _, h := range hosts {
		s.data.mergeDiscoveredHost(h)
	}
	return s.saveUnsafe()
}

// mergeDiscoveredHost applies the merge logic for a single discovered host. It does not
// write to disk.
func (d *StoreData) mergeDiscoveredHost(h DiscoveredHost) {
	if d.DiscoveredHosts == nil {
		d.DiscoveredHosts = make(map[string]DiscoveredHost)
	}

	if existing, exists := d.DiscoveredHosts[h.IP]; exists {
		h.DiscoveredAt = existing.DiscoveredAt
		if !h.IsStatic && existing.IsStatic {
			h.IsStatic = true
		}
		if existing.LastReply != nil && (h.LastReply == nil || h.LastReply.Before(*existing.LastReply)) {
			h.LastReply = existing.LastReply
		}
	} else if h.DiscoveredAt.IsZero() {
		h.DiscoveredAt = time.Now()
	}
	h.LastDiscovered = time.Now()

	d.DiscoveredHosts[h.IP] = h
}

// UpdateLastReplies sets the last reply time of enrolled hosts where the given time is newer,
// and saves once. It returns the number of changed hosts. If the save fails, the times stay
// in memory (see AddOrUpdateDiscoveredHostsBatch).
func (s *Store) UpdateLastReplies(replies map[string]time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	changed := 0
	for ip, t := range replies {
		h, ok := s.data.DiscoveredHosts[ip]
		if !ok || (h.LastReply != nil && !t.After(*h.LastReply)) {
			continue
		}
		t := t
		h.LastReply = &t
		s.data.DiscoveredHosts[ip] = h
		changed++
	}
	if changed == 0 {
		return 0, nil
	}
	return changed, s.saveUnsafe()
}

// RemoveDiscoveredHost removes an IP from the discovered/monitored set. A request of an
// operator uses it. It returns ErrNotFound if the IP is not in the set. If DINIS cannot save
// the change, the store does not change.
func (s *Store) RemoveDiscoveredHost(ip string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.changeUnsafe(func(d *StoreData) error {
		if _, ok := d.DiscoveredHosts[ip]; !ok {
			return ErrNotFound
		}
		delete(d.DiscoveredHosts, ip)
		return nil
	})
}

// PruneDiscoveredHosts removes discovered hosts that no longer belong to any configured enabled CIDR.
// Static hosts (IsStatic == true) are preserved.
func (s *Store) PruneDiscoveredHosts(validCIDRs map[string]bool) error {
	return s.PruneDiscoveredHostsFunc(func(h DiscoveredHost) bool {
		return h.IsStatic || validCIDRs[h.CIDR]
	})
}

// PruneDiscoveredHostsFunc removes discovered hosts for which keep returns false. A rebuild
// of the target list uses it. If the save fails, the hosts stay removed in memory (see
// AddOrUpdateDiscoveredHostsBatch).
func (s *Store) PruneDiscoveredHostsFunc(keep func(DiscoveredHost) bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.data.DiscoveredHosts == nil {
		return nil
	}

	changed := false
	for ip, h := range s.data.DiscoveredHosts {
		if !keep(h) {
			delete(s.data.DiscoveredHosts, ip)
			changed = true
		}
	}

	if changed {
		return s.saveUnsafe()
	}
	return nil
}

// RemoveTargets removes the CIDRs and the enrolled hosts for which remove returns true, and
// saves once. It returns the removed CIDRs, and the removed hosts sorted. The start uses it
// for targets that DINIS cannot monitor. If the save fails, they stay removed in memory (see
// AddOrUpdateDiscoveredHostsBatch).
func (s *Store) RemoveTargets(remove func(target string) bool) ([]CIDRConfig, []string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var removedCIDRs []CIDRConfig
	var removedHosts []string
	cidrs := make([]CIDRConfig, 0, len(s.data.CIDRs))
	for _, c := range s.data.CIDRs {
		if remove(c.CIDR) {
			removedCIDRs = append(removedCIDRs, c)
		} else {
			cidrs = append(cidrs, c)
		}
	}
	for ip := range s.data.DiscoveredHosts {
		if remove(ip) {
			removedHosts = append(removedHosts, ip)
			delete(s.data.DiscoveredHosts, ip)
		}
	}
	if len(removedCIDRs)+len(removedHosts) == 0 {
		return nil, nil, nil
	}
	s.data.CIDRs = cidrs
	sort.Strings(removedHosts)
	return removedCIDRs, removedHosts, s.saveUnsafe()
}

// GetHostMeta returns metadata for an IP.
func (s *Store) GetHostMeta(ip string) (HostMeta, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	meta, ok := s.data.HostMeta[ip]
	return meta, ok
}

// GetAllHostMeta returns a snapshot copy of all host metadata.
func (s *Store) GetAllHostMeta() map[string]HostMeta {
	s.mu.RLock()
	defer s.mu.RUnlock()
	res := make(map[string]HostMeta, len(s.data.HostMeta))
	for ip, m := range s.data.HostMeta {
		res[ip] = m
	}
	return res
}

// SetHostMeta sets alias or notes for an IP. If DINIS cannot save the change, the store does
// not change.
func (s *Store) SetHostMeta(meta HostMeta) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	meta.UpdatedAt = time.Now()
	return s.changeUnsafe(func(d *StoreData) error {
		d.HostMeta[meta.IP] = meta
		return nil
	})
}

// SetHostMetaBatch sets the alias and notes of several hosts and saves once. If DINIS cannot
// save the change, the store does not change.
func (s *Store) SetHostMetaBatch(metas []HostMeta) error {
	if len(metas) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	return s.changeUnsafe(func(d *StoreData) error {
		for _, m := range metas {
			m.UpdatedAt = now
			d.HostMeta[m.IP] = m
		}
		return nil
	})
}

// ConfigReplacement is a complete configuration for ReplaceConfig.
type ConfigReplacement struct {
	CIDRs      []CIDRConfig
	Exclusions []ExclusionConfig
	Settings   AppSettings
	// RemoveHosts are enrolled hosts to delete with the configuration change (the static
	// entries of single-IP CIDRs that the new configuration no longer has).
	RemoveHosts []string
}

// ReplaceConfig replaces the CIDRs, the exclusions and the settings, and saves once. If
// DINIS cannot save the change, the store does not change.
func (s *Store) ReplaceConfig(c ConfigReplacement) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.changeUnsafe(func(d *StoreData) error {
		d.CIDRs = append(make([]CIDRConfig, 0, len(c.CIDRs)), c.CIDRs...)
		d.Exclusions = append(make([]ExclusionConfig, 0, len(c.Exclusions)), c.Exclusions...)
		d.Settings = c.Settings
		for _, ip := range c.RemoveHosts {
			delete(d.DiscoveredHosts, ip)
		}
		return nil
	})
}

// GetSettings returns application settings.
func (s *Store) GetSettings() AppSettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.Settings
}

// UpdateSettings updates application settings. If DINIS cannot save the change, the store
// does not change.
func (s *Store) UpdateSettings(cfg AppSettings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.changeUnsafe(func(d *StoreData) error {
		d.Settings = cfg
		return nil
	})
}

// OverrideSettings sets the settings that the start of DINIS gives: the saved settings in
// their ranges, or the settings with the limit of the flag -max-metric-hosts. The start is
// not a request that gets an answer: DINIS runs with these settings. So if the save fails,
// the settings stay in memory, and the next save that works writes them. The caller logs
// the error.
func (s *Store) OverrideSettings(cfg AppSettings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Settings = cfg
	return s.saveUnsafe()
}
