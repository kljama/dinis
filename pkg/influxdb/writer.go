// Package influxdb provides a lightweight writer that sends ICMP probe results
// to InfluxDB 3 Core using the line-protocol HTTP write endpoint.
package influxdb

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	maxBufferSize     = 10 << 20 // 10 MB maximum buffer ceiling
	maxFailureBackoff = 30 * time.Second
	shutdownFlushWait = 5 * time.Second
	// maxErrorBodyBytes limits how much of an error answer of InfluxDB the writer reads.
	maxErrorBodyBytes = 1 << 20
)

// Writer batches and sends line-protocol data to InfluxDB 3 Core.
type Writer struct {
	url       string
	bucket    string
	token     string
	retention string
	// keepExisting: retention is only for a new database (Config.KeepExisting)
	keepExisting bool
	client       *http.Client

	// dbReady is set once the database is set up (see ensureDatabase); no write is sent
	// before, so InfluxDB cannot create the database without its retention period.
	dbReady     atomic.Bool
	lastDBError time.Time

	// Counters for Stats
	started             time.Time
	lastSuccess         atomic.Int64 // UnixNano of the last successful write
	lastError           atomic.Int64 // UnixNano of the last failed write or setup
	consecutiveFailures atomic.Uint64
	writeErrors         atomic.Uint64
	droppedLines        atomic.Uint64

	mu               sync.Mutex
	buf              bytes.Buffer
	inFlight         int // bytes of the write in progress: not in buf, and not stored yet
	count            int
	droppedSinceWarn uint64
	lastDropWarn     time.Time

	flushInterval time.Duration
	batchSize     int
	flushSignal   chan struct{}
	stopChan      chan struct{}
	// The requests for the log line of a kept database. lookupCancel ends them.
	lookupCtx    context.Context
	lookupCancel context.CancelFunc
	lookups      sync.WaitGroup
	stopOnce     sync.Once
	wg           sync.WaitGroup
}

// Stats is a snapshot of the writer for health checks and metrics.
type Stats struct {
	BufferedBytes       int       // data that is not stored yet, also the data of a write in progress
	LastSuccess         time.Time // zero before the first successful write
	LastError           time.Time // zero if no write/setup has failed
	ConsecutiveFailures uint64    // failed writes/setups since the last success
	Started             time.Time
	WriteErrors         uint64 // writes and database setups that failed after their retries
	DroppedLines        uint64 // probe results dropped (buffer full, or refused by InfluxDB)
	DatabaseReady       bool   // the setup of the database is complete (or it has no setup)
}

// Stats returns a snapshot of the writer.
func (w *Writer) Stats() Stats {
	s := Stats{
		Started:             w.started,
		ConsecutiveFailures: w.consecutiveFailures.Load(),
		WriteErrors:         w.writeErrors.Load(),
		DroppedLines:        w.droppedLines.Load(),
		DatabaseReady:       w.dbReady.Load(),
	}
	if ns := w.lastSuccess.Load(); ns != 0 {
		s.LastSuccess = time.Unix(0, ns)
	}
	if ns := w.lastError.Load(); ns != 0 {
		s.LastError = time.Unix(0, ns)
	}
	// Read the size last: a result that is in the counters above is then also in the size
	w.mu.Lock()
	s.BufferedBytes = w.buf.Len() + w.inFlight
	w.mu.Unlock()
	return s
}

// Config holds InfluxDB writer configuration.
type Config struct {
	URL    string
	Bucket string
	Token  string // optional auth token
	// RetentionPeriod (for example "60d") is set on the database before the first write: the
	// database is created with it, or an existing database is updated. Empty leaves the
	// database as it is, and InfluxDB creates a missing database on the first write.
	RetentionPeriod string
	// KeepExisting gives RetentionPeriod only to a new database. An existing database keeps
	// its period: a smaller period makes InfluxDB delete data.
	KeepExisting  bool
	FlushInterval time.Duration
	BatchSize     int
}

