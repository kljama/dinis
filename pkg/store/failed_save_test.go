package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// failSaves makes each save of the data file fail: the store cannot make its temporary
// file, because a directory has that name. This also works for the user root, for whom a
// directory without write permission is not a limit. The returned function makes saves
// work again.
func failSaves(t *testing.T, dataPath string) func() {
	t.Helper()
	tmp := dataPath + ".tmp"
	if err := os.Mkdir(tmp, 0755); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := os.Remove(tmp); err != nil {
			t.Fatal(err)
		}
	}
}

// contents returns all data that the getters of a store give, as JSON text. The text of two
// stores is equal only if their data is equal. It leaves out the text of the hosts in
// withoutMeta.
func contents(t *testing.T, s *Store, withoutMeta ...string) string {
	t.Helper()
	meta := s.GetAllHostMeta()
	for _, ip := range withoutMeta {
		delete(meta, ip)
	}
	raw, err := json.Marshal(struct {
		CIDRs      []CIDRConfig
		Exclusions []ExclusionConfig
		HostMeta   map[string]HostMeta
		Hosts      map[string]DiscoveredHost
		Settings   AppSettings
	}{s.GetCIDRs(), s.GetExclusions(), meta, s.GetDiscoveredHosts(), s.GetSettings()})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// difference returns the part of each of two texts around the first place where they are
// not equal. The full texts of contents are too long to read in a test failure.
func difference(nameA, a, nameB, b string) string {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	part := func(s string) string {
		from, to := max(i-80, 0), min(i+120, len(s))
		return s[from:to]
	}
	return nameA + ": ..." + part(a) + "...\n" + nameB + ": ..." + part(b) + "..."
}

// newSeededStore returns a store with CIDRs, an exclusion rule, hosts, the text of a host
// and settings that are not the defaults. It also returns the path of the data file.
func newSeededStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "dinis.json")
	s, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	settings := s.GetSettings()
	settings.IntervalSec = 30
	reply := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, err := range []error{
		s.AddOrUpdateCIDR(CIDRConfig{CIDR: "192.0.2.0/24", Description: "lab", Enabled: true}),
		s.AddOrUpdateCIDR(CIDRConfig{CIDR: "192.0.2.7/32", Description: "printer", Enabled: true}),
		s.AddOrUpdateExclusion(ExclusionConfig{Rule: "192.0.2.9", Reason: "test", Enabled: true}),
		s.AddOrUpdateDiscoveredHost(DiscoveredHost{IP: "192.0.2.7", CIDR: "192.0.2.7/32", IsStatic: true}),
		s.AddOrUpdateDiscoveredHost(DiscoveredHost{IP: "192.0.2.20", CIDR: "192.0.2.0/24", LastReply: &reply}),
		s.SetHostMeta(HostMeta{IP: "192.0.2.20", Alias: "switch", Notes: "rack 4"}),
		s.UpdateSettings(settings),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	return s, path
}

