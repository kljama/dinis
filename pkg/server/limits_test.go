package server

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"dinis/pkg/alerts"
	"dinis/pkg/pinger"
)

func TestRequestLimit(t *testing.T) {
	ctx := context.Background()
	l := newRequestLimit(3, 2, 1, 20*time.Millisecond)
	for _, client := range []string{"a", "a", "b"} {
		if err := l.acquire(ctx, client); err != nil {
			t.Fatalf("request of %s: %v", client, err)
		}
	}
	if err := l.acquire(ctx, "a"); !errors.Is(err, errClientBusy) {
		t.Errorf("a third request of the same client: %v, expected errClientBusy", err)
	}
	if err := l.acquire(ctx, "c"); !errors.Is(err, errServerBusy) {
		t.Errorf("a fourth request in total: %v, expected errServerBusy", err)
	}

	// a waits first, but it is at its own limit: the free place is for c
	l.wait = 10 * time.Second
	started := make(chan string, 2)
	wait := func(client string) {
		t.Helper()
		before := waitingRequests(l)
		go func() {
			if err := l.acquire(ctx, client); err != nil {
				t.Errorf("the waiting request of %s: %v", client, err)
			}
			started <- client
		}()
		waitUntil(t, "the request waits", func() bool { return waitingRequests(l) == before+1 })
	}
	wait("a")
	wait("c")
	if err := l.acquire(ctx, "a"); !errors.Is(err, errClientBusy) {
		t.Errorf("a second waiting request of the same client: %v, expected errClientBusy at once", err)
	}
	l.release("b")
	if got := <-started; got != "c" {
		t.Errorf("the free place is for %s, expected c", got)
	}
	l.release("a")
	if got := <-started; got != "a" {
		t.Errorf("the free place is for %s, expected a", got)
	}

	// A client that goes away does not keep its place in the queue
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := l.acquire(canceled, "a"); !errors.Is(err, context.Canceled) {
		t.Errorf("a request that the client canceled: %v", err)
	}

	for _, client := range []string{"a", "a", "c"} {
		l.release(client)
	}
	if l.running != 0 || len(l.queue) != 0 || len(l.clients) != 0 {
		t.Errorf("state after the last request: %d running, %d waiting, %d clients", l.running, len(l.queue), len(l.clients))
	}
}

// startServer starts the HTTP server that main uses, with the time limits of srv.
func startServer(srv *Server) *httptest.Server {
	ts := httptest.NewUnstartedServer(nil)
	ts.Config = srv.HTTPServer()
	ts.Start()
	return ts
}

func waitingRequests(l *requestLimit) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.queue)
}

func waitUntil(t *testing.T, what string, done func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !done(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not in 10 seconds: %s", what)
		}
	}
}

// Each request that needs much memory has the limit, and the other requests do not have it.
func TestLargeRequestsHaveALimit(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	srv.largeRequests.wait = 10 * time.Millisecond
	const busy = "192.0.2.10"
	for range maxLargeRequestsPerClient {
		if err := srv.largeRequests.acquire(context.Background(), busy); err != nil {
			t.Fatal(err)
		}
	}
	send := func(client, method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader("{}"))
		req.RemoteAddr = net.JoinHostPort(client, "40000")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}
	for _, tc := range []struct {
		method, path string
		large        bool
	}{
		{"GET", "/api/hosts", true},
		{"GET", "/api/hosts?search=x&limit=1", true},
		{"GET", "/api/hosts/export", true},
		{"POST", "/api/hosts/import", true},
		{"GET", "/api/config", true},
		{"PUT", "/api/config", true},
		{"POST", "/api/config/preview", true},
		{"GET", "/api/summary", false},
		{"GET", "/api/subnets/matrix", false},
		{"GET", "/api/alerts", false},
		{"GET", "/metrics", false},
		{"GET", "/health", false},
		{"GET", "/", false},
	} {
		rec := send(busy, tc.method, tc.path)
		if refused := rec.Code == http.StatusTooManyRequests; refused != tc.large {
			t.Errorf("%s %s of the busy client: status %d", tc.method, tc.path, rec.Code)
		}
		if tc.large && rec.Header().Get("Retry-After") == "" {
			t.Errorf("%s %s: no Retry-After header", tc.method, tc.path)
		}
		if rec := send("192.0.2.11", tc.method, tc.path); rec.Code == http.StatusTooManyRequests || rec.Code == http.StatusServiceUnavailable && tc.path != "/health" {
			t.Errorf("%s %s of another client: status %d", tc.method, tc.path, rec.Code)
		}
	}

	// All places are in use
	for i := range maxLargeRequests - maxLargeRequestsPerClient {
		if err := srv.largeRequests.acquire(context.Background(), fmt.Sprint("client ", i)); err != nil {
			t.Fatal(err)
		}
	}
	if rec := send("192.0.2.11", "GET", "/api/hosts"); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("all places in use: status %d, expected 503", rec.Code)
	}
}

