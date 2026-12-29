package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"dinis/pkg/alerts"
	"dinis/pkg/store"
)

// activeAlerts returns the active alerts from the API.
func activeAlerts(t *testing.T, srv *Server) []alerts.Alert {
	t.Helper()
	rec := serve(srv, http.MethodGet, "/api/alerts", "")
	var list []alerts.Alert
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("GET /api/alerts: %v: %s", err, rec.Body.String())
	}
	return list
}

// "Acknowledge all" has an optional body. If DINIS cannot read the body, it must acknowledge
// nothing. Before, DINIS ignored such a body and acknowledged all alerts with the default
// name. A note that is longer than the limit of the request (1 MB) is such a body.
func TestAcknowledgeAllRefusesBodyThatItCannotRead(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	coord.alerts.Trigger("192.0.2.77", "", "192.0.2.77/32", "Request timeout")

	cases := []struct {
		name, body string
		want       int
	}{
		{"body that is not complete", `{"ackBy":"NOC",`, http.StatusBadRequest},
		{"body that is not JSON", `ackBy=NOC`, http.StatusBadRequest},
		{"note that is longer than the limit of the request", `{"ackBy":"NOC","note":"` + strings.Repeat("n", maxRequestBodyBytes+1) + `"}`, http.StatusRequestEntityTooLarge},
	}
	for _, tc := range cases {
		rec := serve(srv, http.MethodPost, "/api/alerts/acknowledge-all", tc.body)
		if rec.Code != tc.want {
			t.Errorf("%s: expected %d, got %d: %.120s", tc.name, tc.want, rec.Code, rec.Body.String())
		}
		if list := activeAlerts(t, srv); len(list) != 1 || list[0].Acknowledged {
			t.Fatalf("%s: the refused request changed the alert: %+v", tc.name, list)
		}
	}

	// A request without a body acknowledges all alerts with the default name, as before
	rec := serve(srv, http.MethodPost, "/api/alerts/acknowledge-all", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("no body: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if list := activeAlerts(t, srv); len(list) != 1 || !list[0].Acknowledged || list[0].AcknowledgedBy != "Operator" {
		t.Errorf("no body: expected the alert acknowledged by %q, got %+v", "Operator", list)
	}
}

// "Run discovery" has an optional body with one CIDR. If DINIS cannot read the body, it must
// start no sweep, and the request must not use the rate limit. Before, DINIS ignored such a
// body and started a sweep of all CIDRs.
func TestDiscoveryRunRefusesBodyThatItCannotRead(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	// A sweep in this test must not send probes to the public default targets
	_ = coord.store.DeleteCIDR("1.1.1.1/32")
	_ = coord.store.DeleteCIDR("8.8.8.8/32")

	for _, tc := range []struct {
		name, body string
		want       int
	}{
		{"body that is not complete", `{"cidr":"127.0.0.1/32"`, http.StatusBadRequest},
		{"body that is longer than the limit of the request", `{"cidr":"` + strings.Repeat("1", maxRequestBodyBytes+1) + `"}`, http.StatusRequestEntityTooLarge},
	} {
		rec := serve(srv, http.MethodPost, "/api/discovery/run", tc.body)
		if rec.Code != tc.want {
			t.Errorf("%s: expected %d, got %d: %.120s", tc.name, tc.want, rec.Code, rec.Body.String())
		}
		coord.discMu.RLock()
		used := !coord.discoveryLastTriggered.IsZero()
		pending := coord.discPendingAll || len(coord.discPending) > 0
		coord.discMu.RUnlock()
		if used {
			t.Errorf("%s: the refused request used the rate limit of the discovery", tc.name)
		}
		if pending || coord.GetDiscoveryStatus().IsScanning {
			t.Errorf("%s: the refused request started a discovery sweep", tc.name)
		}
	}
}

// A request without a body starts a sweep of all CIDRs, as before.
func TestDiscoveryRunWithoutBody(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	_ = coord.store.DeleteCIDR("1.1.1.1/32")
	_ = coord.store.DeleteCIDR("8.8.8.8/32")
	coord.discMu.RLock()
	before := coord.lastFullSweep
	coord.discMu.RUnlock()

	rec := serve(srv, http.MethodPost, "/api/discovery/run", "")
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	coord.discMu.RLock()
	used := !coord.discoveryLastTriggered.IsZero()
	coord.discMu.RUnlock()
	if !used {
		t.Error("expected the request to use the rate limit of the discovery")
	}

	// Only a sweep of all CIDRs sets the time of the last full sweep
	deadline := time.Now().Add(15 * time.Second)
	for coord.GetDiscoveryStatus().IsScanning {
		if time.Now().After(deadline) {
			t.Fatal("the discovery still runs after 15 s")
		}
		time.Sleep(20 * time.Millisecond)
	}
	coord.discMu.RLock()
	after := coord.lastFullSweep
	coord.discMu.RUnlock()
	if !after.After(before) {
		t.Error("expected a sweep of all CIDRs: the time of the last full sweep did not change")
	}
}

// DELETE of a CIDR or of an exclusion rule takes the key from the query, or from an optional
// body. If DINIS cannot read the body, it must delete nothing. Before, DINIS ignored the
// error of the JSON decoder and used the part of the body that the decoder could read.
func TestDeleteRefusesBodyThatItCannotRead(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	// A rebuild of the target list in this test must not use the public default targets
	_ = coord.store.DeleteCIDR("1.1.1.1/32")
	_ = coord.store.DeleteCIDR("8.8.8.8/32")
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: "192.0.2.0/30"})
	_ = coord.store.AddOrUpdateExclusion(store.ExclusionConfig{Rule: "192.0.2.9", Enabled: true})

	hasCIDR := func() bool {
		for _, c := range coord.store.GetCIDRs() {
			if c.CIDR == "192.0.2.0/30" {
				return true
			}
		}
		return false
	}
	hasRule := func() bool {
		for _, e := range coord.store.GetExclusions() {
			if e.Rule == "192.0.2.9" {
				return true
			}
		}
		return false
	}

	// The last body of each group starts with a valid key. DINIS gets to the limit of the
	// request before the end of the JSON value: the answer is 413, and DINIS does not use
	// the key.
	tooLong := strings.Repeat("1", maxRequestBodyBytes+1)
	cases := []struct {
		name, url, body string
		want            int
	}{
		// The decoder reports the number as an error, but it puts the first value in the struct
		{"CIDR, second value has the wrong type", "/api/cidrs", `{"cidr":"192.0.2.0/30","cidr":5}`, http.StatusBadRequest},
		{"CIDR, body is not complete", "/api/cidrs", `{"cidr":"192.0.2.0/30"`, http.StatusBadRequest},
		{"CIDR, body is longer than the limit of the request", "/api/cidrs", `{"cidr":"192.0.2.0/30","x":"` + tooLong + `"}`, http.StatusRequestEntityTooLarge},
		{"rule, second value has the wrong type", "/api/exclusions", `{"rule":"192.0.2.9","rule":5}`, http.StatusBadRequest},
		{"rule, body is not complete", "/api/exclusions", `{"rule":"192.0.2.9"`, http.StatusBadRequest},
		{"rule, body is longer than the limit of the request", "/api/exclusions", `{"rule":"192.0.2.9","x":"` + tooLong + `"}`, http.StatusRequestEntityTooLarge},
	}
	for _, tc := range cases {
		rec := serve(srv, http.MethodDelete, tc.url, tc.body)
		if rec.Code != tc.want {
			t.Errorf("%s: expected %d, got %d: %.120s", tc.name, tc.want, rec.Code, rec.Body.String())
		}
		if tc.want == http.StatusBadRequest && !strings.Contains(rec.Body.String(), "Invalid JSON payload") {
			t.Errorf("%s: expected \"Invalid JSON payload\", got: %.120s", tc.name, rec.Body.String())
		}
		if !hasCIDR() || !hasRule() {
			t.Fatalf("%s: the refused request deleted an entry (CIDR there: %v, rule there: %v)", tc.name, hasCIDR(), hasRule())
		}
	}

	// A body that DINIS can read deletes the entry, as before
	if rec := serve(srv, http.MethodDelete, "/api/cidrs", `{"cidr":"192.0.2.0/30"}`); rec.Code != http.StatusOK || hasCIDR() {
		t.Errorf("CIDR in the body: expected 200 and no CIDR, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := serve(srv, http.MethodDelete, "/api/exclusions", `{"rule":"192.0.2.9"}`); rec.Code != http.StatusOK || hasRule() {
		t.Errorf("rule in the body: expected 200 and no rule, got %d: %s", rec.Code, rec.Body.String())
	}
	// A request without a key gets the same answer as before
	if rec := serve(srv, http.MethodDelete, "/api/cidrs", ""); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Missing cidr parameter") {
		t.Errorf("no key: expected 400 \"Missing cidr parameter\", got %d: %s", rec.Code, rec.Body.String())
	}
}
