package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dinis/pkg/alerts"
	"dinis/pkg/pinger"
	"dinis/pkg/store"
	"dinis/pkg/timeseries"
)

func setupTestServer(t *testing.T) (*Server, *Coordinator, func()) {
	tmpDir, err := os.MkdirTemp("", "dinis_server_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	dataPath := filepath.Join(tmpDir, "test_dinis.json")

	st, err := store.NewStore(dataPath)
	if err != nil {
		t.Fatalf("failed to create store: %v", err)
	}

	coord := NewCoordinator(st)
	srv := NewServer(coord, "")

	cleanup := func() {
		coord.Stop()
		_ = os.RemoveAll(tmpDir)
	}

	return srv, coord, cleanup
}

func TestServerEndpoints(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	// Add a test CIDR and test discovered hosts
	if err := coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: "10.0.0.0/24", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	_ = coord.store.AddOrUpdateDiscoveredHost(store.DiscoveredHost{
		IP:             "10.0.0.1",
		CIDR:           "10.0.0.0/24",
		DiscoveredAt:   now,
		LastDiscovered: now,
		IsStatic:       true,
	})
	_ = coord.store.AddOrUpdateDiscoveredHost(store.DiscoveredHost{
		IP:             "10.0.0.2",
		CIDR:           "10.0.0.0/24",
		DiscoveredAt:   now,
		LastDiscovered: now,
		IsStatic:       true,
	})
	coord.RebuildTargetList()

	// Ingest metrics in timeseries store
	tsStore := coord.pinger.GetTimeseriesStore()
	tsStore.Record("10.0.0.1", now, 2.4, true)
	tsStore.Record("10.0.0.2", now, 180.0, false)

	// 1. Test GET /api/hosts without params (legacy array)
	req := httptest.NewRequest(http.MethodGet, "/api/hosts", nil)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var legacyHosts []interface{}
	if err := json.NewDecoder(rec.Body).Decode(&legacyHosts); err != nil {
		t.Fatalf("failed to decode legacy hosts array: %v", err)
	}
	if len(legacyHosts) < 2 {
		t.Errorf("expected at least 2 hosts in legacy array, got %d", len(legacyHosts))
	}

	// 2. Test GET /api/hosts with pagination
	req = httptest.NewRequest(http.MethodGet, "/api/hosts?page=1&limit=1", nil)
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var pagedResp struct {
		Total int           `json:"total"`
		Page  int           `json:"page"`
		Limit int           `json:"limit"`
		Hosts []interface{} `json:"hosts"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&pagedResp); err != nil {
		t.Fatalf("failed to decode paged response: %v", err)
	}
	if pagedResp.Total < 2 || len(pagedResp.Hosts) != 1 {
		t.Errorf("expected total >= 2 and limit 1 host, got total=%d len=%d", pagedResp.Total, len(pagedResp.Hosts))
	}

	// 2b. Test GET /api/hosts with excessive limit clamped to max (500)
	req = httptest.NewRequest(http.MethodGet, "/api/hosts?page=1&limit=999999", nil)
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var clampedResp struct {
		Limit int `json:"limit"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&clampedResp); err != nil {
		t.Fatalf("failed to decode clamped response: %v", err)
	}
	if clampedResp.Limit != 500 {
		t.Errorf("expected limit clamped to 500, got %d", clampedResp.Limit)
	}

	// 3. Test GET /api/subnets/matrix
	req = httptest.NewRequest(http.MethodGet, "/api/subnets/matrix", nil)
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var matrix []struct {
		CIDR       string `json:"cidr"`
		TotalHosts int    `json:"totalHosts"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&matrix); err != nil {
		t.Fatalf("failed to decode matrix response: %v", err)
	}
	if len(matrix) == 0 {
		t.Errorf("expected at least 1 subnet matrix block")
	}

	// 4. Test GET /api/outliers
	req = httptest.NewRequest(http.MethodGet, "/api/outliers", nil)
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	// 5. Test GET /api/hosts/10.0.0.1/history
	req = httptest.NewRequest(http.MethodGet, "/api/hosts/10.0.0.1/history?window=1h", nil)
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for host history, got %d", rec.Code)
	}

	// 6. Test CIDR deletion & outlier removal
	req = httptest.NewRequest(http.MethodDelete, "/api/cidrs?cidr=10.0.0.0/24", nil)
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for CIDR deletion, got %d", rec.Code)
	}

	// Verify outliers after deletion is empty
	req = httptest.NewRequest(http.MethodGet, "/api/outliers", nil)
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for outliers, got %d", rec.Code)
	}
	var postDelOutliers []interface{}
	if err := json.NewDecoder(rec.Body).Decode(&postDelOutliers); err != nil {
		t.Fatalf("failed to decode outliers response: %v", err)
	}
	if len(postDelOutliers) != 0 {
		t.Errorf("expected 0 outliers after CIDR deletion, got %d", len(postDelOutliers))
	}
}

func TestConcurrentRebuildTargetList(t *testing.T) {
	_, coord, cleanup := setupTestServer(t)
	defer cleanup()

	// Seed some initial CIDRs
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{
		CIDR:        "10.10.0.0/24",
		Description: "Office LAN",
		Enabled:     true,
	})

	const numWorkers = 20
	const iterations = 10
	var wg sync.WaitGroup
	wg.Add(numWorkers)

	for w := 0; w < numWorkers; w++ {
		workerID := w
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				ip := fmt.Sprintf("10.10.%d.%d", workerID, i%250+1)

				// Interleave store modifications and rebuilds
				switch (workerID + i) % 4 {
				case 0:
					_ = coord.store.AddOrUpdateDiscoveredHost(store.DiscoveredHost{
						IP:             ip,
						CIDR:           "10.10.0.0/24",
						DiscoveredAt:   time.Now(),
						LastDiscovered: time.Now(),
					})
				case 1:
					_ = coord.store.SetHostMeta(store.HostMeta{
						IP:    ip,
						Alias: fmt.Sprintf("Host-%d-%d", workerID, i),
						Notes: "Concurrent test note",
					})
				case 2:
					_ = coord.store.AddOrUpdateExclusion(store.ExclusionConfig{
						Rule:    ip,
						Reason:  "Maintenance",
						Enabled: i%2 == 0,
					})
				case 3:
					coord.alerts.Trigger(ip, "Test Host", "10.10.0.0/24", "Simulated packet loss")
				}

				coord.RebuildTargetList()
			}
		}()
	}

	wg.Wait()

	// Verify the final coordinator state is intact and accessible
	hosts := coord.pinger.GetAllHosts()
	if len(hosts) == 0 {
		t.Errorf("expected monitored hosts to exist after concurrent rebuilds")
	}
}

func TestConcurrentRebuildAndAPI(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	const numWorkers = 15
	const iterations = 8
	var wg sync.WaitGroup
	wg.Add(numWorkers)

	for w := 0; w < numWorkers; w++ {
		workerID := w
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				switch (workerID + i) % 5 {
				case 0:
					// GET /api/hosts
					req := httptest.NewRequest(http.MethodGet, "/api/hosts", nil)
					rec := httptest.NewRecorder()
					srv.mux.ServeHTTP(rec, req)
					if rec.Code != http.StatusOK {
						t.Errorf("GET /api/hosts returned %d", rec.Code)
					}
				case 1:
					// GET /api/summary
					req := httptest.NewRequest(http.MethodGet, "/api/summary", nil)
					rec := httptest.NewRecorder()
					srv.mux.ServeHTTP(rec, req)
					if rec.Code != http.StatusOK {
						t.Errorf("GET /api/summary returned %d", rec.Code)
					}
				case 2:
					// POST /api/cidrs
					body := fmt.Sprintf(`{"cidr":"172.16.%d.0/24","description":"VLAN %d"}`, workerID, workerID)
					req := httptest.NewRequest(http.MethodPost, "/api/cidrs", bytes.NewBufferString(body))
					rec := httptest.NewRecorder()
					srv.mux.ServeHTTP(rec, req)
					if rec.Code != http.StatusOK {
						t.Errorf("POST /api/cidrs returned %d", rec.Code)
					}
				case 3:
					// POST /api/exclusions
					body := fmt.Sprintf(`{"rule":"172.16.%d.50","reason":"Gateway %d"}`, workerID, workerID)
					req := httptest.NewRequest(http.MethodPost, "/api/exclusions", bytes.NewBufferString(body))
					rec := httptest.NewRecorder()
					srv.mux.ServeHTTP(rec, req)
					if rec.Code != http.StatusOK {
						t.Errorf("POST /api/exclusions returned %d", rec.Code)
					}
				case 4:
					// Explicit RebuildTargetList call
					coord.RebuildTargetList()
				}
			}
		}()
	}

	wg.Wait()
}

func TestPromoteHostStaticTarget(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	// Configure a CIDR
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{
		CIDR:        "192.168.10.0/24",
		Description: "Office Subnet",
		Enabled:     true,
	})
	coord.RebuildTargetList()

	// 1. Promote an IP within the configured CIDR
	req := httptest.NewRequest(http.MethodPost, "/api/hosts/192.168.10.25/promote", nil)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 promoting host within CIDR, got %d", rec.Code)
	}

	// 2. Promote a standalone IP outside any configured CIDR
	req = httptest.NewRequest(http.MethodPost, "/api/hosts/8.8.4.4/promote", nil)
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 promoting standalone host, got %d", rec.Code)
	}

	// Trigger a rebuild to ensure pruning does not drop static hosts
	coord.RebuildTargetList()

	h1, ok1 := coord.pinger.GetHost("192.168.10.25")
	if !ok1 {
		t.Fatalf("expected 192.168.10.25 to still be monitored after rebuild")
	}
	if !h1.IsStatic {
		t.Errorf("expected 192.168.10.25 to be static")
	}
	if h1.CIDR != "192.168.10.0/24" {
		t.Errorf("expected 192.168.10.25 to have CIDR 192.168.10.0/24, got %s", h1.CIDR)
	}

	h2, ok2 := coord.pinger.GetHost("8.8.4.4")
	if !ok2 {
		t.Fatalf("expected 8.8.4.4 to still be monitored after rebuild")
	}
	if !h2.IsStatic {
		t.Errorf("expected 8.8.4.4 to be static")
	}
	if h2.CIDR != "8.8.4.4/32" {
		t.Errorf("expected 8.8.4.4 to have CIDR 8.8.4.4/32, got %s", h2.CIDR)
	}

	// Verify subnet matrix grouping for the promoted subnet host
	req = httptest.NewRequest(http.MethodGet, "/api/subnets/matrix", nil)
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for subnets matrix, got %d", rec.Code)
	}
	var matrix []struct {
		CIDR  string `json:"cidr"`
		Cells []struct {
			IP string `json:"ip"`
		} `json:"cells"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&matrix); err != nil {
		t.Fatalf("failed to decode matrix: %v", err)
	}

	foundInSubnet := false
	for _, block := range matrix {
		if block.CIDR == "192.168.10.0/24" {
			for _, cell := range block.Cells {
				if cell.IP == "192.168.10.25" {
					foundInSubnet = true
					break
				}
			}
		}
	}
	if !foundInSubnet {
		t.Errorf("expected 192.168.10.25 to be grouped in 192.168.10.0/24 matrix block")
	}
}

func TestCORSAndSecurityHeaders(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	// 1. Same-host Origin
	req := httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	req.Host = "monitor.corp.net:8080"
	req.Header.Set("Origin", "http://monitor.corp.net:8080")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200 for matching host origin, got %d", rec.Code)
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "http://monitor.corp.net:8080" {
		t.Errorf("expected matching allow origin, got %q", rec.Header().Get("Access-Control-Allow-Origin"))
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("expected X-Content-Type-Options: nosniff")
	}
	if rec.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Errorf("expected X-Frame-Options: SAMEORIGIN")
	}
	// With this value, the Referer header of a browser has at most the origin of the page. With
	// strict-origin-when-cross-origin, a request to DINIS had the full URL of the page: for a
	// page with ?token= in its URL, a proxy could write the token to its log for each request.
	// The page at / is the one that decides for a browser. The last request gets 403.
	for _, probe := range []struct{ method, path, origin string }{
		{http.MethodGet, "/api/summary", ""},
		{http.MethodGet, "/", ""},
		{http.MethodOptions, "/api/settings", "https://malicious-site.com"},
	} {
		req := httptest.NewRequest(probe.method, probe.path, nil)
		if probe.origin != "" {
			req.Header.Set("Origin", probe.origin)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if got := rec.Header().Get("Referrer-Policy"); got != "strict-origin" {
			t.Errorf("%s %s (status %d): expected Referrer-Policy: strict-origin, got %q", probe.method, probe.path, rec.Code, got)
		}
	}

	// 2. Localhost Origin
	req = httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	req.Header.Set("Origin", "http://localhost:3000")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:3000" {
		t.Errorf("expected allow for localhost origin, got %q", rec.Header().Get("Access-Control-Allow-Origin"))
	}

	// 3. Untrusted cross-origin preflight should be rejected with 403
	req = httptest.NewRequest(http.MethodOptions, "/api/settings", nil)
	req.Header.Set("Origin", "https://malicious-site.com")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("expected 403 Forbidden for untrusted cross-origin preflight, got %d", rec.Code)
	}

	// 4. Untrusted cross-origin GET should not receive Access-Control-Allow-Origin
	req = httptest.NewRequest(http.MethodGet, "/api/hosts", nil)
	req.Header.Set("Origin", "https://malicious-site.com")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("expected empty Allow-Origin for untrusted origin, got %q", rec.Header().Get("Access-Control-Allow-Origin"))
	}

	// 5. Configured explicit allowed origins
	srv.SetAllowedOrigins([]string{"https://dashboard.internal.net"})
	req = httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	req.Header.Set("Origin", "https://dashboard.internal.net")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Header().Get("Access-Control-Allow-Origin") != "https://dashboard.internal.net" {
		t.Errorf("expected explicit allowed origin to be reflected, got %q", rec.Header().Get("Access-Control-Allow-Origin"))
	}
}

