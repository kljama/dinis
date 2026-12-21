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
)

const (
	maxBufferSize     = 10 << 20 // 10 MB maximum buffer ceiling
	maxFailureBackoff = 30 * time.Second
	shutdownFlushWait = 5 * time.Second
)

// Writer batches and sends line-protocol data to InfluxDB 3 Core.
type Writer struct {
	url       string
	bucket    string
	token     string
	retention string
	client    *http.Client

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
	count            int
	droppedSinceWarn uint64
	lastDropWarn     time.Time

	flushInterval time.Duration
	batchSize     int
	flushSignal   chan struct{}
	stopChan      chan struct{}
	stopOnce      sync.Once
	wg            sync.WaitGroup
}

// Stats is a snapshot of the writer for health checks and metrics.
type Stats struct {
	BufferedBytes       int       // data waiting for the next write
	LastSuccess         time.Time // zero before the first successful write
	LastError           time.Time // zero if no write/setup has failed
	ConsecutiveFailures uint64    // failed writes/setups since the last success
	Started             time.Time
	WriteErrors         uint64 // writes and database setups that failed after their retries
	DroppedLines        uint64 // probe results dropped (buffer full, or refused by InfluxDB)
	DatabaseReady       bool   // the database has its retention period (or none is configured)
}

// Stats returns a snapshot of the writer.
func (w *Writer) Stats() Stats {
	w.mu.Lock()
	buffered := w.buf.Len()
	w.mu.Unlock()
	s := Stats{
		BufferedBytes:       buffered,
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
	FlushInterval   time.Duration
	BatchSize       int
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
		url:       strings.TrimRight(cfg.URL, "/"),
		bucket:    cfg.Bucket,
		token:     cfg.Token,
		retention: cfg.RetentionPeriod,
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
	if subnet != "" {
		b = append(b, ",subnet="...)
		b = appendEscapedTag(b, subnet)
	}
	if alias != "" {
		b = append(b, ",alias="...)
		b = appendEscapedTag(b, alias)
	}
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

// ensureDatabase creates the database with the retention period, or sets the retention period
// of an existing database. It returns an error only if InfluxDB is not reachable or fails, so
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
		return fmt.Errorf("status %d: %s", status, msg)
	}
	log.Printf("[INFLUXDB] Warning: could not set retention period %s on database %q (status %d: %s); writing without it", w.retention, w.bucket, status, msg)
	return nil
}

func (w *Writer) configureDatabase(ctx context.Context, method string, body []byte) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, method, w.url+"/api/v3/configure/database", bytes.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if w.token != "" {
		req.Header.Set("Authorization", "Bearer "+w.token)
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return 0, "", err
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

	endpoint := fmt.Sprintf("%s/api/v3/write_lp?db=%s", w.url, url.QueryEscape(w.bucket))

	for attempt := 0; attempt < maxAttempts; attempt++ {
		req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(payload))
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
			log.Printf("[INFLUXDB] Write failed after retries: %v", err)
			w.recordFailure()
			w.retainFailedPayload(payload)
			return false
		}

		// Drain and close body for this attempt so the HTTP connection can be reused
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			w.lastSuccess.Store(time.Now().UnixNano())
			w.consecutiveFailures.Store(0)
			return true
		}

		// Transient server error or rate limit: retry
		if (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500) && attempt < maxAttempts-1 && ctx.Err() == nil {
			time.Sleep(time.Duration(50*(attempt+1)) * time.Millisecond)
			continue
		}

		log.Printf("[INFLUXDB] Write returned status %d", resp.StatusCode)
		w.recordFailure()
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			w.retainFailedPayload(payload)
		} else {
			w.droppedLines.Add(uint64(bytes.Count(payload, []byte{'\n'})))
		}
		return false
	}
	return false
}

// appendEscapedTag appends tag string s to dst, escaping '\', ' ', ',', and '=' per line-protocol spec,
// and sanitizing newlines to spaces so record boundaries remain intact.
func appendEscapedTag(dst []byte, s string) []byte {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\', ' ', ',', '=':
			dst = append(dst, '\\', c)
		case '\n', '\r':
			dst = append(dst, ' ')
		default:
			dst = append(dst, c)
		}
	}
	return dst
}

// escapeTag escapes special characters in tag values per line-protocol spec.
func escapeTag(s string) string {
	var buf []byte
	return string(appendEscapedTag(buf, s))
}
