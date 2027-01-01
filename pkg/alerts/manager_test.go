package alerts

import (
	"fmt"
	"testing"
	"time"
)

func TestAlertManagerLifecycle(t *testing.T) {
	mgr := NewManager(50)

	// 1. Trigger alert
	alt := mgr.Trigger("192.168.1.100", "DB Server", "192.168.1.0/24", "Request timeout")
	if alt.State != AlertStateFiring || alt.Acknowledged {
		t.Fatalf("expected FIRING unacknowledged alert, got: %+v", alt)
	}

	active := mgr.GetActiveAlerts()
	if len(active) != 1 {
		t.Fatalf("expected 1 active alert, got %d", len(active))
	}

	// 2. Acknowledge alert
	ackAlt, err := mgr.Acknowledge("192.168.1.100", "Alice", "Investigating power supply")
	if err != nil {
		t.Fatalf("failed to acknowledge: %v", err)
	}
	if !ackAlt.Acknowledged || ackAlt.State != AlertStateAcknowledged || ackAlt.AcknowledgedBy != "Alice" {
		t.Fatalf("unexpected ack state: %+v", ackAlt)
	}

	// 3. Resolve alert
	resolved, ok := mgr.Resolve("192.168.1.100", ResolveRecovered)
	if !ok || resolved.State != AlertStateResolved {
		t.Fatalf("failed to resolve alert")
	}

	active = mgr.GetActiveAlerts()
	if len(active) != 0 {
		t.Fatalf("expected 0 active alerts after resolution, got %d", len(active))
	}

	hist := mgr.GetAlertHistory(10)
	if len(hist) != 1 || hist[0].IP != "192.168.1.100" {
		t.Fatalf("expected 1 resolved history alert, got %+v", hist)
	}
}

func TestAcknowledgeAll(t *testing.T) {
	mgr := NewManager(50)
	mgr.Trigger("10.0.0.1", "Router 1", "10.0.0.0/24", "Unreachable")
	mgr.Trigger("10.0.0.2", "Router 2", "10.0.0.0/24", "Unreachable")

	acked := mgr.AcknowledgeAll("Bob", "Scheduled maintenance")
	if len(acked) != 2 {
		t.Fatalf("expected 2 acknowledged alerts, got %d", len(acked))
	}

	active := mgr.GetActiveAlerts()
	for _, a := range active {
		if !a.Acknowledged || a.AcknowledgedBy != "Bob" {
			t.Errorf("alert not acknowledged properly: %+v", a)
		}
	}
}

func TestResolveIf(t *testing.T) {
	mgr := NewManager(50)
	mgr.Trigger("10.0.0.1", "Host 1", "10.0.0.0/24", "Down")
	mgr.Trigger("10.0.0.2", "Host 2", "10.0.0.0/24", "Down")
	mgr.Trigger("10.0.0.3", "Host 3", "10.0.0.0/24", "Down")

	// Resolve hosts 1 and 3 based on predicate
	resolved := mgr.ResolveIf(func(a *Alert) bool {
		return a.IP == "10.0.0.1" || a.IP == "10.0.0.3"
	}, ResolveExcluded)

	if len(resolved) != 2 {
		t.Fatalf("expected 2 resolved alerts, got %d", len(resolved))
	}
	for _, a := range resolved {
		if a.ResolveReason != ResolveExcluded {
			t.Errorf("expected resolve reason %q, got %q", ResolveExcluded, a.ResolveReason)
		}
	}

	active := mgr.GetActiveAlerts()
	if len(active) != 1 || active[0].IP != "10.0.0.2" {
		t.Fatalf("expected remaining active alert for 10.0.0.2, got %+v", active)
	}

	hist := mgr.GetAlertHistory(10)
	if len(hist) != 2 {
		t.Fatalf("expected 2 resolved alerts in history, got %d", len(hist))
	}
}

