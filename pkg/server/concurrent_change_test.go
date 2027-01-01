package server

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"dinis/pkg/store"
)

// rounds is the number of rounds of the tests that start two changes at the same time. They
// find a fault only in some of the rounds. TestEachChangeUsesTheNewestData and
// TestEachChangeWaitsForTheOneThatRuns find it in each run, except on a computer that needs
// more than 150 ms for a request and its save. A slow computer does not make them fail.
const rounds = 50

// setupWithoutTargets is setupTestServer without the default targets.
func setupWithoutTargets(t *testing.T) (*Server, *Coordinator) {
	t.Helper()
	srv, coord, cleanup := setupTestServer(t)
	t.Cleanup(cleanup)
	if err := coord.store.ReplaceConfig(store.ConfigReplacement{
		Settings: coord.store.GetSettings(), RemoveHosts: []string{"127.0.0.1", "1.1.1.1", "8.8.8.8"},
	}); err != nil {
		t.Fatal(err)
	}
	coord.RebuildTargetList()
	if h := coord.store.GetDiscoveredHosts(); len(h) != 0 {
		t.Fatalf("expected no hosts at the start of the test, got %v", h)
	}
	return srv, coord
}

// atTheSameTime starts the functions together and waits for all of them.
func atTheSameTime(fns ...func()) {
	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, fn := range fns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			fn()
		}()
	}
	close(start)
	wg.Wait()
}

func hasCIDR(c *Coordinator, cidr string) bool {
	for _, cfg := range c.store.GetCIDRs() {
		if cfg.CIDR == cidr {
			return true
		}
	}
	return false
}

// A CIDR that an operator deletes stays deleted, also when a different operator edits it at
// the same time.
func TestEditDoesNotBringADeletedCIDRBack(t *testing.T) {
	srv, coord := setupWithoutTargets(t)
	const cidr = "192.0.2.0/24"
	back := 0
	for range rounds {
		if err := coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: cidr}); err != nil {
			t.Fatal(err)
		}
		atTheSameTime(
			func() { serve(srv, http.MethodPut, "/api/cidrs", `{"cidr":"`+cidr+`","description":"edited"}`) },
			func() { serve(srv, http.MethodDelete, "/api/cidrs?cidr="+cidr, "") },
		)
		if hasCIDR(coord, cidr) {
			back++
		}
	}
	if back > 0 {
		t.Errorf("the deleted CIDR was there again in %d of %d rounds", back, rounds)
	}
}

// Two edits of different fields of a CIDR at the same time both have an effect.
func TestTwoEditsOfACIDRBothStay(t *testing.T) {
	srv, coord := setupWithoutTargets(t)
	const cidr = "192.0.2.0/24"
	lost := 0
	for range rounds {
		if err := coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: cidr}); err != nil {
			t.Fatal(err)
		}
		atTheSameTime(
			func() { serve(srv, http.MethodPut, "/api/cidrs", `{"cidr":"`+cidr+`","description":"edited"}`) },
			func() { serve(srv, http.MethodPut, "/api/cidrs", `{"cidr":"`+cidr+`","intervalSec":30}`) },
		)
		if got := coord.store.GetCIDRs(); len(got) != 1 || got[0].Description != "edited" || got[0].IntervalSec != 30 {
			lost++
		}
	}
	if lost > 0 {
		t.Errorf("one of the two edits had no effect in %d of %d rounds", lost, rounds)
	}
}

// The same for the settings.
func TestTwoEditsOfTheSettingsBothStay(t *testing.T) {
	srv, coord := setupWithoutTargets(t)
	lost := 0
	for i := range rounds {
		fails, timeout := 2+i%5, 500+i
		atTheSameTime(
			func() { serve(srv, http.MethodPut, "/api/settings", fmt.Sprintf(`{"failThreshold":%d}`, fails)) },
			func() { serve(srv, http.MethodPut, "/api/settings", fmt.Sprintf(`{"timeoutMs":%d}`, timeout)) },
		)
		if got := coord.store.GetSettings(); got.FailThreshold != fails || got.TimeoutMs != timeout {
			lost++
		}
	}
	if lost > 0 {
		t.Errorf("one of the two edits had no effect in %d of %d rounds", lost, rounds)
	}
}

