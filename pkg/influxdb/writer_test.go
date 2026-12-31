package influxdb

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestEscapeTag(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"simple", "simple"},
		{"with space", "with\\ space"},
		{"with,comma", "with\\,comma"},
		{"with=equals", "with\\=equals"},
		{"a b,c=d", "a\\ b\\,c\\=d"},
		// A line break becomes an escaped space. Before, it became a space without a
		// backslash, which ends the tags of the line: InfluxDB refused the line.
		{"line\nbreak", "line\\ break"},
		{"carriage\rreturn", "carriage\\ return"},
	}
	for _, tc := range tests {
		got := escapeTag(tc.input)
		if got != tc.want {
			t.Errorf("escapeTag(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestWriteProbeLineProtocol(t *testing.T) {
	receivedCh := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := new(strings.Builder)
		io.Copy(buf, r.Body)
		receivedCh <- buf.String()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	cfg := Config{
		URL:           srv.URL,
		Bucket:        "testdb",
		FlushInterval: time.Hour, // prevent auto-flush
		BatchSize:     1,         // flush immediately on first write
	}
	w := NewWriter(cfg)
	defer w.Stop()

	ts := time.Unix(0, 1000000000)
	w.WriteProbe("1.2.3.4", "myhost", "10.0.0.0/24", 12.3456, true, ts)

	var received string
	select {
	case received = <-receivedCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for flush")
	}

	if !strings.Contains(received, "icmp_probe,ip=1.2.3.4,subnet=10.0.0.0/24,alias=myhost") {
		t.Errorf("unexpected line-protocol output: %q", received)
	}
	if !strings.Contains(received, "latency_ms=12.346") {
		t.Errorf("missing latency_ms field: %q", received)
	}
	if !strings.Contains(received, "success=1i") {
		t.Errorf("missing success field: %q", received)
	}
	if !strings.Contains(received, "1000000000") {
		t.Errorf("missing timestamp: %q", received)
	}
}

func TestWriteProbeNoSubnetNoAlias(t *testing.T) {
	receivedCh := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := new(strings.Builder)
		io.Copy(buf, r.Body)
		receivedCh <- buf.String()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	cfg := Config{
		URL:           srv.URL,
		Bucket:        "testdb",
		FlushInterval: time.Hour,
		BatchSize:     1,
	}
	w := NewWriter(cfg)
	defer w.Stop()

	ts := time.Unix(0, 2000000000)
	w.WriteProbe("5.6.7.8", "", "", 0.5, false, ts)

	var received string
	select {
	case received = <-receivedCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for flush")
	}

	if !strings.HasPrefix(received, "icmp_probe,ip=5.6.7.8 ") {
		t.Errorf("unexpected measurement/tags: %q", received)
	}
	if strings.Contains(received, "subnet=") || strings.Contains(received, "alias=") {
		t.Errorf("unexpected subnet/alias tags in output: %q", received)
	}
	if !strings.Contains(received, "success=0i") {
		t.Errorf("missing success=0i: %q", received)
	}
}

func TestWriteProbeEndpoint(t *testing.T) {
	type reqInfo struct {
		path, query string
	}
	infoCh := make(chan reqInfo, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		infoCh <- reqInfo{r.URL.Path, r.URL.RawQuery}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	cfg := Config{
		URL:           srv.URL,
		Bucket:        "mydb",
		FlushInterval: time.Hour,
		BatchSize:     1,
	}
	w := NewWriter(cfg)
	defer w.Stop()

	w.WriteProbe("1.1.1.1", "", "", 1.0, true, time.Now())

	var info reqInfo
	select {
	case info = <-infoCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for flush")
	}

	if info.path != "/api/v3/write_lp" {
		t.Errorf("expected path /api/v3/write_lp, got %q", info.path)
	}
	if info.query != "db=mydb" {
		t.Errorf("expected query db=mydb, got %q", info.query)
	}
}

func TestWriterRetryOnTransientFailure(t *testing.T) {
	var attempts int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		att := atomic.AddInt32(&attempts, 1)
		if att < 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	cfg := Config{
		URL:           srv.URL,
		Bucket:        "retrydb",
		FlushInterval: time.Hour,
		BatchSize:     1,
	}
	w := NewWriter(cfg)
	defer w.Stop()

	w.WriteProbe("10.0.0.1", "", "", 2.5, true, time.Now())

	// Wait for worker to flush and retry
	time.Sleep(300 * time.Millisecond)

	if atomic.LoadInt32(&attempts) < 2 {
		t.Errorf("expected at least 2 attempts due to retry, got %d", atomic.LoadInt32(&attempts))
	}
}

func TestWriterGracefulShutdownDrain(t *testing.T) {
	receivedCh := make(chan string, 10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := new(strings.Builder)
		io.Copy(buf, r.Body)
		receivedCh <- buf.String()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	cfg := Config{
		URL:           srv.URL,
		Bucket:        "drainingdb",
		FlushInterval: time.Hour, // no auto ticker flush
		BatchSize:     1000,      // high batch size so it won't auto flush
	}
	w := NewWriter(cfg)

	// Write items that shouldn't flush immediately
	w.WriteProbe("10.0.0.1", "host1", "", 1.0, true, time.Now())
	w.WriteProbe("10.0.0.2", "host2", "", 2.0, true, time.Now())

	// Calling Stop must trigger a final flush
	w.Stop()

	var received string
	select {
	case received = <-receivedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for final flush on Stop()")
	}

	if !strings.Contains(received, "10.0.0.1") || !strings.Contains(received, "10.0.0.2") {
		t.Errorf("expected both hosts in flushed output on Stop, got: %q", received)
	}
}

func BenchmarkWriteProbe(b *testing.B) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	cfg := Config{
		URL:           srv.URL,
		Bucket:        "benchdb",
		FlushInterval: 100 * time.Millisecond,
		BatchSize:     1000,
	}
	w := NewWriter(cfg)
	defer w.Stop()

	ts := time.Now()
	b.ResetTimer()
	b.ReportAllocs()

	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			w.WriteProbe("192.168.1.100", "core-switch-01", "192.168.1.0/24", 1.452, true, ts)
		}
	})
}