func TestSSEStreamShutdownConcurrentWithStop(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	coord.Start()

	// Launch multiple SSE client connections
	var wg sync.WaitGroup
	const numClients = 10
	wg.Add(numClients)

	for i := 0; i < numClients; i++ {
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "/api/stream", nil)
			rec := httptest.NewRecorder()
			// Serve SSE stream
			srv.handleSSE(rec, req)
		}()
	}

	// Wait briefly for clients to register in sseClients
	time.Sleep(20 * time.Millisecond)

	// Broadcast an event to registered SSE clients
	coord.broadcastEvent("test_event", map[string]string{"foo": "bar"})

	// Stop the coordinator while SSE clients are active
	coord.Stop()

	// Wait for all client goroutines to exit without panic
	wg.Wait()
}

func TestSSEClientBufferOverflowDesync(t *testing.T) {
	_, coord, cleanup := setupTestServer(t)
	defer cleanup()

	clientChan := make(chan []byte, 5)
	coord.clientsMu.Lock()
	coord.sseClients[clientChan] = true
	coord.clientsMu.Unlock()

	// Fill the client's channel to capacity
	for i := 0; i < 5; i++ {
		coord.broadcastEvent("fill_event", map[string]int{"seq": i})
	}
	if len(clientChan) != 5 {
		t.Fatalf("expected channel to have 5 messages, got %d", len(clientChan))
	}

	// Next broadcast will trigger buffer overflow -> drain stale messages -> push desync event
	coord.broadcastEvent("overflow_event", map[string]string{"foo": "bar"})

	// Verify the channel now contains the desync event
	if len(clientChan) != 1 {
		t.Fatalf("expected 1 desync message in channel, got %d", len(clientChan))
	}

	msg := string(<-clientChan)
	if !strings.Contains(msg, "event: desync") || !strings.Contains(msg, "buffer_overflow") {
		t.Errorf("expected desync event payload, got %q", msg)
	}
}

func TestConcurrentBroadcastEventBufferOverflow(t *testing.T) {
	_, coord, cleanup := setupTestServer(t)
	defer cleanup()

	// Register 5 clients with tiny buffers
	const numClients = 5
	clients := make([]chan []byte, numClients)
	coord.clientsMu.Lock()
	for i := 0; i < numClients; i++ {
		clients[i] = make(chan []byte, 3)
		coord.sseClients[clients[i]] = true
	}
	coord.clientsMu.Unlock()

	var wg sync.WaitGroup
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()

	// Spawn 10 concurrent broadcasting goroutines hammering events
	for w := 0; w < 10; w++ {
		workerID := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			seq := 0
			for {
				select {
				case <-ctx.Done():
					return
				default:
				}
				seq++
				coord.broadcastEvent("concurrent_event", map[string]interface{}{
					"worker": workerID,
					"seq":    seq,
				})
			}
		}()
	}

	// Concurrently read from some clients slowly
	for i := 0; i < numClients; i++ {
		ch := clients[i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case msg, ok := <-ch:
					if !ok {
						return
					}
					if len(msg) == 0 {
						t.Errorf("received empty message from SSE client channel")
					}
					time.Sleep(1 * time.Millisecond)
				}
			}
		}()
	}

	wg.Wait()
}

func TestHostDetailOrActionInvalidIPValidation(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	invalidPaths := []string{
		"/api/hosts/not-an-ip",
		"/api/hosts/999.999.999.999",
		"/api/hosts/256.0.0.1",
		"/api/hosts/192.168.1.500/history",
		"/api/hosts/invalid-ip/ping",
		"/api/hosts/invalid-ip/enrollment",
		"/api/hosts/invalid-ip/promote",
		"/api/hosts/invalid-ip/meta",
	}

	for _, p := range invalidPaths {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		if strings.HasSuffix(p, "/ping") || strings.HasSuffix(p, "/promote") || strings.HasSuffix(p, "/meta") {
			req = httptest.NewRequest(http.MethodPost, p, bytes.NewBufferString(`{"alias":"bad"}`))
		} else if strings.HasSuffix(p, "/enrollment") {
			req = httptest.NewRequest(http.MethodDelete, p, nil)
		}
		rec := httptest.NewRecorder()
		srv.mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Errorf("path %s expected 400 Bad Request, got %d", p, rec.Code)
		}
	}
}

func TestRunDiscoveryEmptyTargets(t *testing.T) {
	_, coord, cleanup := setupTestServer(t)
	defer cleanup()

	// Disable all CIDRs so targets is completely empty
	cidrs := coord.store.GetCIDRs()
	for _, c := range cidrs {
		c.Enabled = false
		_ = coord.store.AddOrUpdateCIDR(c)
	}

	online, newDisc, err := coord.RunDiscovery("")
	if err != nil {
		t.Fatalf("unexpected error running discovery with empty targets: %v", err)
	}
	if online != 0 || newDisc != 0 {
		t.Errorf("expected 0 online, 0 newDisc, got %d, %d", online, newDisc)
	}

	status := coord.GetDiscoveryStatus()
	if status.IsScanning {
		t.Errorf("expected IsScanning to be false after empty discovery")
	}
	if status.LastScannedCount != 0 {
		t.Errorf("expected LastScannedCount 0, got %d", status.LastScannedCount)
	}
}

func TestRunDiscoveryCancellationOnStop(t *testing.T) {
	_, coord, cleanup := setupTestServer(t)
	defer cleanup()

	// Add a large subnet to scan
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{
		CIDR:    "192.0.2.0/22", // 1024 hosts
		Enabled: true,
	})

	done := make(chan struct{})
	go func() {
		_, _, _ = coord.RunDiscovery("")
		close(done)
	}()

	// Wait briefly for discovery workers to spin up and start probing
	time.Sleep(50 * time.Millisecond)

	// Stop coordinator - must cancel discovery workers immediately
	start := time.Now()
	coord.Stop()

	select {
	case <-done:
		duration := time.Since(start)
		if duration > 2*time.Second {
			t.Errorf("expected discovery to abort quickly upon Stop(), took %v", duration)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("discovery did not abort within 3 seconds of Stop()")
	}
}

func TestRequestBodySizeLimit(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	addStaticHosts(coord, "10.0.0.1")

	// 1. Valid payload under 1MB should succeed. The padding is a field that DINIS does not
	// read: the alias and the notes have their own length limits.
	validPadding := strings.Repeat("a", 500*1024)
	validBody := fmt.Sprintf(`{"alias":"valid-host","notes":"ok","padding":"%s"}`, validPadding)

	reqValid := httptest.NewRequest(http.MethodPost, "/api/hosts/10.0.0.1/meta", bytes.NewBufferString(validBody))
	recValid := httptest.NewRecorder()
	srv.ServeHTTP(recValid, reqValid)

	if recValid.Code != http.StatusOK {
		t.Errorf("expected 200 OK for valid 500KB payload, got %d", recValid.Code)
	}

	// 2. Create a payload larger than 1MB (1.5MB) which should be rejected
	largePadding := strings.Repeat("x", 1500*1024)
	largeBody := fmt.Sprintf(`{"alias":"bad","notes":"%s"}`, largePadding)

	req := httptest.NewRequest(http.MethodPost, "/api/hosts/10.0.0.1/meta", bytes.NewBufferString(largeBody))
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("expected 413 Request Entity Too Large, got %d", rec.Code)
	}
}

func TestJSONDecodeErrorDetails(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	// Malformed JSON (syntax error)
	req := httptest.NewRequest(http.MethodPost, "/api/hosts/127.0.0.1/meta", bytes.NewBufferString(`{"alias": "broken",`))
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request, got %d", rec.Code)
	}

	var resp map[string]string
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if !strings.HasPrefix(resp["error"], "Invalid JSON payload: ") {
		t.Errorf("expected error to contain detailed decode message, got %q", resp["error"])
	}
}

