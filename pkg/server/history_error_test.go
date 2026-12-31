package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dinis/pkg/influxdb"
)

// maxChartMessage is the number of characters that the chart of the dashboard shows
// (drawChartMessage in app.js, with a canvas of 600 pixels).
const maxChartMessage = 85

const historyPath = "/api/hosts/192.0.2.9/history?window=24h"

// The answer for a history that InfluxDB does not give has the cause, but not the address of
// InfluxDB and not the text of its answer. The log has them.
func TestHistoryErrorAnswerHasNoInternalData(t *testing.T) {
	influx := func(status int, body string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()

	tests := []struct {
		name, url, answer, logged string
	}{
		{"no listener", closed.URL,
			"No history: the request to InfluxDB failed (connection refused)", closed.URL},
		{"user name in the URL", strings.Replace(closed.URL, "http://", "http://dbuser:dbpass@", 1),
			"No history: the request to InfluxDB failed (connection refused)", "dbuser"},
		{"unknown host name", "http://influxdb3.invalid:8181",
			"No history: DINIS cannot find the address of the InfluxDB host", "influxdb3.invalid"},
		{"wrong token", influx(401, `{"error": "internal-text"}`),
			"No history: InfluxDB did not accept the token of DINIS (status 401)", "internal-text"},
		{"file limit", influx(500, "internal-text: exceeding the file limit"),
			"No history: too many files for InfluxDB in this window. Select a shorter window.", "internal-text"},
		{"other status", influx(502, "internal-text\nsecond line"),
			"No history: InfluxDB returned an error (status 502)", `internal-text\nsecond line`},
		{"not JSON", influx(200, "<html>internal-text</html>"),
			"No history: DINIS cannot read the answer of InfluxDB", "invalid InfluxDB response"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, coord, cleanup := setupTestServer(t)
			defer cleanup()
			coord.SetInfluxDB(nil, influxdb.NewQuerier(influxdb.Config{URL: tt.url, Bucket: "dinis"}), 60)
			logged := captureLog(t)
			seen := 0

			rec := serve(srv, http.MethodGet, historyPath, "")
			var body struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusBadGateway {
				t.Fatalf("expected 502 with a JSON body, got %d %s", rec.Code, rec.Body.String())
			}
			if body.Error != tt.answer {
				t.Errorf("expected the answer %q, got %q", tt.answer, body.Error)
			}
			if len(body.Error) > maxChartMessage {
				t.Errorf("the chart shows %d characters, and the answer has %d", maxChartMessage, len(body.Error))
			}

			lines := newLines(logged, &seen)
			if len(lines) != 1 || !strings.Contains(lines[0], tt.logged) || !strings.Contains(lines[0], "192.0.2.9") {
				t.Errorf("expected one log line with the host and %q, got %q", tt.logged, lines)
			}
			if strings.Contains(logged.String(), "dbpass") {
				t.Errorf("the log has the password of the URL: %s", logged.String())
			}
		})
	}
}

// The request to InfluxDB stops after a time limit. The answer names this cause.
func TestHistoryErrorAnswerForATimeout(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	q := influxdb.NewQuerier(influxdb.Config{URL: "http://192.0.2.1:8181", Bucket: "dinis"})
	_, err := q.HostHistory(ctx, "192.0.2.9", 24*time.Hour, time.Hour)
	if err == nil {
		t.Fatal("expected an error after the time limit")
	}
	if got, want := historyErrorAnswer(err), "No history: InfluxDB did not answer in time"; got != want {
		t.Errorf("expected %q for %v, got %q", want, err, got)
	}
}

// A browser stops its request when the user selects another window. This is not an error of
// InfluxDB, so the log gets no line.
func TestHistoryRequestThatTheClientStopsIsNotLogged(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	ctx, cancel := context.WithCancel(context.Background())
	release := make(chan struct{})
	influx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel() // the client goes away while InfluxDB works
		<-release
	}))
	defer influx.Close()
	defer close(release)
	coord.SetInfluxDB(nil, influxdb.NewQuerier(influxdb.Config{URL: influx.URL, Bucket: "dinis"}), 60)
	logged := captureLog(t)
	seen := 0

	req := httptest.NewRequest(http.MethodGet, historyPath, nil).WithContext(ctx)
	srv.mux.ServeHTTP(httptest.NewRecorder(), req)
	if ctx.Err() == nil {
		t.Fatal("the request did not get to InfluxDB")
	}
	if lines := newLines(logged, &seen); len(lines) != 0 {
		t.Errorf("expected no log line, got %q", lines)
	}
}

// The dashboard asks again at each refresh. The log gets one line at once, and the others
// are in the count of the next line.
func TestHistoryErrorsDoNotFillTheLog(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	coord.SetInfluxDB(nil, influxdb.NewQuerier(influxdb.Config{URL: closed.URL, Bucket: "dinis"}), 60)
	logged := captureLog(t)
	seen := 0
	for range 20 {
		serve(srv, http.MethodGet, historyPath, "")
	}
	if lines := newLines(logged, &seen); len(lines) != 1 {
		t.Errorf("expected 1 log line for 20 errors, got %d: %q", len(lines), lines)
	}
	coord.Stop()
	if lines := newLines(logged, &seen); !strings.Contains(strings.Join(lines, "\n"), "19 more error(s)") {
		t.Errorf("expected the count of the other 19 errors when DINIS stops, got %q", lines)
	}
}
