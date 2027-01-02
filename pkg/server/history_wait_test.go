package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"
)

// pending returns the history queries that wait or run, and the requests that wait for them.
func pending(c *Coordinator) (queries, requests int) {
	c.histMu.Lock()
	defer c.histMu.Unlock()
	for _, call := range c.histCalls {
		requests += call.waiters
	}
	return len(c.histCalls), requests
}

// block starts 2 history requests whose queries take the 2 places.
func block(t *testing.T, ctx context.Context, srv *Server, stub *slowInflux) {
	t.Helper()
	getHistory(ctx, srv, 1)
	getHistory(ctx, srv, 2)
	eventually(t, "2 queries in InfluxDB", func() bool { running, _, _, _ := stub.counts(); return running == 2 })
}

// A query waits for a limited time. Then the request gets 503, with a text for the chart of
// the dashboard.
func TestHistoryRequestWaitsForALimitedTime(t *testing.T) {
	srv, coord, stub := slowHistory(t)
	if coord.histWait != 10*time.Second {
		t.Errorf("expected a wait of 10 seconds, got %v", coord.histWait)
	}
	block(t, context.Background(), srv, stub)
	coord.histWait = 100 * time.Millisecond
	logged := captureLog(t)
	seen := 0

	start := time.Now()
	rec := answerOf(t, getHistory(context.Background(), srv, 3))
	if waited := time.Since(start); waited < 100*time.Millisecond {
		t.Errorf("expected a wait of 100 ms, got %v", waited)
	}
	var body struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	const want = "No history: too many history queries at this time. Try again in some seconds."
	if rec.Code != http.StatusServiceUnavailable || body.Error != want || rec.Header().Get("Retry-After") != "5" {
		t.Errorf("expected 503 with Retry-After and %q, got %d %q %s", want, rec.Code, rec.Header().Get("Retry-After"), rec.Body.String())
	}
	if len(want) > maxChartMessage {
		t.Errorf("the chart shows %d characters, and the answer has %d", maxChartMessage, len(want))
	}
	if _, _, total, _ := stub.counts(); total != 2 {
		t.Errorf("expected no query for the refused request, got %d queries", total)
	}
	if lines := newLines(logged, &seen); len(lines) != 0 {
		t.Errorf("expected no log line, got %q", lines)
	}
}

// Requests that end free their places. The test ends the requests in a fixed order: if all
// end at the same time, the query that waits can get a free place before DINIS knows that
// its request ended. Then the number of queries that InfluxDB gets is not always the same.
func TestCancelledHistoryRequestsFreeTheirPlace(t *testing.T) {
	for name, waitingEndsFirst := range map[string]bool{
		"the request that waits ends first": true,
		"the requests that run end first":   false,
	} {
		t.Run(name, func(t *testing.T) {
			srv, coord, stub := slowHistory(t)
			running, endRunning := context.WithCancel(context.Background())
			defer endRunning()
			waiting, endWaiting := context.WithCancel(context.Background())
			defer endWaiting()
			block(t, running, srv, stub)
			third := getHistory(waiting, srv, 3)
			eventually(t, "3 queries", func() bool { queries, _ := pending(coord); return queries == 3 })

			queries := 2 // the queries that InfluxDB gets
			if waitingEndsFirst {
				endWaiting()
				answerOf(t, third)
				endRunning()
			} else {
				endRunning()
				queries = 3
				eventually(t, "the query that waited runs", func() bool { running, _, total, _ := stub.counts(); return running == 1 && total == 3 })
				endWaiting()
				answerOf(t, third)
			}
			eventually(t, "the queries in InfluxDB stop", func() bool { _, _, _, cancelled := stub.counts(); return cancelled == queries })
			eventually(t, "no query stays and the places are free", func() bool {
				calls, _ := pending(coord)
				return calls == 0 && len(coord.histSlots) == 0
			})

			// The same host and window, and a new one: each gets a place
			next := []<-chan int{status(getHistory(context.Background(), srv, 1)), status(getHistory(context.Background(), srv, 4))}
			eventually(t, "2 new queries", func() bool { running, _, total, _ := stub.counts(); return running == 2 && total == queries+2 })
			close(stub.release)
			for _, done := range next {
				if code := <-done; code != http.StatusOK {
					t.Errorf("expected 200, got %d", code)
				}
			}
		})
	}
}