// A rebuild of the target list makes the static host of a single-IP CIDR. It must not make
// the host for a CIDR that an operator deletes at the same time: DINIS would monitor it
// until somebody removes it by hand.
func TestRebuildMakesNoHostForADeletedCIDR(t *testing.T) {
	srv, coord := setupWithoutTargets(t)
	left := 0
	for i := range rounds {
		ip := fmt.Sprintf("192.0.2.%d", i+1)
		if err := coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: ip + "/32", Enabled: true}); err != nil {
			t.Fatal(err)
		}
		atTheSameTime(
			coord.RebuildTargetList,
			func() { serve(srv, http.MethodDelete, "/api/cidrs?cidr="+ip+"/32", "") },
		)
		if _, ok := coord.store.GetDiscoveredHost(ip); ok {
			left++
		}
	}
	if left > 0 {
		t.Errorf("the host of the deleted CIDR was still there in %d of %d rounds", left, rounds)
	}
}

// A sweep takes some seconds or minutes. A single-IP CIDR that an operator deletes in this
// time does not come back as a static host when the sweep saves its result.
func TestSweepDoesNotBringADeletedHostBack(t *testing.T) {
	srv, coord := setupWithoutTargets(t)
	const ip = "127.0.0.5"
	if err := coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: ip + "/32", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	coord.RebuildTargetList()

	sweepProbedHook = func() {
		rec := serve(srv, http.MethodDelete, "/api/cidrs?cidr="+ip+"/32", "")
		if rec.Code != http.StatusOK {
			t.Errorf("DELETE: %d %s", rec.Code, rec.Body.String())
		}
	}
	defer func() { sweepProbedHook = nil }()
	online, _, err := coord.RunDiscovery("")
	if err != nil {
		t.Fatal(err)
	}
	if online != 1 {
		t.Fatalf("the test needs a host that answers the sweep, got %d", online)
	}
	if h, ok := coord.store.GetDiscoveredHost(ip); ok {
		t.Errorf("the sweep made the host of the deleted CIDR again: %+v", h)
	}
	if _, ok := coord.pinger.GetHost(ip); ok {
		t.Error("DINIS monitors the host of the deleted CIDR again")
	}
}

// A static host that an operator removes during a sweep can come back, because it answers,
// but not as a static host. A static host that stays is still static.
func TestSweepDoesNotMakeARemovedHostStatic(t *testing.T) {
	srv, coord := setupWithoutTargets(t)
	const removed, stays = "127.0.0.5", "127.0.0.6"
	if err := coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: "127.0.0.4/30", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	for _, ip := range []string{removed, stays} {
		if rec := serve(srv, http.MethodPost, "/api/hosts/"+ip+"/promote", ""); rec.Code != http.StatusOK {
			t.Fatalf("promote: %d %s", rec.Code, rec.Body.String())
		}
	}
	before, _ := coord.store.GetDiscoveredHost(stays)

	sweepProbedHook = func() {
		if rec := serve(srv, http.MethodDelete, "/api/hosts/"+removed+"/enrollment", ""); rec.Code != http.StatusOK {
			t.Errorf("remove: %d %s", rec.Code, rec.Body.String())
		}
	}
	defer func() { sweepProbedHook = nil }()
	if online, _, err := coord.RunDiscovery(""); err != nil || online != 2 {
		t.Fatalf("the test needs 2 hosts that answer the sweep, got %d (error: %v)", online, err)
	}
	if h, ok := coord.store.GetDiscoveredHost(removed); !ok || h.IsStatic {
		t.Errorf("expected the removed host to be there and not static, got %v %+v", ok, h)
	}
	if h, ok := coord.store.GetDiscoveredHost(stays); !ok || !h.IsStatic || !h.DiscoveredAt.Equal(before.DiscoveredAt) {
		t.Errorf("expected the other host to stay static, discovered at %v, got %v %+v", before.DiscoveredAt, ok, h)
	}
}