func TestClientKey(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	for addr, want := range map[string]string{
		"192.0.2.1:1234":             "192.0.2.1",
		"[::ffff:192.0.2.1]:1234":    "192.0.2.1",
		"[2001:db8:1:2:3:4:5:6]:123": "2001:db8:1:2::",
		"[2001:db8:1:2::9]:123":      "2001:db8:1:2::",
		"[2001:db8:1:3::9]:123":      "2001:db8:1:3::",
	} {
		if got := srv.clientKey(&http.Request{RemoteAddr: addr}); got != want {
			t.Errorf("clientKey(%s) = %s, expected %s", addr, got, want)
		}
	}

	// All clients that the proxy does not know are one client, and not the proxy
	if err := srv.SetTrustedProxies([]string{"10.0.0.1"}); err != nil {
		t.Fatal(err)
	}
	key := func(xff string) string {
		return srv.clientKey(&http.Request{RemoteAddr: "10.0.0.1:1234", Header: http.Header{"X-Forwarded-For": {xff}}})
	}
	unknown := key("unknown")
	if other := key("192.0.2.1, unix:"); other != unknown {
		t.Errorf("two unknown clients: %s and %s, expected the same key", unknown, other)
	}
	for _, addr := range []string{"10.0.0.1", "192.0.2.1"} {
		if unknown == key(addr) {
			t.Errorf("an unknown client has the key of %s", addr)
		}
	}
}