// A query can get a free place after all its requests ended: Go selects one of the cases
// that are ready at random. Then the query must free the place, and InfluxDB must not get
// it. The test calls runHistoryCall directly, many times, because a request cannot make
// this occur each time.
func TestEndedHistoryQueryKeepsNoPlace(t *testing.T) {
	_, coord, stub := slowHistory(t)
	close(stub.release) // a query that gets to InfluxDB must not stop the test
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for i := range 1000 { // about half of the calls get a place
		call := &historyCall{cancel: cancel, done: make(chan struct{})}
		coord.runHistoryCall(ctx, call, "192.0.2.9", "192.0.2.9", 24*time.Hour)
		if !errors.Is(call.err, context.Canceled) {
			t.Fatalf("call %d: expected %v, got %v", i, context.Canceled, call.err)
		}
		if used := len(coord.histSlots); used != 0 {
			t.Fatalf("call %d: expected no place in use, got %d", i, used)
		}
	}
	if _, _, total, _ := stub.counts(); total != 0 {
		t.Errorf("expected no query in InfluxDB, got %d", total)
	}
}

// The query that two requests share continues while one of them waits.
func TestSharedHistoryQueryContinuesForTheOtherRequest(t *testing.T) {
	srv, coord, stub := slowHistory(t)
	ctx, cancel := context.WithCancel(context.Background())
	first := getHistory(ctx, srv, 1)
	eventually(t, "the query", func() bool { running, _, _, _ := stub.counts(); return running == 1 })
	second := getHistory(context.Background(), srv, 1)
	eventually(t, "2 requests", func() bool { _, requests := pending(coord); return requests == 2 })

	cancel()
	answerOf(t, first)
	time.Sleep(100 * time.Millisecond) // a query that stops would stop in this time
	stub.release <- struct{}{}
	if rec := answerOf(t, second); rec.Code != http.StatusOK {
		t.Errorf("expected 200, got %d %s", rec.Code, rec.Body.String())
	}
	if _, _, total, cancelled := stub.counts(); total != 1 || cancelled != 0 {
		t.Errorf("expected 1 query that did not stop, got %d with %d stopped", total, cancelled)
	}
}

// A query that waits ends when its requests end, also while the 2 places stay in use. A
// request after that does not get this query.
func TestWaitingHistoryQueryEndsWithItsRequests(t *testing.T) {
	srv, coord, stub := slowHistory(t)
	block(t, context.Background(), srv, stub)
	before := runtime.NumGoroutine()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for range 100 {
		if _, err := coord.influxHistory(ctx, "192.0.2.9", 24*time.Hour); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected %v, got %v", context.Canceled, err)
		}
		if queries, _ := pending(coord); queries != 2 {
			t.Fatalf("expected only the 2 queries that run, got %d", queries)
		}
	}
	eventually(t, "the goroutines end", func() bool { return runtime.NumGoroutine() <= before })
	if _, _, total, _ := stub.counts(); total != 2 {
		t.Errorf("expected 2 queries in InfluxDB, got %d", total)
	}
}

// Many requests do not make many goroutines for queries: a maximum of 32 queries run or wait.
func TestManyHistoryRequestsHaveALimit(t *testing.T) {
	srv, coord, stub := slowHistory(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	block(t, ctx, srv, stub)
	before := runtime.NumGoroutine()

	const requests = 200
	var answers []<-chan int
	for host := range requests {
		answers = append(answers, status(getHistory(ctx, srv, host+3)))
	}
	// 30 requests wait with the 2 that run. The others get 503 immediately.
	const waiting = historyMaxPending - historyMaxQueries
	answered := make(chan int, requests)
	for _, done := range answers {
		go func() { answered <- <-done }()
	}
	for range requests - waiting {
		select {
		case code := <-answered:
			if code != http.StatusServiceUnavailable {
				t.Fatalf("expected 503, got %d", code)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no answer after 5 seconds")
		}
	}
	if queries, _ := pending(coord); queries != historyMaxPending {
		t.Errorf("expected %d queries, got %d", historyMaxPending, queries)
	}
	if _, most, total, _ := stub.counts(); most != 2 || total != 2 {
		t.Errorf("expected 2 queries in InfluxDB, got %d with a maximum of %d", total, most)
	}

	cancel()
	for range waiting {
		<-answered
	}
	eventually(t, "no query stays", func() bool { queries, _ := pending(coord); return queries == 0 })
	eventually(t, "the goroutines end", func() bool { return runtime.NumGoroutine() <= before })
}

// status gives the status of the answer.
func status(done <-chan *httptest.ResponseRecorder) <-chan int {
	code := make(chan int, 1)
	go func() { code <- (<-done).Code }()
	return code
}