// A change of an operator that DINIS cannot save must have no effect. Before, the change
// stayed in memory: the API answered with an error, but DINIS used the change, and the next
// save that worked wrote it to the data file.
func TestChangeThatCannotBeSavedHasNoEffect(t *testing.T) {
	const laterIP = "198.51.100.99"
	newSettings := DefaultSettings()
	newSettings.IntervalSec = 5
	newSettings.AutoDiscovery = false

	for _, tc := range []struct {
		name   string
		change func(s *Store) error
	}{
		{"AddOrUpdateCIDR, new entry", func(s *Store) error {
			return s.AddOrUpdateCIDR(CIDRConfig{CIDR: "198.51.100.0/24", Enabled: true})
		}},
		{"AddOrUpdateCIDR, entry that is there", func(s *Store) error {
			return s.AddOrUpdateCIDR(CIDRConfig{CIDR: "192.0.2.0/24", Description: "changed"})
		}},
		{"DeleteCIDR", func(s *Store) error { return s.DeleteCIDR("192.0.2.0/24") }},
		{"DeleteCIDRAndHosts", func(s *Store) error {
			return s.DeleteCIDRAndHosts("192.0.2.7/32", []string{"192.0.2.7"})
		}},
		{"AddOrUpdateExclusion, new rule", func(s *Store) error {
			return s.AddOrUpdateExclusion(ExclusionConfig{Rule: "192.0.2.30", Enabled: true})
		}},
		{"AddOrUpdateExclusion, rule that is there", func(s *Store) error {
			return s.AddOrUpdateExclusion(ExclusionConfig{Rule: "192.0.2.9", Reason: "changed"})
		}},
		{"DeleteExclusion", func(s *Store) error { return s.DeleteExclusion("192.0.2.9") }},
		{"AddOrUpdateDiscoveredHost, new host", func(s *Store) error {
			return s.AddOrUpdateDiscoveredHost(DiscoveredHost{IP: "192.0.2.40", CIDR: "192.0.2.0/24", IsStatic: true})
		}},
		{"AddOrUpdateDiscoveredHost, host that is there", func(s *Store) error {
			return s.AddOrUpdateDiscoveredHost(DiscoveredHost{IP: "192.0.2.20", CIDR: "192.0.2.0/24", IsStatic: true})
		}},
		{"RemoveDiscoveredHost", func(s *Store) error { return s.RemoveDiscoveredHost("192.0.2.20") }},
		{"SetHostMeta, host without text", func(s *Store) error {
			return s.SetHostMeta(HostMeta{IP: "192.0.2.7", Alias: "printer"})
		}},
		{"SetHostMeta, host that has text", func(s *Store) error {
			return s.SetHostMeta(HostMeta{IP: "192.0.2.20", Alias: "changed"})
		}},
		{"SetHostMetaBatch", func(s *Store) error {
			return s.SetHostMetaBatch([]HostMeta{{IP: "192.0.2.7", Alias: "printer"}, {IP: "192.0.2.20", Alias: "changed"}})
		}},
		{"ReplaceConfig", func(s *Store) error {
			return s.ReplaceConfig(ConfigReplacement{
				CIDRs:       []CIDRConfig{{CIDR: "203.0.113.0/24", Enabled: true}},
				Exclusions:  []ExclusionConfig{},
				Settings:    newSettings,
				RemoveHosts: []string{"192.0.2.7"},
			})
		}},
		{"UpdateSettings", func(s *Store) error { return s.UpdateSettings(newSettings) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, path := newSeededStore(t)
			before := contents(t, s)

			restore := failSaves(t, path)
			if err := tc.change(s); err == nil {
				t.Fatal("expected an error for the change that DINIS cannot save")
			}
			if after := contents(t, s); after != before {
				t.Errorf("the change that DINIS could not save is in memory\n%s", difference("before", before, "after", after))
			}

			// The next save that works must not write the change to the data file
			restore()
			if err := s.SetHostMeta(HostMeta{IP: laterIP, Alias: "later"}); err != nil {
				t.Fatalf("the save after the failure: %v", err)
			}
			_ = s.Close()
			reloaded, err := NewStore(path)
			if err != nil {
				t.Fatal(err)
			}
			defer reloaded.Close()
			if m, ok := reloaded.GetHostMeta(laterIP); !ok || m.Alias != "later" {
				t.Errorf("the data file does not have the change that DINIS saved after the failure: %+v", m)
			}
			if inFile := contents(t, reloaded, laterIP); inFile != before {
				t.Errorf("the data file has the change that DINIS could not save\n%s", difference("before", before, "in file", inFile))
			}
		})
	}
}

// The target of a single-IP CIDR is a static host. DeleteCIDRAndHosts deletes the two, and
// the data file has the result. Each other CIDR and each other host stays.
//
// This test does not show that DeleteCIDRAndHosts saves only one time: a test cannot make
// only a second save fail. The function has one call of changeUnsafe, and the row
// DeleteCIDRAndHosts of TestChangeThatCannotBeSavedHasNoEffect shows that a save that fails
// changes neither the CIDR nor the host. Before, the coordinator used two saves: if the
// second one failed, the CIDR was deleted, its host was still a static target, and the
// request got an error.
func TestDeleteCIDRAndHostsDeletesTheCIDRAndTheHosts(t *testing.T) {
	s, path := newSeededStore(t)
	if err := s.DeleteCIDRAndHosts("192.0.2.7/32", []string{"192.0.2.7"}); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	reloaded, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reloaded.Close()
	for _, c := range reloaded.GetCIDRs() {
		if c.CIDR == "192.0.2.7/32" {
			t.Error("the data file has the CIDR that DINIS deleted")
		}
	}
	hosts := reloaded.GetDiscoveredHosts()
	if _, ok := hosts["192.0.2.7"]; ok {
		t.Error("the data file has the host that DINIS deleted")
	}
	if _, ok := hosts["192.0.2.20"]; !ok {
		t.Error("the data file does not have the other host")
	}
	if n := len(reloaded.GetCIDRs()); n != 4 {
		t.Errorf("expected the 3 default CIDRs and 192.0.2.0/24, got %d CIDRs", n)
	}
}

