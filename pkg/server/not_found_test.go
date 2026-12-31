package server

import (
	"net/http"
	"strings"
	"testing"

	"dinis/pkg/store"
)

// A request that deletes a thing that DINIS does not have gets 404. Before, the answer for a
// CIDR and for a host was 200 with a text that DINIS deleted it, so an operator with a wrong
// address in the request did not see that DINIS continued with the probes.
func TestDeleteOfAThingThatIsNotThere(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	for _, err := range []error{
		coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: "192.0.2.0/24", Enabled: true}),
		coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: "198.51.100.7/32", Enabled: true}),
		coord.store.AddOrUpdateDiscoveredHost(store.DiscoveredHost{IP: "192.0.2.5", CIDR: "192.0.2.0/24"}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	coord.RebuildTargetList()

	for _, tc := range []struct {
		name, url, body string
		want            int
		text            string // a part of the answer
	}{
		{"CIDR", "/api/cidrs?cidr=203.0.113.0/24", "", 404, "203.0.113.0/24"},
		{"CIDR in the body", "/api/cidrs", `{"cidr":"203.0.113.0/24"}`, 404, "203.0.113.0/24"},
		{"part of a CIDR", "/api/cidrs?cidr=192.0.2.0/25", "", 404, "192.0.2.0/25"},
		{"text that is not a CIDR", "/api/cidrs?cidr=abc", "", 404, "abc"},
		{"host", "/api/hosts/192.0.2.6/enrollment", "", 404, "192.0.2.6"},
		{"exclusion rule", "/api/exclusions?rule=192.0.2.5", "", 404, "192.0.2.5"},

		// The same requests for things that are there, and then again
		{"host that is there", "/api/hosts/192.0.2.5/enrollment", "", 200, "un-enrolled"},
		{"the same host again", "/api/hosts/192.0.2.5/enrollment", "", 404, "192.0.2.5"},
		{"CIDR in another form", "/api/cidrs?cidr=192.0.2.77/24", "", 200, "deleted"},
		{"the same CIDR again", "/api/cidrs?cidr=192.0.2.0/24", "", 404, "192.0.2.0/24"},
		{"single IP with no prefix", "/api/cidrs?cidr=198.51.100.7", "", 200, "deleted"},
		{"the same single IP again", "/api/cidrs?cidr=198.51.100.7", "", 404, "198.51.100.7"},
	} {
		rec := serve(srv, http.MethodDelete, tc.url, tc.body)
		if rec.Code != tc.want || !strings.Contains(rec.Body.String(), tc.text) {
			t.Errorf("%s: expected %d with %q, got %d: %s", tc.name, tc.want, tc.text, rec.Code, rec.Body.String())
		}
	}
	if _, ok := coord.pinger.GetHost("198.51.100.7"); ok {
		t.Error("expected no probes to the single IP after the delete of its CIDR")
	}
}
