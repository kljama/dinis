package server

import (
	"encoding/json"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"dinis/pkg/pinger"
	"dinis/pkg/store"
)

// A page number after the last page gives an empty page. Before, (page-1)*limit overflowed
// for a very large page number: the handler panicked on a negative slice index, or it
// returned the first page again.
func TestHostsPageBeyondTheEndIsEmpty(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	addStaticHosts(coord, "10.0.0.1", "10.0.0.2", "10.0.0.3")
	total := len(coord.pinger.GetAllHostsLite())
	if total < 5 {
		t.Fatalf("the test needs at least 5 hosts, got %d", total)
	}

	type page struct {
		Total      int                 `json:"total"`
		TotalPages int                 `json:"totalPages"`
		Hosts      []*pinger.HostState `json:"hosts"`
	}
	get := func(pageNo string) page {
		t.Helper()
		rec := serve(srv, http.MethodGet, "/api/hosts?limit=4&sort=ip-asc&page="+pageNo, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("page %s: expected 200, got %d: %s", pageNo, rec.Code, rec.Body.String())
		}
		var p page
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
			t.Fatalf("page %s: %v", pageNo, err)
		}
		if p.Total != total {
			t.Fatalf("page %s: expected total %d, got %d", pageNo, total, p.Total)
		}
		return p
	}

	if p := get("1"); len(p.Hosts) != 4 {
		t.Fatalf("page 1: expected 4 hosts, got %d", len(p.Hosts))
	}
	last := get("2")
	if len(last.Hosts) != total-4 {
		t.Fatalf("page 2: expected %d hosts, got %d", total-4, len(last.Hosts))
	}
	for _, pageNo := range []string{
		"3",
		"1000000",
		// The two numbers come from the largest int, so they are numbers for the handler with
		// an int of 64 bits and of 32 bits. With 64 bits, they are the same as before:
		// 4611686018427387905 and 9223372036854775807.
		strconv.Itoa(math.MaxInt/2 + 2), // (page-1)*4 wraps to 0
		strconv.Itoa(math.MaxInt),       // (page-1)*4 wraps to a negative number
	} {
		if p := get(pageNo); len(p.Hosts) != 0 {
			t.Errorf("page %s is after the last page: expected no hosts, got %d", pageNo, len(p.Hosts))
		}
	}
}

// DINIS refuses a query parameter that it cannot read with 400, and the answer names the
// parameter. Before, it used the default and said nothing: page=abc gave the first page, and
// window=7d (a Go duration has no unit for days) gave the history of 1 hour.
func TestQueryParameterThatDINISCannotReadIsRefused(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	addStaticHosts(coord, "10.0.0.1")

	// In a query, a plus sign is a space, so "+1" is " 1"
	wrongNumbers := []string{"abc", "0", "-1", "1.5", "+1", "%201", "0x10", "99999999999999999999"}
	wrongWindows := []string{"7d", "24", "0", "0s", "-1h", "abc", "%201h"}
	for _, tc := range []struct {
		url, name string
		values    []string
	}{
		{"/api/hosts?page=", "page", wrongNumbers},
		{"/api/hosts?limit=", "limit", wrongNumbers},
		{"/api/hosts?page=1&lightweight=true&limit=", "limit", wrongNumbers},
		{"/api/outliers?limit=", "limit", wrongNumbers},
		{"/api/alerts/history?limit=", "limit", wrongNumbers},
		{"/api/hosts/10.0.0.1/history?window=", "window", wrongWindows},
	} {
		for _, value := range tc.values {
			rec := serve(srv, http.MethodGet, tc.url+value, "")
			var answer struct {
				Error string `json:"error"`
			}
			err := json.Unmarshal(rec.Body.Bytes(), &answer)
			if want := "The query parameter " + tc.name + " must be "; rec.Code != http.StatusBadRequest || err != nil || !strings.HasPrefix(answer.Error, want) {
				t.Errorf("GET %s%s: expected 400 and an error that starts with %q, got %d: %.200s", tc.url, value, want, rec.Code, rec.Body.String())
			}
		}
	}
}

// A parameter with no value is the same as no parameter: the dashboard sends "search=". A
// limit over the maximum gives the maximum.
func TestQueryParameterDefaultsAndMaximum(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	addStaticHosts(coord, "10.0.0.1")

	for _, tc := range []struct {
		query       string
		page, limit int
	}{
		{"sort=status", 1, 50},
		{"page=&limit=&sort=status", 1, 50},
		{"page=2&limit=1", 2, 1},
		{"page=%2B2&limit=007", 2, 7}, // the same numbers as before
		{"limit=500", 1, 500},
		{"limit=501", 1, 500},
	} {
		rec := serve(srv, http.MethodGet, "/api/hosts?"+tc.query, "")
		var got struct{ Page, Limit int }
		if err := json.Unmarshal(rec.Body.Bytes(), &got); rec.Code != http.StatusOK || err != nil || got.Page != tc.page || got.Limit != tc.limit {
			t.Errorf("GET /api/hosts?%s: expected 200, page %d and limit %d, got %d, page %d and limit %d (%v)", tc.query, tc.page, tc.limit, rec.Code, got.Page, got.Limit, err)
		}
	}
	for _, url := range []string{
		"/api/outliers", "/api/outliers?limit=", "/api/outliers?limit=501",
		"/api/alerts/history", "/api/alerts/history?limit=", "/api/alerts/history?limit=501",
		"/api/hosts/10.0.0.1/history", "/api/hosts/10.0.0.1/history?window=",
		"/api/hosts/10.0.0.1/history?window=30m", "/api/hosts/10.0.0.1/history?window=1h30m",
	} {
		if rec := serve(srv, http.MethodGet, url, ""); rec.Code != http.StatusOK {
			t.Errorf("GET %s: expected 200, got %d: %.200s", url, rec.Code, rec.Body.String())
		}
	}
}