func TestHostsFilterPendingAndMatrixPendingCount(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	// Initially, configured hosts start with StatusPending
	req := httptest.NewRequest(http.MethodGet, "/api/hosts?status=pending", nil)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", rec.Code)
	}

	var resp struct {
		Total int                 `json:"total"`
		Hosts []*pinger.HostState `json:"hosts"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	if resp.Total == 0 {
		t.Errorf("expected pending hosts to be returned, got 0")
	}
	for _, h := range resp.Hosts {
		if h.Status != pinger.StatusPending {
			t.Errorf("expected all returned hosts to be StatusPending, got %s for %s", h.Status, h.IP)
		}
	}

	// Verify subnet matrix has pendingCount populated
	req = httptest.NewRequest(http.MethodGet, "/api/subnets/matrix", nil)
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for subnets matrix, got %d", rec.Code)
	}

	var matrix []timeseries.SubnetMatrixBlock
	if err := json.NewDecoder(rec.Body).Decode(&matrix); err != nil {
		t.Fatalf("failed to decode matrix: %v", err)
	}

	totalPending := 0
	for _, block := range matrix {
		totalPending += block.PendingCount
	}
	if totalPending != len(coord.pinger.GetAllHosts()) {
		t.Errorf("expected total PendingCount %d in matrix, got %d", len(coord.pinger.GetAllHosts()), totalPending)
	}
}

func TestConcurrentRebuildAndStateChange(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	coord.Start()

	// Seed some initial hosts
	for i := 1; i <= 20; i++ {
		ip := fmt.Sprintf("192.168.1.%d", i)
		_ = coord.store.AddOrUpdateDiscoveredHost(store.DiscoveredHost{
			IP:             ip,
			CIDR:           "192.168.1.0/24",
			DiscoveredAt:   time.Now(),
			LastDiscovered: time.Now(),
		})
	}
	coord.RebuildTargetList()

	const numWorkers = 12
	const iterations = 30
	var wg sync.WaitGroup
	wg.Add(numWorkers)

	for w := 0; w < numWorkers; w++ {
		workerID := w
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				ip := fmt.Sprintf("192.168.1.%d", (workerID+i)%20+1)
				switch (workerID + i) % 6 {
				case 0:
					// Simulate host transitioning to Down
					h, ok := coord.pinger.GetHost(ip)
					if ok {
						coord.handleStateChange(h, pinger.StatusUp, pinger.StatusDown)
					}
				case 1:
					// Simulate host transitioning to Up
					h, ok := coord.pinger.GetHost(ip)
					if ok {
						coord.handleStateChange(h, pinger.StatusDown, pinger.StatusUp)
					}
				case 2:
					// Trigger RebuildTargetList
					coord.RebuildTargetList()
				case 3:
					// Trigger Alert Acknowledge
					_ = coord.alerts.AcknowledgeAll("Operator", "Batch test ack")
				case 4:
					// Add/update exclusion and rebuild
					_ = coord.store.AddOrUpdateExclusion(store.ExclusionConfig{
						Rule:    ip,
						Reason:  "Flapping test",
						Enabled: i%2 == 0,
					})
					coord.RebuildTargetList()
				case 5:
					// Wake / TriggerSweep
					coord.pinger.TriggerSweep()
				}
			}
		}()
	}

	wg.Wait()
	_ = srv
}

func TestHostStateChangeAlertConsistency(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	_ = srv

	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{
		CIDR:    "10.10.0.0/24",
		Enabled: true,
	})

	var hosts []store.DiscoveredHost
	now := time.Now()
	for i := 1; i <= 20; i++ {
		hosts = append(hosts, store.DiscoveredHost{
			IP:             fmt.Sprintf("10.10.0.%d", i),
			CIDR:           "10.10.0.0/24",
			DiscoveredAt:   now,
			LastDiscovered: now,
		})
	}
	_ = coord.store.AddOrUpdateDiscoveredHostsBatch(hosts)
	coord.RebuildTargetList()

	var wg sync.WaitGroup
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	var inconsistencyCount int64

	// Concurrent writers simulating state transitions
	for w := 0; w < 4; w++ {
		workerID := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			i := 0
			for {
				select {
				case <-ctx.Done():
					return
				default:
				}
				i++
				ip := fmt.Sprintf("10.10.0.%d", (workerID+i)%20+1)
				if i%2 == 0 {
					// Simulate transition to Down
					h, ok := coord.pinger.GetHost(ip)
					if ok {
						coord.handleStateChange(h, pinger.StatusUp, pinger.StatusDown)
					}
				} else {
					// Simulate transition to Up
					h, ok := coord.pinger.GetHost(ip)
					if ok {
						coord.handleStateChange(h, pinger.StatusDown, pinger.StatusUp)
					}
				}
			}
		}()
	}

	// Concurrent readers inspecting state consistency
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				default:
				}

				allHosts := coord.pinger.GetAllHosts()
				for _, h := range allHosts {
					if h.Status == pinger.StatusDown && !h.AlertActive {
						atomic.AddInt64(&inconsistencyCount, 1)
					}
					if h.Status == pinger.StatusUp && h.AlertActive {
						atomic.AddInt64(&inconsistencyCount, 1)
					}
				}

				summary := coord.pinger.GetSummary()
				if summary.DownCount > 0 && summary.AlertsActive == 0 {
					atomic.AddInt64(&inconsistencyCount, 1)
				}
			}
		}()
	}

	wg.Wait()

	if inconsistencyCount > 0 {
		t.Fatalf("Detected %d inconsistent host/alert state reads during concurrent state changes", inconsistencyCount)
	}
}

func TestCoordinatorStopPersistsPartialDiscovery(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	_ = srv

	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{
		CIDR:    "127.0.0.0/24",
		Enabled: true,
	})

	coord.Start()

	// Trigger async discovery sweep
	coord.TriggerDiscovery("127.0.0.0/24")

	// Wait briefly for discovery to start and probe some hosts
	time.Sleep(50 * time.Millisecond)

	// Stop coordinator in the middle of discovery sweep
	coord.Stop()

	// Verify discovery scanning status is reset to false
	status := coord.GetDiscoveryStatus()
	if status.IsScanning {
		t.Errorf("expected IsScanning to be false after Stop(), got true")
	}

	// Verify store can be read and any discovered hosts were persisted
	discovered := coord.store.GetDiscoveredHosts()
	// Loopback 127.0.0.1 responds to ICMP and should be discovered
	if host, exists := discovered["127.0.0.1"]; exists {
		if host.IP != "127.0.0.1" {
			t.Errorf("unexpected host IP: %v", host.IP)
		}
	}
}

func TestAlertHistoryEndpointAndLifecycle(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	// Initial history should be empty
	req := httptest.NewRequest(http.MethodGet, "/api/alerts/history", nil)
	w := httptest.NewRecorder()
	srv.mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", w.Code)
	}
	var hist []map[string]interface{}
	if err := json.NewDecoder(w.Body).Decode(&hist); err != nil {
		t.Fatalf("failed to decode alert history JSON: %v", err)
	}
	if len(hist) != 0 {
		t.Fatalf("expected 0 initial alert history, got %d", len(hist))
	}

	// Trigger alert by setting host 10.0.0.5 to DOWN
	h := &pinger.HostState{
		IP:     "10.0.0.5",
		CIDR:   "10.0.0.0/24",
		Status: pinger.StatusDown,
	}
	coord.handleStateChange(h, pinger.StatusUp, pinger.StatusDown)

	// Verify active alerts
	wActive := httptest.NewRecorder()
	srv.mux.ServeHTTP(wActive, httptest.NewRequest(http.MethodGet, "/api/alerts", nil))
	var active []map[string]interface{}
	_ = json.NewDecoder(wActive.Body).Decode(&active)
	if len(active) != 1 || active[0]["ip"] != "10.0.0.5" {
		t.Fatalf("expected 1 active alert for 10.0.0.5, got %+v", active)
	}

	// Resolve alert by setting host 10.0.0.5 back to UP
	hUp := &pinger.HostState{
		IP:     "10.0.0.5",
		CIDR:   "10.0.0.0/24",
		Status: pinger.StatusUp,
	}
	coord.handleStateChange(hUp, pinger.StatusDown, pinger.StatusUp)

	// Verify history now contains the resolved incident
	wHist := httptest.NewRecorder()
	srv.mux.ServeHTTP(wHist, httptest.NewRequest(http.MethodGet, "/api/alerts/history", nil))
	if wHist.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", wHist.Code)
	}
	if err := json.NewDecoder(wHist.Body).Decode(&hist); err != nil {
		t.Fatalf("failed to decode alert history JSON: %v", err)
	}
	if len(hist) != 1 {
		t.Fatalf("expected 1 resolved alert in history, got %d", len(hist))
	}
	if hist[0]["ip"] != "10.0.0.5" {
		t.Errorf("expected IP 10.0.0.5, got %v", hist[0]["ip"])
	}
	if hist[0]["state"] != "RESOLVED" {
		t.Errorf("expected state RESOLVED, got %v", hist[0]["state"])
	}
	if hist[0]["resolvedAt"] == nil {
		t.Errorf("expected non-nil resolvedAt")
	}

	// Method Not Allowed test
	wPost := httptest.NewRecorder()
	srv.mux.ServeHTTP(wPost, httptest.NewRequest(http.MethodPost, "/api/alerts/history", nil))
	if wPost.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected 405 Method Not Allowed, got %d", wPost.Code)
	}
}

func TestHostHeaderValidationAndDNSRebinding(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	srv.SetAllowedHosts([]string{"internal.corp.net", "127.0.0.1"})

	// 1. Allowed host should succeed
	req := httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	req.Host = "internal.corp.net:8080"
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200 for allowed host, got %d", rec.Code)
	}

	// 2. Loopback should always succeed
	req = httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	req.Host = "127.0.0.1:8080"
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200 for loopback host, got %d", rec.Code)
	}

	// 3. Unauthorized Host header (DNS rebinding attempt) must be rejected with 403
	req = httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	req.Host = "attacker.evil.com:8080"
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("expected 403 Forbidden for unauthorized Host header, got %d", rec.Code)
	}

	// 4. DNS rebinding CORS check: origin matching an unauthorized Host must NOT be allowed
	req = httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	req.Host = "attacker.evil.com:8080"
	req.Header.Set("Origin", "http://attacker.evil.com:8080")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("expected empty CORS header for unauthorized rebind origin, got %q", rec.Header().Get("Access-Control-Allow-Origin"))
	}
}

func TestAPITokenAuthentication(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	srv.SetAPIToken("super-secret-token-123")

	// 1. Missing token -> 401
	req := httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 for missing token, got %d", rec.Code)
	}

	// 2. Invalid token -> 401
	req = httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	req.Header.Set("Authorization", "Bearer wrong-token")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 for invalid token, got %d", rec.Code)
	}

	// 3. Valid Bearer token -> 200
	req = httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	req.Header.Set("Authorization", "Bearer super-secret-token-123")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200 for valid Bearer token, got %d", rec.Code)
	}

	// 4. Valid X-API-Key -> 200
	req = httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	req.Header.Set("X-API-Key", "super-secret-token-123")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200 for valid X-API-Key header, got %d", rec.Code)
	}

	// 5. Query param token is no longer accepted (tokens must not appear in URLs/logs) -> 401
	req = httptest.NewRequest(http.MethodGet, "/api/summary?token=super-secret-token-123", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 for query token, got %d", rec.Code)
	}

	// 6. Non-API path (e.g. static UI assets) should NOT require token
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code == http.StatusUnauthorized {
		t.Errorf("static UI endpoint should not require token, got %d", rec.Code)
	}
}

func TestRebuildTargetListPreservesLiveHostMetrics(t *testing.T) {
	_, coord, cleanup := setupTestServer(t)
	defer cleanup()

	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{
		CIDR:    "127.0.0.1/32",
		Enabled: true,
	})
	coord.RebuildTargetList()

	// Scheduled probes of 127.0.0.1 establish live metrics
	waitForScheduledProbes(t, coord, "127.0.0.1", 1)
	h, ok := coord.pinger.GetHost("127.0.0.1")
	if !ok || h.Status != pinger.StatusUp {
		t.Fatalf("expected host 127.0.0.1 to be UP after its probes")
	}
	if h.SentPackets == 0 || h.RecvPackets == 0 || len(h.LatencyHistory) == 0 {
		t.Fatalf("expected initial live stats: sent=%d recv=%d hist=%d", h.SentPackets, h.RecvPackets, len(h.LatencyHistory))
	}

	// Add another CIDR and rebuild target list
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{
		CIDR:    "10.0.0.2/32",
		Enabled: true,
	})
	coord.RebuildTargetList()

	// Verify 127.0.0.1 metrics and status were PRESERVED, not wiped back to StatusPending or empty
	updatedH, ok := coord.pinger.GetHost("127.0.0.1")
	if !ok {
		t.Fatalf("expected host 127.0.0.1 to still exist after rebuild")
	}
	if updatedH.Status != pinger.StatusUp {
		t.Errorf("expected status UP preserved across rebuild, got %v", updatedH.Status)
	}
	if updatedH.SentPackets != h.SentPackets || updatedH.RecvPackets != h.RecvPackets {
		t.Errorf("expected packet counts preserved, got sent=%d recv=%d, want sent=%d recv=%d",
			updatedH.SentPackets, updatedH.RecvPackets, h.SentPackets, h.RecvPackets)
	}
	if len(updatedH.LatencyHistory) != len(h.LatencyHistory) {
		t.Errorf("expected latency history preserved, got %d entries, want %d", len(updatedH.LatencyHistory), len(h.LatencyHistory))
	}
}

// waitForScheduledProbes runs the probe engine at its shortest interval until ip has n
// scheduled probes in its history, then stops it. A manual probe (PingSingle) does not add to
// the history.
func waitForScheduledProbes(t *testing.T, coord *Coordinator, ip string, n int) {
	t.Helper()
	s := coord.store.GetSettings()
	s.IntervalSec = 0.5
	if err := coord.applySettings(normalizeSettings(s)); err != nil {
		t.Fatal(err)
	}
	coord.pinger.Start()
	defer coord.pinger.Stop()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if h, ok := coord.pinger.GetHost(ip); ok && len(h.LatencyHistory) >= n {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s did not get %d scheduled probes within 10 s", ip, n)
}

func TestUnexclusionStateTransition(t *testing.T) {
	_, coord, cleanup := setupTestServer(t)
	defer cleanup()

	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{
		CIDR:    "10.0.0.1/32",
		Enabled: true,
	})
	_ = coord.store.AddOrUpdateExclusion(store.ExclusionConfig{
		Rule:    "10.0.0.1",
		Reason:  "Maintenance",
		Enabled: true,
	})
	coord.RebuildTargetList()

	h, ok := coord.pinger.GetHost("10.0.0.1")
	if !ok || h.Status != pinger.StatusExcluded {
		t.Fatalf("expected host 10.0.0.1 to be EXCLUDED, got %v (exists: %v)", h.Status, ok)
	}

	// Remove exclusion rule and rebuild
	_ = coord.store.DeleteExclusion("10.0.0.1")
	coord.RebuildTargetList()

	hAfter, ok := coord.pinger.GetHost("10.0.0.1")
	if !ok {
		t.Fatalf("expected host 10.0.0.1 to exist after removing exclusion")
	}
	if hAfter.Status == pinger.StatusExcluded {
		t.Errorf("expected host status to transition out of EXCLUDED, but is still EXCLUDED")
	}
	if hAfter.IsExcluded {
		t.Errorf("expected IsExcluded to be false")
	}
}

func TestClientIPFiltering(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	srv.SetAllowedClientIPs([]string{
		"192.168.1.50",
		"10.0.0.0/24",
	})

	// 1. Allowed single IP -> 200
	req := httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	req.RemoteAddr = "192.168.1.50:12345"
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200 for allowed single IP, got %d", rec.Code)
	}

	// 2. Allowed CIDR subnet IP -> 200
	req = httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	req.RemoteAddr = "10.0.0.88:12345"
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200 for IP in allowed subnet, got %d", rec.Code)
	}

	// 3. Loopback IP -> always allowed
	req = httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200 for loopback IP, got %d", rec.Code)
	}

	// 4. Disallowed IP -> 403 Forbidden
	req = httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	req.RemoteAddr = "172.16.50.99:12345"
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("expected 403 Forbidden for unapproved client IP, got %d", rec.Code)
	}
}

func TestHealthEndpoints(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	coord.Start() // /health reports a stopped probe engine as a failure

	// Lock down everything: require API token, restrict allowed hosts, restrict allowed client IPs
	srv.SetAPIToken("secret-token")
	srv.SetAllowedHosts([]string{"internal.corp.net"})
	srv.SetAllowedClientIPs([]string{"10.10.10.10"})

	// /health should succeed regardless of auth or IP filters (for Docker/K8s probes)
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	req.RemoteAddr = "172.18.0.2:50000" // container bridge IP
	req.Host = "127.0.0.1:8080"
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200 OK for /health, got %d", rec.Code)
	}

	// /api/health should also succeed
	req = httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.RemoteAddr = "172.18.0.2:50000"
	req.Host = "127.0.0.1:8080"
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200 OK for /api/health, got %d", rec.Code)
	}
}

func TestTrustedProxies(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	srv.SetAllowedClientIPs([]string{"192.168.1.50"})

	// Scenario 1: Untrusted client attempts to spoof X-Forwarded-For
	// Direct socket address is 198.51.100.1 (not in trusted proxies)
	req := httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	req.RemoteAddr = "198.51.100.1:54321"
	req.Header.Set("X-Forwarded-For", "192.168.1.50")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("expected 403 Forbidden for untrusted client attempting XFF spoofing, got %d", rec.Code)
	}

	// Scenario 2: Configure trusted proxy IP (e.g. Docker bridge or reverse proxy)
	srv.SetTrustedProxies([]string{"172.18.0.1"})

	// Now trusted proxy forwards valid client IP -> 200 OK
	req = httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	req.RemoteAddr = "172.18.0.1:54321"
	req.Header.Set("X-Forwarded-For", "192.168.1.50")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200 OK when forwarded through trusted proxy, got %d", rec.Code)
	}

	// Scenario 3: Trusted proxy forwards an unauthorized client IP -> 403 Forbidden
	req = httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	req.RemoteAddr = "172.18.0.1:54321"
	req.Header.Set("X-Forwarded-For", "10.99.99.99")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("expected 403 Forbidden for unauthorized client forwarded by proxy, got %d", rec.Code)
	}

	// Scenario 4: Trusted proxy forwards client IP via X-Real-IP
	req = httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	req.RemoteAddr = "172.18.0.1:54321"
	req.Header.Set("X-Real-IP", "192.168.1.50")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200 OK when forwarded via X-Real-IP by trusted proxy, got %d", rec.Code)
	}

	// Scenario 5: X-Forwarded-Host from trusted proxy
	srv.SetAllowedHosts([]string{"dashboard.mycorp.internal"})
	req = httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	req.RemoteAddr = "172.18.0.1:54321"
	req.Host = "172.18.0.2:8080" // container internal Host
	req.Header.Set("X-Forwarded-Host", "dashboard.mycorp.internal")
	req.Header.Set("X-Real-IP", "192.168.1.50")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200 OK for valid X-Forwarded-Host from trusted proxy, got %d", rec.Code)
	}

	// Scenario 6: Docker preset configuration
	srv.SetTrustedProxies([]string{"docker"})
	req = httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	req.RemoteAddr = "172.19.0.15:43210" // Docker custom network IP
	req.Header.Set("X-Real-IP", "192.168.1.50")
	req.Header.Set("X-Forwarded-Host", "dashboard.mycorp.internal")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200 OK with 'docker' preset trusted proxy, got %d", rec.Code)
	}
}

func TestStaticAssetCaching(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	// 1. Root / or /index.html must have no-cache
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for /, got %d", rec.Code)
	}
	cc := rec.Header().Get("Cache-Control")
	if !strings.Contains(cc, "no-cache") {
		t.Errorf("expected Cache-Control no-cache for root, got %q", cc)
	}

	// 2. Static asset like /app.js should return Cache-Control public and ETag
	req = httptest.NewRequest(http.MethodGet, "/app.js", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for /app.js, got %d", rec.Code)
	}
	cc = rec.Header().Get("Cache-Control")
	if !strings.Contains(cc, "public") || !strings.Contains(cc, "max-age=86400") {
		t.Errorf("expected Cache-Control public max-age=86400 for static asset, got %q", cc)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Errorf("expected non-empty ETag for static asset")
	}

	// 3. Conditional request with matching If-None-Match should return 304 Not Modified
	req = httptest.NewRequest(http.MethodGet, "/app.js", nil)
	req.Header.Set("If-None-Match", etag)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotModified {
		t.Errorf("expected 304 Not Modified for matching ETag, got %d", rec.Code)
	}
}

func TestManualPingRateLimit(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	// First manual ping on 127.0.0.1 should succeed
	req := httptest.NewRequest(http.MethodPost, "/api/hosts/127.0.0.1/ping", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected first ping to succeed with 200 OK, got %d", rec.Code)
	}

	// Immediate second ping on same IP should be rate-limited (429 Too Many Requests)
	req = httptest.NewRequest(http.MethodPost, "/api/hosts/127.0.0.1/ping", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("expected 429 Too Many Requests on immediate second ping, got %d", rec.Code)
	}

	// Immediate ping on a DIFFERENT IP (e.g. 1.1.1.1) should succeed
	req = httptest.NewRequest(http.MethodPost, "/api/hosts/1.1.1.1/ping", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("expected ping on different IP to succeed with 200 OK, got %d", rec.Code)
	}
}

func TestTriggerDiscoveryRejectionOnStop(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	coord.Stop()

	// Direct call should return false and not panic
	if coord.TriggerDiscovery("") {
		t.Errorf("expected TriggerDiscovery to return false after coordinator is stopped")
	}

	// HTTP call should return 503 Service Unavailable
	req := httptest.NewRequest(http.MethodPost, "/api/discovery/run", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("expected 503 Service Unavailable after stop, got %d", rec.Code)
	}
}

func TestStaticAssetETagContentHash(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodGet, "/app.js", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for /app.js, got %d", rec.Code)
	}
	etag := rec.Header().Get("ETag")
	if !strings.HasPrefix(etag, `W/"`) || len(etag) < 10 {
		t.Errorf("expected content-hashed ETag W/\"...\", got %q", etag)
	}
	// Verify it's not the old naive path-based W/"dinis--app.js"
	if strings.Contains(etag, "dinis-") {
		t.Errorf("expected content hash in ETag, got naive path-based ETag %q", etag)
	}
}

