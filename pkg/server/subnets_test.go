package server

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dinis/pkg/pinger"
)

// subnetData is a data file with five subnets. One of them has no name, one is disabled and
// one is a single address. The 192.0.2.0/24 entry is twice in the file.
const subnetData = `{"schemaVersion": 2, "settings": {"autoDiscovery": false}, "cidrs": [
	{"cidr": "10.2.0.0/24", "description": "web", "enabled": true},
	{"cidr": "10.10.0.0/24", "description": "Database", "enabled": true},
	{"cidr": "10.9.0.0/16", "enabled": true},
	{"cidr": "192.0.2.0/24", "description": "Lab", "enabled": false},
	{"cidr": "192.0.2.0/24", "description": "Lab again", "enabled": false},
	{"cidr": "198.51.100.7/32", "description": "0 printer", "enabled": true}]}`

type subnetAnswer struct {
	Total      int `json:"total"`
	Page       int `json:"page"`
	Limit      int `json:"limit"`
	TotalPages int `json:"totalPages"`
	Subnets    []struct {
		Name     string `json:"name"`
		Range    string `json:"range"`
		Up       int    `json:"up"`
		Down     int    `json:"down"`
		Pending  int    `json:"pending"`
		Excluded int    `json:"excluded"`
	} `json:"subnets"`
}

// subnetHosts makes n hosts of the subnet cidr with the status, from the address
// prefix.first on.
func subnetHosts(hosts map[string]*pinger.HostState, cidr, prefix string, first, n int, status pinger.HostStatus) {
	for i := range n {
		ip := fmt.Sprintf("%s.%d", prefix, first+i)
		hosts[ip] = &pinger.HostState{IP: ip, CIDR: cidr, Status: status, IsExcluded: status == pinger.StatusExcluded}
	}
}

// subnetServer is a server with the data file subnetData and these hosts:
//
//	web        6 up, 2 down                       (25 % down, more hosts down)
//	Database   3 up, 1 down                       (25 % down)
//	no name    1 down, 2 pending, 3 excluded      (100 % down)
//	Lab        none
//	0 printer  1 up
//
// and one host of a range that is not configured.
func subnetServer(t *testing.T) (*Server, *Coordinator) {
	t.Helper()
	srv, coord, _ := startOnContent(t, subnetData)
	hosts := map[string]*pinger.HostState{}
	subnetHosts(hosts, "10.2.0.0/24", "10.2.0", 1, 6, pinger.StatusUp)
	subnetHosts(hosts, "10.2.0.0/24", "10.2.0", 7, 2, pinger.StatusDown)
	subnetHosts(hosts, "10.10.0.0/24", "10.10.0", 1, 3, pinger.StatusUp)
	subnetHosts(hosts, "10.10.0.0/24", "10.10.0", 4, 1, pinger.StatusDown)
	subnetHosts(hosts, "10.9.0.0/16", "10.9.1", 1, 1, pinger.StatusDown)
	subnetHosts(hosts, "10.9.0.0/16", "10.9.2", 1, 2, pinger.StatusPending)
	subnetHosts(hosts, "10.9.0.0/16", "10.9.3", 1, 3, pinger.StatusExcluded)
	subnetHosts(hosts, "198.51.100.7/32", "198.51.100", 7, 1, pinger.StatusUp)
	subnetHosts(hosts, "203.0.113.9/32", "203.0.113", 9, 1, pinger.StatusDown)
	coord.pinger.SetHosts(nil)
	coord.pinger.SetHosts(hosts)
	coord.invalidateSnapshots()
	return srv, coord
}

func startOnContent(t *testing.T, content string) (*Server, *Coordinator, func()) {
	t.Helper()
	dataPath := filepath.Join(t.TempDir(), "dinis.json")
	writeTestFile(t, dataPath, content)
	return startOn(t, dataPath)
}

func getSubnets(t *testing.T, srv *Server, query string) subnetAnswer {
	t.Helper()
	rec := serve(srv, http.MethodGet, "/api/subnets"+query, "")
	var answer subnetAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("GET /api/subnets%s: %d %v: %s", query, rec.Code, err, rec.Body)
	}
	return answer
}

func subnetRanges(a subnetAnswer) string {
	var res []string
	for _, s := range a.Subnets {
		res = append(res, s.Range)
	}
	return strings.Join(res, " ")
}