// NewWriter creates a new InfluxDB line-protocol writer.
func NewWriter(cfg Config) *Writer {
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = 5 * time.Second
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 100
	}

	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:        100,
		MaxIdleConnsPerHost: 100,
		IdleConnTimeout:     90 * time.Second,
	}

	w := &Writer{
		url:          strings.TrimRight(cfg.URL, "/"),
		bucket:       cfg.Bucket,
		token:        cfg.Token,
		retention:    cfg.RetentionPeriod,
		keepExisting: cfg.KeepExisting,
		client: &http.Client{
			Transport: transport,
			Timeout:   10 * time.Second,
		},
		flushInterval: cfg.FlushInterval,
		batchSize:     cfg.BatchSize,
		flushSignal:   make(chan struct{}, 1),
		stopChan:      make(chan struct{}),
		started:       time.Now(),
	}
	w.lookupCtx, w.lookupCancel = context.WithCancel(context.Background())
	if w.retention == "" {
		w.dbReady.Store(true)
	}

	w.wg.Add(1)
	go w.flushLoop()
	return w
}

// WriteProbe enqueues a single ICMP probe result for batch writing.
func (w *Writer) WriteProbe(ip string, alias string, subnet string, latencyMs float64, success bool, ts time.Time) {
	// Pre-format line protocol into a stack-allocated buffer without heap allocations:
	// icmp_probe,ip=x.x.x.x[,subnet=...][,alias=...] latency_ms=1.23,success=1i <timestamp_ns>\n
	var line [256]byte
	b := line[:0]
	b = append(b, "icmp_probe,ip="...)
	b = appendEscapedTag(b, ip)
	b = appendTag(b, ",subnet=", subnet)
	b = appendTag(b, ",alias=", alias)
	b = append(b, " latency_ms="...)
	b = strconv.AppendFloat(b, latencyMs, 'f', 3, 64)
	if success {
		b = append(b, ",success=1i "...)
	} else {
		b = append(b, ",success=0i "...)
	}
	b = strconv.AppendInt(b, ts.UnixNano(), 10)
	b = append(b, '\n')

	w.mu.Lock()
	if w.buf.Len()+len(b) <= maxBufferSize {
		w.buf.Write(b)
		w.count++
	} else {
		w.droppedLines.Add(1)
		w.droppedSinceWarn++
		if now := time.Now(); now.Sub(w.lastDropWarn) >= time.Minute {
			log.Printf("[INFLUXDB] Buffer ceiling reached (%d bytes); dropped %d probe metrics since last warning to prevent OOM", maxBufferSize, w.droppedSinceWarn)
			w.lastDropWarn = now
			w.droppedSinceWarn = 0
		}
	}
	shouldSignal := w.count >= w.batchSize
	w.mu.Unlock()

	if shouldSignal {
		select {
		case w.flushSignal <- struct{}{}:
		default:
		}
	}
}

// Stop gracefully flushes remaining data and stops the background loop.
func (w *Writer) Stop() {
	w.stopOnce.Do(func() {
		close(w.stopChan)
		w.wg.Wait()
		ctx, cancel := context.WithTimeout(context.Background(), shutdownFlushWait)
		defer cancel()
		w.flushWithContext(ctx, 1)
		// After the last write
		w.lookupCancel()
		w.lookups.Wait()
	})
}

