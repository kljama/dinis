package influxdb

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"testing"
	"time"
)

// benchWriter is a Writer without its flush loop. Its requests go to a function in memory,
// so no benchmark uses the network or a timer.
func benchWriter() *Writer {
	w := &Writer{
		url:         "http://influx.invalid:8181",
		bucket:      "benchdb",
		batchSize:   math.MaxInt,
		flushSignal: make(chan struct{}, 1),
		client:      &http.Client{Transport: acceptAll{}},
	}
	w.dbReady.Store(true)
	return w
}

type acceptAll struct{}

func (acceptAll) RoundTrip(r *http.Request) (*http.Response, error) {
	if _, err := io.Copy(io.Discard, r.Body); err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody, Request: r}, nil
}

// Several probe workers add lines at the same time. With one CPU, as in
// scripts/bench-compare.sh, they do not run in parallel: run it with -cpu to see the cost
// of the lock.
func BenchmarkWriteProbe(b *testing.B) {
	w := benchWriter()
	ts := time.Unix(1700000000, 0)
	w.buf.Grow(4 << 20)
	b.ResetTimer()
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for i := 1; pb.Next(); i++ {
			w.WriteProbe("192.168.1.100", "core-switch-01", "192.168.1.0/24", 1.452, true, ts)
			if i%1000 == 0 {
				w.mu.Lock()
				w.buf.Reset()
				w.mu.Unlock()
			}
		}
	})
	if w.droppedLines.Load() != 0 {
		b.Fatal("the buffer was full, and lines were dropped")
	}
}

// One operation adds the line of one probe result to the buffer.
func BenchmarkWriteProbeLine(b *testing.B) {
	w := benchWriter()
	ts := time.Unix(1700000000, 0)
	w.buf.Grow(1 << 20)
	i := 0
	b.ReportAllocs()
	for b.Loop() {
		w.WriteProbe("192.168.1.100", "core switch, rack=1", "192.168.1.0/24", 1.452, true, ts)
		if i++; i%1000 == 0 {
			w.buf.Reset()
		}
	}
}

// One operation sends the buffered lines.
func BenchmarkFlush(b *testing.B) {
	for _, n := range []int{1000, 10000} {
		b.Run(fmt.Sprintf("lines=%d", n), func(b *testing.B) {
			w := benchWriter()
			ts := time.Unix(1700000000, 0)
			for range n {
				w.WriteProbe("192.168.1.100", "core-switch-01", "192.168.1.0/24", 1.452, true, ts)
			}
			payload := append([]byte(nil), w.buf.Bytes()...)
			b.ReportAllocs()
			for b.Loop() {
				w.buf.Reset()
				w.buf.Write(payload)
				if !w.flushWithContext(context.Background(), 1) {
					b.Fatal("the flush failed")
				}
			}
		})
	}
}
