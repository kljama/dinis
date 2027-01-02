package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	sixtyDays = `[{"database_name":"dinis","retention_period_ns":5184000000000000}]`
	noPeriod  = `[{"database_name":"dinis"}]`
)

// oneLoopbackTarget is a data file with one target on the loopback address, which DINIS
// probes each second. Thus DINIS soon has a probe result, and it then does the setup of the
// database.
const oneLoopbackTarget = `{"schemaVersion":2,
"cidrs":[{"cidr":"127.0.0.1/32","enabled":true,"includeNetAndBcast":true}],
"settings":{"intervalSec":1,"timeoutMs":500,"autoDiscovery":false,"discoveryIntervalMin":0}}`

// databaseRequests starts DINIS with a stand-in for InfluxDB that says that the database
// exists, or not. databases is its answer for the table of the databases. It returns the requests to change databases that came before the first
// write, in the form "METHOD retention_period", and the log of DINIS.
func databaseRequests(t *testing.T, exists bool, databases string, env, args []string) ([]string, string) {
	t.Helper()
	var mu sync.Mutex
	var requests []string
	written := make(chan struct{})
	var once sync.Once
	influx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/api/v3/query_sql":
			_, _ = w.Write([]byte(databases))
		case "/api/v3/configure/database":
			var body struct {
				Retention string `json:"retention_period"`
			}
			_ = json.Unmarshal(raw, &body)
			mu.Lock()
			requests = append(requests, r.Method+" "+body.Retention)
			mu.Unlock()
			if exists && r.Method == http.MethodPost {
				w.WriteHeader(http.StatusConflict)
			}
		case "/api/v3/write_lp":
			w.WriteHeader(http.StatusNoContent)
			once.Do(func() { close(written) })
		}
	}))
	t.Cleanup(influx.Close)

	dataPath := filepath.Join(t.TempDir(), "dinis.json")
	if err := os.WriteFile(dataPath, []byte(oneLoopbackTarget), 0600); err != nil {
		t.Fatal(err)
	}
	d := startDINISWithEnv(t, append([]string{"INFLUXDB3_URL=" + influx.URL}, env...),
		append([]string{"-host", "127.0.0.1", "-port", "0", "-data", dataPath}, args...)...)
	select {
	case <-written:
	case <-time.After(20 * time.Second):
		t.Fatalf("no write to InfluxDB after 20 seconds: %s", d.output())
	}
	// The line of a database that DINIS does not change can come after the write
	for deadline := time.Now().Add(5 * time.Second); exists && (len(env) == 0 || env[0] == "INFLUXDB3_RETENTION_DAYS=") && len(args) == 0 &&
		!strings.Contains(d.output(), `Database "dinis" is there`) && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	d.stop()
	mu.Lock()
	defer mu.Unlock()
	return slices.Clone(requests), d.output()
}