func TestSubnetCounts(t *testing.T) {
	srv, _ := subnetServer(t)
	rec := serve(srv, http.MethodGet, "/api/subnets", "")
	// The names of the fields are a part of the API. Worst first: the share of hosts down,
	// then the number of hosts down.
	want := `{"limit":25,"page":1,"subnets":[` +
		`{"name":"","range":"10.9.0.0/16","up":0,"down":1,"pending":2,"excluded":3},` +
		`{"name":"web","range":"10.2.0.0/24","up":6,"down":2,"pending":0,"excluded":0},` +
		`{"name":"Database","range":"10.10.0.0/24","up":3,"down":1,"pending":0,"excluded":0},` +
		`{"name":"0 printer","range":"198.51.100.7/32","up":1,"down":0,"pending":0,"excluded":0},` +
		`{"name":"Lab","range":"192.0.2.0/24","up":0,"down":0,"pending":0,"excluded":0}],"total":5,"totalPages":1}` + "\n"
	if rec.Code != http.StatusOK || rec.Body.String() != want {
		t.Errorf("%d %s\nexpected %s", rec.Code, rec.Body, want)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type %q", got)
	}
}

func TestSubnetSortSearchAndFilter(t *testing.T) {
	srv, _ := subnetServer(t)
	const (
		web, db, unnamed = "10.2.0.0/24", "10.10.0.0/24", "10.9.0.0/16"
		lab, printer     = "192.0.2.0/24", "198.51.100.7/32"
	)
	for query, want := range map[string][]string{
		"?sort=worst": {unnamed, web, db, printer, lab},
		// A subnet without a name has its range in place of the name. Upper and lower case
		// letters are equal.
		"?sort=name": {printer, unnamed, db, lab, web},
		// By address, not by text
		"?sort=range":                {web, unnamed, db, lab, printer},
		"?search=DATA":               {db},
		"?search=%20web%20":          {web},
		"?search=%C2%A0wEB%09":       {web},
		"?search=%2010.9.0.0%20":     {unnamed},
		"?search=10.9.":              {unnamed},
		"?search=%2F24&sort=range":   {web, db, lab},
		"?search=nothing":            nil,
		"?down=true&sort=range":      {web, unnamed, db},
		"?down=false&sort=range":     {web, unnamed, db, lab, printer},
		"?down=true&search=web":      {web},
		"?down=&sort=&search=&page=": {unnamed, web, db, printer, lab},
	} {
		a := getSubnets(t, srv, query)
		if got := subnetRanges(a); got != strings.Join(want, " ") || a.Total != len(want) || a.Subnets == nil {
			t.Errorf("%s: total %d: %s, expected %v", query, a.Total, got, want)
		}
	}
}