// The CIDRs can change during a sweep. The sweep saves its hosts with the CIDRs that DINIS
// has at the end, and it does not give a host a CIDR that an operator deleted.
func TestSweepUsesTheCIDRsAtItsEnd(t *testing.T) {
	const swept, larger, static, other = "127.0.0.4/30", "127.0.0.0/24", "127.0.0.5", "127.0.0.6"
	for _, tt := range []struct {
		name   string
		during func(t *testing.T, srv *Server, c *Coordinator)
		want   map[string]string // the CIDR of each host after the sweep
	}{
		{"no change", func(*testing.T, *Server, *Coordinator) {}, map[string]string{static: swept, other: swept}},
		{"the CIDR is deleted and a host is made static", func(t *testing.T, srv *Server, c *Coordinator) {
			if err := c.DeleteCIDR(swept); err != nil {
				t.Error(err)
			}
			if rec := serve(srv, http.MethodPost, "/api/hosts/"+static+"/promote", ""); rec.Code != http.StatusOK {
				t.Errorf("promote: %d %s", rec.Code, rec.Body.String())
			}
		}, map[string]string{static: static + "/32"}},
		{"a different CIDR has the hosts", func(t *testing.T, _ *Server, c *Coordinator) {
			if err := errors.Join(c.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: larger, Enabled: true}), c.DeleteCIDR(swept)); err != nil {
				t.Error(err)
			}
		}, map[string]string{static: larger, other: larger}},
		{"the CIDR is disabled", func(t *testing.T, _ *Server, c *Coordinator) {
			if err := c.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: swept, Enabled: false}); err != nil {
				t.Error(err)
			}
		}, map[string]string{static: swept, other: swept}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv, coord := setupWithoutTargets(t)
			if err := coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: swept, Enabled: true}); err != nil {
				t.Fatal(err)
			}
			sweepProbedHook = func() { tt.during(t, srv, coord) }
			defer func() { sweepProbedHook = nil }()
			online, _, err := coord.RunDiscovery("")
			if err != nil || online != 2 {
				t.Fatalf("the test needs 2 hosts that answer the sweep, got %d (error: %v)", online, err)
			}
			got := map[string]string{}
			for ip, h := range coord.store.GetDiscoveredHosts() {
				got[ip] = h.CIDR
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("expected the hosts %v, got %v", tt.want, got)
			}
		})
	}
}

// A sweep gives each host the longest CIDR that contains it, for each form of a CIDR that
// DINIS can monitor. The API saves a CIDR without spaces and with a prefix length, but
// somebody can write the other forms in the data file.
func TestSweepFindsTheLongestCIDR(t *testing.T) {
	for _, tt := range []struct {
		name   string
		cidrs  []string
		only   string // the CIDR of the sweep, or "" for all
		online int
		want   map[string]string
	}{
		{"spaces", []string{" 127.0.0.4/30 "}, "", 2, map[string]string{"127.0.0.5": " 127.0.0.4/30 ", "127.0.0.6": " 127.0.0.4/30 "}},
		{"no prefix length", []string{"127.0.0.5"}, "", 1, map[string]string{"127.0.0.5": "127.0.0.5"}},
		{"IPv6 form", []string{"127.0.0.4/30", "::ffff:127.0.0.5/128"}, "", 2,
			map[string]string{"127.0.0.5": "::ffff:127.0.0.5/128", "127.0.0.6": "127.0.0.4/30"}},
		{"the larger CIDR is first", []string{"127.0.0.0/30", "127.0.0.2/32"}, "", 2,
			map[string]string{"127.0.0.1": "127.0.0.0/30", "127.0.0.2": "127.0.0.2/32"}},
		{"the larger CIDR is last", []string{"127.0.0.2/32", "127.0.0.0/30"}, "", 2,
			map[string]string{"127.0.0.1": "127.0.0.0/30", "127.0.0.2": "127.0.0.2/32"}},
		{"a sweep of only the larger CIDR", []string{"127.0.0.2/32", "127.0.0.0/30"}, "127.0.0.0/30", 2,
			map[string]string{"127.0.0.1": "127.0.0.0/30", "127.0.0.2": "127.0.0.2/32"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, coord := setupWithoutTargets(t)
			for _, cidr := range tt.cidrs {
				if err := coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: cidr, Enabled: true}); err != nil {
					t.Fatal(err)
				}
			}
			// The number of probes that got a reply: each address counts one time
			online, _, err := coord.RunDiscovery(tt.only)
			if err != nil || online != tt.online {
				t.Fatalf("expected %d replies, got %d (error: %v)", tt.online, online, err)
			}
			got := map[string]string{}
			for ip, h := range coord.store.GetDiscoveredHosts() {
				got[ip] = h.CIDR
				if _, ok := coord.pinger.GetHost(ip); !ok {
					t.Errorf("DINIS does not monitor %s", ip)
				}
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("expected the hosts %q, got %q", tt.want, got)
			}
		})
	}
}

