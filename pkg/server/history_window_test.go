package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dinis/pkg/influxdb"
	"dinis/pkg/timeseries"
)

// windowOfSummary returns the field maxHistoryWindowSec of GET /api/summary, and false if
// the summary does not have it.
func windowOfSummary(t *testing.T, srv *Server) (int64, bool) {
	t.Helper()
	rec := serve(srv, http.MethodGet, "/api/summary", "")
	var fields map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &fields); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("%d %v: %s", rec.Code, err, rec.Body)
	}
	v, ok := fields["maxHistoryWindowSec"].(float64)
	return int64(v), ok
}

func TestSummaryHasTheHistoryWindowOfTheMemory(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	want := int64(timeseries.HourRollupRetention) * 3600
	if got, ok := windowOfSummary(t, srv); !ok || got != want || want != 30*86400 {
		t.Errorf("%d %v, expected %d", got, ok, want)
	}
}

func windowServer(t *testing.T, databases string, configured int) (*Server, *Coordinator, *retentionInflux) {
	t.Helper()
	srv, coord, cleanup := setupTestServer(t)
	t.Cleanup(cleanup)
	stub := &retentionInflux{databases: databases}
	influx := httptest.NewServer(stub)
	t.Cleanup(influx.Close)
	coord.SetInfluxDB(nil, influxdb.NewQuerier(influxdb.Config{URL: influx.URL, Bucket: "dinis"}), configured)
	return srv, coord, stub
}

func lookups(stub *retentionInflux) int {
	stub.mu.Lock()
	defer stub.mu.Unlock()
	return stub.lookups
}

func waitForWindow(t *testing.T, srv *Server, want int64) {
	t.Helper()
	waitUntil(t, "the window in the summary", func() bool {
		got, ok := windowOfSummary(t, srv)
		return ok && got == want
	})
}

// With the InfluxDB export, the window is the one of the history requests. Many requests
// for the summary make one request to InfluxDB in a minute.
func TestSummaryHasTheHistoryWindowOfTheDatabase(t *testing.T) {
	for _, tc := range []struct {
		name, databases string
		configured      int
		want            int64
	}{
		{"7 days", `[{"database_name":"dinis","retention_period_ns":604800000000000}]`, 60, 7 * 86400},
		{"no period", `[{"database_name":"dinis"}]`, 0, 365 * 86400},
		{"no answer about the database", "", 14, 14 * 86400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, stub := windowServer(t, tc.databases, tc.configured)
			waitForWindow(t, srv, tc.want)
			for range 20 {
				if got, ok := windowOfSummary(t, srv); !ok || got != tc.want {
					t.Fatalf("%d %v", got, ok)
				}
			}
			if n := lookups(stub); n != 1 {
				t.Errorf("%d requests to InfluxDB, expected 1", n)
			}
		})
	}
}

// After a history request, the summary has the window with no request of its own.
func TestSummaryUsesTheWindowOfAHistoryRequest(t *testing.T) {
	srv, _, stub := windowServer(t, `[{"database_name":"dinis","retention_period_ns":604800000000000}]`, 0)
	serve(srv, http.MethodGet, "/api/hosts/192.0.2.1/history?window=24h", "")
	if got, ok := windowOfSummary(t, srv); !ok || got != 7*86400 {
		t.Errorf("%d %v", got, ok)
	}
	if n := lookups(stub); n != 1 {
		t.Errorf("%d requests to InfluxDB, expected 1", n)
	}
}

// The summary does not wait for InfluxDB. Without an answer from InfluxDB yet, it does not
// have the field. After a minute, it gives the last value while DINIS reads the new one.
func TestSummaryDoesNotWaitForInfluxDB(t *testing.T) {
	stub := &retentionInflux{databases: `[{"database_name":"dinis","retention_period_ns":604800000000000}]`}
	gate := make(chan struct{})
	influx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-gate
		stub.ServeHTTP(w, r)
	}))
	defer influx.Close()
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	coord.SetInfluxDB(nil, influxdb.NewQuerier(influxdb.Config{URL: influx.URL, Bucket: "dinis"}), 0)
	released := false
	defer func() {
		if !released {
			close(gate)
		}
	}()

	quick := func() (int64, bool) {
		t.Helper()
		start := time.Now()
		got, ok := windowOfSummary(t, srv)
		if d := time.Since(start); d > 2*time.Second {
			t.Fatalf("the summary waited %v", d)
		}
		return got, ok
	}
	for range 3 {
		if got, ok := quick(); ok {
			t.Fatalf("before the answer of InfluxDB: %d", got)
		}
	}
	select {
	case gate <- struct{}{}:
	case <-time.After(5 * time.Second):
		t.Fatal("DINIS sent no request to InfluxDB")
	}
	waitForWindow(t, srv, 7*86400)

	stub.mu.Lock()
	stub.databases = `[{"database_name":"dinis","retention_period_ns":5184000000000000}]`
	stub.mu.Unlock()
	coord.retention.mu.Lock()
	coord.retention.expires = time.Now() // the minute ends
	coord.retention.mu.Unlock()
	for range 3 {
		if got, ok := quick(); !ok || got != 7*86400 {
			t.Fatalf("while DINIS reads the period: %d %v", got, ok)
		}
	}
	close(gate)
	released = true
	waitForWindow(t, srv, 60*86400)
	if n := lookups(stub); n != 2 {
		t.Errorf("%d requests to InfluxDB, expected 2", n)
	}
}

// The dashboard replaces its summary with each event summary_update: the first event and
// the events after it have the field too.
func TestSummaryEventsHaveTheHistoryWindow(t *testing.T) {
	// No target: the started engine sends no probe
	srv, coord, _ := startOnContent(t, `{"schemaVersion": 2, "settings": {"autoDiscovery": false}, "cidrs": []}`)
	coord.Start()
	web := httptest.NewServer(srv)
	defer web.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, web.URL+"/api/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	events, event := 0, ""
	lines := bufio.NewScanner(res.Body)
	for events < 2 && lines.Scan() {
		if name, ok := strings.CutPrefix(lines.Text(), "event: "); ok {
			event = name
		}
		if data, ok := strings.CutPrefix(lines.Text(), "data: "); ok && event == "summary_update" {
			events++
			if !strings.Contains(data, `"maxHistoryWindowSec":2592000`) {
				t.Errorf("event %d: %s", events, data)
			}
		}
	}
	if events != 2 {
		t.Fatalf("%d events summary_update: %v", events, lines.Err())
	}
}