// The overview of the dashboard needs the subnets with at least 3 DOWN hosts and at least
// 10 % of their hosts down. Small subnets with one DOWN host are at the top of the order
// "worst", so a client cannot find the large outage in the first page.
func TestSubnetMinimumFilters(t *testing.T) {
	srv, coord, _ := startOnContent(t, `{"schemaVersion": 2, "settings": {"autoDiscovery": false}, "cidrs": [
		{"cidr": "10.0.0.0/24", "description": "at the limit", "enabled": true},
		{"cidr": "10.0.1.0/24", "description": "below the percent", "enabled": true},
		{"cidr": "10.0.2.0/24", "description": "two hosts", "enabled": true},
		{"cidr": "10.0.3.0/24", "description": "all down", "enabled": true},
		{"cidr": "10.0.4.0/24", "description": "pending", "enabled": true},
		{"cidr": "192.0.2.1/32", "enabled": true},
		{"cidr": "192.0.2.2/32", "enabled": true},
		{"cidr": "198.51.100.0/24", "enabled": true}]}`)
	hosts := map[string]*pinger.HostState{}
	add := func(cidr, prefix string, up, down, other int, otherStatus pinger.HostStatus) {
		subnetHosts(hosts, cidr, prefix, 1, up, pinger.StatusUp)
		subnetHosts(hosts, cidr, prefix, 1+up, down, pinger.StatusDown)
		subnetHosts(hosts, cidr, prefix, 1+up+down, other, otherStatus)
	}
	add("10.0.0.0/24", "10.0.0", 27, 3, 50, pinger.StatusExcluded) // 10 %: excluded hosts do not count
	add("10.0.1.0/24", "10.0.1", 28, 3, 0, pinger.StatusUp)        // 9.7 %
	add("10.0.2.0/24", "10.0.2", 0, 2, 0, pinger.StatusUp)
	add("10.0.3.0/24", "10.0.3", 0, 3, 0, pinger.StatusUp)
	add("10.0.4.0/24", "10.0.4", 0, 0, 40, pinger.StatusPending)
	hosts["192.0.2.1"] = &pinger.HostState{IP: "192.0.2.1", CIDR: "192.0.2.1/32", Status: pinger.StatusDown}
	hosts["192.0.2.2"] = &pinger.HostState{IP: "192.0.2.2", CIDR: "192.0.2.2/32", Status: pinger.StatusDown}
	coord.pinger.SetHosts(nil)
	coord.pinger.SetHosts(hosts)
	coord.invalidateSnapshots()

	const (
		limit, below, two, all, pending = "10.0.0.0/24", "10.0.1.0/24", "10.0.2.0/24", "10.0.3.0/24", "10.0.4.0/24"
		one, other, empty               = "192.0.2.1/32", "192.0.2.2/32", "198.51.100.0/24"
	)
	for query, want := range map[string][]string{
		"?minDown=3&minDownPercent=10&sort=range": {limit, all},
		"?minDown=3&minDownPercent=10&limit=1":    {all},
		"?minDown=3&minDownPercent=10&down=false": {all, limit},
		"?minDown=3&sort=range":                   {limit, below, all},
		"?minDownPercent=10&sort=range":           {limit, two, all, one, other},
		"?minDownPercent=100&sort=range":          {two, all, one, other},
		"?minDown=4":                              nil,
		fmt.Sprintf("?minDown=%d", math.MaxInt):   nil,
		// A subnet with no UP and no DOWN hosts has 0 %
		"?minDownPercent=1&search=10.0.4": nil,
		"?minDownPercent=1&search=198.":   nil,
		// No value is no filter
		"?minDown=&minDownPercent=&sort=range":             {limit, below, two, all, pending, one, other, empty},
		"?minDown=1&minDownPercent=1&down=true&search=two": {two},
	} {
		a := getSubnets(t, srv, query)
		total := len(want)
		if strings.Contains(query, "limit=1") {
			total = 2
		}
		if got := subnetRanges(a); got != strings.Join(want, " ") || a.Total != total || a.Subnets == nil {
			t.Errorf("%s: total %d: %s, expected %d: %v", query, a.Total, got, total, want)
		}
	}

	for _, tc := range []struct{ query, message string }{
		{"?minDown=0", "The query parameter minDown must be a whole number from 1 to "},
		{"?minDown=-1", "The query parameter minDown must be"},
		{"?minDown=x", "The query parameter minDown must be"},
		{"?minDown=1.5", "The query parameter minDown must be"},
		{"?minDown=99999999999999999999", "The query parameter minDown must be"},
		{"?minDownPercent=0", "The query parameter minDownPercent must be a whole number from 1 to 100"},
		{"?minDownPercent=101", "The query parameter minDownPercent must be a whole number from 1 to 100"},
		{"?minDownPercent=-5", "The query parameter minDownPercent must be a whole number from 1 to 100"},
		{"?minDownPercent=10%25", "The query parameter minDownPercent must be a whole number from 1 to 100"},
		{"?minDownPercent=9.5", "The query parameter minDownPercent must be a whole number from 1 to 100"},
	} {
		rec := serve(srv, http.MethodGet, "/api/subnets"+tc.query, "")
		if rec.Code != http.StatusBadRequest || !strings.HasPrefix(rec.Body.String(), `{"error":"`+tc.message) {
			t.Errorf("%s: %d %s", tc.query, rec.Code, rec.Body)
		}
	}
}

