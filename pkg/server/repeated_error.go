package server

import (
	"log"
	"sync"
	"time"
)

// repeatedErrorInterval is the time between two lines of a repeatedError.
const repeatedErrorInterval = time.Minute

// repeatedError writes an error to the log that can come many times in a short time, for
// example while the disk is full. The first error gets its line at once. After a line,
// DINIS counts the errors of the next minute, and then it writes one line with their number
// and the last one. After a minute with no error, the next error is a first one again. So
// the log has all errors in its numbers, and a maximum of one line each minute after the
// first line. It does not have the text of the errors between the first one and the last one.
//
// When DINIS stops, it calls flush. After that, each error gets its line at once: the
// process can end before the end of a minute.
//
// The zero value is ready for use.
type repeatedError struct {
	mu      sync.Mutex
	timer   *time.Timer // runs for a minute after each line; nil: the next error is a first one
	count   int         // the errors since the last line
	last    string
	stopped bool // flush ran
}

// log writes text to the log, or it counts it for the line at the end of the minute.
func (e *repeatedError) log(text string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.timer != nil {
		e.count++
		e.last = text
		return
	}
	log.Printf("[DINIS] %s", text)
	if !e.stopped {
		e.timer = time.AfterFunc(repeatedErrorInterval, e.minuteEnds)
	}
}

func (e *repeatedError) minuteEnds() {
	e.mu.Lock()
	defer e.mu.Unlock()
	// If flush ran while this call waited for the lock, count is 0
	if e.count == 0 {
		e.timer = nil
		return
	}
	e.writeCount()
	e.timer = time.AfterFunc(repeatedErrorInterval, e.minuteEnds)
}

// flush writes the line for the errors that have no line yet, and it does not wait for the
// end of the minute. DINIS calls it when it stops.
func (e *repeatedError) flush() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stopped = true
	if e.timer != nil {
		e.timer.Stop()
		e.timer = nil
	}
	if e.count > 0 {
		e.writeCount()
	}
}

// writeCount writes the line with the number of the errors. The caller holds the lock.
func (e *repeatedError) writeCount() {
	log.Printf("[DINIS] %d more error(s) of this kind in the last minute. The last one: %s", e.count, e.last)
	e.count, e.last = 0, ""
}