func TestAlertHistoryRingBuffer(t *testing.T) {
	mgr := NewManager(3) // Max 3 items

	// Trigger and resolve 5 alerts
	mgr.Trigger("10.0.0.1", "H1", "10.0.0.0/24", "Down")
	mgr.Resolve("10.0.0.1", ResolveRecovered)

	mgr.Trigger("10.0.0.2", "H2", "10.0.0.0/24", "Down")
	mgr.Resolve("10.0.0.2", ResolveRecovered)

	mgr.Trigger("10.0.0.3", "H3", "10.0.0.0/24", "Down")
	mgr.Resolve("10.0.0.3", ResolveRecovered)

	// History should now contain 3 items: 10.0.0.3 (newest), 10.0.0.2, 10.0.0.1 (oldest)
	hist := mgr.GetAlertHistory(10)
	if len(hist) != 3 {
		t.Fatalf("expected 3 items in history, got %d", len(hist))
	}
	if hist[0].IP != "10.0.0.3" || hist[1].IP != "10.0.0.2" || hist[2].IP != "10.0.0.1" {
		t.Fatalf("unexpected history order: %v, %v, %v", hist[0].IP, hist[1].IP, hist[2].IP)
	}

	// Resolve 4th item -> should overwrite 10.0.0.1
	mgr.Trigger("10.0.0.4", "H4", "10.0.0.0/24", "Down")
	mgr.Resolve("10.0.0.4", ResolveRecovered)

	hist = mgr.GetAlertHistory(10)
	if len(hist) != 3 {
		t.Fatalf("expected 3 items in history after wrap, got %d", len(hist))
	}
	if hist[0].IP != "10.0.0.4" || hist[1].IP != "10.0.0.3" || hist[2].IP != "10.0.0.2" {
		t.Fatalf("unexpected history order after wrap: %v, %v, %v", hist[0].IP, hist[1].IP, hist[2].IP)
	}

	// Test limit smaller than count
	histLimit := mgr.GetAlertHistory(2)
	if len(histLimit) != 2 || histLimit[0].IP != "10.0.0.4" || histLimit[1].IP != "10.0.0.3" {
		t.Fatalf("unexpected limited history: %+v", histLimit)
	}
}

// The alerts come from a map. Without an order, each request gave a different list, and the
// alerts in the dashboard moved under the pointer of the user.
func TestActiveAlertsHaveAnOrder(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	mgr := NewManager(50)
	var st State
	for i := range 20 { // at the same time: in the order of the address
		st.Active = append(st.Active, Alert{ID: fmt.Sprint(i), IP: fmt.Sprintf("10.0.0.%d", 20-i), State: AlertStateFiring, StartedAt: start})
	}
	st.Active = append(st.Active,
		Alert{ID: "old", IP: "10.0.0.100", State: AlertStateFiring, StartedAt: start.Add(-time.Hour)},
		Alert{ID: "new", IP: "10.0.0.200", State: AlertStateAcknowledged, Acknowledged: true, StartedAt: start.Add(time.Hour)})
	mgr.ImportState(st)

	want := []string{"10.0.0.200"} // the newest alert first
	for i := range 20 {
		want = append(want, fmt.Sprintf("10.0.0.%d", i+1))
	}
	want = append(want, "10.0.0.100")
	for range 5 {
		active := mgr.GetActiveAlerts()
		if len(active) != len(want) {
			t.Fatalf("expected %d alerts, got %d", len(want), len(active))
		}
		for i, a := range active {
			if a.IP != want[i] {
				t.Fatalf("alert %d: expected %s, got %s", i, want[i], a.IP)
			}
		}
	}
}

func BenchmarkGetActiveAlertsCleanupBaseline(b *testing.B) {
	mgr := NewManager(1000)
	for i := 0; i < 500; i++ {
		ip := fmt.Sprintf("10.0.%d.%d", (i/256)%256, i%256)
		mgr.Trigger(ip, "host", "10.0.0.0/24", "err")
	}

	b.ResetTimer()
	b.ReportAllocs()

	for i := 0; i < b.N; i++ {
		alerts := mgr.GetActiveAlerts()
		for _, a := range alerts {
			_ = a.IP
		}
	}
}