func (w *Writer) flushLoop() {
	defer w.wg.Done()
	ticker := time.NewTicker(w.flushInterval)
	defer ticker.Stop()

	baseBackoff := w.flushInterval
	if baseBackoff > 2*time.Second {
		baseBackoff = 2 * time.Second
	}
	if baseBackoff < 50*time.Millisecond {
		baseBackoff = 50 * time.Millisecond
	}

	var backoff time.Duration
	var nextRetry time.Time
	var retryTimer *time.Timer
	var retryC <-chan time.Time
	defer func() {
		if retryTimer != nil {
			retryTimer.Stop()
		}
	}()

	tryFlush := func() {
		if !nextRetry.IsZero() && time.Now().Before(nextRetry) {
			return
		}
		if w.flushWithContext(context.Background(), 3) {
			backoff = 0
			nextRetry = time.Time{}
			if retryTimer != nil {
				retryTimer.Stop()
			}
			retryC = nil
			return
		}
		if backoff == 0 {
			backoff = baseBackoff
		} else {
			backoff *= 2
			if backoff > maxFailureBackoff {
				backoff = maxFailureBackoff
			}
		}
		nextRetry = time.Now().Add(backoff)
		if retryTimer == nil {
			retryTimer = time.NewTimer(backoff)
		} else {
			retryTimer.Reset(backoff)
		}
		retryC = retryTimer.C
	}

	for {
		select {
		case <-w.stopChan:
			return
		case <-ticker.C:
			tryFlush()
		case <-w.flushSignal:
			tryFlush()
		case <-retryC:
			tryFlush()
		}
	}
}

// retainFailedPayload puts a payload that could not be written back in front of the buffer.
// If both do not fit in maxBufferSize, the oldest lines of the payload are dropped.
func (w *Writer) retainFailedPayload(payload []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.inFlight = 0

	if excess := w.buf.Len() + len(payload) - maxBufferSize; excess > 0 {
		dropped := len(payload)
		if excess < len(payload) {
			// Cut at the end of the line that contains byte excess, so only whole lines go
			if i := bytes.IndexByte(payload[excess-1:], '\n'); i >= 0 {
				dropped = excess + i
			}
		}
		lines := bytes.Count(payload[:dropped], []byte{'\n'})
		w.droppedLines.Add(uint64(lines))
		log.Printf("[INFLUXDB] Buffer ceiling reached; dropping the %d oldest buffered lines to prevent OOM", lines)
		payload = payload[dropped:]
	}
	var newBuf bytes.Buffer
	newBuf.Grow(len(payload) + w.buf.Len())
	newBuf.Write(payload)
	newBuf.Write(w.buf.Bytes())
	w.buf = newBuf
}

// ensureDatabase creates the database with the retention period. For an existing database, it
// sets the retention period, but not with keepExisting. It returns an error only if InfluxDB is not reachable or fails, so
// the call is repeated; other problems are logged and writes start anyway.
func (w *Writer) ensureDatabase(ctx context.Context) error {
	body, _ := json.Marshal(map[string]string{"db": w.bucket, "retention_period": w.retention})
	status, msg, err := w.configureDatabase(ctx, http.MethodPost, body)
	if err != nil {
		return err
	}
	switch {
	case status >= 200 && status < 300:
		log.Printf("[INFLUXDB] Created database %q with retention period %s", w.bucket, w.retention)
		return nil
	case status == http.StatusConflict && w.keepExisting:
		// The request for the log line runs apart from the writes: they do not wait for it
		w.lookups.Add(1)
		go w.logKeptDatabase()
		return nil
	case status == http.StatusConflict:
		// The database exists: apply the retention period to it
		status, msg, err = w.configureDatabase(ctx, http.MethodPut, body)
		if err != nil {
			return err
		}
		if status >= 200 && status < 300 {
			log.Printf("[INFLUXDB] Set retention period of database %q to %s", w.bucket, w.retention)
			return nil
		}
	}
	if status >= 500 || status == http.StatusTooManyRequests {
		return fmt.Errorf("status %d: %q", status, shortText(msg))
	}
	log.Printf("[INFLUXDB] Warning: could not set retention period %s on database %q (status %d: %q); writing without it", w.retention, w.bucket, status, shortText(msg))
	return nil
}