// A client that does not read its answer does not keep its place and the memory of the answer.
func TestClientThatDoesNotReadIsDisconnected(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	srv.slowClientTimeout = 200 * time.Millisecond
	hosts := make(map[string]*pinger.HostState)
	for i := range 20000 { // about 40 MB of JSON: more than the buffers of a connection
		ip := fmt.Sprintf("10.1.%d.%d", i>>8, i&255)
		hosts[ip] = &pinger.HostState{IP: ip, Notes: strings.Repeat("n", 1500)}
	}
	coord.pinger.SetHosts(hosts)
	ts := startServer(srv)
	defer ts.Close()

	running := func() int {
		srv.largeRequests.mu.Lock()
		defer srv.largeRequests.mu.Unlock()
		return srv.largeRequests.running
	}
	conn, err := net.Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprint(conn, "GET /api/hosts HTTP/1.1\r\nHost: x\r\n\r\n")
	waitUntil(t, "the request runs", func() bool { return running() == 1 })
	waitUntil(t, "the request of the client that does not read ends", func() bool { return running() == 0 })

	// A slow client that reads gets the full answer, also if it needs more than the timeout
	res, err := http.Get(ts.URL + "/api/hosts")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	start, size := time.Now(), 0
	buf := make([]byte, 1<<20)
	for {
		n, err := io.ReadFull(res.Body, buf)
		size += n
		if err != nil {
			if err != io.EOF && err != io.ErrUnexpectedEOF {
				t.Fatalf("the slow client got an error after %d bytes: %v", size, err)
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if size < 30<<20 || time.Since(start) < 2*srv.slowClientTimeout {
		t.Errorf("the test does not show a slow client: %d bytes in %s", size, time.Since(start))
	}
}

// A client that sends requests and never reads the small answers loses its connection.
func TestSmallAnswersHaveATimeLimit(t *testing.T) {
	for _, path := range []string{"/health", "/api/summary", "/api/stream"} {
		t.Run(path, func(t *testing.T) {
			srv, coord, cleanup := setupTestServer(t)
			defer cleanup()
			coord.maxSSEClients = 0 // each request for a stream gets the answer 503
			srv.slowClientTimeout = 200 * time.Millisecond
			ts := startServer(srv)
			defer ts.Close()
			conn, err := net.Dial("tcp", ts.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.(*net.TCPConn).SetReadBuffer(4096)
			requests := []byte(strings.Repeat("GET "+path+" HTTP/1.1\r\nHost: x\r\n\r\n", 100))
			for {
				// The write stops when all buffers are full, and fails when DINIS closes the connection
				_ = conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
				if _, err := conn.Write(requests); errors.Is(err, os.ErrDeadlineExceeded) {
					t.Fatal("DINIS waits for a client that does not read")
				} else if err != nil {
					return
				}
			}
		})
	}
}

// A client that announces a body and does not send it loses its connection, for each method:
// net/http reads the body before the answer, also if the handler does not use it.
func TestBodyThatDoesNotComeHasATimeLimit(t *testing.T) {
	for _, tc := range []struct{ request, setup string }{
		{"GET /health", ""},
		{"GET /api/summary", ""},
		{"GET /api/summary", "token"},
		{"GET /api/hosts", ""}, // has a place
		{"POST /api/hosts/import", ""},
		{"POST /api/cidrs", ""},
		{"DELETE /api/cidrs", ""},
		{"DELETE /api/exclusions", ""},
		{"GET /api/stream", "no streams"},
		{"GET /health", "Expect: unknown"}, // net/http answers this without DINIS
	} {
		t.Run(strings.TrimSpace(tc.request+" "+tc.setup), func(t *testing.T) {
			srv, coord, cleanup := setupTestServer(t)
			defer cleanup()
			srv.bodyTimeout = 200 * time.Millisecond
			header := ""
			switch tc.setup {
			case "token":
				srv.SetAPIToken("secret")
			case "no streams":
				coord.maxSSEClients = 0
			case "Expect: unknown":
				header = tc.setup + "\r\n"
			}
			hosts := make(map[string]*pinger.HostState)
			for i := range 100 { // an answer that net/http starts to send in the handler
				ip := fmt.Sprint("10.1.0.", i)
				hosts[ip] = &pinger.HostState{IP: ip}
			}
			coord.pinger.SetHosts(hosts)
			ts := startServer(srv)
			defer ts.Close()
			conn, err := net.Dial("tcp", ts.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			fmt.Fprintf(conn, "%s HTTP/1.1\r\nHost: x\r\n%sContent-Length: 10\r\n\r\n", tc.request, header)
			_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
			if _, err := io.Copy(io.Discard, conn); errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatal("DINIS waits for the body")
			}
			srv.largeRequests.mu.Lock()
			defer srv.largeRequests.mu.Unlock()
			if srv.largeRequests.running != 0 {
				t.Error("the request has its place after the end of the connection")
			}
		})
	}
}

// oneConn is a listener that gives one connection.
type oneConn struct {
	conn chan net.Conn
	addr net.Addr
}

func (l *oneConn) Accept() (net.Conn, error) {
	if c, ok := <-l.conn; ok {
		return c, nil
	}
	return nil, net.ErrClosed
}
func (l *oneConn) Close() error   { close(l.conn); return nil } // net/http calls it one time
func (l *oneConn) Addr() net.Addr { return l.addr }

// serveOnPipe serves one connection that has no buffer: each write of DINIS waits for the
// reader. The channel is closed when DINIS closes the connection.
func serveOnPipe(t *testing.T, srv *Server) (net.Conn, <-chan bool) {
	t.Helper()
	client, conn := net.Pipe()
	l := &oneConn{conn: make(chan net.Conn, 1), addr: conn.LocalAddr()}
	l.conn <- conn
	closed := make(chan bool)
	hs := srv.HTTPServer()
	hs.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateClosed {
			close(closed)
		}
	}
	go func() { _ = hs.Serve(l) }()
	t.Cleanup(func() { _ = client.Close(); _ = hs.Close() })
	return client, closed
}

func waitForClose(t *testing.T, closed <-chan bool) {
	t.Helper()
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("DINIS waits for the client with no time limit")
	}
}

// A browser can open a connection some time before it sends the request. The time for the body
// starts with the request.
func TestTimeForTheBodyStartsWithTheRequest(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	srv.bodyTimeout = time.Second
	ts := startServer(srv)
	defer ts.Close()
	conn, err := net.Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	time.Sleep(srv.bodyTimeout * 3 / 2)
	const body = `{"cidr": "192.0.2.0/30", "enabled": true}`
	fmt.Fprintf(conn, "POST /api/cidrs HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n", len(body))
	time.Sleep(100 * time.Millisecond) // the body comes after the header
	fmt.Fprint(conn, body)
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		answer, _ := io.ReadAll(res.Body)
		t.Errorf("status %d: %s", res.StatusCode, answer)
	}
}

// net/http answers some requests without DINIS. These answers have a time limit too.
func TestAnswersOfNetHTTPHaveATimeLimit(t *testing.T) {
	for name, request := range map[string]string{
		"not HTTP":          "hello\r\n\r\n",
		"no Host header":    "GET / HTTP/1.1\r\n\r\n",
		"transfer encoding": "POST / HTTP/1.1\r\nHost: x\r\nTransfer-Encoding: unknown\r\n\r\n",
		"Expect header":     "GET / HTTP/1.1\r\nHost: x\r\nExpect: unknown\r\n\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			srv, _, cleanup := setupTestServer(t)
			defer cleanup()
			srv.slowClientTimeout = 200 * time.Millisecond
			client, closed := serveOnPipe(t, srv)
			fmt.Fprint(client, request)
			waitForClose(t, closed)
		})
	}
}

