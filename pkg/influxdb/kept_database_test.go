package influxdb

import (
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// keptLog collects the log lines of a test.
type keptLog struct {
	mu   sync.Mutex
	text strings.Builder
}

func (l *keptLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

func (l *keptLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

// hangingPeriod returns a writer for a database that is there and that DINIS does not change,
// and an InfluxDB that does not answer the request for the retention period. written gets the
// body of each write.
func hangingPeriod(t *testing.T) (w *Writer, written chan string, logged *keptLog) {
	t.Helper()
	written = make(chan string, 10)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/api/v3/configure/database":
			rw.WriteHeader(http.StatusConflict)
		case "/api/v3/query_sql":
			select {
			case <-release:
			case <-r.Context().Done():
			}
		case "/api/v3/write_lp":
			written <- string(body)
			rw.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) }) // before Close: it waits for the requests

	logged = &keptLog{}
	before := log.Writer()
	log.SetOutput(logged)
	t.Cleanup(func() { log.SetOutput(before) })

	return NewWriter(Config{URL: srv.URL, Bucket: "dinis", RetentionPeriod: "7d", KeepExisting: true, FlushInterval: time.Hour}), written, logged
}

const keptLine = `Database "dinis" is there. DINIS does not change its retention period`

// The request for the retention period is only for a log line. If the first write is in Stop
// and InfluxDB does not answer this request, DINIS must write the data and stop.
func TestStopWritesTheDataIfTheRetentionPeriodRequestHangs(t *testing.T) {
	w, written, logged := hangingPeriod(t)
	w.WriteProbe("192.0.2.1", "", "", 1.5, true, time.Now())
	start := time.Now()
	w.Stop()
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("Stop took %v", took)
	}
	select {
	case body := <-written:
		if !strings.Contains(body, "ip=192.0.2.1") {
			t.Errorf("expected the point in the write, got %q", body)
		}
	default:
		t.Error("the data was not written")
	}
	// The request ends with Stop, and it has its log line then
	if n := strings.Count(logged.String(), keptLine); n != 1 {
		t.Errorf("expected the log line one time, got %d: %s", n, logged)
	}
}

// The writes do not wait for the request for the retention period.
func TestWritesDoNotWaitForTheRetentionPeriodRequest(t *testing.T) {
	w, written, logged := hangingPeriod(t)
	defer w.Stop()
	for range 2 {
		w.WriteProbe("192.0.2.1", "", "", 1.5, true, time.Now())
		start := time.Now()
		w.flush()
		if took := time.Since(start); took > 2*time.Second {
			t.Errorf("the write took %v", took)
		}
		select {
		case <-written:
		default:
			t.Fatal("the data was not written")
		}
	}
	if strings.Contains(logged.String(), keptLine) {
		t.Errorf("expected no log line while InfluxDB does not answer: %s", logged)
	}
}
