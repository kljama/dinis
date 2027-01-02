package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"dinis/pkg/pinger"
)

const matrixData = `{"schemaVersion": 2, "settings": {"autoDiscovery": false}, "cidrs": [
	{"cidr": "10.2.0.0/24", "description": "web", "enabled": true},
	{"cidr": "10.9.0.0/16", "description": "campus", "enabled": true, "intervalSec": 30},
	{"cidr": "10.20.0.0/16", "enabled": true},
	{"cidr": "192.0.2.0/24", "description": "empty", "enabled": false},
	{"cidr": "198.51.100.7/32", "enabled": true}]}`

// matrixServer is a server with the data file matrixData. The /16 "campus" has hosts in
// the blocks 1, 2, 3 and 10. The /16 10.20.0.0 has one host in each of 70 blocks. One host
// is in a range that is not configured.
func matrixServer(t *testing.T) (*Server, *Coordinator) {
	t.Helper()
	srv, coord, _ := startOnContent(t, matrixData)
	hosts := map[string]*pinger.HostState{}
	subnetHosts(hosts, "10.2.0.0/24", "10.2.0", 1, 3, pinger.StatusUp)
	subnetHosts(hosts, "10.2.0.0/24", "10.2.0", 4, 1, pinger.StatusDown)
	subnetHosts(hosts, "10.9.0.0/16", "10.9.1", 1, 1, pinger.StatusUp)
	subnetHosts(hosts, "10.9.0.0/16", "10.9.2", 1, 2, pinger.StatusDown)
	subnetHosts(hosts, "10.9.0.0/16", "10.9.3", 1, 1, pinger.StatusDown)
	subnetHosts(hosts, "10.9.0.0/16", "10.9.3", 2, 1, pinger.StatusUp)
	subnetHosts(hosts, "10.9.0.0/16", "10.9.10", 1, 1, pinger.StatusPending)
	subnetHosts(hosts, "10.9.0.0/16", "10.9.10", 2, 1, pinger.StatusExcluded)
	for i := range 70 {
		subnetHosts(hosts, "10.20.0.0/16", fmt.Sprintf("10.20.%d", i), 1, 1, pinger.StatusUp)
	}
	subnetHosts(hosts, "198.51.100.7/32", "198.51.100", 7, 1, pinger.StatusDown)
	subnetHosts(hosts, "203.0.113.9/32", "203.0.113", 9, 1, pinger.StatusDown)
	hosts["10.9.2.1"].Alias = "core switch"
	hosts["10.9.1.1"].LatencyMs, hosts["10.9.1.1"].PacketLoss = 4.5, 20
	coord.pinger.SetHosts(nil)
	coord.pinger.SetHosts(hosts)
	coord.invalidateSnapshots()
	return srv, coord
}

type matrixAnswer struct {
	Total      int               `json:"total"`
	Page       int               `json:"page"`
	Limit      int               `json:"limit"`
	TotalPages int               `json:"totalPages"`
	Blocks     []json.RawMessage `json:"blocks"`
}

func getMatrix(t *testing.T, srv *Server, query string) matrixAnswer {
	t.Helper()
	rec := serve(srv, http.MethodGet, "/api/subnets/matrix"+query, "")
	var answer matrixAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("GET /api/subnets/matrix%s: %d %v: %s", query, rec.Code, err, rec.Body)
	}
	return answer
}

func blockField(t *testing.T, block json.RawMessage, name string) string {
	t.Helper()
	var fields map[string]any
	if err := json.Unmarshal(block, &fields); err != nil {
		t.Fatal(err)
	}
	s, _ := fields[name].(string)
	return s
}

func blockNames(t *testing.T, a matrixAnswer) string {
	t.Helper()
	var res []string
	for _, b := range a.Blocks {
		res = append(res, blockField(t, b, "cidr"))
	}
	return strings.Join(res, " ")
}

// The blocks of one subnet are the same as in the matrix of all subnets: the same fields,
// cells and values, in the order of the addresses.
func TestMatrixOfOneSubnetHasTheBlocksOfTheFullMatrix(t *testing.T) {
	srv, _ := matrixServer(t)
	var full []json.RawMessage
	rec := serve(srv, http.MethodGet, "/api/subnets/matrix", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &full); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("%d %v", rec.Code, err)
	}
	for _, tc := range []struct{ cidr, blocks string }{
		{"10.9.0.0/16", "10.9.1.0/24 10.9.2.0/24 10.9.3.0/24 10.9.10.0/24"},
		{"10.2.0.0/24", "10.2.0.0/24"},
		{"198.51.100.7/32", "198.51.100.7/32"},
	} {
		a := getMatrix(t, srv, "?cidr="+tc.cidr)
		if got := blockNames(t, a); got != tc.blocks || a.Total != len(a.Blocks) || a.Page != 1 || a.Limit != 16 || a.TotalPages != 1 {
			t.Errorf("%s: total %d, page %d of %d, limit %d: %s", tc.cidr, a.Total, a.Page, a.TotalPages, a.Limit, got)
		}
		var want []string
		for _, b := range full {
			if blockField(t, b, "parentCidr") == tc.cidr {
				want = append(want, string(b))
			}
		}
		var got []string
		for _, b := range a.Blocks {
			got = append(got, string(b))
		}
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s:\n%s\nexpected\n%s", tc.cidr, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
}