// A client that does not read the end of its event stream loses its connection. So does one that
// announced a body and never sent it: net/http reads the body after the stream.
func TestEndOfAStreamHasATimeLimit(t *testing.T) {
	for _, tc := range []struct {
		name, header string
		reads        bool
	}{
		{"does not read", "", false},
		{"body does not come", "Content-Length: 10\r\nExpect: 100-continue\r\n", true},
		{"chunked body does not come", "Transfer-Encoding: chunked\r\nConnection: close\r\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, coord, cleanup := setupTestServer(t)
			defer cleanup()
			srv.slowClientTimeout = 200 * time.Millisecond
			srv.bodyTimeout = 200 * time.Millisecond
			client, closed := serveOnPipe(t, srv)
			fmt.Fprintf(client, "GET /api/stream HTTP/1.1\r\nHost: x\r\n%s\r\n", tc.header)
			for lines := bufio.NewScanner(client); lines.Scan() && !strings.HasPrefix(lines.Text(), "data: "); {
			}
			if tc.reads {
				go func() { _, _ = io.Copy(io.Discard, client) }()
			}
			coord.CloseStreams()
			waitForClose(t, closed)
		})
	}
}

// With "Expect: 100-continue", net/http writes to the client when the handler reads the body.
// A client that does not read this line loses its connection and its place.
func TestUploadThatDoesNotReadContinueEnds(t *testing.T) {
	for _, path := range []string{"/api/hosts/import", "/api/cidrs"} { // with a place, and without
		t.Run(path, func(t *testing.T) {
			srv, _, cleanup := setupTestServer(t)
			defer cleanup()
			srv.slowClientTimeout = 200 * time.Millisecond
			srv.bodyTimeout = 300 * time.Millisecond
			client, closed := serveOnPipe(t, srv)
			fmt.Fprintf(client, "POST %s HTTP/1.1\r\nHost: x\r\nContent-Length: 10\r\nExpect: 100-continue\r\n\r\n", path)
			waitForClose(t, closed)
			srv.largeRequests.mu.Lock()
			defer srv.largeRequests.mu.Unlock()
			if srv.largeRequests.running != 0 {
				t.Error("the upload has its place after the end of the connection")
			}
		})
	}
}

// The time limit of one answer does not stop a later answer on the same connection, and an
// upload can wait for a place and then send its body.
func TestLimitsEndWithTheRequest(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	srv.slowClientTimeout = 500 * time.Millisecond
	srv.bodyTimeout = time.Second
	ts := startServer(srv)
	defer ts.Close()
	conn, err := net.Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	answers := bufio.NewReader(conn)
	get := func(what string, status int) {
		t.Helper()
		res, err := http.ReadResponse(answers, nil)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		if res.StatusCode != status {
			t.Errorf("%s: status %d, expected %d", what, res.StatusCode, status)
		}
	}
	for _, path := range []string{"/api/summary", "/health", "/api/summary", "/api/none"} {
		fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: x\r\n\r\n", path)
		status := http.StatusOK
		if path == "/health" {
			status = http.StatusServiceUnavailable // the engine of the test does not run
		} else if path == "/api/none" {
			status = http.StatusNotFound
		}
		get(path, status)
		time.Sleep(srv.slowClientTimeout * 3 / 2)
	}

	for range maxLargeRequestsPerClient {
		if err := srv.largeRequests.acquire(context.Background(), "127.0.0.1"); err != nil {
			t.Fatal(err)
		}
	}
	const body = "ip,alias\n192.0.2.1,a\n"
	fmt.Fprintf(conn, "POST /api/hosts/import?dryRun=true HTTP/1.1\r\nHost: x\r\nContent-Length: %d\r\nExpect: 100-continue\r\n\r\n", len(body))
	waitUntil(t, "the upload waits", func() bool { return waitingRequests(srv.largeRequests) == 1 })
	time.Sleep(3 * srv.slowClientTimeout) // the time for "100 Continue" starts after the wait
	srv.largeRequests.release("127.0.0.1")
	get("the start of the upload", http.StatusContinue)
	fmt.Fprint(conn, body)
	get("the upload", http.StatusOK)
}

