package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	"dinis/pkg/alerts"
	"dinis/pkg/store"
)

// targetsInStore returns the CIDRs and the enrolled hosts of the store, sorted.
func targetsInStore(st *store.Store) []string {
	targets := []string{}
	for _, c := range st.GetCIDRs() {
		targets = append(targets, "cidr "+c.CIDR)
	}
	for ip := range st.GetDiscoveredHosts() {
		targets = append(targets, "host "+ip)
	}
	sort.Strings(targets)
	return targets
}

// DINIS probes only IPv4 addresses. Before, it accepted an IPv6 address as a target: each
// probe failed, and the host had the status DOWN and an alert that never ended.
func TestIPv6TargetIsRefused(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	before := targetsInStore(coord.store)
	const onlyIPv4 = "DINIS monitors only IPv4 addresses"
	const ipv6Config = `{"version":1,"cidrs":[{"cidr":"2001:db8::1/128","enabled":true}],"exclusions":[]}`

	for _, tc := range []struct {
		name, method, path, body string
		status                   int
		reason                   string
	}{
		{"new CIDR, an address", http.MethodPost, "/api/cidrs", `{"cidr":"2001:db8::1"}`, 400, onlyIPv4},
		{"new CIDR, /128", http.MethodPost, "/api/cidrs", `{"cidr":"2001:db8::1/128"}`, 400, onlyIPv4},
		{"new CIDR, not enabled", http.MethodPost, "/api/cidrs", `{"cidr":"2001:db8::1/128","enabled":false}`, 400, onlyIPv4},
		{"new CIDR, a range", http.MethodPost, "/api/cidrs", `{"cidr":"2001:db8::/64"}`, 400, onlyIPv4},
		// PUT changes only an entry that exists
		{"change of a CIDR", http.MethodPut, "/api/cidrs", `{"cidr":"2001:db8::1/128","enabled":true}`, 404, "CIDR not found"},
		{"static host", http.MethodPost, "/api/hosts/2001:db8::1/promote", "", 400, onlyIPv4},
		{"configuration file", http.MethodPut, "/api/config", ipv6Config, 400, onlyIPv4},
		// The preview always gives 200, and the errors in its answer
		{"preview of a configuration file", http.MethodPost, "/api/config/preview", ipv6Config, 200, onlyIPv4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
			if rec.Code != tc.status {
				t.Errorf("status %d, expected %d: %s", rec.Code, tc.status, rec.Body)
			}
			if !strings.Contains(rec.Body.String(), tc.reason) {
				t.Errorf("the answer does not give the reason %q: %s", tc.reason, rec.Body)
			}
			if strings.HasPrefix(tc.path, "/api/config") && !strings.Contains(rec.Body.String(), `"valid":false`) {
				t.Errorf("the file is valid: %s", rec.Body)
			}
			if after := targetsInStore(coord.store); !reflect.DeepEqual(after, before) {
				t.Errorf("the targets changed: %v, expected %v", after, before)
			}
		})
	}
}

// An IPv4 address in the IPv6 form is an IPv4 target: DINIS can probe it.
func TestIPv4MappedTargetStays(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/cidrs", strings.NewReader(`{"cidr":"::ffff:192.0.2.1/128"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, expected 200: %s", rec.Code, rec.Body)
	}
	removeIPv6Targets(coord.store)
	coord.RebuildTargetList()
	if _, ok := coord.pinger.GetHost("192.0.2.1"); !ok {
		t.Error("DINIS does not monitor 192.0.2.1")
	}
}