func BenchmarkResolveIfCleanup(b *testing.B) {
	// No alert matches, so ResolveIf changes nothing and one manager serves all operations
	mgr := NewManager(1000)
	for j := 0; j < 500; j++ {
		ip := fmt.Sprintf("10.0.%d.%d", (j/256)%256, j%256)
		mgr.Trigger(ip, "host", "10.0.0.0/24", "err")
	}

	b.ReportAllocs()
	for b.Loop() {
		mgr.ResolveIf(func(a *Alert) bool {
			return false // none match, typical case where no alerts need cleanup
		}, ResolveRemoved)
	}
}

func TestAlertMetadataUpdateAndRetrigger(t *testing.T) {
	mgr := NewManager(50)

	// Initial trigger with empty alias and base CIDR
	alt1 := mgr.Trigger("10.0.0.5", "", "10.0.0.0/16", "Packet loss")
	if alt1.Alias != "" || alt1.CIDR != "10.0.0.0/16" {
		t.Fatalf("unexpected initial alert: %+v", alt1)
	}

	// 1. Re-trigger with updated alias and narrower CIDR
	alt2 := mgr.Trigger("10.0.0.5", "Web Server", "10.0.0.0/24", "Connection refused")
	if alt2.Alias != "Web Server" {
		t.Errorf("expected updated alias 'Web Server', got %q", alt2.Alias)
	}
	if alt2.CIDR != "10.0.0.0/24" {
		t.Errorf("expected updated CIDR '10.0.0.0/24', got %q", alt2.CIDR)
	}
	if alt2.LastError != "Connection refused" {
		t.Errorf("expected updated LastError, got %q", alt2.LastError)
	}

	// 2. Direct metadata update via UpdateAlertMetadata
	ok := mgr.UpdateAlertMetadata("10.0.0.5", "Production Web Server", "10.0.0.0/24")
	if !ok {
		t.Fatalf("expected UpdateAlertMetadata to return true")
	}

	active, exists := mgr.GetAlertForIP("10.0.0.5")
	if !exists {
		t.Fatalf("expected active alert for 10.0.0.5")
	}
	if active.Alias != "Production Web Server" {
		t.Errorf("expected alias 'Production Web Server', got %q", active.Alias)
	}

	// Update for non-existent IP returns false
	if mgr.UpdateAlertMetadata("192.168.99.99", "Ghost", "192.168.99.0/24") {
		t.Errorf("expected false for unknown IP")
	}
}

func TestExportImportState(t *testing.T) {
	m := NewManager(3)
	v0 := m.Version()

	m.Trigger("10.0.0.1", "core", "10.0.0.0/24", "timeout")
	if _, err := m.Acknowledge("10.0.0.1", "Alice", "on it"); err != nil {
		t.Fatal(err)
	}
	for _, ip := range []string{"10.0.0.2", "10.0.0.3", "10.0.0.4", "10.0.0.5"} {
		m.Trigger(ip, "", "", "timeout")
		m.Resolve(ip, ResolveRecovered)
	}
	if m.Version() == v0 {
		t.Fatalf("expected version to change after alert changes")
	}

	st := m.ExportState()
	if len(st.Active) != 1 || len(st.History) != 3 {
		t.Fatalf("expected 1 active and 3 history entries (max 3), got %d and %d", len(st.Active), len(st.History))
	}
	if st.History[0].IP != "10.0.0.3" || st.History[2].IP != "10.0.0.5" {
		t.Errorf("expected history oldest first (10.0.0.3 .. 10.0.0.5), got %s .. %s", st.History[0].IP, st.History[2].IP)
	}

	m2 := NewManager(2)
	m2.ImportState(st)
	a, ok := m2.GetAlertForIP("10.0.0.1")
	if !ok || !a.Acknowledged || a.AcknowledgedBy != "Alice" {
		t.Errorf("expected acknowledged alert to be imported, got %+v ok=%v", a, ok)
	}
	hist := m2.GetAlertHistory(0)
	if len(hist) != 2 || hist[0].IP != "10.0.0.5" || hist[1].IP != "10.0.0.4" {
		t.Errorf("expected the newest 2 history entries, newest first, got %+v", hist)
	}

	// An imported alert continues: triggering it again keeps ID, start and acknowledgement
	again := m2.Trigger("10.0.0.1", "", "", "timeout")
	if again.ID != a.ID || !again.Acknowledged {
		t.Errorf("expected re-trigger to continue the imported alert, got %+v", again)
	}
}

