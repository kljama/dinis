package server

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"syscall"
	"time"

	"dinis/pkg/influxdb"
	"dinis/pkg/timeseries"
)

const (
	// historyCacheTTL: the host modal refreshes every few seconds; an InfluxDB query over
	// many days reads many files, so its answer is kept for this long.
	historyCacheTTL = time.Minute
	// historyCacheMax bounds the cache (one entry per host and window).
	historyCacheMax = 512
	// historyMaxPoints: windows longer than this many hours use buckets of several hours.
	historyMaxPoints = 720
)

type cachedHistory struct {
	points  []timeseries.RollupPoint
	expires time.Time
}

// historyBucket returns the bucket size for a window: 1 hour, or more for windows over 30
// days, so that a chart has at most historyMaxPoints points.
func historyBucket(window time.Duration) time.Duration {
	hours := int64(math.Ceil(window.Hours() / historyMaxPoints))
	if hours < 1 {
		hours = 1
	}
	return time.Duration(hours) * time.Hour
}

const (
	// unlimitedHistoryWindow is the longest window for a database without a retention period.
	unlimitedHistoryWindow = 365 * 24 * time.Hour
	// retentionCacheTTL and retentionQueryWait: DINIS reads the retention period of the
	// database a maximum of one time each minute, and it waits for it only a short time.
	retentionCacheTTL  = time.Minute
	retentionQueryWait = 5 * time.Second
)

type cachedRetention struct {
	mu      sync.Mutex
	expires time.Time
	period  time.Duration // 0: no retention period
	found   bool          // InfluxDB gave the period of the database
}

// databaseRetention returns the retention period that the database has. This can be a
// different period than the one of the configuration: without a value, DINIS does not change
// an existing database. Requests at the same time get the answer of one query. The query does
// not end with the request of a client, because other requests use its result.
func (c *Coordinator) databaseRetention() (time.Duration, bool) {
	r := &c.retention
	r.mu.Lock()
	defer r.mu.Unlock()
	if !time.Now().Before(r.expires) {
		ctx, cancel := context.WithTimeout(context.Background(), retentionQueryWait)
		defer cancel()
		var err error
		r.period, r.found, err = c.influxQuery.RetentionPeriod(ctx)
		// An error gets no log line: the history query has the same problem and logs it, or
		// the token cannot read this table, and DINIS uses the configuration.
		r.found = r.found && err == nil
		r.expires = time.Now().Add(retentionCacheTTL)
	}
	return r.period, r.found
}

// maxHistoryWindow is the longest window that DINIS asks InfluxDB for: the retention period
// of the database. If DINIS cannot read it, the period of the configuration applies. With no
// period in the two, the maximum is 365 days.
func (c *Coordinator) maxHistoryWindow() time.Duration {
	if period, found := c.databaseRetention(); found {
		if period <= 0 {
			return unlimitedHistoryWindow
		}
		return period
	}
	if c.retentionDays <= 0 {
		return unlimitedHistoryWindow
	}
	// The limit of 100 years keeps the result in the range of a duration
	return time.Duration(min(c.retentionDays, 36500)) * 24 * time.Hour
}