// logKeptDatabase writes the log line of a database that DINIS does not change. A database
// without a retention period grows without a limit, so the line then says this. Stop ends the
// request for the period, and the line is then the one without it.
func (w *Writer) logKeptDatabase() {
	defer w.lookups.Done()
	ctx, cancel := context.WithTimeout(w.lookupCtx, retentionLookupWait)
	defer cancel()
	q := &Querier{url: w.url, db: w.bucket, token: w.token, client: w.client}
	// If DINIS cannot read the period, the second line is also correct
	if period, found, err := q.RetentionPeriod(ctx); err == nil && found && period == 0 {
		log.Printf("[INFLUXDB] Database %q is there and has no retention period: InfluxDB keeps all data. DINIS does not change it. To set a period, set INFLUXDB3_RETENTION_DAYS or -influxdb-retention-days, and start DINIS again (with Docker Compose: docker compose up -d, because docker compose restart does not read .env again). InfluxDB then deletes the data that is not in the period", w.bucket)
		return
	}
	log.Printf("[INFLUXDB] Database %q is there. DINIS does not change its retention period, because INFLUXDB3_RETENTION_DAYS and -influxdb-retention-days are not set", w.bucket)
}

// retentionLookupWait: the longest time of the request for the retention period.
const retentionLookupWait = 5 * time.Second

func (w *Writer) configureDatabase(ctx context.Context, method string, body []byte) (int, string, error) {
	req, err := newRequest(ctx, method, w.url, "/api/v3/configure/database", body)
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if w.token != "" {
		req.Header.Set("Authorization", "Bearer "+w.token)
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return 0, "", withoutURL(err)
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return resp.StatusCode, string(bytes.TrimSpace(msg)), nil
}

func (w *Writer) recordFailure() {
	w.writeErrors.Add(1)
	w.consecutiveFailures.Add(1)
	w.lastError.Store(time.Now().UnixNano())
}

// writeDone tells that the data of the write in progress is stored or dropped. Call it before
// the result goes into the counters (see Stats).
func (w *Writer) writeDone() {
	w.mu.Lock()
	w.inFlight = 0
	w.mu.Unlock()
}

func (w *Writer) flush() {
	w.flushWithContext(context.Background(), 3)
}

func (w *Writer) flushWithContext(ctx context.Context, maxAttempts int) bool {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	w.mu.Lock()
	if w.buf.Len() == 0 {
		w.mu.Unlock()
		return true
	}
	payload := make([]byte, w.buf.Len())
	copy(payload, w.buf.Bytes())
	w.buf.Reset()
	w.inFlight = len(payload)
	w.count = 0
	w.mu.Unlock()

	if !w.dbReady.Load() {
		if err := w.ensureDatabase(ctx); err != nil {
			w.recordFailure()
			if time.Since(w.lastDBError) >= time.Minute {
				log.Printf("[INFLUXDB] Database setup failed, data stays buffered: %v", err)
				w.lastDBError = time.Now()
			}
			w.retainFailedPayload(payload)
			return false
		}
		w.dbReady.Store(true)
	}

	path := "/api/v3/write_lp?db=" + url.QueryEscape(w.bucket)

	for attempt := 0; attempt < maxAttempts; attempt++ {
		req, err := newRequest(ctx, http.MethodPost, w.url, path, payload)
		if err != nil {
			log.Printf("[INFLUXDB] Failed to create request: %v", err)
			w.recordFailure()
			w.retainFailedPayload(payload)
			return false
		}
		req.Header.Set("Content-Type", "text/plain; charset=utf-8")
		if w.token != "" {
			req.Header.Set("Authorization", "Bearer "+w.token)
		}

		resp, err := w.client.Do(req)
		if err != nil {
			if attempt < maxAttempts-1 && ctx.Err() == nil {
				time.Sleep(time.Duration(50*(attempt+1)) * time.Millisecond)
				continue
			}
			log.Printf("[INFLUXDB] Write failed after retries: %v", withoutURL(err))
			w.recordFailure()
			w.retainFailedPayload(payload)
			return false
		}

		// The start of an error answer says why InfluxDB refused the write
		var answer []byte
		if resp.StatusCode >= 300 {
			answer, _ = io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
		}
		// Drain and close body for this attempt so the HTTP connection can be reused
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			w.writeDone()
			w.lastSuccess.Store(time.Now().UnixNano())
			w.consecutiveFailures.Store(0)
			return true
		}

		// Transient server error or rate limit: retry
		if (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500) && attempt < maxAttempts-1 && ctx.Err() == nil {
			time.Sleep(time.Duration(50*(attempt+1)) * time.Millisecond)
			continue
		}

		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			w.recordFailure()
			log.Printf("[INFLUXDB] Write returned status %d: %q", resp.StatusCode, shortText(string(answer)))
			w.retainFailedPayload(payload)
		} else {
			lines := bytes.Count(payload, []byte{'\n'})
			refused, reason := refusedLines(answer, lines)
			log.Printf("[INFLUXDB] Write returned status %d: InfluxDB refused %d of %d lines: %q", resp.StatusCode, refused, lines, reason)
			w.writeDone()
			w.droppedLines.Add(uint64(refused))
			w.recordFailure()
		}
		return false
	}
	return false
}

