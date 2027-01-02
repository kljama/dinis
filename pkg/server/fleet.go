package server

import (
	"fmt"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"

	"dinis/pkg/store"
)

const (
	// fleetSampleInterval is the time for one sample of the fleet history. Each such part of
	// the clock time (12:00, 12:05, ...) gets at most one sample.
	fleetSampleInterval = 5 * time.Minute
	// fleetCheckInterval is how often DINIS looks if the sample of the current part is there.
	// So a part in which hosts were not pinged yet gets its sample soon after they are.
	fleetCheckInterval = 10 * time.Second
	fleetHistoryKeep   = 7 * 24 * time.Hour
	maxFleetSamples    = int(fleetHistoryKeep / fleetSampleInterval)
)

// fleetHistory is the fleet history in memory. The samples are in the order of their time.
// A change makes a new slice, so a reader can use the old one without the lock.
type fleetHistory struct {
	mu      sync.RWMutex
	samples []store.FleetSample
}

func (f *fleetHistory) get() []store.FleetSample {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.samples
}

func (f *fleetHistory) set(samples []store.FleetSample) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.samples = samples
}

// loadFleetHistory reads the history file. A file that DINIS cannot use gives a warning and
// an empty history, and does not stop the start. The next sample replaces the file.
func (c *Coordinator) loadFleetHistory() {
	samples, err := c.store.LoadFleetHistory()
	if err != nil {
		// The error can have a part of the file: in quotes, and with a maximum length
		text := err.Error()
		if len(text) > maxLoggedPathLen {
			text = text[:maxLoggedPathLen]
		}
		log.Printf("[DINIS] Warning: cannot read the fleet history file %s. DINIS starts with an empty fleet history. Cause: %s", strconv.Quote(c.store.FleetHistoryPath()), strconv.Quote(text))
		return
	}
	// The file can be from another program
	samples = slices.DeleteFunc(samples, func(s store.FleetSample) bool {
		return s.Time.IsZero() || s.Up < 0 || s.Down < 0 || s.Pending < 0
	})
	for i := range samples {
		samples[i].Time = samples[i].Time.UTC().Truncate(time.Second)
	}
	slices.SortFunc(samples, func(a, b store.FleetSample) int { return a.Time.Compare(b.Time) })
	c.fleet.set(samples[max(0, len(samples)-maxFleetSamples):])
}

// fleetLoop saves the samples of the fleet history.
func (c *Coordinator) fleetLoop() {
	ticker := time.NewTicker(c.fleetCheckEvery)
	defer ticker.Stop()
	for {
		select {
		case <-c.stopChan:
			return
		case now := <-ticker.C:
			c.sampleFleet(now)
		}
	}
}

// sampleFleet adds the sample of the time now to the fleet history and saves it, if the
// history has no sample for this part of the clock time. There is no sample while more than
// 1 % of the hosts are not pinged yet (for example after a restart), and none without
// hosts. Excluded hosts do not count: DINIS does not ping them. Only one goroutine at a time
// calls this function.
func (c *Coordinator) sampleFleet(now time.Time) {
	now = now.UTC().Truncate(time.Second)
	samples := c.fleet.get()
	if n := len(samples); n > 0 && samples[n-1].Time.Truncate(fleetSampleInterval).Equal(now.Truncate(fleetSampleInterval)) {
		return
	}
	summary := c.pinger.GetSummary()
	hosts := summary.UpCount + summary.DownCount + summary.PendingCount
	if hosts == 0 || summary.PendingCount*100 > hosts {
		return
	}

	// The samples of the last 7 days before this one. A sample that is later than this one
	// is from before the clock was set back, and it leaves the history.
	kept := make([]store.FleetSample, 0, len(samples)+1)
	for _, s := range samples {
		if s.Time.After(now.Add(-fleetHistoryKeep)) && s.Time.Before(now) {
			kept = append(kept, s)
		}
	}
	kept = append(kept, store.FleetSample{Time: now, Up: summary.UpCount, Down: summary.DownCount, Pending: summary.PendingCount})
	kept = kept[max(0, len(kept)-maxFleetSamples):]
	c.fleet.set(kept)

	// After a save that failed, the history stays in memory, and the next save writes it
	if err := c.store.SaveFleetHistory(kept); err != nil {
		c.fleetSaveErrors.log(fmt.Sprintf("Error saving the fleet history: %v", err))
	}
}

// fleetSamples returns the samples of the time window before now. The result is not nil.
func (c *Coordinator) fleetSamples(now time.Time, window time.Duration) []store.FleetSample {
	res := []store.FleetSample{}
	for _, s := range c.fleet.get() {
		if s.Time.After(now.Add(-window)) && !s.Time.After(now) {
			res = append(res, s)
		}
	}
	return res
}

// handleFleetHistory answers GET /api/fleet/history?window=24h|7d.
func (s *Server) handleFleetHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	// Without the parameter, the window is 24h. DINIS accepts no other value, not an empty
	// one and not two values.
	query, err := url.ParseQuery(r.URL.RawQuery)
	name := "24h"
	values := query["window"]
	if len(values) == 1 {
		name = values[0]
	}
	window, ok := map[string]time.Duration{"24h": 24 * time.Hour, "7d": fleetHistoryKeep}[name]
	if err != nil || len(values) > 1 || !ok {
		writeError(w, http.StatusBadRequest, "The query parameter window must be 24h or 7d")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Window      string              `json:"window"`
		IntervalSec int                 `json:"intervalSec"`
		Samples     []store.FleetSample `json:"samples"`
	}{name, int(fleetSampleInterval / time.Second), s.coord.fleetSamples(time.Now(), window)})
}
