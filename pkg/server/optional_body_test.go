package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"dinis/pkg/alerts"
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

	rec := serve(srv, http.MethodPost, "/api/discovery/run", `{"cidr":"127.0.0.1/32"`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
	coord.discMu.RLock()
	used := !coord.discoveryLastTriggered.IsZero()
	pending := coord.discPendingAll || len(coord.discPending) > 0
	coord.discMu.RUnlock()
	if used {
		t.Error("the refused request used the rate limit of the discovery")
	}
	if pending || coord.GetDiscoveryStatus().IsScanning {
		t.Error("the refused request started a discovery sweep")
	}
}

// A request without a body starts a sweep of all CIDRs, as before.
func TestDiscoveryRunWithoutBody(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	_ = coord.store.DeleteCIDR("1.1.1.1/32")
	_ = coord.store.DeleteCIDR("8.8.8.8/32")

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
}