func TestSettingsMaxMetricHostsClamping(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	// 1. MaxMetricHosts <= 0 should default to 10000
	payload := `{"discoveryIntervalMin":60,"intervalSec":5,"timeoutMs":1000,"failThreshold":2,"concurrency":50,"maxMetricHosts":0}`
	req := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", rec.Code)
	}
	var res store.AppSettings
	if err := json.NewDecoder(rec.Body).Decode(&res); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if res.MaxMetricHosts != 10000 {
		t.Errorf("expected MaxMetricHosts=10000 for 0, got %d", res.MaxMetricHosts)
	}

	// 2. MaxMetricHosts between 1 and 499 should clamp to 500
	payload = `{"discoveryIntervalMin":60,"intervalSec":5,"timeoutMs":1000,"failThreshold":2,"concurrency":50,"maxMetricHosts":100}`
	req = httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", rec.Code)
	}
	if err := json.NewDecoder(rec.Body).Decode(&res); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if res.MaxMetricHosts != 500 {
		t.Errorf("expected MaxMetricHosts clamped to 500 for 100, got %d", res.MaxMetricHosts)
	}

	// 3. MaxMetricHosts > 500000 should clamp to 500000
	payload = `{"discoveryIntervalMin":60,"intervalSec":5,"timeoutMs":1000,"failThreshold":2,"concurrency":50,"maxMetricHosts":600000}`
	req = httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", rec.Code)
	}
	if err := json.NewDecoder(rec.Body).Decode(&res); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if res.MaxMetricHosts != 500000 {
		t.Errorf("expected MaxMetricHosts clamped to 500000 for 600000, got %d", res.MaxMetricHosts)
	}
}