// A row that the CSV reader cannot parse is reported as invalid, also when the error is in
// its first column. Before, the import asked the reader for the position of a field that it
// did not have, and the handler panicked.
func TestHostImportReportsRowWithUnreadableFirstColumn(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	addStaticHosts(coord, "10.0.0.1", "10.0.0.2", "10.0.0.3")

	csvData := "ip,alias\n" +
		"10.0.0.1,core switch\n" +
		"10.0.0.2\"x,bare quote in the first column\n" +
		"\"10.0.0.3\"y,text after a quoted first column\n" +
		"10.0.0.3,ok \"quote\" in the second column\n"
	rec := serve(srv, http.MethodPost, "/api/hosts/import?dryRun=true", csvData)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var res HostImportResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Rows != 1 || res.Updated != 1 {
		t.Errorf("expected 1 readable row that updates 1 host, got rows=%d updated=%d", res.Rows, res.Updated)
	}
	if res.InvalidN != 3 || len(res.Invalid) != 3 {
		t.Fatalf("expected 3 invalid rows, got %d: %v", res.InvalidN, res.Invalid)
	}
	for i, wantLine := range []string{"line 3:", "line 4:", "line 5:"} {
		if !strings.HasPrefix(res.Invalid[i], wantLine) {
			t.Errorf("invalid[%d]: expected the prefix %q, got %q", i, wantLine, res.Invalid[i])
		}
	}
}

// discoveryIntervalMin has an upper limit. Without it, a very large value overflowed the
// duration to a negative number: the next run was in the past, and DINIS started a full
// sweep each minute.
func TestDiscoveryIntervalHasUpperLimit(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	rec := serve(srv, http.MethodPut, "/api/settings", `{"discoveryIntervalMin": 200000000}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var got store.AppSettings
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.DiscoveryIntervalMin != maxDiscoveryIntervalMin {
		t.Errorf("expected discoveryIntervalMin to be limited to %d, got %d", maxDiscoveryIntervalMin, got.DiscoveryIntervalMin)
	}
	if saved := coord.store.GetSettings().DiscoveryIntervalMin; saved != maxDiscoveryIntervalMin {
		t.Errorf("expected the saved value %d, got %d", maxDiscoveryIntervalMin, saved)
	}

	for _, minutes := range []int{1, 240, maxDiscoveryIntervalMin, 200000000, math.MaxInt} {
		if d := discoveryInterval(minutes); d <= 0 || d > time.Duration(maxDiscoveryIntervalMin)*time.Minute {
			t.Errorf("discoveryInterval(%d) = %v: expected a positive duration up to the limit", minutes, d)
		}
	}
}

// A value over the limit in the data file (written by hand or by an older version) does not
// put the next run in the past. At the start, DINIS brings the value into its range: the
// discovery status and the store have the limit. updateNextRunUnsafe also limits a value
// that is over the limit, so the test also gives it the largest int. The next run must be
// the last full sweep plus the limit, to the nanosecond. Without the limit, the duration of
// the largest int overflows to a negative number, with an int of 64 bits and of 32 bits.
//
// The value of the file fits an int of 32 bits, so the test also runs on such a platform.
func TestDiscoveryIntervalFromDataFileIsLimited(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dinis.json")
	raw := `{"schemaVersion":2,"settings":{"discoveryIntervalMin":2000000000,"intervalSec":60,"timeoutMs":1000,"failThreshold":2,"concurrency":10,"maxMetricHosts":10000}}`
	if err := os.WriteFile(path, []byte(raw), 0644); err != nil {
		t.Fatal(err)
	}
	st, err := store.NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	coord := NewCoordinator(st)
	defer coord.Stop()

	if got := coord.GetDiscoveryStatus().IntervalMin; got != maxDiscoveryIntervalMin {
		t.Errorf("expected the interval of the status to be limited to %d, got %d", maxDiscoveryIntervalMin, got)
	}
	inStore := st.GetSettings().DiscoveryIntervalMin
	if inStore != maxDiscoveryIntervalMin {
		t.Errorf("expected the interval of the store to be limited to %d, got %d", maxDiscoveryIntervalMin, inStore)
	}
	now := time.Now()
	want := now.Add(time.Duration(maxDiscoveryIntervalMin) * time.Minute)
	for _, intervalMin := range []int{inStore, math.MaxInt} {
		coord.discMu.Lock()
		coord.lastFullSweep = now
		coord.updateNextRunUnsafe(intervalMin)
		next := coord.discoveryStatus.NextRun
		coord.discMu.Unlock()
		if next == nil || !next.Equal(want) {
			t.Errorf("updateNextRunUnsafe(%d): expected the next run %d minutes after the last full sweep (%v), got %v", intervalMin, maxDiscoveryIntervalMin, want, next)
		}
	}
}

// The history of a host without data is an empty JSON array, not null, for the minute
// rollups and for the hour rollups.
func TestHostHistoryWithoutDataIsJSONArray(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	addStaticHosts(coord, "10.0.0.1")

	for _, url := range []string{
		"/api/hosts/10.0.0.1/history?window=1h",
		"/api/hosts/10.0.0.1/history?window=24h",
		"/api/hosts/203.0.113.9/history?window=1h", // not monitored
	} {
		rec := serve(srv, http.MethodGet, url, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: expected 200, got %d", url, rec.Code)
		}
		if body := strings.TrimSpace(rec.Body.String()); body != "[]" {
			t.Errorf("%s: expected an empty JSON array, got %q", url, body)
		}
	}
}
