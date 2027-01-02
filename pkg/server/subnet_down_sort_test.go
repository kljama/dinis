package server

import (
	"net/http"
	"strings"
	"testing"

	"dinis/pkg/pinger"
)

// sort=down puts the subnet with the most DOWN hosts first. With the same number, the
// higher percentage comes first, and then the name. The names here are in the opposite
// order of the percentages, so that the name cannot give the order of the percentages.
func TestSubnetSortByDownHosts(t *testing.T) {
	srv, coord, _ := startOnContent(t, `{"schemaVersion": 2, "settings": {"autoDiscovery": false}, "cidrs": [
		{"cidr": "10.0.0.0/24", "description": "a low share", "enabled": true},
		{"cidr": "10.0.1.0/24", "description": "b all down", "enabled": true},
		{"cidr": "10.0.2.0/24", "description": "c most hosts", "enabled": true},
		{"cidr": "10.0.3.0/24", "description": "e equal", "enabled": true},
		{"cidr": "10.0.4.0/24", "description": "d equal", "enabled": true},
		{"cidr": "10.0.5.0/24", "description": "0 no hosts", "enabled": true}]}`)
	hosts := map[string]*pinger.HostState{}
	add := func(cidr, prefix string, up, down int) {
		subnetHosts(hosts, cidr, prefix, 1, up, pinger.StatusUp)
		subnetHosts(hosts, cidr, prefix, 1+up, down, pinger.StatusDown)
	}
	add("10.0.0.0/24", "10.0.0", 9, 1)
	add("10.0.1.0/24", "10.0.1", 0, 1)
	add("10.0.2.0/24", "10.0.2", 98, 2)
	add("10.0.3.0/24", "10.0.3", 1, 1)
	add("10.0.4.0/24", "10.0.4", 1, 1)
	coord.pinger.SetHosts(nil)
	coord.pinger.SetHosts(hosts)
	coord.invalidateSnapshots()

	const (
		low, all, most, equalE, equalD, none = "10.0.0.0/24", "10.0.1.0/24", "10.0.2.0/24", "10.0.3.0/24", "10.0.4.0/24", "10.0.5.0/24"
	)
	for query, want := range map[string]string{
		"?sort=down": strings.Join([]string{most, all, equalD, equalE, low, none}, " "),
		// The order of the other values did not change
		"?sort=worst": strings.Join([]string{all, equalD, equalE, low, most, none}, " "),
		"":            strings.Join([]string{all, equalD, equalE, low, most, none}, " "),
		// With the filters and pages
		"?sort=down&minDown=2":                 most,
		"?sort=down&minDownPercent=50&limit=2": all + " " + equalD,
		"?sort=down&down=true&limit=2&page=2":  equalD + " " + equalE,
	} {
		if got := subnetRanges(getSubnets(t, srv, query)); got != want {
			t.Errorf("%s: %s, expected %s", query, got, want)
		}
	}
	rec := serve(srv, http.MethodGet, "/api/subnets?sort=Down", "")
	if want := `{"error":"The query parameter sort must be worst, down, name or range"}` + "\n"; rec.Code != http.StatusBadRequest || rec.Body.String() != want {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}