func TestCIDRIntervalEndpointsAndSSEHeartbeat(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "dinis-server-interval-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	dbPath := filepath.Join(tmpDir, "data.json")
	st, err := store.NewStore(dbPath)
	if err != nil {
		t.Fatalf("failed to create store: %v", err)
	}
	defer st.Close()

	coord := NewCoordinator(st)
	srv := NewServer(coord, "")

	// 1. POST /api/cidrs with custom intervalSec
	postPayload := `{"cidr":"192.168.100.0/24","description":"VLAN 100","intervalSec":2.5}`
	req := httptest.NewRequest(http.MethodPost, "/api/cidrs", strings.NewReader(postPayload))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on POST /api/cidrs, got %d: %s", rec.Code, rec.Body.String())
	}
	var postRes struct {
		CIDR store.CIDRConfig `json:"cidr"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&postRes); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if postRes.CIDR.IntervalSec != 2.5 {
		t.Errorf("expected IntervalSec=2.5, got %f", postRes.CIDR.IntervalSec)
	}

	// 2. PUT /api/cidrs to update intervalSec
	putPayload := `{"cidr":"192.168.100.0/24","intervalSec":5.0}`
	req = httptest.NewRequest(http.MethodPut, "/api/cidrs", strings.NewReader(putPayload))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on PUT /api/cidrs, got %d: %s", rec.Code, rec.Body.String())
	}
	var putRes store.CIDRConfig
	if err := json.NewDecoder(rec.Body).Decode(&putRes); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if putRes.IntervalSec != 5.0 {
		t.Errorf("expected updated IntervalSec=5.0, got %f", putRes.IntervalSec)
	}

	// 3. GET /api/cidrs verifies persistence
	req = httptest.NewRequest(http.MethodGet, "/api/cidrs", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	var getRes []store.CIDRConfig
	if err := json.NewDecoder(rec.Body).Decode(&getRes); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	var found bool
	for _, c := range getRes {
		if c.CIDR == "192.168.100.0/24" {
			found = true
			if c.IntervalSec != 5.0 {
				t.Errorf("expected GET /api/cidrs to return IntervalSec=5.0, got %f", c.IntervalSec)
			}
		}
	}
	if !found {
		t.Errorf("expected 192.168.100.0/24 in GET /api/cidrs list")
	}

	// 4. Test decoupled 1-second SSE heartbeat
	coord.Start()
	defer coord.Stop()

	sseServer := httptest.NewServer(srv)
	defer sseServer.Close()

	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(sseServer.URL + "/api/stream")
	if err != nil {
		t.Fatalf("failed to connect to SSE stream: %v", err)
	}
	defer resp.Body.Close()

	buf := make([]byte, 1024)
	n, err := resp.Body.Read(buf)
	if err != nil && n == 0 {
		t.Fatalf("failed to read SSE stream: %v", err)
	}
	received := string(buf[:n])
	if !strings.Contains(received, "event: summary_update") {
		t.Errorf("expected initial/heartbeat summary_update event, got:\n%s", received)
	}
}

func TestRebuildTargetListLongestPrefixMatch(t *testing.T) {
	_, coord, cleanup := setupTestServer(t)
	defer cleanup()

	// 1. Parent subnet @ 10s interval
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{
		CIDR:        "192.168.1.0/24",
		Enabled:     true,
		IntervalSec: 10.0,
	})

	// 2. Specific host override @ 2s interval
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{
		CIDR:        "192.168.1.50/32",
		Enabled:     true,
		IntervalSec: 2.0,
	})

	now := time.Now()
	// Add discovered hosts with legacy/deviating CIDR tags
	_ = coord.store.AddOrUpdateDiscoveredHost(store.DiscoveredHost{
		IP:             "192.168.1.10",
		CIDR:           "192.168.1.10/32",
		DiscoveredAt:   now,
		LastDiscovered: now,
		IsStatic:       false,
	})
	_ = coord.store.AddOrUpdateDiscoveredHost(store.DiscoveredHost{
		IP:             "192.168.1.50",
		CIDR:           "Static",
		DiscoveredAt:   now,
		LastDiscovered: now,
		IsStatic:       true,
	})

	coord.RebuildTargetList()

	// 192.168.1.10 must be normalized to parent 192.168.1.0/24
	h1, ok1 := coord.pinger.GetHost("192.168.1.10")
	if !ok1 {
		t.Fatalf("expected 192.168.1.10 to exist in pinger")
	}
	if h1.CIDR != "192.168.1.0/24" {
		t.Errorf("expected 192.168.1.10 to be mapped to 192.168.1.0/24, got %q", h1.CIDR)
	}

	// 192.168.1.50 must match more specific /32 override
	h2, ok2 := coord.pinger.GetHost("192.168.1.50")
	if !ok2 {
		t.Fatalf("expected 192.168.1.50 to exist in pinger")
	}
	if h2.CIDR != "192.168.1.50/32" {
		t.Errorf("expected 192.168.1.50 to be mapped to 192.168.1.50/32, got %q", h2.CIDR)
	}
}

func TestSubnetsMatrixInheritsParentInterval(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	_ = coord.store.DeleteCIDR("127.0.0.1/32")
	_ = coord.store.DeleteCIDR("1.1.1.1/32")
	_ = coord.store.DeleteCIDR("8.8.8.8/32")
	_ = coord.store.RemoveDiscoveredHost("127.0.0.1")
	_ = coord.store.RemoveDiscoveredHost("1.1.1.1")
	_ = coord.store.RemoveDiscoveredHost("8.8.8.8")

	// Configure a /22 subnet with custom interval 30.0s and description
	err := coord.store.AddOrUpdateCIDR(store.CIDRConfig{
		CIDR:        "10.0.0.0/22",
		Description: "HQ Corporate Network",
		Enabled:     true,
		IntervalSec: 30.0,
		CreatedAt:   time.Now(),
	})
	if err != nil {
		t.Fatalf("failed to add CIDR: %v", err)
	}

	now := time.Now()
	// Add hosts across different /24 blocks within the /22
	hosts := []string{"10.0.0.5", "10.0.1.10", "10.0.2.15", "10.0.3.20"}
	for _, ip := range hosts {
		_ = coord.store.AddOrUpdateDiscoveredHost(store.DiscoveredHost{
			IP:             ip,
			CIDR:           "10.0.0.0/22",
			DiscoveredAt:   now,
			LastDiscovered: now,
			IsStatic:       false,
		})
	}

	coord.RebuildTargetList()

	// Query /api/subnets/matrix
	req := httptest.NewRequest(http.MethodGet, "/api/subnets/matrix", nil)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for subnets matrix, got %d", rec.Code)
	}

	var matrix []timeseries.SubnetMatrixBlock
	if err := json.NewDecoder(rec.Body).Decode(&matrix); err != nil {
		t.Fatalf("failed to decode matrix: %v", err)
	}

	// Should have 4 /24 blocks: 10.0.0.0/24, 10.0.1.0/24, 10.0.2.0/24, 10.0.3.0/24
	if len(matrix) != 4 {
		t.Fatalf("expected 4 subnet matrix blocks for /22, got %d", len(matrix))
	}

	expectedBlocks := map[string]bool{
		"10.0.0.0/24": true,
		"10.0.1.0/24": true,
		"10.0.2.0/24": true,
		"10.0.3.0/24": true,
	}

	for _, block := range matrix {
		if !expectedBlocks[block.CIDR] {
			t.Errorf("unexpected block CIDR: %s", block.CIDR)
		}
		if block.ParentCIDR != "10.0.0.0/22" {
			t.Errorf("block %s: expected ParentCIDR '10.0.0.0/22', got %q", block.CIDR, block.ParentCIDR)
		}
		if block.ParentDescription != "HQ Corporate Network" {
			t.Errorf("block %s: expected ParentDescription 'HQ Corporate Network', got %q", block.CIDR, block.ParentDescription)
		}
		if block.IntervalSec != 30.0 {
			t.Errorf("block %s: expected IntervalSec 30.0, got %f", block.CIDR, block.IntervalSec)
		}
		if !block.IsCustomInterval {
			t.Errorf("block %s: expected IsCustomInterval true, got false", block.CIDR)
		}
		if block.TotalHosts != 1 {
			t.Errorf("block %s: expected TotalHosts 1, got %d", block.CIDR, block.TotalHosts)
		}
	}
}

func TestSubnetsMatrixWithSpecificOverride(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	_ = coord.store.DeleteCIDR("127.0.0.1/32")
	_ = coord.store.DeleteCIDR("1.1.1.1/32")
	_ = coord.store.DeleteCIDR("8.8.8.8/32")
	_ = coord.store.RemoveDiscoveredHost("127.0.0.1")
	_ = coord.store.RemoveDiscoveredHost("1.1.1.1")
	_ = coord.store.RemoveDiscoveredHost("8.8.8.8")

	// Configure parent /22 with 30s interval
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{
		CIDR:        "10.0.0.0/22",
		Description: "HQ Range",
		Enabled:     true,
		IntervalSec: 30.0,
		CreatedAt:   time.Now(),
	})

	// Configure specific /24 override with 10s interval
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{
		CIDR:        "10.0.1.0/24",
		Description: "Server VLAN",
		Enabled:     true,
		IntervalSec: 10.0,
		CreatedAt:   time.Now(),
	})

	now := time.Now()
	_ = coord.store.AddOrUpdateDiscoveredHost(store.DiscoveredHost{
		IP:             "10.0.0.5",
		CIDR:           "10.0.0.0/22",
		DiscoveredAt:   now,
		LastDiscovered: now,
	})
	_ = coord.store.AddOrUpdateDiscoveredHost(store.DiscoveredHost{
		IP:             "10.0.1.10",
		CIDR:           "10.0.1.0/24",
		DiscoveredAt:   now,
		LastDiscovered: now,
	})

	coord.RebuildTargetList()

	req := httptest.NewRequest(http.MethodGet, "/api/subnets/matrix", nil)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)

	var matrix []timeseries.SubnetMatrixBlock
	if err := json.NewDecoder(rec.Body).Decode(&matrix); err != nil {
		t.Fatalf("failed to decode matrix: %v", err)
	}

	if len(matrix) != 2 {
		t.Fatalf("expected 2 blocks, got %d", len(matrix))
	}

	for _, b := range matrix {
		if b.CIDR == "10.0.0.0/24" {
			if b.ParentCIDR != "10.0.0.0/22" || b.IntervalSec != 30.0 {
				t.Errorf("10.0.0.0/24: expected parent 10.0.0.0/22 with interval 30.0, got parent %s with interval %f", b.ParentCIDR, b.IntervalSec)
			}
		} else if b.CIDR == "10.0.1.0/24" {
			if b.ParentCIDR != "10.0.1.0/24" || b.IntervalSec != 10.0 {
				t.Errorf("10.0.1.0/24: expected parent 10.0.1.0/24 with interval 10.0, got parent %s with interval %f", b.ParentCIDR, b.IntervalSec)
			}
		}
	}
}

func TestPromoteHostLongestPrefixCIDR(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	// Add broad /16 CIDR first, then specific /24 CIDR
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{
		CIDR:        "10.200.0.0/16",
		Description: "Broad Campus",
		Enabled:     true,
	})
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{
		CIDR:        "10.200.5.0/24",
		Description: "Data Center Lab",
		Enabled:     true,
	})

	// Promote an undiscovered IP inside the /24
	req := httptest.NewRequest(http.MethodPost, "/api/hosts/10.200.5.99/promote", nil)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 promoting host, got %d: %s", rec.Code, rec.Body.String())
	}

	// Verify store has longest prefix CIDR 10.200.5.0/24, not 10.200.0.0/16
	discHosts := coord.store.GetDiscoveredHosts()
	h, exists := discHosts["10.200.5.99"]
	if !exists {
		t.Fatalf("expected 10.200.5.99 in discovered hosts")
	}
	if h.CIDR != "10.200.5.0/24" {
		t.Errorf("expected promoted host CIDR 10.200.5.0/24, got %q", h.CIDR)
	}
}

func TestHostMetaAlertSynchronization(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{
		CIDR:        "10.150.0.0/24",
		Description: "Testing Subnet",
		Enabled:     true,
	})
	now := time.Now()
	_ = coord.store.AddOrUpdateDiscoveredHost(store.DiscoveredHost{
		IP:             "10.150.0.10",
		CIDR:           "10.150.0.0/24",
		DiscoveredAt:   now,
		LastDiscovered: now,
		IsStatic:       true,
	})
	coord.RebuildTargetList()

	// 1. Trigger an alert when host has no custom alias
	coord.alerts.Trigger("10.150.0.10", "", "10.150.0.0/24", "Connection timeout")
	alt, ok := coord.alerts.GetAlertForIP("10.150.0.10")
	if !ok || alt.Alias != "" {
		t.Fatalf("expected initial alert with empty alias, got: %+v", alt)
	}

	// 2. User updates host metadata via /api/hosts/{ip}/meta
	metaBody := `{"alias":"Primary Gateway","notes":"Rack A"}`
	req := httptest.NewRequest(http.MethodPost, "/api/hosts/10.150.0.10/meta", strings.NewReader(metaBody))
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from meta update, got %d", rec.Code)
	}

	// 3. Verify active alert now carries the updated alias
	updatedAlt, ok := coord.alerts.GetAlertForIP("10.150.0.10")
	if !ok {
		t.Fatalf("expected active alert to still exist")
	}
	if updatedAlt.Alias != "Primary Gateway" {
		t.Errorf("expected alert alias to be updated to 'Primary Gateway', got %q", updatedAlt.Alias)
	}

	// 4. Host detail returns the persisted notes
	req = httptest.NewRequest(http.MethodGet, "/api/hosts/10.150.0.10", nil)
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	var detail pinger.HostState
	if err := json.NewDecoder(rec.Body).Decode(&detail); err != nil {
		t.Fatalf("failed to decode host detail: %v", err)
	}
	if detail.Notes != "Rack A" {
		t.Errorf("expected host notes 'Rack A', got %q", detail.Notes)
	}

	// 5. Explorer search matches on notes
	req = httptest.NewRequest(http.MethodGet, "/api/hosts?search=rack&lightweight=true", nil)
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	var page struct {
		Total int                 `json:"total"`
		Hosts []*pinger.HostState `json:"hosts"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&page); err != nil {
		t.Fatalf("failed to decode hosts page: %v", err)
	}
	if page.Total != 1 || len(page.Hosts) != 1 || page.Hosts[0].IP != "10.150.0.10" {
		t.Errorf("expected notes search to return 10.150.0.10, got total=%d hosts=%v", page.Total, page.Hosts)
	}
}