// A change that stops before the save gives its own error, and DINIS does not try to save:
// with saves that fail, a delete of an entry that is not there returns ErrNotFound and not
// the error of a save.
func TestChangeThatStopsDoesNotSave(t *testing.T) {
	s, path := newSeededStore(t)
	before := contents(t, s)
	restore := failSaves(t, path)
	defer restore()

	for name, err := range map[string]error{
		"DeleteExclusion": s.DeleteExclusion("203.0.113.1"),
		"DeleteCIDR":      s.DeleteCIDR("203.0.113.0/24"),
		// The CIDR is not there, so its host stays
		"DeleteCIDRAndHosts":   s.DeleteCIDRAndHosts("203.0.113.0/24", []string{"192.0.2.7"}),
		"RemoveDiscoveredHost": s.RemoveDiscoveredHost("203.0.113.1"),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: expected ErrNotFound, got %v", name, err)
		}
	}
	if after := contents(t, s); after != before {
		t.Errorf("the change that stopped is in memory\n%s", difference("before", before, "after", after))
	}
}

// Hosts that DINIS finds, the times of their last replies, and hosts that a rebuild of the
// target list removes are not changes of an operator: no request gets an error for them. If
// DINIS cannot save them, it keeps them in memory and continues to monitor with them, and
// the next save that works writes them. The same is true for a setting that a flag of the
// start gives. This test protects that behaviour.
func TestStateThatDINISFoundStaysAfterASaveThatFails(t *testing.T) {
	s, path := newSeededStore(t)
	reply := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

	check := func(where string, st *Store) {
		t.Helper()
		hosts := st.GetDiscoveredHosts()
		if _, ok := hosts["192.0.2.50"]; !ok {
			t.Errorf("%s: the host that DINIS found is not there", where)
		}
		if h := hosts["192.0.2.20"]; h.LastReply == nil || !h.LastReply.Equal(reply) {
			t.Errorf("%s: the time of the last reply is %v, expected %v", where, h.LastReply, reply)
		}
		if _, ok := hosts["192.0.2.7"]; ok {
			t.Errorf("%s: the host that DINIS removed is there", where)
		}
		if _, ok := hosts["192.0.2.21"]; ok {
			t.Errorf("%s: the host that the start removed is there", where)
		}
		for _, c := range st.GetCIDRs() {
			if c.CIDR == "192.0.2.7/32" {
				t.Errorf("%s: the CIDR that the start removed is there", where)
			}
		}
		if n := st.GetSettings().MaxMetricHosts; n != 500 {
			t.Errorf("%s: the limit of the start flag is %d, expected 500", where, n)
		}
	}

	restore := failSaves(t, path)
	if err := s.AddOrUpdateDiscoveredHostsBatch([]DiscoveredHost{{IP: "192.0.2.50", CIDR: "192.0.2.0/24"}, {IP: "192.0.2.21", CIDR: "192.0.2.0/24"}}); err == nil {
		t.Error("AddOrUpdateDiscoveredHostsBatch: expected the error of the save")
	}
	if n, err := s.UpdateLastReplies(map[string]time.Time{"192.0.2.20": reply}); err == nil || n != 1 {
		t.Errorf("UpdateLastReplies: expected 1 changed host and the error of the save, got %d, %v", n, err)
	}
	if err := s.PruneDiscoveredHostsFunc(func(h DiscoveredHost) bool { return h.IP != "192.0.2.7" }); err == nil {
		t.Error("PruneDiscoveredHostsFunc: expected the error of the save")
	}
	// The CIDR and the host that the start removes go together
	cidrs, removedHosts, err := s.RemoveTargets(func(target string) bool { return target == "192.0.2.7/32" || target == "192.0.2.21" })
	if err == nil || len(cidrs) != 1 || cidrs[0].CIDR != "192.0.2.7/32" || cidrs[0].Description != "printer" || !reflect.DeepEqual(removedHosts, []string{"192.0.2.21"}) {
		t.Errorf("RemoveTargets: expected the two targets and the error of the save, got %+v, %v, %v", cidrs, removedHosts, err)
	}
	// The settings of the start stay in memory also if DINIS cannot save them
	flagSettings := s.GetSettings()
	flagSettings.MaxMetricHosts = 500
	if err := s.OverrideSettings(flagSettings); err == nil {
		t.Error("OverrideSettings: expected the error of the save")
	}
	check("in memory, after the saves that failed", s)

	// A change of an operator that fails now has no effect, and it does not remove this
	// state from memory
	if err := s.SetHostMeta(HostMeta{IP: "192.0.2.50", Alias: "not saved"}); err == nil {
		t.Error("SetHostMeta: expected the error of the save")
	}
	if m, ok := s.GetHostMeta("192.0.2.50"); ok {
		t.Errorf("the text that DINIS could not save is in memory: %+v", m)
	}
	check("in memory, after a change of an operator that failed", s)

	restore()
	if err := s.SetHostMeta(HostMeta{IP: "192.0.2.50", Alias: "later"}); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	reloaded, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reloaded.Close()
	check("in the data file, after the next save that worked", reloaded)
	if m, _ := reloaded.GetHostMeta("192.0.2.50"); m.Alias != "later" {
		t.Errorf("in the data file: the alias is %q, expected \"later\"", m.Alias)
	}
}