// ipv6TargetsOfAnEarlierVersion is a data file with IPv6 targets: a CIDR with its static
// host, a CIDR that is not enabled, and a host that an operator made static.
const ipv6TargetsOfAnEarlierVersion = `{"schemaVersion":2,"cidrs":[` +
	`{"cidr":"192.0.2.1/32","enabled":true},{"cidr":"2001:db8::1/128","description":"router","enabled":true},` +
	`{"cidr":"2001:db8::2/128","enabled":false},{"cidr":"::ffff:192.0.2.9/128","enabled":true}],` +
	`"exclusions":[{"rule":"2001:db8::/32","enabled":true}],` +
	`"hostMeta":{"2001:db8::1":{"ip":"2001:db8::1","alias":"core","notes":"rack 1"}},` +
	`"discoveredHosts":{"192.0.2.1":{"ip":"192.0.2.1","cidr":"192.0.2.1/32","isStatic":true},` +
	`"192.0.2.9":{"ip":"192.0.2.9","cidr":"::ffff:192.0.2.9/128","isStatic":true},` +
	`"2001:db8::1":{"ip":"2001:db8::1","cidr":"2001:db8::1/128","isStatic":true},` +
	`"2001:db8::3":{"ip":"2001:db8::3","cidr":"2001:db8::3/128","isStatic":true}},"settings":{"autoDiscovery":false}}`

// At the start, DINIS removes the IPv6 targets that an earlier version accepted, and it
// closes their alerts. The log names each target.
func TestStartRemovesIPv6Targets(t *testing.T) {
	st, dataPath := storeFromDataFile(t, ipv6TargetsOfAnEarlierVersion)
	if err := st.SaveAlertState(alerts.State{Active: []alerts.Alert{
		{ID: "a1", IP: "2001:db8::1", State: "ACTIVE"}, {ID: "a2", IP: "192.0.2.1", State: "ACTIVE"},
	}}); err != nil {
		t.Fatal(err)
	}
	logged := captureLog(t)
	coord := NewCoordinator(st)

	want := []string{"cidr 192.0.2.1/32", "cidr ::ffff:192.0.2.9/128", "host 192.0.2.1", "host 192.0.2.9"}
	if got := targetsInStore(st); !reflect.DeepEqual(got, want) {
		t.Errorf("the targets are %v, expected %v", got, want)
	}
	monitored := coord.pinger.GetStatusMap()
	if len(monitored) != 2 {
		t.Errorf("DINIS monitors %v, expected 192.0.2.1 and 192.0.2.9", monitored)
	}
	active := coord.alerts.GetActiveAlertsMap()
	if _, ok := active["192.0.2.1"]; !ok || len(active) != 1 {
		t.Errorf("the active alerts are %v, expected only the alert of 192.0.2.1", active)
	}
	if h := coord.alerts.GetAlertHistory(10); len(h) != 1 || h[0].IP != "2001:db8::1" || h[0].ResolveReason != alerts.ResolveRemoved {
		t.Errorf("the history of the alerts is %+v, expected the alert of 2001:db8::1 with the reason %q", h, alerts.ResolveRemoved)
	}
	for _, line := range []string{
		`Removed the CIDR 2001:db8::1/128 (description "router"): `, `Removed the CIDR 2001:db8::2/128 (description ""): `,
		"Removed the host 2001:db8::1: ", "Removed the host 2001:db8::3: ",
	} {
		if !strings.Contains(logged.String(), line) {
			t.Errorf("the log does not have %q:\n%s", line, logged)
		}
	}
	// The exclusion rules, and the alias and the notes of a host, are not targets
	if n := len(st.GetExclusions()); n != 1 {
		t.Errorf("the store has %d exclusion rules, expected 1", n)
	}
	if m, _ := st.GetHostMeta("2001:db8::1"); m.Alias != "core" || m.Notes != "rack 1" {
		t.Errorf("the alias and the notes changed: %+v", m)
	}

	// The next start finds nothing to remove
	coord.Stop()
	raw, err := os.ReadFile(dataPath)
	if err != nil {
		t.Fatal(err)
	}
	st2, _ := storeFromDataFile(t, string(raw))
	if got := targetsInStore(st2); !reflect.DeepEqual(got, want) {
		t.Errorf("in the data file: the targets are %v, expected %v", got, want)
	}
	logged2 := captureLog(t)
	removeIPv6Targets(st2)
	if logged2.String() != "" {
		t.Errorf("the next start logs: %s", logged2)
	}
}