func TestOutlierHostAliasPropagation(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{
		CIDR:        "10.100.0.0/24",
		Description: "Office",
		Enabled:     true,
	})
	now := time.Now()
	_ = coord.store.AddOrUpdateDiscoveredHost(store.DiscoveredHost{
		IP:             "10.100.0.7",
		CIDR:           "10.100.0.0/24",
		DiscoveredAt:   now,
		LastDiscovered: now,
	})
	_ = coord.store.SetHostMeta(store.HostMeta{
		IP:    "10.100.0.7",
		Alias: "Print Server",
	})
	coord.RebuildTargetList()

	// Record degraded metrics to produce an outlier
	ts := coord.pinger.GetTimeseriesStore()
	ts.Record("10.100.0.7", now, 250.0, true)
	ts.Record("10.100.0.7", now.Add(time.Second), 0, false)
	ts.Record("10.100.0.7", now.Add(2*time.Second), 300.0, true)

	req := httptest.NewRequest(http.MethodGet, "/api/outliers", nil)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/outliers, got %d", rec.Code)
	}

	var outliers []timeseries.OutlierHost
	if err := json.NewDecoder(rec.Body).Decode(&outliers); err != nil {
		t.Fatalf("failed to decode outliers: %v", err)
	}

	var found *timeseries.OutlierHost
	for i := range outliers {
		if outliers[i].IP == "10.100.0.7" {
			found = &outliers[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("expected 10.100.0.7 to be in outliers list")
	}
	if found.Alias != "Print Server" {
		t.Errorf("expected outlier alias 'Print Server', got %q", found.Alias)
	}
}

func TestAlertHistoryLimitQueryParam(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	// Generate 15 alerts and resolve them so they enter history
	for i := 1; i <= 15; i++ {
		ip := fmt.Sprintf("10.88.0.%d", i)
		coord.alerts.Trigger(ip, fmt.Sprintf("Host-%d", i), "10.88.0.0/24", "Loss")
		coord.alerts.Resolve(ip, alerts.ResolveRecovered)
	}

	// 1. Query with ?limit=5
	req := httptest.NewRequest(http.MethodGet, "/api/alerts/history?limit=5", nil)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var hist5 []*alerts.Alert
	if err := json.NewDecoder(rec.Body).Decode(&hist5); err != nil {
		t.Fatalf("failed to decode history: %v", err)
	}
	if len(hist5) != 5 {
		t.Errorf("expected 5 history items, got %d", len(hist5))
	}

	// 2. Query with ?limit=99999 (should clamp to maxPaginationLimit)
	req = httptest.NewRequest(http.MethodGet, "/api/alerts/history?limit=99999", nil)
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var histClamped []*alerts.Alert
	if err := json.NewDecoder(rec.Body).Decode(&histClamped); err != nil {
		t.Fatalf("failed to decode history: %v", err)
	}
	if len(histClamped) != 15 {
		t.Errorf("expected all 15 history items when limit clamped, got %d", len(histClamped))
	}
}

func TestSettingsPartialUpdatePreservesFields(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	put := func(body string) store.AppSettings {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
		}
		var res store.AppSettings
		if err := json.NewDecoder(rec.Body).Decode(&res); err != nil {
			t.Fatalf("failed to decode response: %v", err)
		}
		return res
	}

	put(`{"maxMetricHosts":20000,"discoveryIntervalMin":30,"autoDiscovery":true}`)

	// Body without maxMetricHosts / discovery fields must not reset them
	res := put(`{"intervalSec":5,"timeoutMs":800,"failThreshold":3,"concurrency":50}`)
	if res.MaxMetricHosts != 20000 {
		t.Errorf("expected MaxMetricHosts to stay 20000, got %d", res.MaxMetricHosts)
	}
	if res.DiscoveryIntervalMin != 30 || !res.AutoDiscovery {
		t.Errorf("expected discovery settings preserved, got interval=%d auto=%v", res.DiscoveryIntervalMin, res.AutoDiscovery)
	}
	if res.IntervalSec != 5 || res.TimeoutMs != 800 || res.FailThreshold != 3 || res.Concurrency != 50 {
		t.Errorf("expected provided fields applied, got %+v", res)
	}
	if stored := coord.store.GetSettings(); stored.MaxMetricHosts != 20000 {
		t.Errorf("expected stored MaxMetricHosts 20000, got %d", stored.MaxMetricHosts)
	}
}

func TestStreamTicketAuthentication(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	srv.SetAPIToken("super-secret-token-123")

	issueTicket := func() string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/stream/ticket", nil)
		req.Header.Set("Authorization", "Bearer super-secret-token-123")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 issuing ticket, got %d", rec.Code)
		}
		var res struct {
			Ticket string `json:"ticket"`
		}
		if err := json.NewDecoder(rec.Body).Decode(&res); err != nil || res.Ticket == "" {
			t.Fatalf("expected ticket in response, err=%v", err)
		}
		return res.Ticket
	}

	openStream := func(ticket string) *httptest.ResponseRecorder {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		req := httptest.NewRequest(http.MethodGet, "/api/stream?ticket="+ticket, nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	// Ticket endpoint itself requires the API token
	req := httptest.NewRequest(http.MethodPost, "/api/stream/ticket", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 issuing ticket without token, got %d", rec.Code)
	}

	// Valid ticket opens the stream
	ticket := issueTicket()
	rec = openStream(ticket)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "event: summary_update") {
		t.Errorf("expected stream to open with ticket, got %d: %q", rec.Code, rec.Body.String())
	}

	// Tickets are single-use
	rec = openStream(ticket)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 reusing ticket, got %d", rec.Code)
	}

	// Unknown ticket is rejected
	rec = openStream("deadbeef")
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 for unknown ticket, got %d", rec.Code)
	}

	// Tickets only authorize the stream endpoint
	ticket = issueTicket()
	req = httptest.NewRequest(http.MethodGet, "/api/summary?ticket="+ticket, nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 for ticket on non-stream endpoint, got %d", rec.Code)
	}

	// Expired tickets are rejected
	ticket = issueTicket()
	srv.ticketMu.Lock()
	srv.streamTickets[ticket] = time.Now().Add(-time.Second)
	srv.ticketMu.Unlock()
	rec = openStream(ticket)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 for expired ticket, got %d", rec.Code)
	}
}

func TestSnapshotResponseCacheAndInvalidation(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	getMatrix := func() string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/subnets/matrix", nil)
		rec := httptest.NewRecorder()
		srv.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 from matrix, got %d", rec.Code)
		}
		return rec.Body.String()
	}

	first := getMatrix()

	// Changing the store without a rebuild leaves the cached snapshot in place
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: "10.77.0.5/32", Description: "Cache Probe", Enabled: true})
	if second := getMatrix(); second != first {
		t.Errorf("expected cached matrix body within TTL")
	}

	// A target rebuild invalidates the cache
	coord.RebuildTargetList()
	if third := getMatrix(); third == first || !strings.Contains(third, "10.77.0.5") {
		t.Errorf("expected fresh matrix containing new target after rebuild, got %s", third)
	}

	// Entries expire after the TTL
	coord.snapMu.Lock()
	for k, v := range coord.snapCache {
		v.expires = time.Now().Add(-time.Millisecond)
		coord.snapCache[k] = v
	}
	coord.snapMu.Unlock()
	_ = coord.store.DeleteCIDR("10.77.0.5/32")
	_ = coord.store.RemoveDiscoveredHost("10.77.0.5")
	coord.pinger.SetHosts(map[string]*pinger.HostState{})
	if fourth := getMatrix(); strings.Contains(fourth, "10.77.0.5") {
		t.Errorf("expected expired cache entry to be rebuilt, got %s", fourth)
	}
}

func TestOutliersEmptyListIsJSONArray(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodGet, "/api/outliers", nil)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("expected empty JSON array, got %q", rec.Body.String())
	}
}

func TestSingleIPTargetDeleteAndDisableStopMonitoring(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	do := func(method, path, body string) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s: expected 200, got %d: %s", method, path, rec.Code, rec.Body.String())
		}
	}
	monitored := func(ip string) bool {
		_, ok := coord.pinger.GetHost(ip)
		return ok
	}

	// Single-IP target is monitored as soon as it is added
	do(http.MethodPost, "/api/cidrs", `{"cidr":"192.0.2.7/32","description":"Single target"}`)
	if !monitored("192.0.2.7") {
		t.Fatalf("expected 192.0.2.7 to be monitored after adding its CIDR")
	}

	// Disabling the CIDR stops monitoring; re-enabling restores it
	do(http.MethodPut, "/api/cidrs", `{"cidr":"192.0.2.7/32","enabled":false}`)
	if monitored("192.0.2.7") {
		t.Errorf("expected 192.0.2.7 not to be monitored while its CIDR is disabled")
	}
	do(http.MethodPut, "/api/cidrs", `{"cidr":"192.0.2.7/32","enabled":true}`)
	if !monitored("192.0.2.7") {
		t.Errorf("expected 192.0.2.7 to be monitored again after re-enabling its CIDR")
	}

	// Deleting the CIDR stops monitoring and removes the stored target
	do(http.MethodDelete, "/api/cidrs?cidr=192.0.2.7/32", "")
	if monitored("192.0.2.7") {
		t.Errorf("expected 192.0.2.7 not to be monitored after deleting its CIDR")
	}
	if _, ok := coord.store.GetDiscoveredHost("192.0.2.7"); ok {
		t.Errorf("expected stored target for 192.0.2.7 to be removed")
	}

	// A host promoted within a larger range survives deletion of that range
	do(http.MethodPost, "/api/cidrs", `{"cidr":"198.51.100.0/24","description":"Range"}`)
	do(http.MethodPost, "/api/hosts/198.51.100.20/promote", "")
	do(http.MethodDelete, "/api/cidrs?cidr=198.51.100.0/24", "")
	if !monitored("198.51.100.20") {
		t.Errorf("expected promoted host 198.51.100.20 to stay monitored after its range was deleted")
	}

	// A disabled single-IP target inside another enabled range is still monitored via that range
	do(http.MethodPost, "/api/cidrs", `{"cidr":"203.0.113.0/24","description":"Covering range"}`)
	do(http.MethodPost, "/api/cidrs", `{"cidr":"203.0.113.9/32","description":"Inner target"}`)
	do(http.MethodPut, "/api/cidrs", `{"cidr":"203.0.113.9/32","enabled":false}`)
	h, ok := coord.pinger.GetHost("203.0.113.9")
	if !ok || h.CIDR != "203.0.113.0/24" {
		t.Errorf("expected 203.0.113.9 to stay monitored under 203.0.113.0/24, got ok=%v host=%+v", ok, h)
	}
}

