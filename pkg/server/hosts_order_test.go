package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"dinis/pkg/pinger"
)

// docs/api.md: without a value for a parameter other than "lightweight", the answer is an array.
func TestHostsArrayOrPages(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	for query, first := range map[string]string{
		"":                         "[",
		"?lightweight=true":        "[",
		"?limit=&search=":          "[",
		"?page=&status=&sort=":     "[",
		"?search=%20&status=%20":   "[", // only white space is no value
		"?limit=5":                 "{",
		"?page=1":                  "{",
		"?search=10.":              "{",
		"?search=no-such-host":     "{",
		"?status=all":              "{",
		"?sort=ip-asc":             "{",
		"?lightweight=true&page=1": "{",
	} {
		if rec := serve(srv, http.MethodGet, "/api/hosts"+query, ""); rec.Code != http.StatusOK || rec.Body.String()[:1] != first {
			t.Errorf("GET /api/hosts%s: expected 200 and %s, got %d and %.40s", query, first, rec.Code, rec.Body.String())
		}
	}
}

// A page with no hosts has an empty array. Before, "hosts" was null if no host matched, and a
// script that expects a list can stop with an error.
func TestHostsPageWithNoHostsHasAnEmptyArray(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	for _, query := range []string{"?search=no-such-host", "?search=no-such-host&lightweight=true", "?page=1000"} {
		rec := serve(srv, http.MethodGet, "/api/hosts"+query, "")
		var answer map[string]json.RawMessage
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
			t.Fatalf("GET /api/hosts%s: %v", query, err)
		}
		if hosts := string(answer["hosts"]); rec.Code != http.StatusOK || hosts != "[]" {
			t.Errorf("GET /api/hosts%s: expected 200 and [], got %d and %.40s", query, rec.Code, hosts)
		}
	}
}

// The hosts come from a map. Without an order, each page was a part of a different list: a
// client that read all pages did not get all hosts, and got others two times.
func TestHostsPagesWithoutSortHaveEachHostOnce(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	hosts := make(map[string]*pinger.HostState)
	for i := range 60 {
		ip := fmt.Sprintf("10.0.0.%d", i+1)
		hosts[ip] = &pinger.HostState{IP: ip, Status: pinger.StatusUp}
	}
	coord.pinger.SetHosts(hosts)

	for _, query := range []string{"", "&status=up", "&search=10.0", "&lightweight=true"} {
		var got []string
		for page := 1; page <= 6; page++ {
			rec := serve(srv, http.MethodGet, fmt.Sprintf("/api/hosts?limit=10&page=%d%s", page, query), "")
			var body struct {
				Hosts []pinger.HostState `json:"hosts"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK {
				t.Fatalf("query %q, page %d: %d, %v", query, page, rec.Code, err)
			}
			for _, h := range body.Hosts {
				got = append(got, h.IP)
			}
		}
		if len(got) != 60 {
			t.Fatalf("query %q: expected 60 hosts, got %d", query, len(got))
		}
		for i, ip := range got {
			if want := fmt.Sprintf("10.0.0.%d", i+1); ip != want {
				t.Fatalf("query %q, host %d: expected %s, got %s", query, i+1, want, ip)
			}
		}
	}
}