// refusedLines returns how many lines of a refused write InfluxDB did not store, and the
// reason for the log. InfluxDB writes the valid lines of a request and lists the other lines
// in its answer ("partial write"). Without such a list, all lines of the request count:
//   - InfluxDB refused the full request (for example, the request is not UTF-8).
//   - The answer is longer than maxErrorBodyBytes, so its JSON text is not complete. The
//     count is then too high, because InfluxDB stored the valid lines.
func refusedLines(answer []byte, lines int) (int, string) {
	var partial struct {
		Error string `json:"error"`
		Data  []struct {
			ErrorMessage string `json:"error_message"`
			LineNumber   int    `json:"line_number"`
		} `json:"data"`
	}
	if err := json.Unmarshal(answer, &partial); err == nil {
		if n := len(partial.Data); n > 0 && n <= lines {
			first := partial.Data[0]
			return n, shortText(fmt.Sprintf("%s (line %d: %s)", partial.Error, first.LineNumber, first.ErrorMessage))
		}
		if partial.Error != "" {
			return lines, shortText(partial.Error)
		}
	}
	return lines, shortText(string(answer))
}

// shortText returns the start of a text of InfluxDB for a log line: the first 300 bytes, and
// "..." if the text is longer. The cut can be in the middle of a character. The log lines
// print the text with %q, which shows such bytes as escape sequences.
func shortText(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "the answer has no text"
	}
	if len(s) > 300 {
		s = s[:300] + "..."
	}
	return s
}

// appendTag appends a tag to dst: key (for example ",alias=") and the escaped value. It
// appends nothing if no character of the value stays.
func appendTag(dst []byte, key, value string) []byte {
	if strings.TrimRight(value, `\`) == "" {
		return dst
	}
	dst = append(dst, key...)
	return appendEscapedTag(dst, value)
}

// appendEscapedTag appends tag value s to dst in a form that InfluxDB accepts:
//   - '\', ' ', ',', and '=' get a backslash (line-protocol spec).
//   - A control character becomes a space. A line break ends the record, and InfluxDB
//     refuses a line with a tab in a tag value.
//   - A byte that is not UTF-8 becomes U+FFFD. InfluxDB refuses a full request that is not
//     UTF-8, with the lines of all other hosts.
//   - Backslashes at the end are left out. Line protocol has no form for them.
func appendEscapedTag(dst []byte, s string) []byte {
	s = strings.TrimRight(s, `\`)
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			switch {
			case c == '\\', c == ' ', c == ',', c == '=':
				dst = append(dst, '\\', c)
			case c < 0x20, c == 0x7f:
				dst = append(dst, '\\', ' ')
			default:
				dst = append(dst, c)
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			dst = append(dst, "\uFFFD"...)
		} else {
			dst = append(dst, s[i:i+size]...)
		}
		i += size
	}
	return dst
}

// escapeTag escapes special characters in tag values per line-protocol spec.
func escapeTag(s string) string {
	var buf []byte
	return string(appendEscapedTag(buf, s))
}