func TestDiscoveryRequestsQueueWhileSweepRuns(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	// Unreachable TEST-NET addresses make the first sweep wait for the discovery timeout
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: "192.0.2.0/28", Enabled: true})
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: "127.0.0.0/30", Enabled: true})

	accepted, queued := coord.RequestDiscovery("192.0.2.0/28")
	if !accepted || queued {
		t.Fatalf("expected the first request to start a sweep, got accepted=%v queued=%v", accepted, queued)
	}
	// Wait until the sweep has taken its request off the queue (requests arriving before
	// that are merged into the same sweep)
	for {
		coord.discMu.RLock()
		taken := len(coord.discPending) == 0 && !coord.discPendingAll
		coord.discMu.RUnlock()
		if taken {
			break
		}
		time.Sleep(time.Millisecond)
	}

	// A second request while the sweep runs is queued, not dropped
	req := httptest.NewRequest(http.MethodPost, "/api/discovery/run", strings.NewReader(`{"cidr":"127.0.0.0/30"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for a request queued behind a running sweep, got %d: %s", rec.Code, rec.Body.String())
	}

	deadline := time.Now().Add(15 * time.Second)
	for coord.GetDiscoveryStatus().IsScanning {
		if time.Now().After(deadline) {
			t.Fatalf("discovery still running after 15s")
		}
		time.Sleep(50 * time.Millisecond)
	}

	status := coord.GetDiscoveryStatus()
	if status.LastScannedCount != 2 {
		t.Errorf("expected the queued sweep of 127.0.0.0/30 (2 addresses) to run last, got LastScannedCount=%d", status.LastScannedCount)
	}
	if _, ok := coord.store.GetDiscoveredHost("127.0.0.1"); !ok {
		t.Errorf("expected the queued sweep to discover 127.0.0.1")
	}

	// Single-CIDR sweeps don't count as full sweeps, so they don't postpone the periodic one
	coord.discMu.RLock()
	lastFull := coord.lastFullSweep
	coord.discMu.RUnlock()
	if !lastFull.IsZero() {
		t.Errorf("single-CIDR sweeps must not update the last full sweep time")
	}
	if status.NextRun != nil {
		t.Errorf("expected no NextRun before the first full sweep, got %v", status.NextRun)
	}
}

func TestRunDiscoveryReportsDiscoveredHosts(t *testing.T) {
	_, coord, cleanup := setupTestServer(t)
	defer cleanup()

	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: "127.0.0.0/30", Enabled: true})
	online, _, err := coord.RunDiscovery("127.0.0.0/30")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if online != 2 {
		t.Errorf("expected 2 loopback hosts to answer, got %d", online)
	}
	if coord.GetDiscoveryStatus().IsScanning {
		t.Errorf("expected discovery to be idle after a synchronous sweep")
	}

	// A full sweep updates the periodic schedule
	if _, _, err := coord.RunDiscovery(""); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	status := coord.GetDiscoveryStatus()
	if status.NextRun == nil {
		t.Fatalf("expected NextRun after a full sweep")
	}
	want := 240 * time.Minute
	if got := status.NextRun.Sub(*status.LastRun); got < want-time.Second || got > want+time.Second {
		t.Errorf("expected NextRun 240 minutes after the full sweep, got %v", got)
	}
}

func TestAlertStateSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dinis.json")

	st, err := store.NewStore(path)
	if err != nil {
		t.Fatalf("failed to create store: %v", err)
	}
	_ = st.AddOrUpdateCIDR(store.CIDRConfig{CIDR: "192.0.2.77/32", Description: "Restore Target", Enabled: true})
	coord := NewCoordinator(st)

	coord.alerts.Trigger("192.0.2.77", "Restore Target", "192.0.2.77/32", "Request timeout")
	acked, err := coord.alerts.Acknowledge("192.0.2.77", "Alice", "Rebooting the switch")
	if err != nil {
		t.Fatalf("acknowledge failed: %v", err)
	}
	coord.alerts.Trigger("192.0.2.78", "", "", "Request timeout")
	coord.alerts.Resolve("192.0.2.78", alerts.ResolveRecovered)

	coord.Stop() // saves the alert state
	_ = st.Close()

	st2, err := store.NewStore(path)
	if err != nil {
		t.Fatalf("failed to reopen store: %v", err)
	}
	coord2 := NewCoordinator(st2)
	defer func() {
		coord2.Stop()
		_ = st2.Close()
	}()

	restored, ok := coord2.alerts.GetAlertForIP("192.0.2.77")
	if !ok {
		t.Fatalf("expected the active alert to be restored")
	}
	if restored.ID != acked.ID || !restored.StartedAt.Equal(acked.StartedAt) {
		t.Errorf("expected the same alert (ID %s, started %v), got ID %s started %v", acked.ID, acked.StartedAt, restored.ID, restored.StartedAt)
	}
	if !restored.Acknowledged || restored.AcknowledgedBy != "Alice" || restored.AckNote != "Rebooting the switch" {
		t.Errorf("expected the acknowledgement to be restored, got %+v", restored)
	}

	h, ok := coord2.pinger.GetHost("192.0.2.77")
	if !ok {
		t.Fatalf("expected the host to be monitored")
	}
	if h.Status != pinger.StatusDown || !h.AlertActive || !h.AlertAcknowledged || h.AlertAckBy != "Alice" {
		t.Errorf("expected the host to restart DOWN with its acknowledged alert, got status=%s alertActive=%v ack=%v by=%q",
			h.Status, h.AlertActive, h.AlertAcknowledged, h.AlertAckBy)
	}
	if summary := coord2.pinger.GetSummary(); summary.AlertsActive != 1 || summary.AckCount != 1 {
		t.Errorf("expected summary to count the restored alert, got active=%d ack=%d", summary.AlertsActive, summary.AckCount)
	}

	history := coord2.alerts.GetAlertHistory(10)
	if len(history) != 1 || history[0].IP != "192.0.2.78" {
		t.Errorf("expected the resolved alert in history, got %+v", history)
	}
}

func TestSettingsDownProbeInterval(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	if got := coord.store.GetSettings().DownProbeIntervalSec; got != 0 {
		t.Fatalf("expected default downProbeIntervalSec 0, got %d", got)
	}

	put := func(body string) store.AppSettings {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		var res store.AppSettings
		if err := json.NewDecoder(rec.Body).Decode(&res); err != nil {
			t.Fatalf("failed to decode response: %v", err)
		}
		return res
	}

	if got := put(`{"downProbeIntervalSec":-5}`).DownProbeIntervalSec; got != 0 {
		t.Errorf("expected negative value clamped to 0, got %d", got)
	}
	if got := put(`{"downProbeIntervalSec":100000}`).DownProbeIntervalSec; got != 86400 {
		t.Errorf("expected large value clamped to 86400, got %d", got)
	}
	put(`{"downProbeIntervalSec":600}`)
	if got := put(`{"intervalSec":30}`).DownProbeIntervalSec; got != 600 {
		t.Errorf("expected partial update to keep downProbeIntervalSec 600, got %d", got)
	}
}

func serve(srv *Server, method, url, body string) *httptest.ResponseRecorder {
	var rdr *strings.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	} else {
		rdr = strings.NewReader("")
	}
	req := httptest.NewRequest(method, url, rdr)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

// Un-enrolling a single-IP CIDR target cannot stop monitoring it, so the request is refused
// and the alert of an ongoing outage stays active.
func TestUnenrollSingleIPTargetKeepsAlert(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	ip := "192.0.2.10" // TEST-NET-1: never replies
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: ip + "/32", Enabled: true})
	coord.RebuildTargetList()
	coord.pinger.PingSingle(context.Background(), ip)
	coord.pinger.PingSingle(context.Background(), ip)
	if _, ok := coord.alerts.GetAlertForIP(ip); !ok {
		t.Fatal("expected an active alert after two failed probes")
	}

	rec := serve(srv, http.MethodDelete, "/api/hosts/"+ip+"/enrollment", "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 for a single-IP CIDR target, got %d: %s", rec.Code, rec.Body.String())
	}
	h, ok := coord.pinger.GetHost(ip)
	if _, alert := coord.alerts.GetAlertForIP(ip); !ok || h.Status != pinger.StatusDown || !h.AlertActive || !alert {
		t.Fatalf("expected the host to stay DOWN with its alert, got %+v alert=%v", h, alert)
	}
}

func TestUnenrollRangeHostClosesAlertAsRemoved(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	ip := "192.0.2.30"
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: "192.0.2.0/24", Enabled: true})
	_ = coord.store.AddOrUpdateDiscoveredHost(store.DiscoveredHost{IP: ip, CIDR: "192.0.2.0/24"})
	coord.RebuildTargetList()
	coord.alerts.Trigger(ip, "", "192.0.2.0/24", "Request timeout")

	if rec := serve(srv, http.MethodDelete, "/api/hosts/"+ip+"/enrollment", ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if _, ok := coord.pinger.GetHost(ip); ok {
		t.Fatal("expected the host to be no longer monitored")
	}
	hist := coord.alerts.GetAlertHistory(1)
	if len(hist) != 1 || hist[0].IP != ip || hist[0].ResolveReason != alerts.ResolveRemoved {
		t.Fatalf("expected the alert closed with reason %q, got %+v", alerts.ResolveRemoved, hist)
	}
}

func TestExclusionClosesAlertAsExcluded(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	ip := "192.0.2.40"
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: ip + "/32", Enabled: true})
	coord.RebuildTargetList()
	coord.alerts.Trigger(ip, "", ip+"/32", "Request timeout")

	if rec := serve(srv, http.MethodPost, "/api/exclusions", `{"rule":"192.0.2.0/24","reason":"lab"}`); rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	hist := coord.alerts.GetAlertHistory(1)
	if len(hist) != 1 || hist[0].ResolveReason != alerts.ResolveExcluded {
		t.Fatalf("expected the alert closed with reason %q, got %+v", alerts.ResolveExcluded, hist)
	}
	h, _ := coord.pinger.GetHost(ip)
	if h.ExclusionRule != "192.0.2.0/24" {
		t.Fatalf("expected the host to name its exclusion rule, got %q", h.ExclusionRule)
	}

	// The host IP is not a rule: deleting it must fail, not report success
	if rec := serve(srv, http.MethodDelete, "/api/exclusions?rule="+ip, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for a rule that does not exist, got %d", rec.Code)
	}
	if rec := serve(srv, http.MethodDelete, "/api/exclusions?rule=192.0.2.0/24", ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for the subnet rule, got %d", rec.Code)
	}
	if h, _ := coord.pinger.GetHost(ip); h.IsExcluded {
		t.Fatal("expected the host to be monitored again")
	}
}

func TestManualPingOnExcludedHostChangesNothing(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	ip := "192.0.2.20"
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: ip + "/32", Enabled: true})
	_ = coord.store.AddOrUpdateExclusion(store.ExclusionConfig{Rule: ip, Enabled: true})
	coord.RebuildTargetList()

	for i := 0; i < 2; i++ {
		if rec := serve(srv, http.MethodPost, "/api/hosts/"+ip+"/ping", ""); rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		time.Sleep(1100 * time.Millisecond) // manual pings are limited to one per second
	}
	h, _ := coord.pinger.GetHost(ip)
	if _, alert := coord.alerts.GetAlertForIP(ip); h.Status != pinger.StatusExcluded || h.SentPackets != 0 || alert {
		t.Fatalf("expected the excluded host unchanged and no alert, got status=%s sent=%d alert=%v", h.Status, h.SentPackets, alert)
	}
	if s := coord.pinger.GetSummary(); s.ExcludedCount < 1 || s.DownCount != 0 {
		t.Fatalf("unexpected summary %+v", s)
	}
}

func TestExplorerPageIncludesLatencyHistory(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	waitForScheduledProbes(t, coord, "127.0.0.1", 2)

	rec := serve(srv, http.MethodGet, "/api/hosts?page=1&limit=50&status=all&search=&sort=status&lightweight=true", "")
	var page struct {
		Hosts []*pinger.HostState `json:"hosts"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&page); err != nil {
		t.Fatal(err)
	}
	for _, h := range page.Hosts {
		if h.IP == "127.0.0.1" {
			if len(h.LatencyHistory) < 2 {
				t.Fatalf("expected the history values on the page, got %v", h.LatencyHistory)
			}
			return
		}
	}
	t.Fatal("127.0.0.1 not on the page")
}

