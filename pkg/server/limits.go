package server

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"
)

// Limits for requests that need much memory and processor time: the list of all hosts, the
// list of subnets, the CSV files and the configuration file. Without them, one client can
// use all memory, and it can delay the probes.
const (
	maxLargeRequests          = 8  // at the same time, for all clients
	maxLargeRequestsPerClient = 2  // at the same time, for one client
	maxLargeWaitingPerClient  = 64 // a client with more waiting requests gets 429 at once
	largeRequestWait          = 10 * time.Second

	maxStreamsPerClient = 64

	// A client must read each part of an answer in this time, or DINIS closes the connection
	slowClientTimeout = 15 * time.Second
	answerPartBytes   = 64 << 10

	// A client must send the body of a request in this time
	requestBodyTimeout = 15 * time.Second
)

var (
	errClientBusy = errors.New("this client has too many large requests at the same time")
	errServerBusy = errors.New("DINIS has too many large requests at the same time")
)

// requestLimit lets a limited number of requests run at the same time, in total and for each
// client. More requests wait. A request that ends lets the first waiting request run whose
// client is below its limit, so a client with many requests does not stop the others.
type requestLimit struct {
	total, perClient, waitingPerClient int
	wait                               time.Duration

	mu      sync.Mutex
	running int
	clients map[string]*clientRequests
	queue   []*waitingRequest
}

type clientRequests struct{ running, waiting int }

type waitingRequest struct {
	client string
	start  chan struct{} // closed when the request can run
}

func newRequestLimit(total, perClient, waitingPerClient int, wait time.Duration) *requestLimit {
	return &requestLimit{
		total: total, perClient: perClient, waitingPerClient: waitingPerClient, wait: wait,
		clients: make(map[string]*clientRequests),
	}
}

// acquire waits until a request of the client can run. Call release after each acquire that
// returns no error.
func (l *requestLimit) acquire(ctx context.Context, client string) error {
	l.mu.Lock()
	c := l.clients[client]
	if c == nil {
		c = &clientRequests{}
		l.clients[client] = c
	}
	if l.running < l.total && c.running < l.perClient {
		l.running++
		c.running++
		l.mu.Unlock()
		return nil
	}
	if c.waiting >= l.waitingPerClient {
		l.mu.Unlock()
		return errClientBusy
	}
	w := &waitingRequest{client: client, start: make(chan struct{})}
	c.waiting++
	l.queue = append(l.queue, w)
	l.mu.Unlock()

	timer := time.NewTimer(l.wait)
	defer timer.Stop()
	var err error
	select {
	case <-w.start:
		return nil
	case <-ctx.Done():
		err = ctx.Err()
	case <-timer.C:
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	for i, q := range l.queue {
		if q == w {
			l.queue = append(l.queue[:i], l.queue[i+1:]...)
			c.waiting--
			if err == nil {
				err = errServerBusy
				if c.running >= l.perClient {
					err = errClientBusy
				}
			}
			l.forgetUnsafe(client)
			return err
		}
	}
	return nil // release let the request run at the same moment
}

func (l *requestLimit) release(client string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.running--
	l.clients[client].running--

	waiting := l.queue[:0]
	for _, w := range l.queue {
		c := l.clients[w.client]
		if l.running < l.total && c.running < l.perClient {
			l.running++
			c.running++
			c.waiting--
			close(w.start)
		} else {
			waiting = append(waiting, w)
		}
	}
	clear(l.queue[len(waiting):])
	l.queue = waiting
	l.forgetUnsafe(client)
}

// forgetUnsafe removes a client with no requests, so that the map does not grow.
func (l *requestLimit) forgetUnsafe(client string) {
	if c := l.clients[client]; c != nil && c.running == 0 && c.waiting == 0 {
		delete(l.clients, client)
	}
}

// clientKey is the name of a client for the limits: its IPv4 address, or the /64 network of its
// IPv6 address, because one system usually has all addresses of such a network. All clients whose
// address DINIS does not know are one client.
func (s *Server) clientKey(r *http.Request) string {
	ip := s.getClientIP(r)
	if ip != nil && ip.To4() == nil {
		ip = ip.Mask(net.CIDRMask(64, 128))
	}
	return ip.String()
}

// largeRequest applies the limit for large requests to a handler.
func (s *Server) largeRequest(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		client := s.clientKey(r)
		if err := s.largeRequests.acquire(r.Context(), client); err != nil {
			status := http.StatusServiceUnavailable
			if errors.Is(err, errClientBusy) {
				status = http.StatusTooManyRequests
			}
			w.Header().Set("Retry-After", "5")
			writeError(w, status, "Try again later: "+err.Error())
			return
		}
		defer s.largeRequests.release(client)
		s.limitTime(w, r) // the time starts after the wait
		next(w, r)
	}
}

// HTTPServer returns the HTTP server of DINIS. Its time limits apply to each request, also if
// net/http answers it without a call of ServeHTTP (a bad request, an unknown Expect header).
func (s *Server) HTTPServer() *http.Server {
	return &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 15 * time.Second,
		ReadTimeout:       s.bodyTimeout,
		WriteTimeout:      s.slowClientTimeout,
		IdleTimeout:       120 * time.Second,
		ConnContext:       limitSendBuffer,
	}
}

// limitTime starts the time again that a client has to read what DINIS writes and to send the
// body of its request. net/http itself also reads and writes in a handler: it sends
// "100 Continue", and it reads the rest of a body before it sends an answer. handleSSE removes
// the write limit for an open stream. DINIS never removes the read limit: net/http does this
// when the body is complete.
func (s *Server) limitTime(w http.ResponseWriter, r *http.Request) {
	s.limitWriteTime(w)
	if r.ContentLength != 0 { // -1: the length is not known
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(s.bodyTimeout))
	}
}

func (s *Server) limitWriteTime(w http.ResponseWriter) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(s.slowClientTimeout))
}

// answerWriter writes an answer in parts and gives the client a limited time for each part. A
// client that does not read then cannot keep the answer in the memory of DINIS.
type answerWriter struct {
	http.ResponseWriter
	rc      *http.ResponseController
	timeout time.Duration
}

func (w *answerWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *answerWriter) Write(b []byte) (int, error) {
	written := 0
	for {
		part := b[written:min(written+answerPartBytes, len(b))]
		_ = w.rc.SetWriteDeadline(time.Now().Add(w.timeout))
		n, err := w.ResponseWriter.Write(part)
		written += n
		if err != nil || written >= len(b) {
			return written, err
		}
	}
}

// serveWithTimeout runs the handler with an answerWriter. The event stream has its own limits.
func (s *Server) serveWithTimeout(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/stream" {
		s.mux.ServeHTTP(w, r)
		return
	}
	rc := http.NewResponseController(w)
	s.mux.ServeHTTP(&answerWriter{ResponseWriter: w, rc: rc, timeout: s.slowClientTimeout}, r)
}

// connSendBuffer is the send buffer of a connection in the kernel (Linux uses two times this
// value). The kernel accepts more data only when about one third of the buffer is free. By
// default, the buffer can grow to 4 MB: a slow client then needs more than slowClientTimeout
// for one third, and DINIS closes its connection although it reads.
const connSendBuffer = 128 << 10

// limitSendBuffer is the ConnContext function of the HTTP server.
func limitSendBuffer(ctx context.Context, conn net.Conn) context.Context {
	if c, ok := conn.(*net.TCPConn); ok {
		_ = c.SetWriteBuffer(connSendBuffer)
	}
	return ctx
}