func TestWriterRetainFailedPayload(t *testing.T) {
	var shouldFail int32 = 1
	receivedCh := make(chan string, 10)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.LoadInt32(&shouldFail) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		buf := new(strings.Builder)
		io.Copy(buf, r.Body)
		receivedCh <- buf.String()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	cfg := Config{
		URL:           srv.URL,
		Bucket:        "retryretaindb",
		FlushInterval: 100 * time.Millisecond,
		BatchSize:     1,
	}
	w := NewWriter(cfg)

	// Write probe while server is returning 500 InternalServerError
	w.WriteProbe("10.99.99.1", "failing-host", "", 5.5, true, time.Now())

	// Allow initial attempts to fail and retain
	time.Sleep(350 * time.Millisecond)

	// Recover the server
	atomic.StoreInt32(&shouldFail, 0)

	// Enqueue another probe to trigger a successful flush of retained data
	w.WriteProbe("10.99.99.2", "succeeding-host", "", 2.2, true, time.Now())

	var received string
	select {
	case received = <-receivedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for flush after server recovery")
	}

	w.Stop()

	// The flushed data must contain the previously failed probe payload
	if !strings.Contains(received, "10.99.99.1") {
		t.Errorf("expected previously failed probe 10.99.99.1 to be retained and flushed, got: %q", received)
	}
}

type recordedReq struct {
	method, path, body string
}