func TestSubnetPages(t *testing.T) {
	srv, _ := subnetServer(t)
	for _, tc := range []struct {
		query                          string
		page, limit, totalPages, count int
	}{
		{"?limit=2", 1, 2, 3, 2},
		{"?limit=2&page=3", 3, 2, 3, 1},
		{"?limit=2&page=4", 4, 2, 3, 0},
		{"?limit=5", 1, 5, 1, 5},
		{"?limit=501", 1, 500, 1, 5},
		// (page-1)*limit overflows an int
		{fmt.Sprintf("?limit=500&page=%d", math.MaxInt), math.MaxInt, 500, 1, 0},
	} {
		a := getSubnets(t, srv, tc.query)
		if a.Page != tc.page || a.Limit != tc.limit || a.Total != 5 || a.TotalPages != tc.totalPages || len(a.Subnets) != tc.count || a.Subnets == nil {
			t.Errorf("%s: %+v", tc.query, a)
		}
	}
	all := subnetRanges(getSubnets(t, srv, ""))
	var pages []string
	for page := 1; page <= 3; page++ {
		pages = append(pages, subnetRanges(getSubnets(t, srv, fmt.Sprintf("?limit=2&page=%d", page))))
	}
	if got := strings.Join(pages, " "); got != all {
		t.Errorf("pages %s, all %s", got, all)
	}
}

func TestSubnetRequestsThatDINISRefuses(t *testing.T) {
	srv, _ := subnetServer(t)
	for _, query := range []string{
		"?page=0", "?page=-1", "?page=x", "?limit=0", "?limit=1.5", "?page=99999999999999999999",
		"?sort=Worst", "?sort=ip-asc", "?down=yes", "?down=1", "?down=TRUE",
	} {
		rec := serve(srv, http.MethodGet, "/api/subnets"+query, "")
		if rec.Code != http.StatusBadRequest || !strings.HasPrefix(rec.Body.String(), `{"error":"The query parameter `) {
			t.Errorf("%s: %d %s", query, rec.Code, rec.Body)
		}
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		if rec := serve(srv, method, "/api/subnets", ""); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: %d", method, rec.Code)
		}
	}
	if rec := serve(srv, http.MethodGet, "/api/subnets/other", ""); rec.Code != http.StatusNotFound {
		t.Errorf("unknown path: %d", rec.Code)
	}
	if rec := serve(srv, http.MethodGet, "/api/subnets/matrix", ""); rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), "[") {
		t.Errorf("matrix: %d %s", rec.Code, rec.Body)
	}
	srv.SetAPIToken("secret")
	if rec := serve(srv, http.MethodGet, "/api/subnets", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("without a token: %d", rec.Code)
	}
}

func TestSubnetListWithoutSubnets(t *testing.T) {
	srv, _, _ := startOnContent(t, `{"schemaVersion": 2, "cidrs": []}`)
	rec := serve(srv, http.MethodGet, "/api/subnets", "")
	if want := `{"limit":25,"page":1,"subnets":[],"total":0,"totalPages":0}` + "\n"; rec.Code != http.StatusOK || rec.Body.String() != want {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

// A count that started after the last change before a request is good for this request, also
// if hosts change all the time. Here a host changes during each count and before each
// request: the 7 requests that come during the first count share the second one.
func TestConcurrentSubnetRequestsShareACount(t *testing.T) {
	_, coord := subnetServer(t)
	var counts atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	arrived := make(chan struct{}, 8)
	coord.subnetCache.beforeLock = func() { arrived <- struct{}{} }
	coord.subnetCache.beforeCount = func() {
		first := counts.Add(1) == 1
		coord.invalidateSnapshots()
		if first {
			close(started)
			<-release
		}
	}
	var wg sync.WaitGroup
	// request starts a request and returns when it is before the lock of the cache
	request := func() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if rows := coord.subnetRows(); len(rows) != 5 {
				t.Errorf("%d rows", len(rows))
			}
		}()
		<-arrived
	}

	request()
	<-started
	for range 7 {
		coord.invalidateSnapshots()
		request()
	}
	close(release)
	wg.Wait()

	// The count that ran when the 7 requests came is too old for them. One more is for all.
	if n := counts.Load(); n != 2 {
		t.Errorf("%d counts for 8 requests, expected 2", n)
	}
}

// With the same address, the larger block comes first.
func TestSubnetSortByRangeWithTheSameAddress(t *testing.T) {
	srv, _, _ := startOnContent(t, `{"schemaVersion": 2, "settings": {"autoDiscovery": false}, "cidrs": [
		{"cidr": "10.20.0.0/24"}, {"cidr": "10.20.0.0/32"}, {"cidr": "10.20.0.0/16"}, {"cidr": "10.3.0.0/24"}]}`)
	want := "10.3.0.0/24 10.20.0.0/16 10.20.0.0/24 10.20.0.0/32"
	if got := subnetRanges(getSubnets(t, srv, "?sort=range")); got != want {
		t.Errorf("%s, expected %s", got, want)
	}
}

