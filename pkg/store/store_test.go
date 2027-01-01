package store

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStore(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "dinis-store-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	dbPath := filepath.Join(tmpDir, "data.json")
	s, err := NewStore(dbPath)
	if err != nil {
		t.Fatalf("failed to create store: %v", err)
	}

	// 1. Verify default CIDRs
	cidrs := s.GetCIDRs()
	if len(cidrs) == 0 {
		t.Fatalf("expected default CIDRs, got none")
	}

	// 2. Add custom CIDR
	err = s.AddOrUpdateCIDR(CIDRConfig{
		CIDR:        "10.0.0.0/24",
		Description: "Office LAN",
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("failed to add CIDR: %v", err)
	}

	// 3. Add exclusion
	err = s.AddOrUpdateExclusion(ExclusionConfig{
		Rule:    "10.0.0.1",
		Reason:  "Default Gateway",
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("failed to add exclusion: %v", err)
	}

	// 4. Reload from disk to verify persistence
	_ = s.Close()
	s2, err := NewStore(dbPath)
	if err != nil {
		t.Fatalf("failed to reload store: %v", err)
	}
	defer s2.Close()

	var foundCIDR, foundExcl bool
	for _, c := range s2.GetCIDRs() {
		if c.CIDR == "10.0.0.0/24" {
			foundCIDR = true
		}
	}
	for _, e := range s2.GetExclusions() {
		if e.Rule == "10.0.0.1" {
			foundExcl = true
		}
	}

	if !foundCIDR || !foundExcl {
		t.Fatalf("reloaded store missing data: cidr=%v, excl=%v", foundCIDR, foundExcl)
	}
}

func TestPruneDiscoveredHostsPreservesStatic(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "dinis-store-prune-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	dbPath := filepath.Join(tmpDir, "data.json")
	s, err := NewStore(dbPath)
	if err != nil {
		t.Fatalf("failed to create store: %v", err)
	}

	// Add dynamic host in 192.168.1.0/24
	_ = s.AddOrUpdateDiscoveredHost(DiscoveredHost{
		IP:       "192.168.1.50",
		CIDR:     "192.168.1.0/24",
		IsStatic: false,
	})

	// Add dynamic host in old CIDR 172.16.0.0/24
	_ = s.AddOrUpdateDiscoveredHost(DiscoveredHost{
		IP:       "172.16.0.20",
		CIDR:     "172.16.0.0/24",
		IsStatic: false,
	})

	// Add static host promoted with CIDR "Static" or standalone IP
	_ = s.AddOrUpdateDiscoveredHost(DiscoveredHost{
		IP:       "8.8.8.8",
		CIDR:     "Static",
		IsStatic: true,
	})

	// Add static host with /32 CIDR
	_ = s.AddOrUpdateDiscoveredHost(DiscoveredHost{
		IP:       "1.1.1.1",
		CIDR:     "1.1.1.1/32",
		IsStatic: true,
	})

	// Valid CIDRs now only includes 192.168.1.0/24
	validCIDRs := map[string]bool{
		"192.168.1.0/24": true,
	}

	if err := s.PruneDiscoveredHosts(validCIDRs); err != nil {
		t.Fatalf("failed to prune discovered hosts: %v", err)
	}

	hosts := s.GetDiscoveredHosts()

	// 192.168.1.50 (valid CIDR, dynamic) should remain
	if _, ok := hosts["192.168.1.50"]; !ok {
		t.Errorf("expected 192.168.1.50 to remain")
	}

	// 172.16.0.20 (invalid CIDR, dynamic) should be pruned
	if _, ok := hosts["172.16.0.20"]; ok {
		t.Errorf("expected 172.16.0.20 to be pruned")
	}

	// 8.8.8.8 (Static, not in validCIDRs) MUST NOT be pruned
	if _, ok := hosts["8.8.8.8"]; !ok {
		t.Errorf("expected static host 8.8.8.8 (CIDR: Static) to be preserved")
	}

	// 1.1.1.1 (Static, not in validCIDRs) MUST NOT be pruned
	if _, ok := hosts["1.1.1.1"]; !ok {
		t.Errorf("expected static host 1.1.1.1 to be preserved")
	}
}

func TestStoreNullJSONDeserialization(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "dinis_null_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	dataPath := filepath.Join(tmpDir, "null_dinis.json")
	nullJSON := `{
		"cidrs": null,
		"exclusions": null,
		"hostMeta": null,
		"discoveredHosts": null,
		"settings": {
			"intervalSec": 60,
			"timeoutMs": 1000
		}
	}`

	if err := os.WriteFile(dataPath, []byte(nullJSON), 0644); err != nil {
		t.Fatalf("failed to write null json: %v", err)
	}

	st, err := NewStore(dataPath)
	if err != nil {
		t.Fatalf("failed to initialize store from null json: %v", err)
	}

	cidrs := st.GetCIDRs()
	if cidrs == nil {
		t.Errorf("expected non-nil CIDRs slice, got nil")
	}
	if len(cidrs) != 0 {
		t.Errorf("expected empty CIDRs slice, got len %d", len(cidrs))
	}

	exclusions := st.GetExclusions()
	if exclusions == nil {
		t.Errorf("expected non-nil Exclusions slice, got nil")
	}
	if len(exclusions) != 0 {
		t.Errorf("expected empty Exclusions slice, got len %d", len(exclusions))
	}

	hosts := st.GetDiscoveredHosts()
	if hosts == nil {
		t.Errorf("expected non-nil DiscoveredHosts map, got nil")
	}

	_, ok := st.GetHostMeta("192.168.1.1")
	if ok {
		t.Errorf("expected ok == false for non-existent HostMeta")
	}
}

func TestSaveUnsafeTmpFileCleanupOnRenameError(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "dinis_rename_fail_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	dbPath := filepath.Join(tmpDir, "data.json")
	s, err := NewStore(dbPath)
	if err != nil {
		t.Fatalf("failed to create store: %v", err)
	}

	// Remove original file and create a non-empty directory with the same name,
	// causing os.Rename(tmpFile, dbPath) to fail.
	_ = os.Remove(dbPath)
	if err := os.Mkdir(dbPath, 0755); err != nil {
		t.Fatalf("failed to create directory in place of file: %v", err)
	}
	// Add a dummy file inside dbPath so it's a non-empty directory (ensures EISDIR / ENOTEMPTY on rename)
	_ = os.WriteFile(filepath.Join(dbPath, "dummy"), []byte("data"), 0644)

	// Attempt saveUnsafe, which will fail during Rename
	err = s.saveUnsafe()
	if err == nil {
		t.Fatalf("expected saveUnsafe to fail when renaming file onto a non-empty directory")
	}

	// Verify that the .tmp file was deleted and not left orphaned
	tmpFile := dbPath + ".tmp"
	if _, statErr := os.Stat(tmpFile); !os.IsNotExist(statErr) {
		t.Errorf("expected tmp file %s to be cleaned up, but it still exists (statErr=%v)", tmpFile, statErr)
	}
}

func TestDisabledCIDRDoesNotPruneDiscoveredHosts(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "dinis_disabled_cidr_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	dbPath := filepath.Join(tmpDir, "data.json")
	s, err := NewStore(dbPath)
	if err != nil {
		t.Fatalf("failed to create store: %v", err)
	}

	// Add CIDR 192.168.10.0/24 (disabled)
	_ = s.AddOrUpdateCIDR(CIDRConfig{
		CIDR:    "192.168.10.0/24",
		Enabled: false,
	})

	// Add discovered host under this CIDR
	_ = s.AddOrUpdateDiscoveredHost(DiscoveredHost{
		IP:       "192.168.10.5",
		CIDR:     "192.168.10.0/24",
		IsStatic: false,
	})

	// When allConfiguredCIDRs includes the disabled CIDR, PruneDiscoveredHosts MUST NOT delete the host
	allConfiguredCIDRs := map[string]bool{
		"192.168.10.0/24": true,
	}

	if err := s.PruneDiscoveredHosts(allConfiguredCIDRs); err != nil {
		t.Fatalf("prune failed: %v", err)
	}

	hosts := s.GetDiscoveredHosts()
	if _, exists := hosts["192.168.10.5"]; !exists {
		t.Errorf("expected discovered host in disabled CIDR to be preserved on disk")
	}

	// Now simulate deleting the CIDR from configuration (allConfiguredCIDRs empty)
	if err := s.PruneDiscoveredHosts(map[string]bool{}); err != nil {
		t.Fatalf("prune after delete failed: %v", err)
	}

	hostsAfterDelete := s.GetDiscoveredHosts()
	if _, exists := hostsAfterDelete["192.168.10.5"]; exists {
		t.Errorf("expected discovered host to be pruned after CIDR was deleted")
	}
}

func TestStoreFileLock(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "dinis_file_lock_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	dbPath := filepath.Join(tmpDir, "data.json")
	s1, err := NewStore(dbPath)
	if err != nil {
		t.Fatalf("failed to create initial store: %v", err)
	}
	defer s1.Close()

	// Attempting to open a second store on the same file path while s1 is open MUST fail
	s2, err := NewStore(dbPath)
	if err == nil {
		s2.Close()
		t.Fatalf("expected NewStore to fail due to file lock, but succeeded")
	}
	if !strings.Contains(err.Error(), "database is locked") {
		t.Errorf("expected 'database is locked' error, got: %v", err)
	}

	// Close s1; now a new store MUST succeed
	if err := s1.Close(); err != nil {
		t.Fatalf("failed to close s1: %v", err)
	}

	s3, err := NewStore(dbPath)
	if err != nil {
		t.Fatalf("expected NewStore to succeed after s1 was closed, got: %v", err)
	}
	_ = s3.Close()
}

func TestCIDRIntervalSec(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "dinis-store-interval-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	dbPath := filepath.Join(tmpDir, "data.json")
	s, err := NewStore(dbPath)
	if err != nil {
		t.Fatalf("failed to create store: %v", err)
	}

	// 1. Add CIDR with custom interval
	err = s.AddOrUpdateCIDR(CIDRConfig{
		CIDR:        "10.50.0.0/24",
		Description: "Fast Poll Subnet",
		Enabled:     true,
		IntervalSec: 2.5,
	})
	if err != nil {
		t.Fatalf("failed to add CIDR: %v", err)
	}

	// 2. Add CIDR with clamped interval (> 3600 -> 3600)
	err = s.AddOrUpdateCIDR(CIDRConfig{
		CIDR:        "10.60.0.0/24",
		Description: "Slow Poll Subnet",
		Enabled:     true,
		IntervalSec: 99999,
	})
	if err != nil {
		t.Fatalf("failed to add CIDR: %v", err)
	}

	_ = s.Close()

	// 3. Reload and verify
	s2, err := NewStore(dbPath)
	if err != nil {
		t.Fatalf("failed to reload store: %v", err)
	}
	defer s2.Close()

	for _, c := range s2.GetCIDRs() {
		if c.CIDR == "10.50.0.0/24" {
			if c.IntervalSec != 2.5 {
				t.Errorf("expected IntervalSec=2.5, got %f", c.IntervalSec)
			}
		}
		if c.CIDR == "10.60.0.0/24" {
			if c.IntervalSec != 3600 {
				t.Errorf("expected IntervalSec=3600, got %f", c.IntervalSec)
			}
		}
	}
}

func TestStoreSettingsPartialDefaults(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "dinis-store-settings-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	dbPath := filepath.Join(tmpDir, "data.json")
	s, err := NewStore(dbPath)
	if err != nil {
		t.Fatalf("failed to create store: %v", err)
	}

	customSettings := AppSettings{
		DiscoveryIntervalMin: 120,
		IntervalSec:          15.0,
		TimeoutMs:            2500,
		FailThreshold:        5,
		Concurrency:          350,
		MaxMetricHosts:       25000,
		AutoDiscovery:        false,
	}
	if err := s.UpdateSettings(customSettings); err != nil {
		t.Fatalf("failed to update settings: %v", err)
	}
	_ = s.Close()

	// Manually corrupt only IntervalSec to 0 in the JSON file
	raw, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("failed to read store file: %v", err)
	}
	corrupted := strings.Replace(string(raw), `"intervalSec":15`, `"intervalSec":0`, 1)
	if err := os.WriteFile(dbPath, []byte(corrupted), 0644); err != nil {
		t.Fatalf("failed to write corrupted store file: %v", err)
	}

	// Reload store and verify custom settings are preserved, while IntervalSec reset to default
	s2, err := NewStore(dbPath)
	if err != nil {
		t.Fatalf("failed to reload store: %v", err)
	}
	defer s2.Close()

	loaded := s2.GetSettings()
	if loaded.IntervalSec != 60.0 {
		t.Errorf("expected default IntervalSec 60.0, got %f", loaded.IntervalSec)
	}
	if loaded.TimeoutMs != 2500 {
		t.Errorf("expected TimeoutMs 2500 to be preserved, got %d", loaded.TimeoutMs)
	}
	if loaded.FailThreshold != 5 {
		t.Errorf("expected FailThreshold 5 to be preserved, got %d", loaded.FailThreshold)
	}
	if loaded.Concurrency != 350 {
		t.Errorf("expected Concurrency 350 to be preserved, got %d", loaded.Concurrency)
	}
	if loaded.MaxMetricHosts != 25000 {
		t.Errorf("expected MaxMetricHosts 25000 to be preserved, got %d", loaded.MaxMetricHosts)
	}
	if loaded.AutoDiscovery != false {
		t.Errorf("expected AutoDiscovery false to be preserved, got %v", loaded.AutoDiscovery)
	}
}

func TestLoadOlderFileGetsDefaultsForNewSettings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "dinis.json")
	old := `{"cidrs":[],"exclusions":[],"hostMeta":{},"discoveredHosts":{},` +
		`"settings":{"discoveryIntervalMin":60,"intervalSec":30,"timeoutMs":800,"failThreshold":3,"concurrency":50,"maxMetricHosts":2000,"autoDiscovery":false}}`
	if err := os.WriteFile(path, []byte(old), 0644); err != nil {
		t.Fatal(err)
	}

	st, err := NewStore(path)
	if err != nil {
		t.Fatalf("failed to load store: %v", err)
	}
	defer st.Close()

	s := st.GetSettings()
	if s.DownProbeIntervalSec != 0 {
		t.Errorf("expected missing downProbeIntervalSec to default to 0, got %d", s.DownProbeIntervalSec)
	}
	if s.IntervalSec != 30 || s.AutoDiscovery || s.MaxMetricHosts != 2000 {
		t.Errorf("expected stored settings to be kept, got %+v", s)
	}

	// A value set after the migration is saved with the new version and is not migrated again
	s.DownProbeIntervalSec = 300
	if err := st.UpdateSettings(s); err != nil {
		t.Fatal(err)
	}
	st.Close()
	st2, err := NewStore(path)
	if err != nil {
		t.Fatalf("failed to reload store: %v", err)
	}
	defer st2.Close()
	if got := st2.GetSettings().DownProbeIntervalSec; got != 300 {
		t.Errorf("expected an explicit 300 to be kept, got %d", got)
	}
}