// Without a value for the retention days, a new database gets 7 days, and DINIS does not
// change an existing database: an update must not delete data. With a value, DINIS applies it
// also to an existing database.
func TestStartSetsTheRetentionPeriod(t *testing.T) {
	const keeps = `Database "dinis" is there. DINIS does not change its retention period`
	const unlimited = `Database "dinis" is there and has no retention period: InfluxDB keeps all data. ` +
		`DINIS does not change it. To set a period, set INFLUXDB3_RETENTION_DAYS or -influxdb-retention-days, ` +
		`and start DINIS again (with Docker Compose: docker compose up -d, because docker compose restart does not read .env again). ` +
		`InfluxDB then deletes the data that is not in the period`
	for _, tc := range []struct {
		name   string
		exists bool
		env    []string
		args   []string
		want   []string
		keeps  bool // the log says that the database keeps its retention period
		start  string
	}{
		{"no value, new database", false, nil, nil, []string{"POST 7d"}, false,
			"retention: not set, 7 days for a new database)"},
		{"no value, existing database", true, nil, nil, []string{"POST 7d"}, true,
			"retention: not set, 7 days for a new database)"},
		{"empty variable, existing database", true, []string{"INFLUXDB3_RETENTION_DAYS="}, nil, []string{"POST 7d"}, true,
			"retention: not set, 7 days for a new database)"},
		{"variable, existing database", true, []string{"INFLUXDB3_RETENTION_DAYS=30"}, nil, []string{"POST 30d", "PUT 30d"}, false,
			"retention: 30 days)"},
		{"variable with the default, existing database", true, []string{"INFLUXDB3_RETENTION_DAYS=7"}, nil, []string{"POST 7d", "PUT 7d"}, false,
			"retention: 7 days)"},
		{"flag with the default, existing database", true, nil, []string{"-influxdb-retention-days", "7"}, []string{"POST 7d", "PUT 7d"}, false,
			"retention: 7 days)"},
		{"variable 0", true, []string{"INFLUXDB3_RETENTION_DAYS=0"}, nil, nil, false,
			"retention: 0 days)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, log := databaseRequests(t, tc.exists, sixtyDays, tc.env, tc.args)
			if !slices.Equal(got, tc.want) {
				t.Errorf("expected the database requests %q, got %q", tc.want, got)
			}
			if n := strings.Count(log, keeps); tc.keeps != (n == 1) || n > 1 {
				t.Errorf("expected the line %q: %v, got %d lines: %s", keeps, tc.keeps, n, log)
			}
			if !strings.Contains(log, tc.start) {
				t.Errorf("expected %q in the log: %s", tc.start, log)
			}
			if strings.Contains(log, unlimited) {
				t.Errorf("the database has a retention period, but the log says that it has none: %s", log)
			}
		})
	}
}

// The log line of a database that DINIS does not change says if it has no retention period,
// and how to set one. Such a database grows without a limit.
func TestStartSaysThatADatabaseHasNoRetentionPeriod(t *testing.T) {
	const unlimited = `Database "dinis" is there and has no retention period: InfluxDB keeps all data. ` +
		`DINIS does not change it. To set a period, set INFLUXDB3_RETENTION_DAYS or -influxdb-retention-days, ` +
		`and start DINIS again (with Docker Compose: docker compose up -d, because docker compose restart does not read .env again). ` +
		`InfluxDB then deletes the data that is not in the period`
	got, log := databaseRequests(t, true, noPeriod, nil, nil)
	if !slices.Equal(got, []string{"POST 7d"}) {
		t.Errorf("expected only the request to make the database, got %q", got)
	}
	if strings.Count(log, unlimited) != 1 {
		t.Errorf("expected the line %q one time: %s", unlimited, log)
	}
}

// If DINIS cannot read the retention period of the database, the longest history window is the
// one of the value. Without a value, it is not the 7 days of a new database: the database that
// is there can have more data.
func TestStartKeepsTheLongWindowsIfItCannotReadThePeriod(t *testing.T) {
	influx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if body, _ := io.ReadAll(r.Body); strings.Contains(string(body), `"db":"_internal"`) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte("[]"))
	}))
	defer influx.Close()
	for _, tc := range []struct {
		name string
		env  []string
		want string
	}{
		{"no value", nil, "1440h0m0s"},
		{"value", []string{"INFLUXDB3_RETENTION_DAYS=14"}, "336h0m0s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataPath := filepath.Join(t.TempDir(), "dinis.json")
			if err := os.WriteFile(dataPath, []byte(noTargets), 0600); err != nil {
				t.Fatal(err)
			}
			d := startDINISWithEnv(t, append([]string{"INFLUXDB3_URL=" + influx.URL}, tc.env...),
				"-host", "127.0.0.1", "-port", "0", "-data", dataPath)
			client := &http.Client{Timeout: 5 * time.Second}
			defer client.CloseIdleConnections()
			resp, err := client.Get(d.url + "/api/hosts/192.0.2.9/history?window=1440h")
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if got := resp.Header.Get("X-History-Window"); resp.StatusCode != http.StatusOK || got != tc.want {
				t.Errorf("expected 200 with the window %q, got %d with %q", tc.want, resp.StatusCode, got)
			}
			d.stop()
		})
	}
}
