package influxdb

import (
	"bytes"
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The answer to the setup of the database can come from another server (a proxy, a wrong
// URL). Its text is in quotes and has a maximum length in the log: a line break in it must
// not start a new line, which looks like a line of DINIS.
func TestSetupAnswerStaysInOneLogLine(t *testing.T) {
	const forged = "[INFLUXDB] forged line"
	for _, tt := range []struct {
		name   string
		status int
		text   string
		want   string
	}{
		{"InfluxDB fails", http.StatusInternalServerError, "no disk\n" + forged,
			`Database setup failed, data stays buffered: status 500: "no disk\n[INFLUXDB] forged line"`},
		{"InfluxDB refuses the setup", http.StatusBadRequest, "no\r\n" + forged,
			`(status 400: "no\r\n[INFLUXDB] forged line"); writing without it`},
		{"no text", http.StatusBadRequest, "", `(status 400: "the answer has no text"); writing without it`},
		{"long text", http.StatusInternalServerError, strings.Repeat("x", 400),
			`status 500: "` + strings.Repeat("x", 300) + `..."`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v3/configure/database" {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.text)
			}))
			defer srv.Close()

			var logged bytes.Buffer
			before := log.Writer()
			log.SetOutput(&logged)
			defer log.SetOutput(before)

			w := NewWriter(Config{URL: srv.URL, Bucket: "dinis", RetentionPeriod: "60d", FlushInterval: time.Hour})
			w.WriteProbe("10.0.0.1", "", "", 1, true, time.Now())
			w.flushWithContext(context.Background(), 1)
			w.Stop()

			if !strings.Contains(logged.String(), tt.want) {
				t.Errorf("expected the log to have %s, got: %s", tt.want, logged.String())
			}
			for _, line := range strings.Split(logged.String(), "\n") {
				if strings.HasPrefix(line, forged) {
					t.Errorf("the text of the server starts a log line: %s", logged.String())
				}
			}
		})
	}
}