func TestAlertStateFile(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(filepath.Join(dir, "dinis.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if want := filepath.Join(dir, "dinis.alerts.json"); st.AlertStatePath() != want {
		t.Errorf("expected alert state path %s, got %s", want, st.AlertStatePath())
	}

	var v map[string]int
	if ok, err := st.LoadAlertState(&v); err != nil || ok {
		t.Fatalf("expected no saved state yet, got ok=%v err=%v", ok, err)
	}
	if err := st.SaveAlertState(map[string]int{"active": 2}); err != nil {
		t.Fatalf("save failed: %v", err)
	}
	if ok, err := st.LoadAlertState(&v); err != nil || !ok || v["active"] != 2 {
		t.Fatalf("expected saved state back, got ok=%v err=%v v=%v", ok, err, v)
	}
}

func TestDownStateFile(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(filepath.Join(dir, "dinis.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if want := filepath.Join(dir, "dinis.state.json"); st.DownStatePath() != want {
		t.Errorf("expected state path %s, got %s", want, st.DownStatePath())
	}
	if down, found, err := st.LoadDownState(); err != nil || found || len(down) != 0 {
		t.Fatalf("no state file: got %v found=%v err=%v", down, found, err)
	}
	since := time.Date(2026, 12, 30, 8, 15, 0, 123456789, time.UTC)
	if err := st.SaveDownState(map[string]time.Time{"192.0.2.5": since}); err != nil {
		t.Fatalf("save failed: %v", err)
	}
	raw, err := os.ReadFile(st.DownStatePath())
	if want := `{"downSince":{"192.0.2.5":"2026-12-30T08:15:00.123456789Z"}}`; err != nil || string(raw) != want {
		t.Errorf("state file %s (%v), expected %s", raw, err, want)
	}
	down, found, err := st.LoadDownState()
	if err != nil || !found || len(down) != 1 || !down["192.0.2.5"].Equal(since) {
		t.Fatalf("expected the saved state, got %v found=%v err=%v", down, found, err)
	}

	// A file that DINIS cannot read is found, so DINIS does not read the alert file of 1.x
	if err := os.WriteFile(st.DownStatePath(), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if down, found, err := st.LoadDownState(); err == nil || !found || len(down) != 0 {
		t.Fatalf("broken state file: got %v found=%v err=%v", down, found, err)
	}
}

func TestLoadDownStateOfVersion1(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(filepath.Join(dir, "dinis.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if down, err := st.LoadDownStateOfVersion1(); err != nil || len(down) != 0 {
		t.Fatalf("no alert file: got %v, %v", down, err)
	}

	path := filepath.Join(dir, "dinis.alerts.json")
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Only the active alerts. An entry with no address or no start gives nothing.
	write(`{"active": [{"ip": "192.0.2.5", "startedAt": "2026-12-30T08:15:00Z"},
		{"ip": "", "startedAt": "2026-12-30T08:15:00Z"}, {"ip": "192.0.2.6"}],
		"history": [{"ip": "192.0.2.7", "startedAt": "2026-12-30T08:15:00Z"}]}`)
	down, err := st.LoadDownStateOfVersion1()
	if err != nil || len(down) != 1 || !down["192.0.2.5"].Equal(time.Date(2026, 12, 30, 8, 15, 0, 0, time.UTC)) {
		t.Errorf("got %v, %v", down, err)
	}

	// The limit of the size: a sparse file, so the test writes nothing
	write(`{"active": []}`)
	if err := os.Truncate(path, maxOldAlertFileBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LoadDownStateOfVersion1(); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("a file over the limit: %v", err)
	}

	// A named pipe with no writer must not block
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LoadDownStateOfVersion1(); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("a named pipe: %v", err)
	}
}

func TestLastReplyPersistsAndMergeKeepsNewest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dinis.json")
	st, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.AddOrUpdateDiscoveredHost(DiscoveredHost{IP: "10.0.0.1", CIDR: "10.0.0.0/24"})
	t1 := time.Now().Add(-time.Hour).Truncate(time.Second)
	n, err := st.UpdateLastReplies(map[string]time.Time{"10.0.0.1": t1, "10.9.9.9": t1})
	if err != nil || n != 1 {
		t.Fatalf("expected 1 changed host (unknown IPs are ignored), got %d %v", n, err)
	}
	if n, _ := st.UpdateLastReplies(map[string]time.Time{"10.0.0.1": t1.Add(-time.Minute)}); n != 0 {
		t.Fatal("an older time must not replace a newer one")
	}
	// A discovery sweep writes the host again: the saved last reply stays
	_ = st.AddOrUpdateDiscoveredHostsBatch([]DiscoveredHost{{IP: "10.0.0.1", CIDR: "10.0.0.0/24"}})
	_ = st.Close()

	st2, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	h, _ := st2.GetDiscoveredHost("10.0.0.1")
	if h.LastReply == nil || !h.LastReply.Equal(t1) {
		t.Fatalf("expected the last reply %v after a restart, got %v", t1, h.LastReply)
	}
}

func TestReplaceConfigAndMetaBatch(t *testing.T) {
	st, err := NewStore(filepath.Join(t.TempDir(), "dinis.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.AddOrUpdateDiscoveredHost(DiscoveredHost{IP: "8.8.8.8", CIDR: "8.8.8.8/32", IsStatic: true})
	settings := DefaultSettings()
	settings.IntervalSec = 30
	err = st.ReplaceConfig(ConfigReplacement{
		CIDRs:       []CIDRConfig{{CIDR: "10.1.0.0/24", Enabled: true}},
		Exclusions:  []ExclusionConfig{{Rule: "10.1.0.1", Enabled: true}},
		Settings:    settings,
		RemoveHosts: []string{"8.8.8.8"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if c := st.GetCIDRs(); len(c) != 1 || c[0].CIDR != "10.1.0.0/24" {
		t.Fatalf("unexpected CIDRs %+v", c)
	}
	if e := st.GetExclusions(); len(e) != 1 || st.GetSettings().IntervalSec != 30 {
		t.Fatalf("unexpected exclusions %+v or settings", e)
	}
	if _, ok := st.GetDiscoveredHost("8.8.8.8"); ok {
		t.Fatal("expected the static host of the removed CIDR to be deleted")
	}
	if err := st.SetHostMetaBatch([]HostMeta{{IP: "10.1.0.5", Alias: "a"}, {IP: "10.1.0.6", Notes: "n"}}); err != nil {
		t.Fatal(err)
	}
	if m := st.GetAllHostMeta(); m["10.1.0.5"].Alias != "a" || m["10.1.0.6"].Notes != "n" || m["10.1.0.5"].UpdatedAt.IsZero() {
		t.Fatalf("unexpected metadata %+v", m)
	}
}

func TestLoadOlderFileTurnsOffDownProbeBackoff(t *testing.T) {
	cases := []struct {
		name string
		file string
		want int
	}{
		{"old default, no version", `{"settings":{"downProbeIntervalSec":300}}`, 0},
		{"old default, version 1", `{"schemaVersion":1,"settings":{"downProbeIntervalSec":300}}`, 0},
		{"own value", `{"schemaVersion":1,"settings":{"downProbeIntervalSec":600}}`, 600},
		{"current version", `{"schemaVersion":2,"settings":{"downProbeIntervalSec":300}}`, 300},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "dinis.json")
			if err := os.WriteFile(path, []byte(tc.file), 0644); err != nil {
				t.Fatal(err)
			}
			st, err := NewStore(path)
			if err != nil {
				t.Fatalf("failed to load store: %v", err)
			}
			defer st.Close()
			if got := st.GetSettings().DownProbeIntervalSec; got != tc.want {
				t.Fatalf("expected downProbeIntervalSec %d, got %d", tc.want, got)
			}
		})
	}
}

func TestMigrateSettingsOnlyChangesHeldOldDefaults(t *testing.T) {
	all := func(string) bool { return true }
	none := func(string) bool { return false }

	s := AppSettings{Concurrency: 100, DownProbeIntervalSec: 300}
	if got := MigrateSettings(&s, 0, all); strings.Join(got, ",") != "concurrency,downProbeIntervalSec" ||
		s.Concurrency != 1000 || s.DownProbeIntervalSec != 0 {
		t.Fatalf("from version 0: got %v %+v", got, s)
	}
	s = AppSettings{Concurrency: 100, DownProbeIntervalSec: 300}
	if got := MigrateSettings(&s, 1, all); strings.Join(got, ",") != "downProbeIntervalSec" || s.Concurrency != 100 {
		t.Fatalf("from version 1: got %v %+v", got, s)
	}
	s = AppSettings{Concurrency: 100, DownProbeIntervalSec: 300}
	if got := MigrateSettings(&s, SchemaVersion, all); len(got) != 0 || s.DownProbeIntervalSec != 300 {
		t.Fatalf("current version: got %v %+v", got, s)
	}
	s = AppSettings{Concurrency: 100, DownProbeIntervalSec: 300}
	if got := MigrateSettings(&s, 0, none); len(got) != 0 || s.Concurrency != 100 || s.DownProbeIntervalSec != 300 {
		t.Fatalf("settings not held by the source: got %v %+v", got, s)
	}
}

func TestLoadOlderFileMigratesDefaultConcurrency(t *testing.T) {
	cases := []struct {
		name string
		file string
		want int
	}{
		{"old default", `{"settings":{"concurrency":100}}`, 1000},
		{"own value", `{"settings":{"concurrency":50}}`, 50},
		{"current version", `{"schemaVersion":1,"settings":{"concurrency":100}}`, 100},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "dinis.json")
			if err := os.WriteFile(path, []byte(tc.file), 0644); err != nil {
				t.Fatal(err)
			}
			st, err := NewStore(path)
			if err != nil {
				t.Fatalf("failed to load store: %v", err)
			}
			defer st.Close()
			if got := st.GetSettings().Concurrency; got != tc.want {
				t.Fatalf("expected concurrency %d, got %d", tc.want, got)
			}
		})
	}
}

func TestUpdateCIDRAndExclusionPreserveCreatedAt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dinis.json")
	st, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	orig := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := st.AddOrUpdateCIDR(CIDRConfig{CIDR: "10.20.0.0/24", Description: "v1", Enabled: true, CreatedAt: orig}); err != nil {
		t.Fatal(err)
	}
	if err := st.AddOrUpdateCIDR(CIDRConfig{CIDR: "10.20.0.0/24", Description: "v2", Enabled: true, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for _, c := range st.GetCIDRs() {
		if c.CIDR == "10.20.0.0/24" && !c.CreatedAt.Equal(orig) {
			t.Fatalf("expected CIDR CreatedAt %v to be preserved, got %v", orig, c.CreatedAt)
		}
	}

	if err := st.AddOrUpdateExclusion(ExclusionConfig{Rule: "10.20.0.1", Reason: "r1", Enabled: true, CreatedAt: orig}); err != nil {
		t.Fatal(err)
	}
	if err := st.AddOrUpdateExclusion(ExclusionConfig{Rule: "10.20.0.1", Reason: "r2", Enabled: true, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for _, e := range st.GetExclusions() {
		if e.Rule == "10.20.0.1" && !e.CreatedAt.Equal(orig) {
			t.Fatalf("expected exclusion CreatedAt %v to be preserved, got %v", orig, e.CreatedAt)
		}
	}
}