// A sweep waits for the change that runs before it saves its hosts.
func TestSweepWaitsForTheChangeThatRuns(t *testing.T) {
	_, coord := setupWithoutTargets(t)
	if err := coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: "127.0.0.0/30", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	probed := make(chan struct{})
	sweepProbedHook = func() { close(probed) }
	defer func() { sweepProbedHook = nil }()

	coord.rebuildMu.Lock()
	done := make(chan int, 1)
	go func() {
		online, _, _ := coord.RunDiscovery("")
		done <- online
	}()
	<-probed
	time.Sleep(150 * time.Millisecond)
	during := len(coord.store.GetDiscoveredHosts())
	coord.rebuildMu.Unlock()
	if online := <-done; online != 2 {
		t.Fatalf("the test needs 2 hosts that answer the sweep, got %d", online)
	}
	if during != 0 {
		t.Errorf("the sweep saved %d hosts during a different change", during)
	}
	if got := len(coord.store.GetDiscoveredHosts()); got != 2 {
		t.Errorf("expected 2 hosts after the sweep, got %d", got)
	}
}

// An import that removes a single-IP CIDR keeps its host if a different CIDR of the file
// has it, as the deletion of the CIDR does.
func TestConfigImportKeepsAHostThatADifferentCIDRHas(t *testing.T) {
	for _, tt := range []struct {
		name, cidrs string
		want        bool
	}{
		{"a larger CIDR has the host", `[{"cidr":"192.0.2.0/24","enabled":true}]`, true},
		{"a disabled CIDR has the host", `[{"cidr":"192.0.2.0/24","enabled":false}]`, true},
		{"no CIDR has the host", `[{"cidr":"198.51.100.0/24","enabled":true}]`, false},
		{"no CIDR", `[]`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv, coord := setupWithoutTargets(t)
			const ip = "192.0.2.7"
			if err := coord.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: ip + "/32", Enabled: true}); err != nil {
				t.Fatal(err)
			}
			settings := coord.store.GetSettings()
			settings.AutoDiscovery = false
			if err := coord.store.UpdateSettings(settings); err != nil {
				t.Fatal(err)
			}
			coord.RebuildTargetList()

			version := fmt.Sprint(configFileVersion)
			rec := serve(srv, http.MethodPut, "/api/config", `{"version":`+version+`,"cidrs":`+tt.cidrs+`,"exclusions":[]}`)
			if rec.Code != http.StatusOK {
				t.Fatalf("import: %d %s", rec.Code, rec.Body.String())
			}
			if _, ok := coord.store.GetDiscoveredHost(ip); ok != tt.want {
				t.Errorf("the host is there: %v, expected %v", ok, tt.want)
			}
		})
	}
}

