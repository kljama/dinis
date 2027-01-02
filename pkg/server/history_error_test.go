package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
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
			"No history: the request to InfluxDB failed (connection refused)", strings.TrimPrefix(closed.URL, "http://")},
		{"user name in the URL", strings.Replace(closed.URL, "http://", "http://dbuser:dbpass@", 1),
			"No history: the request to InfluxDB failed (connection refused)", "connection refused"},
		{"password with a #", "http://dbuser:20261231#dbpass@influxdb3:8181",
			"No history: the URL of InfluxDB in the configuration of DINIS is not valid", "the URL of InfluxDB is not valid"},
		{"password with a /", "http://dbuser:20261231/dbpass@influxdb3:8181",
			"No history: the URL of InfluxDB in the configuration of DINIS is not valid", "the URL of InfluxDB is not valid"},
		{"password with a ?", "http://dbuser:20261231?dbpass@influxdb3:8181",
			"No history: the URL of InfluxDB in the configuration of DINIS is not valid", "the URL of InfluxDB is not valid"},
		{"invalid URL with a password", "http://dbuser:dbpass@127.0.0.1:81 81",
			"No history: the URL of InfluxDB in the configuration of DINIS is not valid", "the URL of InfluxDB is not valid"},
		{"URL with no scheme", "dbuser:dbpass@influxdb3:8181",
			"No history: the URL of InfluxDB in the configuration of DINIS is not valid", "the URL of InfluxDB is not valid"},
		{"URL with a wrong scheme", "htp://dbuser:dbpass@influxdb3:8181",
			"No history: the URL of InfluxDB in the configuration of DINIS is not valid", "the URL of InfluxDB is not valid"},
		{"URL with one slash", "http:/dbuser:dbpass@influxdb3:8181",
			"No history: the URL of InfluxDB in the configuration of DINIS is not valid", "the URL of InfluxDB is not valid"},
		{"no valid token", influx(401, `{"error": "internal-text"}`),
			"No history: InfluxDB did not get a valid token from DINIS (status 401)", "internal-text"},
		{"file limit", influx(500, "internal-text: exceeding the file limit"),
			"No history: too many files for InfluxDB in this window. Select a shorter window.", "internal-text"},
		{"other status", influx(502, "internal-text\nsecond line"),
			"No history: InfluxDB returned an error (status 502)", `internal-text\nsecond line`},
		{"not JSON", influx(200, "<html>internal-text</html>"),
			"No history: DINIS cannot read the answer of InfluxDB", "invalid InfluxDB response"},
		{"answer that stops in the middle", influx(200, `[{"bucket_s": 1`),
			"No history: DINIS cannot read the answer of InfluxDB", "invalid InfluxDB response"},
		{"long answer that is not HTTP", notHTTP(t),
			"No history: the request to InfluxDB failed", "malformed HTTP response"},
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
			for _, line := range lines {
				if len(line) > maxLoggedHistoryError+100 {
					t.Errorf("the log line has %d bytes", len(line))
				}
			}
			// The user name and the parts of the password of the URLs
			for _, secret := range []string{"dbuser", "dbpass", "20261231"} {
				if strings.Contains(logged.String(), secret) {
					t.Errorf("the log has %q of the URL: %s", secret, logged.String())
				}
			}
		})
	}
}

// notHTTP starts a server that answers with a long line that is not HTTP.
func notHTTP(t *testing.T) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_, _ = conn.Read(make([]byte, 4096)) // the request
			// No space: with one, the error of net/http has only the text before it
			_, _ = conn.Write([]byte(strings.Repeat("internal-text", 200) + "\r\n\r\n"))
			_ = conn.Close()
		}
	}()
	return "http://" + listener.Addr().String()
}

// The error of a host name that DNS does not know has the name and the address of the DNS
// server. The test makes the error itself: it does not depend on the DNS of the computer.
func TestHistoryErrorAnswerForAnUnknownHost(t *testing.T) {
	err := fmt.Errorf("%w: %w", influxdb.ErrRequestFailed, &net.OpError{Op: "dial", Net: "tcp",
		Err: &net.DNSError{Err: "no such host", Name: "influxdb3.internal", Server: "192.0.2.53:53", IsNotFound: true}})
	if got, want := historyErrorAnswer(err), "No history: DINIS cannot find the address of the InfluxDB host"; got != want {
		t.Errorf("expected %q, got %q", want, got)
	}
}

// The request to InfluxDB stops after a time limit, before the answer or in its middle. The
// answer of DINIS names this cause.
func TestHistoryErrorAnswerForATimeout(t *testing.T) {
	release := make(chan struct{})
	for _, start := range []string{"", `[{"bucket_s": 1`} {
		influx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if start != "" {
				_, _ = w.Write([]byte(start))
				_ = http.NewResponseController(w).Flush()
			}
			<-release
		}))
		defer influx.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		q := influxdb.NewQuerier(influxdb.Config{URL: influx.URL, Bucket: "dinis"})
		_, err := q.HostHistory(ctx, "192.0.2.9", 24*time.Hour, time.Hour)
		if err == nil {
			t.Error("expected an error after the time limit")
			continue // not Fatal: the servers stop only after close(release)
		}
		if got, want := historyErrorAnswer(err), "No history: InfluxDB did not answer in time"; got != want {
			t.Errorf("answer that starts with %q: expected %q for %v, got %q", start, want, err, got)
		}
	}
	close(release)
}

// A client can close its connection while InfluxDB works, for example when the user closes
// the page. This is not an error of InfluxDB, so the log gets no line.
func TestHistoryRequestThatTheClientStopsIsNotLogged(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	ctx, cancel := context.WithCancel(context.Background())
	release := make(chan struct{})
	influx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]string
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req["db"] == "_internal" {
			_, _ = w.Write([]byte("[]")) // the request for the retention period
			return
		}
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