// DINIS counts the hosts one time for many requests, and again after a change. A sort of one
// request does not change the list of the next one.
func TestSubnetCountsAreCached(t *testing.T) {
	srv, coord := subnetServer(t)
	printer := func() int {
		a := getSubnets(t, srv, "?search=printer")
		return a.Subnets[0].Up
	}
	first := subnetRanges(getSubnets(t, srv, "?sort=range"))
	getSubnets(t, srv, "?sort=name")
	if again := subnetRanges(getSubnets(t, srv, "?sort=range")); again != first {
		t.Errorf("%s, then %s", first, again)
	}

	// No change of the state: the same counts while the cache is valid
	coord.subnetCache.mu.Lock()
	coord.subnetCache.expires = time.Now().Add(time.Hour)
	coord.subnetCache.mu.Unlock()
	coord.pinger.SetHosts(nil)
	if n := printer(); n != 1 {
		t.Errorf("%d hosts up before the change", n)
	}
	coord.invalidateSnapshots()
	if n := printer(); n != 0 {
		t.Errorf("%d hosts up after the change", n)
	}
	// And again after the time of the cache
	coord.pinger.SetHosts(map[string]*pinger.HostState{"198.51.100.7": {IP: "198.51.100.7", CIDR: "198.51.100.7/32", Status: pinger.StatusUp}})
	coord.subnetCache.mu.Lock()
	coord.subnetCache.expires = time.Now()
	coord.subnetCache.mu.Unlock()
	if n := printer(); n != 1 {
		t.Errorf("%d hosts up after the time of the cache", n)
	}
}

// A new name of a subnet is in the next answer.
func TestSubnetListAfterAChange(t *testing.T) {
	srv, _ := subnetServer(t)
	getSubnets(t, srv, "")
	if rec := serve(srv, http.MethodPut, "/api/cidrs", `{"cidr":"10.2.0.0/24","description":"frontend"}`); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if a := getSubnets(t, srv, "?search=frontend"); a.Total != 1 {
		t.Errorf("%+v", a)
	}
}