// Each request that changes the configuration or the targets waits for the change or the
// rebuild that runs, before it changes the store.
func TestEachChangeWaitsForTheOneThatRuns(t *testing.T) {
	type state struct {
		cidrs      []store.CIDRConfig
		exclusions []store.ExclusionConfig
		hosts      map[string]store.DiscoveredHost
		settings   store.AppSettings
		meta       map[string]store.HostMeta
	}
	for _, tt := range []struct{ name, method, url, body string }{
		{"add a CIDR", http.MethodPost, "/api/cidrs", `{"cidr":"198.51.100.0/24","enabled":false}`},
		{"edit a CIDR", http.MethodPut, "/api/cidrs", `{"cidr":"192.0.2.0/24","description":"edited"}`},
		{"delete a CIDR", http.MethodDelete, "/api/cidrs?cidr=192.0.2.0/24", ""},
		{"add a rule", http.MethodPost, "/api/exclusions", `{"rule":"192.0.2.9"}`},
		{"delete a rule", http.MethodDelete, "/api/exclusions?rule=192.0.2.8", ""},
		{"make a host static", http.MethodPost, "/api/hosts/192.0.2.7/promote", ""},
		{"remove a host", http.MethodDelete, "/api/hosts/192.0.2.7/enrollment", ""},
		{"settings", http.MethodPut, "/api/settings", `{"failThreshold":7}`},
		{"edit the alias of a host", http.MethodPut, "/api/hosts/192.0.2.7/meta", `{"alias":"printer"}`},
		{"import hosts", http.MethodPost, "/api/hosts/import", "ip,alias\n192.0.2.7,printer\n"},
		{"import", http.MethodPut, "/api/config", fmt.Sprintf(`{"version":%d,"cidrs":[],"exclusions":[]}`, configFileVersion)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv, coord := setupWithoutTargets(t)
			settings := coord.store.GetSettings()
			settings.AutoDiscovery = false
			if err := coord.store.ReplaceConfig(store.ConfigReplacement{
				CIDRs:      []store.CIDRConfig{{CIDR: "192.0.2.0/24", Enabled: true}},
				Exclusions: []store.ExclusionConfig{{Rule: "192.0.2.8", Enabled: true}},
				Settings:   settings,
			}); err != nil {
				t.Fatal(err)
			}
			if err := coord.store.AddOrUpdateDiscoveredHost(store.DiscoveredHost{IP: "192.0.2.7", CIDR: "192.0.2.0/24"}); err != nil {
				t.Fatal(err)
			}
			read := func() state {
				return state{coord.store.GetCIDRs(), coord.store.GetExclusions(), coord.store.GetDiscoveredHosts(), coord.store.GetSettings(), coord.store.GetAllHostMeta()}
			}
			before := read()
			coord.RebuildTargetList() // DINIS monitors the host

			coord.rebuildMu.Lock()
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() { done <- serve(srv, tt.method, tt.url, tt.body) }()
			time.Sleep(150 * time.Millisecond)
			during := read()
			coord.rebuildMu.Unlock()

			if rec := <-done; rec.Code != http.StatusOK {
				t.Fatalf("%d %s", rec.Code, rec.Body.String())
			}
			if !reflect.DeepEqual(before, during) {
				t.Errorf("the request did not wait: before %+v, then %+v", before, during)
			}
			if reflect.DeepEqual(before, read()) {
				t.Error("the request changed nothing")
			}
		})
	}
}

// A client that sends the body of its request slowly does not stop the changes of others,
// and its edit of the settings does not take them back.
func TestSlowEditOfTheSettingsKeepsTheOtherChange(t *testing.T) {
	srv, coord := setupWithoutTargets(t)
	body, send := io.Pipe()
	slow := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/settings", body))
		slow <- rec
	}()
	// This write returns when the handler reads the body
	if _, err := io.Copy(send, strings.NewReader(`{"failThreshold":`)); err != nil {
		t.Fatal(err)
	}

	other := make(chan *httptest.ResponseRecorder, 1)
	go func() { other <- serve(srv, http.MethodPut, "/api/settings", `{"timeoutMs":1234}`) }()
	select {
	case rec := <-other:
		if rec.Code != http.StatusOK {
			t.Errorf("the other change: %d %s", rec.Code, rec.Body.String())
		}
	case <-time.After(5 * time.Second):
		t.Error("the slow client stops the other change")
	}

	if _, err := io.Copy(send, strings.NewReader(`7}`)); err != nil {
		t.Error(err)
	}
	_ = send.Close()
	if rec := <-slow; rec.Code != http.StatusOK {
		t.Errorf("the slow change: %d %s", rec.Code, rec.Body.String())
	}
	if got := coord.store.GetSettings(); got.FailThreshold != 7 || got.TimeoutMs != 1234 {
		t.Errorf("expected the two changes, got failThreshold %d and timeoutMs %d", got.FailThreshold, got.TimeoutMs)
	}
}

