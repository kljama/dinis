package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"dinis/pkg/influxdb"
)

// slowInflux is a stand-in for InfluxDB whose history queries wait until the test releases
// them. It counts them.
type slowInflux struct {
	release chan struct{} // one value lets one query answer; close lets all answer
	fail    bool          // answer with status 500

	mu                              sync.Mutex
	running, most, total, cancelled int
}

func (f *slowInflux) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// The server finds a closed connection only after the handler read the body
	var req map[string]string
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req["db"] == "_internal" {
		_, _ = w.Write([]byte("[]"))
		return
	}
	f.mu.Lock()
	f.total++
	f.running++
	f.most = max(f.most, f.running)
	f.mu.Unlock()
	select {
	case <-f.release:
	case <-r.Context().Done():
		f.mu.Lock()
		f.running--
		f.cancelled++
		f.mu.Unlock()
		return
	}
	// Before the answer: DINIS can start the next query as soon as it has the answer
	f.mu.Lock()
	f.running--
	f.mu.Unlock()
	if f.fail {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	_, _ = w.Write([]byte("[]"))
}

func (f *slowInflux) counts() (running, most, total, cancelled int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.running, f.most, f.total, f.cancelled
}

// slowHistory returns a server whose InfluxDB is a slowInflux.
func slowHistory(t *testing.T) (*Server, *Coordinator, *slowInflux) {
	t.Helper()
	srv, coord, cleanup := setupTestServer(t)
	t.Cleanup(cleanup)
	stub := &slowInflux{release: make(chan struct{})}
	influx := httptest.NewServer(stub)
	t.Cleanup(influx.Close)
	// Before Close: it waits for the queries
	t.Cleanup(func() {
		select {
		case <-stub.release:
		default:
			close(stub.release)
		}
	})
	coord.SetInfluxDB(nil, influxdb.NewQuerier(influxdb.Config{URL: influx.URL, Bucket: "dinis"}), 60)
	return srv, coord, stub
}

// getHistory sends a history request for the host 192.0.2.<host> in a new goroutine. The
// channel gets the answer.
func getHistory(ctx context.Context, srv *Server, host int) <-chan *httptest.ResponseRecorder {
	done := make(chan *httptest.ResponseRecorder, 1)
	req := httptest.NewRequest(http.MethodGet, "/api/hosts/192.0.2."+strconv.Itoa(host)+"/history?window=168h", nil).WithContext(ctx)
	go func() {
		rec := httptest.NewRecorder()
		srv.mux.ServeHTTP(rec, req)
		done <- rec
	}()
	return done
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("after 5 seconds: %s", what)
		}
	}
}

func answerOf(t *testing.T, done <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case rec := <-done:
		return rec
	case <-time.After(5 * time.Second):
		t.Fatal("no answer after 5 seconds")
		return nil
	}
}

// Large history queries at the same time can make InfluxDB use all its memory. DINIS runs a
// maximum of 2, and the other requests wait.
func TestHistoryQueriesHaveALimit(t *testing.T) {
	srv, _, stub := slowHistory(t)
	var answers []<-chan *httptest.ResponseRecorder
	for host := range 10 {
		answers = append(answers, getHistory(context.Background(), srv, host+1))
	}
	eventually(t, "2 queries in InfluxDB", func() bool { running, _, _, _ := stub.counts(); return running >= 2 })
	time.Sleep(200 * time.Millisecond) // more queries would come in this time
	close(stub.release)
	for _, done := range answers {
		if rec := answerOf(t, done); rec.Code != http.StatusOK {
			t.Errorf("expected 200, got %d %s", rec.Code, rec.Body.String())
		}
	}
	if _, most, total, _ := stub.counts(); most != 2 || total != 10 {
		t.Errorf("expected 10 queries with a maximum of 2 at the same time, got %d with %d", total, most)
	}
}

func TestSameHistoryRequestsShareOneQuery(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run("InfluxDB fails: "+strconv.FormatBool(fail), func(t *testing.T) {
			srv, _, stub := slowHistory(t)
			stub.fail = fail
			want := http.StatusOK
			if fail {
				want = http.StatusBadGateway
			}
			var answers []<-chan *httptest.ResponseRecorder
			for range 8 {
				answers = append(answers, getHistory(context.Background(), srv, 1))
			}
			eventually(t, "a query in InfluxDB", func() bool { running, _, _, _ := stub.counts(); return running >= 1 })
			time.Sleep(200 * time.Millisecond) // the other requests come in this time
			close(stub.release)
			for _, done := range answers {
				if rec := answerOf(t, done); rec.Code != want {
					t.Errorf("expected %d, got %d %s", want, rec.Code, rec.Body.String())
				}
			}
			if _, _, total, _ := stub.counts(); total != 1 {
				t.Errorf("expected 1 query for 8 requests, got %d", total)
			}
			// DINIS does not keep an error: the next request makes a new query
			answerOf(t, getHistory(context.Background(), srv, 1))
			wantTotal := 1
			if fail {
				wantTotal = 2
			}
			if _, _, total, _ := stub.counts(); total != wantTotal {
				t.Errorf("expected %d queries after one more request, got %d", wantTotal, total)
			}
		})
	}
}