// hostsOf returns the IPs of an answer of GET /api/hosts with parameters, in its order.
func hostsOf(t *testing.T, srv *Server, query string) string {
	t.Helper()
	rec := serve(srv, http.MethodGet, "/api/hosts"+query, "")
	var answer struct {
		Total int                 `json:"total"`
		Hosts []*pinger.HostState `json:"hosts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("GET /api/hosts%s: %d %v: %s", query, rec.Code, err, rec.Body)
	}
	if answer.Total != len(answer.Hosts) || answer.Hosts == nil {
		t.Fatalf("%s: total %d, %d hosts", query, answer.Total, len(answer.Hosts))
	}
	var ips []string
	for _, h := range answer.Hosts {
		ips = append(ips, h.IP)
	}
	return strings.Join(ips, " ")
}

// hostFilterServer has the subnets web and Database. The hosts of web have their own names.
func hostFilterServer(t *testing.T) *Server {
	t.Helper()
	srv, coord, _ := startOnContent(t, subnetData)
	at := func(hour int) *time.Time {
		v := time.Date(2027, 1, 1, hour, 0, 0, 0, time.UTC)
		return &v
	}
	hosts := map[string]*pinger.HostState{}
	for ip, h := range map[string]pinger.HostState{
		"10.2.0.1":  {CIDR: "10.2.0.0/24", Alias: "alpha", Status: pinger.StatusUp},
		"10.2.0.2":  {CIDR: "10.2.0.0/24", Alias: "beta", Status: pinger.StatusDown, DownSince: at(2)},
		"10.2.0.3":  {CIDR: "10.2.0.0/24", Alias: "gamma", Status: pinger.StatusDown, DownSince: at(3)},
		"10.10.0.1": {CIDR: "10.10.0.0/24", Status: pinger.StatusDown, DownSince: at(1)},
		"10.10.0.2": {CIDR: "10.10.0.0/24", Status: pinger.StatusDown, DownSince: at(3)},
		"10.10.0.3": {CIDR: "10.10.0.0/24", Status: pinger.StatusExcluded, IsExcluded: true},
		"10.10.0.4": {CIDR: "10.10.0.0/24", Status: pinger.StatusPending},
	} {
		h.IP = ip
		hosts[ip] = &h
	}
	coord.pinger.SetHosts(nil)
	coord.pinger.SetHosts(hosts)
	return srv
}

func TestHostsSortByDownSince(t *testing.T) {
	srv := hostFilterServer(t)
	// Hosts without downSince come last, by IP. Equal times are by IP.
	for query, want := range map[string]string{
		"?sort=downsince-desc": "10.2.0.3 10.10.0.2 10.2.0.2 10.10.0.1 10.2.0.1 10.10.0.3 10.10.0.4",
		"?sort=downsince-asc":  "10.10.0.1 10.2.0.2 10.2.0.3 10.10.0.2 10.2.0.1 10.10.0.3 10.10.0.4",
	} {
		for _, suffix := range []string{"", "&lightweight=true"} {
			if got := hostsOf(t, srv, query+suffix); got != want {
				t.Errorf("%s%s: %s, expected %s", query, suffix, got, want)
			}
		}
	}
}

func TestHostsSearchBySubnetName(t *testing.T) {
	srv := hostFilterServer(t)
	for query, want := range map[string]string{
		// The hosts of web have their own names
		"?search=WEB":             "10.2.0.1 10.2.0.2 10.2.0.3",
		"?search=datab":           "10.10.0.1 10.10.0.2 10.10.0.3 10.10.0.4",
		"?search=web&status=down": "10.2.0.2 10.2.0.3",
		"?search=alpha":           "10.2.0.1",
		"?search=printer":         "",
		"?search=nothing":         "",

		// Spaces around the text, also from a paste, and upper-case or lower-case letters
		"?search=%20%20wEb%09":         "10.2.0.1 10.2.0.2 10.2.0.3",
		"?search=%C2%A0AlPhA%C2%A0":    "10.2.0.1",
		"?search=%2010.2.0.1%20":       "10.2.0.1",
		"?search=%2010.10.0.0%2F24%0A": "10.10.0.1 10.10.0.2 10.10.0.3 10.10.0.4",
	} {
		if got := hostsOf(t, srv, query); got != want {
			t.Errorf("%s: %s, expected %s", query, got, want)
		}
	}
}

func TestHostsSubnetFilter(t *testing.T) {
	srv := hostFilterServer(t)
	for query, want := range map[string]string{
		"?subnet=10.2.0.0/24":                     "10.2.0.1 10.2.0.2 10.2.0.3",
		"?subnet=%2010.2.0.0%2F24%20":             "10.2.0.1 10.2.0.2 10.2.0.3",
		"?subnet=10.10.0.0/24&status=down":        "10.10.0.1 10.10.0.2",
		"?subnet=10.10.0.0/24&search=0.4":         "10.10.0.4",
		"?subnet=10.2.0.0/24&sort=downsince-desc": "10.2.0.3 10.2.0.2 10.2.0.1",
		// The range must be the text of GET /api/subnets
		"?subnet=10.2.0.0":       "",
		"?subnet=10.2.0.9/24":    "",
		"?subnet=10.2.0.0/2":     "",
		"?subnet=web":            "",
		"?subnet=203.0.113.0/24": "",
	} {
		if got := hostsOf(t, srv, query); got != want {
			t.Errorf("%s: %s, expected %s", query, got, want)
		}
	}
	// Without a value, the parameter has no effect: the answer is the array of all hosts
	for _, query := range []string{"?subnet=", "?subnet=%20"} {
		if rec := serve(srv, http.MethodGet, "/api/hosts"+query, ""); !strings.HasPrefix(rec.Body.String(), "[{") {
			t.Errorf("%s: %.100s", query, rec.Body)
		}
	}
}

// Each host of a subnet of the list is a host of the filter with its range.
func TestSubnetFilterAgreesWithTheCounts(t *testing.T) {
	srv, _ := subnetServer(t)
	for _, s := range getSubnets(t, srv, "").Subnets {
		ips := strings.Fields(hostsOf(t, srv, "?subnet="+s.Range))
		if len(ips) != s.Up+s.Down+s.Pending+s.Excluded {
			t.Errorf("%s: %d hosts, counts %+v", s.Range, len(ips), s)
		}
	}
}