// influxStub answers database configuration requests with the given statuses (POST, PUT)
// and records every request.
func influxStub(t *testing.T, postStatus, putStatus int) (*httptest.Server, func() []recordedReq) {
	t.Helper()
	var mu sync.Mutex
	var reqs []recordedReq
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		reqs = append(reqs, recordedReq{r.Method, r.URL.Path, string(body)})
		mu.Unlock()
		switch {
		case r.URL.Path == "/api/v3/configure/database" && r.Method == http.MethodPost:
			w.WriteHeader(postStatus)
		case r.URL.Path == "/api/v3/configure/database" && r.Method == http.MethodPut:
			w.WriteHeader(putStatus)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() []recordedReq {
		mu.Lock()
		defer mu.Unlock()
		return append([]recordedReq(nil), reqs...)
	}
}

func TestWriterCreatesDatabaseWithRetentionBeforeFirstWrite(t *testing.T) {
	srv, reqs := influxStub(t, http.StatusOK, http.StatusOK)
	w := NewWriter(Config{URL: srv.URL, Bucket: "dinis", RetentionPeriod: "60d", FlushInterval: time.Hour})
	w.WriteProbe("10.0.0.1", "", "", 1.5, true, time.Now())
	w.Stop()

	got := reqs()
	if len(got) != 2 {
		t.Fatalf("expected create + write, got %+v", got)
	}
	if got[0].method != http.MethodPost || got[0].path != "/api/v3/configure/database" ||
		!strings.Contains(got[0].body, `"db":"dinis"`) || !strings.Contains(got[0].body, `"retention_period":"60d"`) {
		t.Fatalf("expected the database to be created with its retention period first, got %+v", got[0])
	}
	if got[1].path != "/api/v3/write_lp" {
		t.Fatalf("expected the write after the database setup, got %+v", got[1])
	}
}

func TestWriterSetsRetentionOnExistingDatabase(t *testing.T) {
	srv, reqs := influxStub(t, http.StatusConflict, http.StatusOK)
	w := NewWriter(Config{URL: srv.URL, Bucket: "dinis", RetentionPeriod: "60d", FlushInterval: time.Hour})
	w.WriteProbe("10.0.0.1", "", "", 1.5, true, time.Now())
	w.Stop()

	got := reqs()
	if len(got) != 3 || got[1].method != http.MethodPut || !strings.Contains(got[1].body, `"retention_period":"60d"`) || got[2].path != "/api/v3/write_lp" {
		t.Fatalf("expected POST (409), PUT with the retention period, then the write; got %+v", got)
	}
}

func TestWriterWritesIfRetentionCannotBeSet(t *testing.T) {
	// An InfluxDB version without PUT /api/v3/configure/database
	srv, reqs := influxStub(t, http.StatusConflict, http.StatusMethodNotAllowed)
	w := NewWriter(Config{URL: srv.URL, Bucket: "dinis", RetentionPeriod: "60d", FlushInterval: time.Hour})
	w.WriteProbe("10.0.0.1", "", "", 1.5, true, time.Now())
	w.Stop()
	if got := reqs(); len(got) != 3 || got[2].path != "/api/v3/write_lp" {
		t.Fatalf("expected the data to be written anyway, got %+v", got)
	}
}

func TestWriterHoldsDataUntilDatabaseIsSetUp(t *testing.T) {
	srv, reqs := influxStub(t, http.StatusServiceUnavailable, http.StatusOK)
	w := NewWriter(Config{URL: srv.URL, Bucket: "dinis", RetentionPeriod: "60d", FlushInterval: time.Hour})
	w.WriteProbe("10.0.0.1", "", "", 1.5, true, time.Now())
	w.flush()
	for _, r := range reqs() {
		if r.path == "/api/v3/write_lp" {
			t.Fatal("no data may be written before the database is set up")
		}
	}
	w.mu.Lock()
	buffered := w.buf.Len()
	w.mu.Unlock()
	if buffered == 0 {
		t.Fatal("expected the data to stay buffered")
	}
	close(w.stopChan)
	w.wg.Wait()
}

func TestRetainFailedPayloadDropsOnlyOldestLines(t *testing.T) {
	w := &Writer{}
	line := func(i int) string {
		return fmt.Sprintf("icmp_probe,ip=10.0.0.%d latency_ms=1.00,success=1i %d\n", i%250, i)
	}
	var payload, newer bytes.Buffer
	for i := 0; payload.Len() < maxBufferSize-200; i++ {
		payload.WriteString(line(i))
	}
	for i := 0; i < 50; i++ {
		newer.WriteString(line(1_000_000 + i))
	}
	w.buf.Write(newer.Bytes())
	w.retainFailedPayload(payload.Bytes())

	got := w.buf.Bytes()
	if len(got) > maxBufferSize {
		t.Fatalf("buffer exceeds the ceiling: %d", len(got))
	}
	if !bytes.HasSuffix(got, newer.Bytes()) {
		t.Fatal("the newest data must be kept")
	}
	kept := got[:len(got)-newer.Len()]
	if len(kept) == 0 || !bytes.HasSuffix(payload.Bytes(), kept) || !bytes.HasPrefix(kept, []byte("icmp_probe,")) {
		t.Fatalf("expected the newest whole lines of the failed payload to be kept (kept %d bytes)", len(kept))
	}
}

func TestQuerierHostHistory(t *testing.T) {
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		gotBody = string(body)
		if r.URL.Path != "/api/v3/query_sql" || r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`[
		 {"bucket_s": 1791800000, "probes": 60, "replies": 58, "min_ms": 1.5, "max_ms": 9.25, "avg_ms": 2.5,
		  "p50_ms": 2.25, "p95_ms": 5.5, "p99_ms": 9.0, "jitter_ms": 0.75},
		 {"bucket_s": 1791803600, "probes": 12, "replies": 0, "min_ms": null, "max_ms": null, "avg_ms": null,
		  "p50_ms": null, "p95_ms": null, "p99_ms": null, "jitter_ms": null}]`))
	}))
	defer srv.Close()

	q := NewQuerier(Config{URL: srv.URL + "/", Bucket: "dinis", Token: "tok"})
	pts, err := q.HostHistory(context.Background(), "10.0.0.1", 24*time.Hour, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"db":"dinis"`, `"format":"json"`, "ip = '10.0.0.1'", "INTERVAL '86400 seconds'", "INTERVAL '3600 seconds'"} {
		if !strings.Contains(gotBody, want) {
			t.Errorf("query is missing %s: %s", want, gotBody)
		}
	}
	if len(pts) != 2 || pts[0].Start.Unix() != 1791800000 || pts[0].Probes != 60 || pts[0].Replies != 58 ||
		pts[0].P95Ms != 5.5 || pts[0].JitterMs == nil || *pts[0].JitterMs != 0.75 {
		t.Fatalf("unexpected first point %+v", pts[0])
	}
	if pts[1].Replies != 0 || pts[1].JitterMs != nil || pts[1].AvgMs != 0 {
		t.Fatalf("unexpected point without replies %+v", pts[1])
	}
}

func TestQuerierMissingTableAndErrors(t *testing.T) {
	status, msg := http.StatusInternalServerError, "table 'public.iox.icmp_probe' not found"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(msg))
	}))
	defer srv.Close()
	q := NewQuerier(Config{URL: srv.URL, Bucket: "dinis"})
	if pts, err := q.HostHistory(context.Background(), "10.0.0.1", time.Hour*24, time.Hour); err != nil || len(pts) != 0 {
		t.Fatalf("a missing table means no data yet, got %v %v", pts, err)
	}
	msg = "query would exceed file limit"
	if _, err := q.HostHistory(context.Background(), "10.0.0.1", time.Hour*24, time.Hour); err == nil || !strings.Contains(err.Error(), "file limit") {
		t.Fatalf("expected the InfluxDB error, got %v", err)
	}
}

func TestWriterStats(t *testing.T) {
	status := http.StatusNoContent
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
	}))
	defer srv.Close()
	w := NewWriter(Config{URL: srv.URL, Bucket: "dinis", FlushInterval: time.Hour})
	defer w.Stop()

	w.WriteProbe("10.0.0.1", "", "", 1, true, time.Now())
	if s := w.Stats(); s.BufferedBytes == 0 || !s.LastSuccess.IsZero() || !s.DatabaseReady {
		t.Fatalf("unexpected stats before the flush: %+v", s)
	}
	w.flush()
	if s := w.Stats(); s.BufferedBytes != 0 || s.LastSuccess.IsZero() || s.WriteErrors != 0 {
		t.Fatalf("unexpected stats after a good write: %+v", s)
	}
	status = http.StatusBadRequest // refused: the lines are dropped
	w.WriteProbe("10.0.0.1", "", "", 1, true, time.Now())
	w.WriteProbe("10.0.0.2", "", "", 1, true, time.Now())
	w.flush()
	if s := w.Stats(); s.WriteErrors != 1 || s.DroppedLines != 2 {
		t.Fatalf("unexpected stats after a refused write: %+v", s)
	}
}

// The data of a write that is not complete is not stored yet, so it must count as waiting.
func TestStatsCountTheDataOfAWriteInProgress(t *testing.T) {
	for _, tc := range []struct {
		status int
		waits  bool // the data waits for the next write after the answer
	}{
		{http.StatusNoContent, false},
		{http.StatusUnauthorized, false}, // refused: the lines are dropped
		{http.StatusTooManyRequests, true},
	} {
		started, answer := make(chan struct{}), make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			started <- struct{}{}
			<-answer
			w.WriteHeader(tc.status)
		}))
		w := NewWriter(Config{URL: srv.URL, Bucket: "dinis", FlushInterval: time.Hour})
		w.WriteProbe("10.0.0.1", "", "", 1, true, time.Now())
		before := w.Stats().BufferedBytes

		done := make(chan struct{})
		go func() {
			w.flushWithContext(context.Background(), 1)
			close(done)
		}()
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			t.Fatalf("status %d: the write did not start", tc.status)
		}
		if got := w.Stats().BufferedBytes; got != before || got == 0 {
			t.Errorf("status %d, during the write: expected %d bytes, got %d", tc.status, before, got)
		}
		close(answer)
		<-done
		want := 0
		if tc.waits {
			want = before
		}
		if got := w.Stats().BufferedBytes; got != want {
			t.Errorf("status %d, after the write: expected %d bytes, got %d", tc.status, want, got)
		}
		go func() { // Stop writes the data that waits
			for range started {
			}
		}()
		w.Stop()
		srv.Close()
		close(started)
	}
}

// refuseWrites answers each write with 401, without a network.
type refuseWrites struct{}

func (refuseWrites) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusUnauthorized, Body: http.NoBody, Request: r}, nil
}

// A line that Stats counts as dropped must not also count as waiting. This needs the correct
// order in Stats and in the writer, so the test reads Stats all the time during many writes.
func TestStatsDoNotCountADroppedLineAsWaiting(t *testing.T) {
	log.SetOutput(io.Discard) // one line for each write
	defer log.SetOutput(os.Stderr)
	const readers = 4
	for range 20000 {
		w := NewWriter(Config{URL: "http://influxdb.invalid", Bucket: "dinis", FlushInterval: time.Hour})
		w.client.Transport = refuseWrites{}
		w.WriteProbe("10.0.0.1", "", "", 1, true, time.Now())

		var started sync.WaitGroup
		started.Add(readers)
		written := make(chan struct{})
		waiting := make(chan int, readers)
		for range readers {
			go func() {
				started.Done()
				for {
					last := false
					select {
					case <-written:
						last = true
					default:
					}
					if s := w.Stats(); s.DroppedLines > 0 || last {
						waiting <- s.BufferedBytes
						return
					}
					runtime.Gosched() // for a computer with one processor
				}
			}()
		}
		started.Wait()
		w.flushWithContext(context.Background(), 1)
		close(written)
		failed := false
		for range readers {
			if n := <-waiting; n != 0 {
				t.Errorf("the line is dropped, but %d bytes wait", n)
				failed = true
			}
		}
		if n := w.Stats().DroppedLines; n != 1 {
			t.Errorf("expected 1 dropped line, got %d", n)
			failed = true
		}
		w.Stop()
		if failed {
			return
		}
	}
}

func TestWriterRetainsPayloadOn429(t *testing.T) {
	var fail429 atomic.Bool
	fail429.Store(true)
	receivedCh := make(chan string, 4)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail429.Load() {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		b, _ := io.ReadAll(r.Body)
		receivedCh <- string(b)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	w := NewWriter(Config{URL: srv.URL + "/", Bucket: "my db", FlushInterval: 80 * time.Millisecond, BatchSize: 1})
	defer w.Stop()

	w.WriteProbe("10.0.0.42", "", "", 3.1234, true, time.Now())
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && w.Stats().ConsecutiveFailures == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if s := w.Stats(); s.DroppedLines != 0 || s.BufferedBytes == 0 || s.ConsecutiveFailures == 0 || s.LastError.IsZero() {
		t.Fatalf("expected 429 payload to stay buffered with ConsecutiveFailures > 0, got %+v", s)
	}

	fail429.Store(false)
	select {
	case got := <-receivedCh:
		if !strings.Contains(got, "10.0.0.42") || !strings.Contains(got, "latency_ms=3.123") {
			t.Fatalf("expected retained 429 probe with 3-decimal latency, got %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for retained 429 payload after recovery")
	}

	// Wait for the HTTP 204 response to be processed by flush()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && w.Stats().ConsecutiveFailures != 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if s := w.Stats(); s.ConsecutiveFailures != 0 {
		t.Errorf("expected ConsecutiveFailures reset to 0 after recovery, got %d", s.ConsecutiveFailures)
	}
	// Double Stop must not panic
	w.Stop()
	w.Stop()
}

func TestWriterTrimsTrailingSlashAndEscapesBucket(t *testing.T) {
	type reqInfo struct{ path, query string }
	ch := make(chan reqInfo, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ch <- reqInfo{r.URL.Path, r.URL.RawQuery}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	w := NewWriter(Config{URL: srv.URL + "///", Bucket: "net stats", FlushInterval: time.Hour, BatchSize: 1})
	defer w.Stop()
	w.WriteProbe("10.0.0.1", "", "", 1.0, true, time.Now())

	select {
	case info := <-ch:
		if info.path != "/api/v3/write_lp" {
			t.Fatalf("expected clean path /api/v3/write_lp, got %q", info.path)
		}
		if info.query != "db=net+stats" {
			t.Fatalf("expected escaped bucket query db=net+stats, got %q", info.query)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for request")
	}
}

func TestQuerierDoesNotSwallowGeneric404(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()
	q := NewQuerier(Config{URL: srv.URL, Bucket: "dinis"})
	if _, err := q.HostHistory(context.Background(), "10.0.0.1", 24*time.Hour, time.Hour); err == nil {
		t.Fatal("expected generic HTTP 404 'page not found' to return an error, not empty history")
	}
}