func TestShutdownDoesNotWaitForSSE(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	ts := httptest.NewUnstartedServer(srv)
	ts.Config.RegisterOnShutdown(coord.CloseStreams)
	ts.Start()
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := make([]byte, 64)
	if _, err := resp.Body.Read(buf); err != nil {
		t.Fatalf("expected the first SSE event, got %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	if err := ts.Config.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown failed: %v", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("shutdown waited %v for the open SSE stream", d)
	}

	// After CloseStreams, new streams are refused
	rec := serve(srv, http.MethodGet, "/api/stream", "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for a new stream during shutdown, got %d", rec.Code)
	}
}

func TestRebuildUsesLongestPrefix(t *testing.T) {
	_, coord, cleanup := setupTestServer(t)
	defer cleanup()
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: "10.50.0.0/16", Description: "Campus", Enabled: true})
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: "10.50.5.0/24", Description: "Server room", Enabled: true})
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: "10.50.6.0/24", Description: "Disabled", Enabled: false})
	for _, ip := range []string{"10.50.5.7", "10.50.6.1", "10.50.200.9"} {
		_ = coord.store.AddOrUpdateDiscoveredHost(store.DiscoveredHost{IP: ip, CIDR: "10.50.0.0/16"})
	}
	coord.RebuildTargetList()

	want := map[string][2]string{
		"10.50.5.7":   {"10.50.5.0/24", "Server room"},
		"10.50.6.1":   {"10.50.0.0/16", "Campus"}, // the /24 is disabled
		"10.50.200.9": {"10.50.0.0/16", "Campus"},
	}
	for ip, w := range want {
		h, ok := coord.pinger.GetHost(ip)
		if !ok || h.CIDR != w[0] || h.Alias != w[1] {
			t.Errorf("%s: got cidr=%q alias=%q, want %q %q", ip, h.CIDR, h.Alias, w[0], w[1])
		}
	}
}

func TestSettingsRecoveryThreshold(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	if got := coord.store.GetSettings().RecoveryThreshold; got != 2 {
		t.Fatalf("expected the default recovery threshold 2, got %d", got)
	}
	rec := serve(srv, http.MethodPut, "/api/settings", `{"recoveryThreshold":3}`)
	if rec.Code != http.StatusOK || coord.store.GetSettings().RecoveryThreshold != 3 {
		t.Fatalf("expected recoveryThreshold 3 to be saved, got %d %s", rec.Code, rec.Body.String())
	}
	serve(srv, http.MethodPut, "/api/settings", `{"recoveryThreshold":0}`)
	if got := coord.store.GetSettings().RecoveryThreshold; got != 1 {
		t.Fatalf("expected recoveryThreshold 0 to be clamped to 1, got %d", got)
	}
}

func TestNormalizeSettingsProbeLimits(t *testing.T) {
	for in, want := range map[int]int{-5: 0, 0: 0, 10: 10, 99999: 3600} {
		s := store.DefaultSettings()
		s.ConfirmProbeSec = in
		if got := normalizeSettings(s).ConfirmProbeSec; got != want {
			t.Errorf("confirmProbeSec %d: got %d, want %d", in, got, want)
		}
	}
	for in, want := range map[int]int{0: pinger.DefaultConcurrency, 50: 50, 5000: 5000, 20000: maxConcurrency} {
		s := store.DefaultSettings()
		s.Concurrency = in
		if got := normalizeSettings(s).Concurrency; got != want {
			t.Errorf("concurrency %d: got %d, want %d", in, got, want)
		}
	}
}

// A settings change while a sweep runs must not be undone when the sweep ends: NextRun must
// use the new discovery interval, not the one the sweep read when it started.
func TestDiscoveryIntervalChangeDuringSweep(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	for _, c := range coord.store.GetCIDRs() {
		c.Enabled = false
		_ = coord.store.AddOrUpdateCIDR(c)
	}
	settings := coord.store.GetSettings()
	settings.DiscoveryIntervalMin = 60
	if err := coord.applySettings(settings); err != nil {
		t.Fatalf("applySettings: %v", err)
	}

	// Change the interval through the API after the sweep has read the settings
	sweepDoneHook = func() {
		req := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"discoveryIntervalMin":1440}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("PUT /api/settings: got %d: %s", rec.Code, rec.Body.String())
		}
	}
	defer func() { sweepDoneHook = nil }()

	if _, _, err := coord.RunDiscovery(""); err != nil {
		t.Fatalf("RunDiscovery: %v", err)
	}

	status := coord.GetDiscoveryStatus()
	if status.IntervalMin != 1440 {
		t.Fatalf("IntervalMin: got %d, want 1440", status.IntervalMin)
	}
	if status.LastRun == nil || status.NextRun == nil {
		t.Fatalf("LastRun and NextRun must be set: %+v", status)
	}
	if got := status.NextRun.Sub(*status.LastRun); got != 1440*time.Minute {
		t.Errorf("NextRun - LastRun: got %v, want %v", got, 1440*time.Minute)
	}
}

func TestEngineStateChangeStaleCallbackDoesNotKillNewAlert(t *testing.T) {
	_, coord, cleanup := setupTestServer(t)
	defer cleanup()

	ip := "192.0.2.50"
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: ip + "/32", Enabled: true})
	coord.RebuildTargetList()

	// Simulate outage #1 -> recovery -> immediate outage #2 (all handled atomically in BeforeStateChange)
	hDown := &pinger.HostState{IP: ip, CIDR: ip + "/32", Status: pinger.StatusDown, LastError: "timeout"}
	coord.handleBeforeStateChange(hDown, pinger.StatusUp, pinger.StatusDown)
	hUp := &pinger.HostState{IP: ip, CIDR: ip + "/32", Status: pinger.StatusUp}
	coord.handleBeforeStateChange(hUp, pinger.StatusDown, pinger.StatusUp)
	hDown2 := &pinger.HostState{IP: ip, CIDR: ip + "/32", Status: pinger.StatusDown, LastError: "timeout 2"}
	coord.handleBeforeStateChange(hDown2, pinger.StatusUp, pinger.StatusDown)
	coord.pinger.SetHostAlertState(ip, hDown2.AlertActive, hDown2.AlertID, false, "", "", nil, hDown2.AlertStartedAt)

	// Now the stale OnStateChange callback from the earlier recovery arrives late
	coord.handleEngineStateChange(hUp, pinger.StatusDown, pinger.StatusUp)

	// Outage #2's active alert MUST still exist!
	alt, ok := coord.alerts.GetAlertForIP(ip)
	if !ok || alt.ID != hDown2.AlertID {
		t.Fatalf("stale recovery callback killed new outage alert: got ok=%v alt=%+v want ID=%s", ok, alt, hDown2.AlertID)
	}
}

func TestOverlappingCIDRDeletePreservesCoveredHostsAndNormalizedDelete(t *testing.T) {
	_, coord, cleanup := setupTestServer(t)
	defer cleanup()

	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: "10.50.0.0/16", Enabled: true})
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: "10.50.1.0/24", Enabled: true})
	_ = coord.store.AddOrUpdateDiscoveredHost(store.DiscoveredHost{IP: "10.50.1.7", CIDR: "10.50.1.0/24"})
	coord.RebuildTargetList()

	// Deleting /24 must keep 10.50.1.7 because 10.50.0.0/16 still covers it
	if err := coord.DeleteCIDR("10.50.1.0/24"); err != nil {
		t.Fatal(err)
	}
	h, ok := coord.pinger.GetHost("10.50.1.7")
	if !ok || h.CIDR != "10.50.0.0/16" {
		t.Fatalf("expected 10.50.1.7 to stay monitored under 10.50.0.0/16, got ok=%v host=%+v", ok, h)
	}

	// Adding a /32 inside /16 and deleting it with bare IP ("10.50.1.8") must delete the /32
	// CIDR while keeping 10.50.1.8 monitored under 10.50.0.0/16
	_ = coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: "10.50.1.8/32", Enabled: true})
	coord.RebuildTargetList()
	if err := coord.DeleteCIDR("10.50.1.8"); err != nil {
		t.Fatal(err)
	}
	for _, c := range coord.store.GetCIDRs() {
		if c.CIDR == "10.50.1.8/32" {
			t.Fatal("expected bare IP delete to remove 10.50.1.8/32")
		}
	}
	if _, ok := coord.pinger.GetHost("10.50.1.8"); !ok {
		t.Fatal("expected 10.50.1.8 to remain monitored under covering /16")
	}
}

func TestHostsSortDeterministicTieBreakingAndLatencyOrder(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	coord.pinger.SetHosts(map[string]*pinger.HostState{
		"10.0.0.10": {IP: "10.0.0.10", Status: pinger.StatusUp, LatencyMs: 5.0, PacketLoss: 0},
		"10.0.0.2":  {IP: "10.0.0.2", Status: pinger.StatusUp, LatencyMs: 5.0, PacketLoss: 0},
		"10.0.0.1":  {IP: "10.0.0.1", Status: pinger.StatusDown, LatencyMs: 1.0, PacketLoss: 0}, // stale RTT while DOWN
		"10.0.0.3":  {IP: "10.0.0.3", Status: pinger.StatusUp, LatencyMs: 2.0, PacketLoss: 0},
	})

	for _, sortKey := range []string{"loss", "latency-asc", "latency-desc"} {
		var firstOrder []string
		for run := 0; run < 10; run++ {
			rec := serve(srv, http.MethodGet, "/api/hosts?page=1&limit=50&sort="+sortKey, "")
			if rec.Code != http.StatusOK {
				t.Fatalf("sort=%s: got %d", sortKey, rec.Code)
			}
			var resp struct {
				Hosts []pinger.HostState `json:"hosts"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			got := make([]string, len(resp.Hosts))
			for i, h := range resp.Hosts {
				got[i] = h.IP
			}
			if run == 0 {
				firstOrder = got
			} else if strings.Join(got, ",") != strings.Join(firstOrder, ",") {
				t.Fatalf("sort=%s not deterministic: run 0=%v, run %d=%v", sortKey, firstOrder, run, got)
			}
		}
		if sortKey == "latency-asc" {
			// UP hosts ordered by latency (2ms, then 5ms tie-broken by IP), DOWN host last
			want := "10.0.0.3,10.0.0.2,10.0.0.10,10.0.0.1"
			if strings.Join(firstOrder, ",") != want {
				t.Fatalf("latency-asc order = %v, want %s", firstOrder, want)
			}
		}
	}
}

func TestSnapshotInvalidationDoesNotBlockOnBuild(t *testing.T) {
	_, coord, cleanup := setupTestServer(t)
	defer cleanup()

	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = coord.cachedSnapshotJSON("slow", func() interface{} {
			close(started)
			<-release
			return map[string]string{"v": "old"}
		})
	}()

	<-started
	// invalidateSnapshots must return immediately even while build() is running
	invDone := make(chan struct{})
	go func() {
		coord.invalidateSnapshots()
		close(invDone)
	}()
	select {
	case <-invDone:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("invalidateSnapshots blocked while a snapshot build was running")
	}
	close(release)
	<-done

	// The stale build started before invalidation must NOT be cached
	body, err := coord.cachedSnapshotJSON("slow", func() interface{} {
		return map[string]string{"v": "fresh"}
	})
	if err != nil || !strings.Contains(string(body), `"fresh"`) {
		t.Fatalf("expected invalidated in-flight build not to populate cache, got %q err=%v", string(body), err)
	}
}

func TestNewCoordinatorNormalizesCorruptSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dinis.json")
	raw := `{"schemaVersion":2,"settings":{"intervalSec":0.001,"timeoutMs":999999,"concurrency":100000,"downProbeIntervalSec":-10,"confirmProbeSec":-5,"maxMetricHosts":10000}}`
	if err := os.WriteFile(path, []byte(raw), 0644); err != nil {
		t.Fatal(err)
	}
	st, err := store.NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	coord := NewCoordinator(st)
	coord.Start()
	defer coord.Stop()

	if workers := coord.pinger.Stats().Workers; workers > maxConcurrency {
		t.Fatalf("expected startup concurrency to be clamped to <= %d, got %d", maxConcurrency, workers)
	}
}