// Without the parameter cidr, or with an empty value, the answer is the matrix of all
// subnets, and DINIS does not read page, limit and sort.
func TestMatrixWithoutCIDRDidNotChange(t *testing.T) {
	srv, _ := matrixServer(t)
	want := serve(srv, http.MethodGet, "/api/subnets/matrix", "").Body.String()
	if !strings.HasPrefix(want, `[{"cidr":`) {
		t.Fatalf("%.80s", want)
	}
	for _, query := range []string{"?cidr=", "?page=2&limit=1&sort=down", "?page=x&limit=0&sort=no", "?other=1"} {
		rec := serve(srv, http.MethodGet, "/api/subnets/matrix"+query, "")
		if rec.Code != http.StatusOK || rec.Body.String() != want {
			t.Errorf("%s: %d, %d bytes, expected %d bytes", query, rec.Code, rec.Body.Len(), len(want))
		}
	}
}

func TestMatrixOfOneSubnetPagesAndSort(t *testing.T) {
	srv, _ := matrixServer(t)
	const campus = "?cidr=10.9.0.0%2F16"
	for _, tc := range []struct {
		query                          string
		total, page, limit, totalPages int
		blocks                         string
	}{
		{campus + "&sort=down", 4, 1, 16, 1, "10.9.2.0/24 10.9.3.0/24 10.9.1.0/24 10.9.10.0/24"},
		{campus + "&sort=range", 4, 1, 16, 1, "10.9.1.0/24 10.9.2.0/24 10.9.3.0/24 10.9.10.0/24"},
		{campus + "&sort=&page=&limit=", 4, 1, 16, 1, "10.9.1.0/24 10.9.2.0/24 10.9.3.0/24 10.9.10.0/24"},
		{campus + "&limit=3&page=2", 4, 2, 3, 2, "10.9.10.0/24"},
		{campus + "&sort=down&limit=1&page=2", 4, 2, 1, 4, "10.9.3.0/24"},
		{campus + "&page=2", 4, 2, 16, 1, ""},
		{"?cidr=192.0.2.0/24", 0, 1, 16, 0, ""},
	} {
		a := getMatrix(t, srv, tc.query)
		if got := blockNames(t, a); got != tc.blocks || a.Total != tc.total || a.Page != tc.page ||
			a.Limit != tc.limit || a.TotalPages != tc.totalPages || a.Blocks == nil {
			t.Errorf("%s: total %d, page %d of %d, limit %d: %q (nil: %v)", tc.query, a.Total, a.Page, a.TotalPages, a.Limit, got, a.Blocks == nil)
		}
	}
}

// One answer has a maximum number of blocks, also if the client asks for more.
func TestMatrixOfOneSubnetHasAMaximumOfBlocks(t *testing.T) {
	srv, _ := matrixServer(t)
	for _, tc := range []struct {
		query                     string
		limit, blocks, totalPages int
		first                     string
	}{
		{"", 16, 16, 5, "10.20.0.0/24"},
		{"&limit=64", 64, 64, 2, "10.20.0.0/24"},
		{"&limit=65", 64, 64, 2, "10.20.0.0/24"},
		{"&limit=100000&page=2", 64, 6, 2, "10.20.64.0/24"},
	} {
		a := getMatrix(t, srv, "?cidr=10.20.0.0/16"+tc.query)
		if a.Total != 70 || a.Limit != tc.limit || len(a.Blocks) != tc.blocks || a.TotalPages != tc.totalPages ||
			blockField(t, a.Blocks[0], "cidr") != tc.first {
			t.Errorf("%q: total %d, limit %d, %d blocks, %d pages", tc.query, a.Total, a.Limit, len(a.Blocks), a.TotalPages)
		}
	}
}

// DINIS answers only for the exact range of a configured subnet. An error has no data of
// the request.
func TestMatrixRequestsThatDINISRefuses(t *testing.T) {
	srv, _ := matrixServer(t)
	const notConfigured = `{"error":"The query parameter cidr must be the range of a configured subnet"}` + "\n"
	for _, cidr := range []string{
		"10.9.1.0/24", "203.0.113.9/32", "198.51.100.7", "10.2.0.1/24", "%2010.2.0.0/24", "x", "Static",
		"%3Cscript%3E", strings.Repeat("9", 5000),
	} {
		rec := serve(srv, http.MethodGet, "/api/subnets/matrix?cidr="+cidr, "")
		if rec.Code != http.StatusNotFound || rec.Body.String() != notConfigured {
			t.Errorf("%.40s: %d %.200s", cidr, rec.Code, rec.Body)
		}
	}
	for _, query := range []string{"page=0", "page=x", "limit=0", "limit=1.5", "sort=name", "sort=Down"} {
		rec := serve(srv, http.MethodGet, "/api/subnets/matrix?cidr=10.2.0.0/24&"+query, "")
		if rec.Code != http.StatusBadRequest || !strings.HasPrefix(rec.Body.String(), `{"error":"The query parameter `) {
			t.Errorf("%s: %d %s", query, rec.Code, rec.Body)
		}
	}
	if rec := serve(srv, http.MethodPost, "/api/subnets/matrix?cidr=10.2.0.0/24", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", rec.Code)
	}
	srv.SetAPIToken("secret")
	for _, cidr := range []string{"10.2.0.0/24", "x"} {
		if rec := serve(srv, http.MethodGet, "/api/subnets/matrix?cidr="+cidr, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s without a token: %d", cidr, rec.Code)
		}
	}
}