// A request after a change does not get a result from before the change.
func TestSnapshotAfterAChangeIsNew(t *testing.T) {
	_, coord, cleanup := setupTestServer(t)
	defer cleanup()
	inBuild, finish := make(chan bool), make(chan bool)
	go func() {
		_, _ = coord.cachedSnapshotJSON("k", func() interface{} { close(inBuild); <-finish; return "old" })
	}()
	<-inBuild
	coord.invalidateSnapshots()
	got := make(chan string, 1)
	go func() {
		body, _ := coord.cachedSnapshotJSON("k", func() interface{} { return "new" })
		got <- string(body)
	}()
	select {
	case body := <-got:
		if body != "\"new\"\n" {
			t.Errorf("result %s, expected new", body)
		}
	case <-time.After(10 * time.Second):
		t.Error("the request waits for the result from before the change")
	}
	close(finish)
}

// The dashboard requests the alerts when it gets an event. The cache must then not have the list
// from before the event: the dashboard would show it until the next event.
func TestAlertListIsNewWhenTheEventIsSent(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	list := func() string {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest("GET", "/api/alerts", nil))
		return strings.TrimSpace(rec.Body.String())
	}
	// No event goes out while the test has this lock
	coord.broadcastMu.Lock()
	defer coord.broadcastMu.Unlock()

	const ip = "192.0.2.5"
	if got := list(); got != "[]" {
		t.Fatalf("no alerts: %s", got)
	}
	coord.alerts.Trigger(ip, "", "192.0.2.0/24", "timeout")
	if got := list(); !strings.Contains(got, ip) {
		t.Errorf("after a new alert: %s", got)
	}
	if _, err := coord.alerts.Acknowledge(ip, "marko", ""); err != nil {
		t.Fatal(err)
	}
	if got := list(); !strings.Contains(got, "marko") {
		t.Errorf("after the acknowledgement: %s", got)
	}
	coord.alerts.Resolve(ip, alerts.ResolveRecovered)
	if got := list(); got != "[]" {
		t.Errorf("after the end of the alert: %s", got)
	}

	// The event waits for the lock only if there is a client
	coord.clientsMu.Lock()
	coord.sseClients[make(chan []byte, 10)] = true
	coord.clientsMu.Unlock()
	before := coord.snapGen.Load()
	go coord.handleEngineStateChange(&pinger.HostState{IP: ip}, pinger.StatusUp, pinger.StatusDown)
	waitUntil(t, "the snapshots are invalid before the event is sent", func() bool { return coord.snapGen.Load() > before })
}

// The time limits of a request do not end an open event stream.
func TestEventStreamHasNoTimeLimit(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	srv.slowClientTimeout = 200 * time.Millisecond
	srv.bodyTimeout = 200 * time.Millisecond
	ts := startServer(srv)
	defer ts.Close()
	defer coord.CloseStreams()
	conn, err := net.Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	// The body starts the read limit too. net/http removes it when it has read the body.
	fmt.Fprint(conn, "GET /api/stream HTTP/1.1\r\nHost: x\r\nContent-Length: 2\r\n\r\n{}")
	lines := bufio.NewScanner(conn)
	next := func(want string) {
		t.Helper()
		for lines.Scan() {
			if strings.Contains(lines.Text(), want) {
				return
			}
		}
		t.Fatalf("the stream ended before %q: %v", want, lines.Err())
	}
	next("event: summary_update")
	for i := range 3 {
		time.Sleep(2 * srv.slowClientTimeout)
		coord.broadcastEvent(fmt.Sprint("test_", i), i)
		next(fmt.Sprint("event: test_", i))
	}
}

func TestEventStreamsOfOneClientHaveALimit(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	open := func(client string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/api/stream", nil).WithContext(ctx)
		req.RemoteAddr = net.JoinHostPort(client, "40000")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}
	streams := func(client string) int {
		coord.clientsMu.Lock()
		defer coord.clientsMu.Unlock()
		return coord.sseByClient[client]
	}
	for range maxStreamsPerClient {
		go open("192.0.2.10")
	}
	waitUntil(t, "all streams are open", func() bool { return streams("192.0.2.10") == maxStreamsPerClient })
	if rec := open("192.0.2.10"); rec.Code != http.StatusTooManyRequests {
		t.Errorf("one more stream of the client: status %d, expected 429", rec.Code)
	}
	go open("192.0.2.11")
	waitUntil(t, "the stream of another client is open", func() bool { return streams("192.0.2.11") == 1 })

	cancel()
	waitUntil(t, "no stream is counted", func() bool {
		coord.clientsMu.Lock()
		defer coord.clientsMu.Unlock()
		return len(coord.sseByClient) == 0 && len(coord.sseClients) == 0
	})
}
