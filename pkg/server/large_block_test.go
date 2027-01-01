package server

import (
	"fmt"
	"net/http"
	"testing"

	"dinis/pkg/store"
)

// Only a sweep needs the addresses of a block with more than one host. The other functions
// need the text, the prefix or the number of hosts of a block, and they must not make its
// address list: a /16 has 65,534 addresses, and a file of 16 MiB has thousands of blocks.
// The test counts allocations. Each address of a list needs at least one.
func TestLargeBlocksAreNotExpanded(t *testing.T) {
	const blocks = 8
	// Far below one address list of one /16, and far above what the functions need
	const maxAllocs = 20000

	srv, coord := setupWithoutTargets(t)
	settings := coord.store.GetSettings()
	settings.AutoDiscovery = false // POST /api/cidrs must not start a sweep
	var current, file []store.CIDRConfig
	for i := range blocks {
		current = append(current, store.CIDRConfig{CIDR: fmt.Sprintf("127.%d.0.0/16", i), Enabled: i%2 == 0})
		file = append(file, store.CIDRConfig{CIDR: fmt.Sprintf("127.%d.0.0/16", 100+i), Enabled: i%2 == 0})
	}
	if err := coord.store.ReplaceConfig(store.ConfigReplacement{CIDRs: current, Settings: settings}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		run  func()
	}{
		{"the plan of an import that adds and removes blocks", func() {
			plan := coord.planConfig(ConfigFile{Version: configFileVersion, CIDRs: &file, Exclusions: &[]store.ExclusionConfig{}})
			if len(plan.changes.Errors) != 0 || len(plan.changes.CIDRs.Added) != blocks || len(plan.changes.CIDRs.Removed) != blocks {
				t.Errorf("unexpected plan %+v", plan.changes)
			}
		}},
		{"a rebuild with enabled and disabled blocks", coord.RebuildTargetList},
		{"the search for a single-IP CIDR", func() {
			if got := coord.singleIPTargetCIDR("127.0.0.1"); got != "" {
				t.Errorf("unexpected single-IP CIDR %q", got)
			}
		}},
		{"POST /api/cidrs", func() {
			if rec := serve(srv, http.MethodPost, "/api/cidrs", `{"cidr":"127.200.0.0/16"}`); rec.Code != http.StatusOK {
				t.Errorf("unexpected answer %d %s", rec.Code, rec.Body.String())
			}
		}},
		{"the deletion of a block", func() {
			_ = coord.DeleteCIDR("127.200.0.0/16") // the second run does not find it
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := testing.AllocsPerRun(1, tc.run); got > maxAllocs {
				t.Errorf("%.0f allocations, expected at most %d", got, maxAllocs)
			}
		})
	}
}
