package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

func (s *Store) saveUnsafe() error {
	// Compact JSON serialization eliminates indentation overhead and cuts disk I/O by ~50%
	raw, err := json.Marshal(s.data)
	if err != nil {
		return fmt.Errorf("failed to encode store data: %w", err)
	}
	return writeFileAtomic(s.filePath, raw)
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

// GetCIDRs returns all configured CIDRs.
func (s *Store) GetCIDRs() []CIDRConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	res := make([]CIDRConfig, len(s.data.CIDRs))
	copy(res, s.data.CIDRs)
	return res
}

// AddOrUpdateCIDR adds or updates a CIDR block.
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

	var found bool
	for i, existing := range s.data.CIDRs {
		if existing.CIDR == c.CIDR {
			if !existing.CreatedAt.IsZero() {
				c.CreatedAt = existing.CreatedAt
			}
			s.data.CIDRs[i] = c
			found = true
			break
		}
	}
	if !found {
		if c.CreatedAt.IsZero() {
			c.CreatedAt = time.Now()
		}
		s.data.CIDRs = append(s.data.CIDRs, c)
	}

	return s.saveUnsafe()
}

// DeleteCIDR deletes a CIDR configuration.
func (s *Store) DeleteCIDR(cidr string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	newList := make([]CIDRConfig, 0, len(s.data.CIDRs))
	for _, c := range s.data.CIDRs {
		if c.CIDR != cidr {
			newList = append(newList, c)
		}
	}
	s.data.CIDRs = newList
	return s.saveUnsafe()
}

// GetExclusions returns all exclusions.
func (s *Store) GetExclusions() []ExclusionConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	res := make([]ExclusionConfig, len(s.data.Exclusions))
	copy(res, s.data.Exclusions)
	return res
}

// AddOrUpdateExclusion adds or updates an exclusion rule.
func (s *Store) AddOrUpdateExclusion(e ExclusionConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	var found bool
	for i, existing := range s.data.Exclusions {
		if existing.Rule == e.Rule {
			if !existing.CreatedAt.IsZero() {
				e.CreatedAt = existing.CreatedAt
			}
			s.data.Exclusions[i] = e
			found = true
			break
		}
	}
	if !found {
		if e.CreatedAt.IsZero() {
			e.CreatedAt = time.Now()
		}
		s.data.Exclusions = append(s.data.Exclusions, e)
	}

	return s.saveUnsafe()
}

// DeleteExclusion deletes an exclusion rule. It returns ErrNotFound if no rule matches.
func (s *Store) DeleteExclusion(rule string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	newList := make([]ExclusionConfig, 0, len(s.data.Exclusions))
	for _, e := range s.data.Exclusions {
		if e.Rule != rule {
			newList = append(newList, e)
		}
	}
	if len(newList) == len(s.data.Exclusions) {
		return ErrNotFound
	}
	s.data.Exclusions = newList
	return s.saveUnsafe()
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

// AddOrUpdateDiscoveredHost saves or updates a discovered host entry.
func (s *Store) AddOrUpdateDiscoveredHost(h DiscoveredHost) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.mergeDiscoveredHostUnsafe(h)
	return s.saveUnsafe()
}

// AddOrUpdateDiscoveredHostsBatch saves or updates multiple discovered host
// entries in a single atomic write. This avoids N separate JSON serializations
// and disk writes when processing large discovery sweeps.
func (s *Store) AddOrUpdateDiscoveredHostsBatch(hosts []DiscoveredHost) error {
	if len(hosts) == 0 {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for _, h := range hosts {
		s.mergeDiscoveredHostUnsafe(h)
	}
	return s.saveUnsafe()
}

// mergeDiscoveredHostUnsafe applies the merge logic for a single discovered
// host without acquiring the lock or writing to disk. Caller must hold s.mu.
func (s *Store) mergeDiscoveredHostUnsafe(h DiscoveredHost) {
	if s.data.DiscoveredHosts == nil {
		s.data.DiscoveredHosts = make(map[string]DiscoveredHost)
	}

	if existing, exists := s.data.DiscoveredHosts[h.IP]; exists {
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

	s.data.DiscoveredHosts[h.IP] = h
}

// UpdateLastReplies sets the last reply time of enrolled hosts where the given time is newer,
// and saves once. It returns the number of changed hosts.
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

// RemoveDiscoveredHost removes an IP from the discovered/monitored set.
func (s *Store) RemoveDiscoveredHost(ip string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.data.DiscoveredHosts != nil {
		delete(s.data.DiscoveredHosts, ip)
	}
	return s.saveUnsafe()
}

// PruneDiscoveredHosts removes discovered hosts that no longer belong to any configured enabled CIDR.
// Static hosts (IsStatic == true) are preserved.
func (s *Store) PruneDiscoveredHosts(validCIDRs map[string]bool) error {
	return s.PruneDiscoveredHostsFunc(func(h DiscoveredHost) bool {
		return h.IsStatic || validCIDRs[h.CIDR]
	})
}

// PruneDiscoveredHostsFunc removes discovered hosts for which keep returns false.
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

// SetHostMeta sets alias or notes for an IP.
func (s *Store) SetHostMeta(meta HostMeta) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	meta.UpdatedAt = time.Now()
	s.data.HostMeta[meta.IP] = meta
	return s.saveUnsafe()
}

// SetHostMetaBatch sets the alias and notes of several hosts and saves once.
func (s *Store) SetHostMetaBatch(metas []HostMeta) error {
	if len(metas) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for _, m := range metas {
		m.UpdatedAt = now
		s.data.HostMeta[m.IP] = m
	}
	return s.saveUnsafe()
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

// ReplaceConfig replaces the CIDRs, the exclusions and the settings, and saves once.
func (s *Store) ReplaceConfig(c ConfigReplacement) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.CIDRs = append(make([]CIDRConfig, 0, len(c.CIDRs)), c.CIDRs...)
	s.data.Exclusions = append(make([]ExclusionConfig, 0, len(c.Exclusions)), c.Exclusions...)
	s.data.Settings = c.Settings
	for _, ip := range c.RemoveHosts {
		delete(s.data.DiscoveredHosts, ip)
	}
	return s.saveUnsafe()
}

// GetSettings returns application settings.
func (s *Store) GetSettings() AppSettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.Settings
}

// UpdateSettings updates application settings.
func (s *Store) UpdateSettings(cfg AppSettings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Settings = cfg
	return s.saveUnsafe()
}