func TestHistoryLimitPerHost(t *testing.T) {
	mgr := NewManager(100)
	mgr.maxPerHost = 3

	mgr.Trigger("10.0.0.9", "Stable", "10.0.0.0/24", "Down")
	mgr.Resolve("10.0.0.9", ResolveRecovered)
	// A flapping host resolves many alerts
	for i := 0; i < 10; i++ {
		mgr.Trigger("10.0.0.1", "Flapping", "10.0.0.0/24", "Down")
		mgr.Resolve("10.0.0.1", ResolveRecovered)
	}

	hist := mgr.GetAlertHistory(0)
	perHost := map[string]int{}
	for _, a := range hist {
		perHost[a.IP]++
	}
	if perHost["10.0.0.1"] != 3 {
		t.Errorf("expected 3 history entries for the flapping host, got %d", perHost["10.0.0.1"])
	}
	if perHost["10.0.0.9"] != 1 {
		t.Errorf("expected the other host's incident to stay in history, got %d entries", perHost["10.0.0.9"])
	}
	if hist[0].IP != "10.0.0.1" || hist[len(hist)-1].IP != "10.0.0.9" {
		t.Errorf("expected newest first, got %s .. %s", hist[0].IP, hist[len(hist)-1].IP)
	}
}

func TestResolveReasonIsKept(t *testing.T) {
	mgr := NewManager(10)
	mgr.Trigger("10.0.0.1", "", "", "Down")
	a, ok := mgr.Resolve("10.0.0.1", ResolveRemoved)
	if !ok || a.ResolveReason != ResolveRemoved {
		t.Fatalf("expected resolve reason %q, got %+v", ResolveRemoved, a)
	}
	st := mgr.ExportState()
	m2 := NewManager(10)
	m2.ImportState(st)
	if h := m2.GetAlertHistory(1); len(h) != 1 || h[0].ResolveReason != ResolveRemoved {
		t.Fatalf("expected the reason to survive export/import, got %+v", h)
	}
}

func TestAlertUniqueIDsWithinSameSecond(t *testing.T) {
	mgr := NewManager(10)
	a1 := mgr.Trigger("10.0.0.1", "H1", "10.0.0.0/24", "timeout")
	mgr.Resolve("10.0.0.1", ResolveRecovered)
	a2 := mgr.Trigger("10.0.0.1", "H1", "10.0.0.0/24", "timeout")
	if a1.ID == a2.ID {
		t.Fatalf("expected unique IDs for rapid flap within same second, both got %q", a1.ID)
	}
}

func TestUpdateAlertMetadataCanClearAlias(t *testing.T) {
	mgr := NewManager(10)
	mgr.Trigger("10.0.0.1", "OldAlias", "10.0.0.0/24", "timeout")
	if !mgr.UpdateAlertMetadata("10.0.0.1", "", "10.0.0.0/24") {
		t.Fatal("expected UpdateAlertMetadata to return true")
	}
	a, ok := mgr.GetAlertForIP("10.0.0.1")
	if !ok || a.Alias != "" {
		t.Fatalf("expected empty alias after clearing metadata, got %+v", a)
	}
}

func TestGetAlertForIPComputesNonNegativeDuration(t *testing.T) {
	mgr := NewManager(10)
	future := time.Now().Add(time.Hour)
	past := time.Now().Add(-5 * time.Second)
	mgr.ImportState(State{
		Active: []Alert{
			{ID: "a1", IP: "10.0.0.1", State: AlertStateFiring, StartedAt: past},
			{ID: "a2", IP: "10.0.0.2", State: AlertStateFiring, StartedAt: future},
		},
	})
	a1, ok := mgr.GetAlertForIP("10.0.0.1")
	if !ok || a1.DurationSec < 4 {
		t.Fatalf("expected live duration >= 4s from GetAlertForIP, got %+v", a1)
	}
	a2, ok := mgr.GetAlertForIP("10.0.0.2")
	if !ok || a2.DurationSec != 0 {
		t.Fatalf("expected negative duration clamped to 0, got %+v", a2)
	}
}
