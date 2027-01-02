package server

import (
	"errors"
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

// fleetHistory is the fleet history in memory. The samples are in the order in which DINIS
// added them, which is not the order of their time after the clock was set back.
// A change makes a new slice, so a reader can use the old one without the lock.
type fleetHistory struct {
	mu      sync.RWMutex
	samples []store.FleetSample
	// keepFile: DINIS could not read the history file at the start, and does not write it.
	// Set before Start only.
	keepFile bool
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

// loadFleetHistory reads the history file. A problem with the file gives a warning and an
// empty history, and does not stop the start. The next sample replaces a file with content
// that DINIS cannot use. DINIS does not write a file that it could not read (for example one
// of another user): its content can be good.
func (c *Coordinator) loadFleetHistory() {
	samples, err := c.store.LoadFleetHistory()
	if err != nil {
		result := "the next sample replaces the file"
		if !errors.Is(err, store.ErrFleetHistoryContent) {
			c.fleet.keepFile = true
			result = "does not write this file. Correct the cause, then start DINIS again"
		}
		// The error can have a part of the file: in quotes, and with a maximum length
		text := err.Error()
		if len(text) > maxLoggedPathLen {
			text = text[:maxLoggedPathLen]
		}
		log.Printf("[DINIS] Warning: cannot read the fleet history file %s. DINIS starts with an empty fleet history and %s. Cause: %s", strconv.Quote(c.store.FleetHistoryPath()), result, strconv.Quote(text))
		return
	}
	// The file can be from another program. DINIS cannot save a time with a year after 9999,
	// which a time with a zone can have in UTC.
	samples = slices.DeleteFunc(samples, func(s store.FleetSample) bool {
		year := s.Time.UTC().Year()
		return s.Time.IsZero() || year < 0 || year > 9999 || s.Up < 0 || s.Down < 0 || s.Pending < 0
	})
	for i := range samples {
		samples[i].Time = samples[i].Time.UTC().Truncate(time.Second)
	}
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
// last two samples that DINIS added are not of this part of the clock time. There is no
// sample while more than 1 % of the hosts are not pinged yet (for example after a restart),
// and none without hosts. Excluded hosts do not count: DINIS does not ping them. Only one
// goroutine at a time calls this function.
//
// The clock can be wrong, for example on a host without a battery clock before NTP syncs.
// So the time of a sample removes no other sample: the history loses only the sample that
// DINIS added first, when it is full. Two samples, not one, stop a clock that two sources
// set in turn from filling the history.
func (c *Coordinator) sampleFleet(now time.Time) {
	now = now.UTC().Truncate(time.Second)
	samples := c.fleet.get()
	for _, s := range samples[max(0, len(samples)-2):] {
		if s.Time.Truncate(fleetSampleInterval).Equal(now.Truncate(fleetSampleInterval)) {
			return
		}
	}
	summary := c.pinger.GetSummary()
	hosts := summary.UpCount + summary.DownCount + summary.PendingCount
	if hosts == 0 || summary.PendingCount*100 > hosts {
		return
	}

	// A new slice, because of the readers
	kept := append(slices.Clip(samples), store.FleetSample{Time: now, Up: summary.UpCount, Down: summary.DownCount, Pending: summary.PendingCount})
	kept = kept[max(0, len(kept)-maxFleetSamples):]
	c.fleet.set(kept)
	if c.fleet.keepFile {
		return
	}

	// After a save that failed, the history stays in memory, and the next save writes it
	if err := c.store.SaveFleetHistory(kept); err != nil {
		c.fleetSaveErrors.log(fmt.Sprintf("Error saving the fleet history: %v", err))
	}
}

// fleetSamples returns the samples of the time window before now, in the order of their
// time. The result is not nil.
func (c *Coordinator) fleetSamples(now time.Time, window time.Duration) []store.FleetSample {
	res := []store.FleetSample{}
	for _, s := range c.fleet.get() {
		if s.Time.After(now.Add(-window)) && !s.Time.After(now) {
			res = append(res, s)
		}
	}
	slices.SortStableFunc(res, func(a, b store.FleetSample) int { return a.Time.Compare(b.Time) })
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