// influxHistory returns the history of a host from InfluxDB, in the format of the in-memory
// rollups. The first and the last bucket can be partial: they are marked with Partial.
func (c *Coordinator) influxHistory(ctx context.Context, ip string, window time.Duration) ([]timeseries.RollupPoint, error) {
	key := ip + "|" + window.String()
	now := time.Now()
	c.histMu.Lock()
	if e, ok := c.histCache[key]; ok && now.Before(e.expires) {
		c.histMu.Unlock()
		return e.points, nil
	}
	c.histMu.Unlock()

	bucket := historyBucket(window)
	rows, err := c.influxQuery.HostHistory(ctx, ip, window, bucket)
	if err != nil {
		return nil, err
	}
	start := now.Add(-window)
	points := make([]timeseries.RollupPoint, 0, len(rows))
	for _, r := range rows {
		p := timeseries.RollupPoint{
			Timestamp:         r.Start,
			BucketDuration:    bucket,
			BucketDurationSec: bucket.Seconds(),
			BucketDurationStr: bucket.String(),
			SampleCount:       r.Probes,
			Partial:           r.Start.Before(start) || r.Start.Add(bucket).After(now),
		}
		if r.Probes > 0 {
			p.PacketLossPct = round3f(100 * float64(r.Probes-r.Replies) / float64(r.Probes))
			p.UpRatio = round6f(float64(r.Replies) / float64(r.Probes))
		}
		if r.Replies > 0 {
			p.MinLatencyMs = round3f(r.MinMs)
			p.MaxLatencyMs = round3f(r.MaxMs)
			p.AvgLatencyMs = round3f(r.AvgMs)
			p.P50LatencyMs = round3f(r.P50Ms)
			p.P95LatencyMs = round3f(r.P95Ms)
			p.P99LatencyMs = round3f(r.P99Ms)
		}
		if r.JitterMs != nil {
			j := round3f(*r.JitterMs)
			p.JitterMs = &j
		}
		points = append(points, p)
	}

	c.histMu.Lock()
	if len(c.histCache) >= historyCacheMax {
		clear(c.histCache)
	}
	c.histCache[key] = cachedHistory{points: points, expires: now.Add(historyCacheTTL)}
	c.histMu.Unlock()
	return points, nil
}

// historyErrorAnswer returns the text for a client when the history cannot come from
// InfluxDB. The error can have the address of InfluxDB, the address of a DNS server and the
// text of another server, so the answer has only a fixed text, a status or the text of an
// error number of the operating system. writeHistoryError writes the details to the log. The
// chart of the dashboard shows only the first 85 characters: keep each text below that.
func historyErrorAnswer(err error) string {
	if errors.Is(err, influxdb.ErrInvalidURL) {
		return "No history: the URL of InfluxDB in the configuration of DINIS is not valid"
	}
	var status *influxdb.StatusError
	if errors.As(err, &status) {
		switch {
		case status.Status == http.StatusUnauthorized:
			return "No history: InfluxDB did not get a valid token from DINIS (status 401)"
		case status.FileLimit():
			return "No history: too many files for InfluxDB in this window. Select a shorter window."
		}
		return fmt.Sprintf("No history: InfluxDB returned an error (status %d)", status.Status)
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "No history: DINIS cannot find the address of the InfluxDB host"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "No history: InfluxDB did not answer in time"
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return "No history: the request to InfluxDB failed (" + errno.Error() + ")"
	}
	if errors.Is(err, influxdb.ErrRequestFailed) {
		return "No history: the request to InfluxDB failed"
	}
	return "No history: DINIS cannot read the answer of InfluxDB"
}

// maxLoggedHistoryError is the maximum length of the error in the log line of
// writeHistoryError, in bytes, without the "..." of a cut. An error of net/http can have a
// long text of another server, for example the first line of an answer that is not HTTP.
const maxLoggedHistoryError = 1000

// writeHistoryError answers a request whose history InfluxDB does not give: 502 with the
// text of historyErrorAnswer. The details go to the log. The dashboard sends the request
// again at each refresh, so the log gets a maximum of one line each minute after the first
// one (repeatedError). If the client closed the connection (for example, the user closed
// the page), DINIS stopped the query itself: there is no error of InfluxDB and no line.
func (s *Server) writeHistoryError(w http.ResponseWriter, r *http.Request, ip string, window time.Duration, err error) {
	if r.Context().Err() == nil {
		text := err.Error()
		if len(text) > maxLoggedHistoryError {
			text = strings.ToValidUTF8(text[:maxLoggedHistoryError], "") + "..."
		}
		s.coord.historyErrors.log(fmt.Sprintf("Cannot read the history of %s (window %s) from InfluxDB: %s", ip, window, text))
	}
	writeError(w, http.StatusBadGateway, historyErrorAnswer(err))
}

func round3f(v float64) float64 {
	return math.Round(v*1000) / 1000
}

func round6f(v float64) float64 {
	return math.Round(v*1e6) / 1e6
}
