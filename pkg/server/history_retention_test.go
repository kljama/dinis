package server

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"dinis/pkg/influxdb"
)

// retentionInflux is a stand-in for InfluxDB with the table of the databases. It records the
// window of each history query, in seconds.
type retentionInflux struct {
	mu        sync.Mutex
	databases string // the rows of system.databases; "" gives status 500
	lookups   int
	windows   []string
}

var queryWindow = regexp.MustCompile(`time >= now\(\) - INTERVAL '(\d+) seconds'`)

func (f *retentionInflux) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req map[string]string
	_ = json.NewDecoder(r.Body).Decode(&req)
	f.mu.Lock()
	defer f.mu.Unlock()
	if req["db"] == "_internal" {
		f.lookups++
		if f.databases == "" || !strings.Contains(req["q"], "database_name = 'dinis'") {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(f.databases))
		return
	}
	if m := queryWindow.FindStringSubmatch(req["q"]); m != nil {
		f.windows = append(f.windows, m[1])
	}
	_, _ = w.Write([]byte("[]"))
}

// The longest history window is the retention period of the database, also when DINIS does
// not set it. The answer has the window that DINIS used.
func TestHistoryWindowFollowsTheRetentionPeriod(t *testing.T) {
	row := func(ns string) string { return `[{"database_name":"dinis","retention_period_ns":` + ns + `}]` }
	const day = 86400
	for _, tt := range []struct {
		name       string
		databases  string
		configured int // retention days of the configuration, 0: not set
		window     string
		want       int // seconds
	}{
		{"7 days, 30-day window", row("604800000000000"), 7, "720h", 7 * day},
		{"new database, no value, 30-day window", row("604800000000000"), 0, "720h", 7 * day},
		{"7 days, 24-hour window", row("604800000000000"), 7, "24h", day},
		{"existing 60 days, no value", row("5184000000000000"), 0, "1440h", 60 * day},
		{"existing 90 days, no value", row("7776000000000000"), 0, "2160h", 90 * day},
		{"the database has a longer period than the value", row("5184000000000000"), 7, "1440h", 60 * day},
		{"no period", `[{"database_name":"dinis"}]`, 0, "9000h", 365 * day},
		{"no answer about the database, value", "", 7, "720h", 7 * day},
		{"no answer about the database, no value", "", 0, "1440h", 60 * day},
		{"no database, value", "[]", 14, "720h", 14 * day},
		{"too many days for a duration", "", math.MaxInt, "1440h", 60 * day},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv, coord, cleanup := setupTestServer(t)
			defer cleanup()
			stub := &retentionInflux{databases: tt.databases}
			influx := httptest.NewServer(stub)
			defer influx.Close()
			coord.SetInfluxDB(nil, influxdb.NewQuerier(influxdb.Config{URL: influx.URL, Bucket: "dinis"}), tt.configured)

			rec := serve(srv, http.MethodGet, "/api/hosts/127.0.0.1/history?window="+tt.window, "")
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d %s", rec.Code, rec.Body.String())
			}
			serve(srv, http.MethodGet, "/api/hosts/192.0.2.1/history?window="+tt.window, "")

			stub.mu.Lock()
			defer stub.mu.Unlock()
			want := itoa(int64(tt.want))
			if len(stub.windows) != 2 || stub.windows[0] != want || stub.windows[1] != want {
				t.Errorf("expected 2 queries of %s seconds, got %v", want, stub.windows)
			}
			if stub.lookups != 1 {
				t.Errorf("expected 1 request for the retention period in a minute, got %d", stub.lookups)
			}
			if got, want := rec.Header().Get("X-History-Window"), (time.Duration(tt.want) * time.Second).String(); got != want {
				t.Errorf("expected the header X-History-Window %q, got %q", want, got)
			}
		})
	}
}
