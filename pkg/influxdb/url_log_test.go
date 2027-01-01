package influxdb

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The log lines of the writer give the cause of an error, but not the URL of InfluxDB with
// its user name and its password.
func TestWriterDoesNotLogTheURL(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	withUser := strings.Replace(closed.URL, "http://", "http://dbuser:dbpass@", 1)

	for _, tt := range []struct {
		name, url, retention, want string
	}{
		{"write", withUser, "", "[INFLUXDB] Write failed after retries: "},
		{"database setup", withUser, "60d", "[INFLUXDB] Database setup failed, data stays buffered: "},
		// main does not start with such a URL
		{"write with an invalid URL", "http://dbuser:dbpass@127.0.0.1:81 81", "",
			"[INFLUXDB] Failed to create request: the URL of InfluxDB is not valid"},
		{"database setup with an invalid URL", "http://dbuser:dbpass@127.0.0.1:81 81", "60d",
			"[INFLUXDB] Database setup failed, data stays buffered: the URL of InfluxDB is not valid"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var logged bytes.Buffer
			before := log.Writer()
			log.SetOutput(&logged)
			defer log.SetOutput(before)

			w := NewWriter(Config{URL: tt.url, Bucket: "dinis", RetentionPeriod: tt.retention, FlushInterval: time.Hour})
			w.WriteProbe("10.0.0.1", "", "", 1, true, time.Now())
			if w.flushWithContext(context.Background(), 1) {
				t.Error("expected the write to fail")
			}
			if w.Stats().BufferedBytes == 0 {
				t.Error("the writer did not keep the data")
			}
			w.Stop()

			if !strings.Contains(logged.String(), tt.want) {
				t.Errorf("expected the log to have %q, got: %s", tt.want, logged.String())
			}
			if tt.url == withUser && !strings.Contains(logged.String(), "connection refused") {
				t.Errorf("the log does not have the cause: %s", logged.String())
			}
			if strings.Contains(logged.String(), "dbuser") || strings.Contains(logged.String(), "dbpass") {
				t.Errorf("the log has the user name or the password of the URL: %s", logged.String())
			}
		})
	}
}
