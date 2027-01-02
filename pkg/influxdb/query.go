package influxdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Querier runs SQL queries against InfluxDB 3 (POST /api/v3/query_sql).
type Querier struct {
	url    string
	db     string
	token  string
	client *http.Client
}

// NewQuerier creates a query client for the database in cfg.Bucket.
func NewQuerier(cfg Config) *Querier {
	return &Querier{
		url:    strings.TrimRight(cfg.URL, "/"),
		db:     cfg.Bucket,
		token:  cfg.Token,
		client: &http.Client{Timeout: 30 * time.Second},
	}
}

// ErrInvalidURL is the error of a request when DINIS cannot use the URL of InfluxDB (refer
// to CheckURL). It does not have the URL, because the URL can have a password.
var ErrInvalidURL = errors.New("the URL of InfluxDB is not valid")

// ErrRequestFailed is the error of a query when net/http gives no answer that DINIS can use,
// for example: there is no connection, or the other server does not answer with correct
// HTTP. The error that it wraps has the cause, and it does not have the URL of the
// configuration.
var ErrRequestFailed = errors.New("the request failed")

// StatusError is an answer of InfluxDB with a status that is not 200. Text is the start of
// its body. The body can also come from another server (a proxy, a wrong URL), so Text is
// for the log and not for a client of DINIS.
type StatusError struct {
	Status int
	Text   string
}

// Error returns the status and the start of the text, in quotes: a line break in the text
// does not start a new line in the log.
func (e *StatusError) Error() string {
	return fmt.Sprintf("InfluxDB returned status %d: %q", e.Status, shortText(e.Text))
}

// FileLimit tells if InfluxDB refused the query because it needs more files than
// --query-file-limit permits.
func (e *StatusError) FileLimit() bool {
	return strings.Contains(e.Text, "file limit")
}

// Query runs sql and returns the rows. Numbers are json.Number. A query on a table or database
// that does not exist yet (no data written) returns no rows and no error.
func (q *Querier) Query(ctx context.Context, sql string) ([]map[string]any, error) {
	body, _ := json.Marshal(map[string]string{"db": q.db, "q": sql, "format": "json"})
	req, err := newRequest(ctx, http.MethodPost, q.url, "/api/v3/query_sql", body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if q.token != "" {
		req.Header.Set("Authorization", "Bearer "+q.token)
	}
	resp, err := q.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRequestFailed, withoutURL(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		text := strings.TrimSpace(string(msg))
		lower := strings.ToLower(text)
		if strings.Contains(lower, "not found") &&
			(strings.Contains(lower, "table") || strings.Contains(lower, "icmp_probe") || strings.Contains(lower, "database")) {
			return nil, nil // no data written yet
		}
		return nil, &StatusError{Status: resp.StatusCode, Text: text}
	}

	dec := json.NewDecoder(resp.Body)
	dec.UseNumber()
	var rows []map[string]any
	if err := dec.Decode(&rows); err != nil && err != io.EOF {
		return nil, fmt.Errorf("invalid InfluxDB response: %w", err)
	}
	return rows, nil
}

// RetentionPeriod returns the retention period of the database, from the table of the
// databases of InfluxDB. The period 0 means that InfluxDB keeps all data. found is false if
// InfluxDB has no database with this name.
func (q *Querier) RetentionPeriod(ctx context.Context) (period time.Duration, found bool, err error) {
	internal := *q
	internal.db = "_internal"
	rows, err := internal.Query(ctx, "SELECT database_name, retention_period_ns FROM system.databases WHERE database_name = '"+
		strings.ReplaceAll(q.db, "'", "''")+"'")
	if err != nil {
		return 0, false, err
	}
	for _, r := range rows {
		if r["database_name"] == q.db {
			// The answer does not have the field of a database without a period
			return time.Duration(num(r["retention_period_ns"])), true, nil
		}
	}
	return 0, false, nil
}

// HistoryPoint is one time bucket of the latency history of a host.
type HistoryPoint struct {
	Start   time.Time
	Probes  int
	Replies int
	// Latency values of the successful probes; zero if the bucket has no reply.
	MinMs, MaxMs, AvgMs, P50Ms, P95Ms, P99Ms float64
	// JitterMs is the mean difference between consecutive successful probes (the first step
	// may start in the previous bucket); nil if the bucket has no such pair.
	JitterMs *float64
}

// HostHistory returns the history of one host for the last window, in buckets of the given
// size. ip must be a valid IP address.
func (q *Querier) HostHistory(ctx context.Context, ip string, window, bucket time.Duration) ([]HistoryPoint, error) {
	ip = strings.ReplaceAll(ip, "'", "''")
	win := int64(window / time.Second)
	bin := int64(bucket / time.Second)
	// approx_percentile_cont(expr, p) is the form that all InfluxDB 3 versions accept.
	sql := fmt.Sprintf(`
WITH replies AS (
  SELECT time, latency_ms,
         abs(latency_ms - lag(latency_ms) OVER (ORDER BY time)) AS step_ms
  FROM icmp_probe
  WHERE ip = '%[1]s' AND success = 1 AND time >= now() - INTERVAL '%[2]d seconds'
),
latency AS (
  SELECT date_bin(INTERVAL '%[3]d seconds', time) AS bucket,
         min(latency_ms) AS min_ms, max(latency_ms) AS max_ms, avg(latency_ms) AS avg_ms,
         approx_percentile_cont(latency_ms, 0.5)  AS p50_ms,
         approx_percentile_cont(latency_ms, 0.95) AS p95_ms,
         approx_percentile_cont(latency_ms, 0.99) AS p99_ms,
         avg(step_ms) AS jitter_ms
  FROM replies
  GROUP BY date_bin(INTERVAL '%[3]d seconds', time)
),
probes AS (
  SELECT date_bin(INTERVAL '%[3]d seconds', time) AS bucket, count(*) AS probes, sum(success) AS replies
  FROM icmp_probe
  WHERE ip = '%[1]s' AND time >= now() - INTERVAL '%[2]d seconds'
  GROUP BY date_bin(INTERVAL '%[3]d seconds', time)
)
SELECT CAST(p.bucket AS BIGINT) / 1000000000 AS bucket_s, p.probes, p.replies,
       l.min_ms, l.max_ms, l.avg_ms, l.p50_ms, l.p95_ms, l.p99_ms, l.jitter_ms
FROM probes p LEFT JOIN latency l ON p.bucket = l.bucket
ORDER BY p.bucket`, ip, win, bin)

	rows, err := q.Query(ctx, sql)
	if err != nil {
		return nil, err
	}
	points := make([]HistoryPoint, 0, len(rows))
	for _, r := range rows {
		p := HistoryPoint{
			Start:   time.Unix(int64(num(r["bucket_s"])), 0),
			Probes:  int(num(r["probes"])),
			Replies: int(num(r["replies"])),
			MinMs:   num(r["min_ms"]),
			MaxMs:   num(r["max_ms"]),
			AvgMs:   num(r["avg_ms"]),
			P50Ms:   num(r["p50_ms"]),
			P95Ms:   num(r["p95_ms"]),
			P99Ms:   num(r["p99_ms"]),
		}
		if v, ok := r["jitter_ms"].(json.Number); ok {
			if f, err := v.Float64(); err == nil {
				p.JitterMs = &f
			}
		}
		points = append(points, p)
	}
	return points, nil
}

// num converts a JSON number (or null) to float64; null and invalid values give 0.
func num(v any) float64 {
	if n, ok := v.(json.Number); ok {
		f, _ := n.Float64()
		return f
	}
	return 0
}