// A request that waits for a different change uses the data after this change, and not data
// that it read before.
func TestEachChangeUsesTheNewestData(t *testing.T) {
	const ip, single, larger = "192.0.2.7", "192.0.2.7/32", "192.0.2.0/24"
	add := func(c *Coordinator, cidr string) error {
		return c.store.AddOrUpdateCIDR(store.CIDRConfig{CIDR: cidr, Enabled: true})
	}
	addHost := func(c *Coordinator) error {
		return c.store.AddOrUpdateDiscoveredHost(store.DiscoveredHost{IP: ip, CIDR: single, IsStatic: true})
	}
	hasHost := func(c *Coordinator) bool {
		_, ok := c.store.GetDiscoveredHost(ip)
		return ok
	}
	for _, tt := range []struct {
		name              string
		before, during    func(c *Coordinator) error
		method, url, body string
		status            int
		good              func(c *Coordinator) bool
	}{
		{"edit of a CIDR that is deleted",
			func(c *Coordinator) error { return add(c, larger) },
			func(c *Coordinator) error { return c.store.DeleteCIDR(larger) },
			http.MethodPut, "/api/cidrs", `{"cidr":"` + larger + `","description":"edited"}`, http.StatusNotFound,
			func(c *Coordinator) bool { return !hasCIDR(c, larger) }},
		{"deletion of a CIDR whose host gets a different CIDR",
			func(c *Coordinator) error { return errors.Join(add(c, single), addHost(c)) },
			func(c *Coordinator) error { return add(c, larger) },
			http.MethodDelete, "/api/cidrs?cidr=" + single, "", http.StatusOK,
			func(c *Coordinator) bool { return !hasCIDR(c, single) && hasHost(c) }},
		{"removal of a host that gets its own CIDR",
			addHost,
			func(c *Coordinator) error { return add(c, single) },
			http.MethodDelete, "/api/hosts/" + ip + "/enrollment", "", http.StatusConflict,
			hasHost},
		{"static host that gets a CIDR",
			func(*Coordinator) error { return nil },
			func(c *Coordinator) error { return add(c, larger) },
			http.MethodPost, "/api/hosts/" + ip + "/promote", "", http.StatusOK,
			func(c *Coordinator) bool { h, ok := c.store.GetDiscoveredHost(ip); return ok && h.CIDR == larger }},
		{"settings",
			func(*Coordinator) error { return nil },
			func(c *Coordinator) error {
				s := c.store.GetSettings()
				s.TimeoutMs = 1234
				return c.store.UpdateSettings(s)
			},
			http.MethodPut, "/api/settings", `{"failThreshold":7}`, http.StatusOK,
			func(c *Coordinator) bool {
				s := c.store.GetSettings()
				return s.TimeoutMs == 1234 && s.FailThreshold == 7
			}},
		{"import of hosts without the column notes",
			func(c *Coordinator) error {
				err := errors.Join(add(c, single), c.store.SetHostMeta(store.HostMeta{IP: ip, Notes: "old"}))
				c.RebuildTargetList()
				return err
			},
			func(c *Coordinator) error { return c.store.SetHostMeta(store.HostMeta{IP: ip, Notes: "new"}) },
			http.MethodPost, "/api/hosts/import", "ip,alias\n" + ip + ",printer\n", http.StatusOK,
			func(c *Coordinator) bool {
				m, _ := c.store.GetHostMeta(ip)
				return m.Alias == "printer" && m.Notes == "new"
			}},
		{"import that removes a new CIDR",
			func(*Coordinator) error { return nil },
			func(c *Coordinator) error { return errors.Join(add(c, single), addHost(c)) },
			http.MethodPut, "/api/config", fmt.Sprintf(`{"version":%d,"cidrs":[],"exclusions":[]}`, configFileVersion), http.StatusOK,
			func(c *Coordinator) bool { return !hasCIDR(c, single) && !hasHost(c) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv, coord := setupWithoutTargets(t)
			if err := tt.before(coord); err != nil {
				t.Fatal(err)
			}
			coord.rebuildMu.Lock()
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() { done <- serve(srv, tt.method, tt.url, tt.body) }()
			time.Sleep(150 * time.Millisecond) // the request comes to the lock
			err := tt.during(coord)
			coord.rebuildMu.Unlock()
			rec := <-done
			if err != nil {
				t.Fatal(err)
			}
			if rec.Code != tt.status {
				t.Errorf("expected the status %d, got %d: %s", tt.status, rec.Code, rec.Body.String())
			}
			if !tt.good(coord) {
				t.Errorf("the request used old data: CIDRs %+v, hosts %+v, metadata %+v", coord.store.GetCIDRs(), coord.store.GetDiscoveredHosts(), coord.store.GetAllHostMeta())
			}
		})
	}
}
