package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// sameOriginHost compares the host and the port of an origin with the host of the request.
// The origin must have the form that a browser sends for a web page.
func TestSameOriginHostForms(t *testing.T) {
	for _, tc := range []struct {
		origin, host string
		want         bool
	}{
		{"http://dinis.lan", "dinis.lan", true},
		{"http://dinis.lan", "DINIS.LAN", true},
		{"HTTP://dinis.lan", "dinis.lan:80", true},
		{"https://dinis.lan:443", "dinis.lan", true},
		{"http://dinis.lan:8080", "dinis.lan:8080", true},
		{"http://[2001:db8::a]:8080", "[2001:DB8::A]:8080", true},
		{"http://[2001:db8::a]", "[2001:db8::a]:80", true},
		// An IPv6 host without brackets has no port
		{"http://[2001:db8::a]", "2001:db8::a", true},
		{"http://[2001:db8::a]:8080", "2001:db8::a", false},
		{"http://[2001:db8::a]:8080", "[2001:db8::a]", false},
		{"http://[2001:db8::a]", "[2001:db8::a]:8080", false},
		// Brackets that are not a pair are a part of the name
		{"http://dinis.lan", "[dinis.lan", false},
		{"http://dinis.lan", "dinis.lan]", false},
		// Ports are compared as text. A name with a dot at the end is another name.
		{"http://dinis.lan:080", "dinis.lan:80", false},
		{"http://dinis.lan.", "dinis.lan", false},
		{"https://dinis.lan", "dinis.lan:80", false},
		{"http://dinis.lan", "", false},
		// Not the form of an origin of a web page
		{"", "dinis.lan", false},
		{"null", "null", false},
		{"dinis.lan", "dinis.lan", false},
		{"ftp://dinis.lan", "dinis.lan", false},
		{"ftp://DINIS.lan", "dinis.lan", false},
		{"http://user@dinis.lan", "dinis.lan", false},
		{"http://dinis.lan/", "dinis.lan", false},
		{"http://dinis.lan/page", "dinis.lan", false},
		{"http://dinis.lan?x=1", "dinis.lan", false},
		{"http://dinis.lan#x", "dinis.lan", false},
		{"http://dinis.lan?", "dinis.lan", false},
		{"http://dinis.lan#", "dinis.lan", false},
		{"http://dinis.lan:80?", "dinis.lan", false},
		// url.Parse decodes a percent escape in the host. The Origin of a browser has no
		// percent escape (it has the ASCII form of the host), so such an Origin is refused.
		{"http://d%C3%A9.lan", "dé.lan", false},
		{"http://[fe80::1%25eth0]", "[fe80::1%eth0]", false},
	} {
		if got := sameOriginHost(tc.origin, tc.host); got != tc.want {
			t.Errorf("sameOriginHost(%q, %q) = %v, expected %v", tc.origin, tc.host, got, tc.want)
		}
	}
}

// A browser sends no Sec-Fetch-Site header to a plain HTTP address. DINIS then compares the
// Origin header with the host of the request. The same host can have a different form: a
// host name has no case, and the default port of the scheme can be there or not. Before,
// DINIS compared the two texts. It refused the dashboard behind a proxy that sends the host
// in another form.
func TestSameHostInAnotherFormIsAccepted(t *testing.T) {
	cases := []struct {
		name, host, origin string
	}{
		{"the host name has another case", "Dinis.LAN:8080", "http://dinis.lan:8080"},
		{"the host has the default port of HTTP", "dinis.lan:80", "http://dinis.lan"},
		{"the Origin has the default port of HTTP", "dinis.lan", "http://dinis.lan:80"},
		{"the host has the default port of HTTPS", "dinis.lan:443", "https://dinis.lan"},
		{"the host has an empty port", "dinis.lan:", "http://dinis.lan"},
		{"IPv6 address with another case and the default port", "[2001:db8::a]", "http://[2001:DB8::A]:80"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, coord, cleanup := setupTestServer(t)
			defer cleanup()

			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, browserRequest(http.MethodPost, "/api/exclusions", tc.host, exclusionBody,
				map[string]string{"Origin": tc.origin}))
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
			}
			if n := len(coord.store.GetExclusions()); n != 1 {
				t.Errorf("expected 1 exclusion rule, got %d", n)
			}
		})
	}
}

// The same applies to the host that a trusted proxy sends in X-Forwarded-Host.
func TestForwardedHostInAnotherFormIsAccepted(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	if err := srv.SetTrustedProxies([]string{"172.30.0.5"}); err != nil {
		t.Fatal(err)
	}

	req := browserRequest(http.MethodPost, "/api/exclusions", "dinis:8080", exclusionBody,
		map[string]string{"Origin": "http://dinis.lan", "X-Forwarded-Host": "Dinis.lan:80"})
	req.RemoteAddr = "172.30.0.5:40000"
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
}

// Another port is another origin. The default port of the other scheme is another port.
func TestOtherPortOrHostIsStillCrossSite(t *testing.T) {
	cases := []struct {
		name, host, origin string
	}{
		{"HTTP origin, the host has the port of HTTPS", "dinis.lan:443", "http://dinis.lan"},
		{"HTTPS origin, the host has the port of HTTP", "dinis.lan:80", "https://dinis.lan"},
		{"the host has another port", "dinis.lan:8080", "http://dinis.lan"},
		{"the Origin has another port", "dinis.lan", "http://dinis.lan:8080"},
		{"another host that starts with the same name", "dinis.lan.evil.example", "http://dinis.lan"},
		{"another host, the same port", "dinis.lan:80", "http://evil.example"},
		{"a scheme without a default port", "dinis.lan:80", "ftp://dinis.lan"},
		{"a scheme that is not http or https, the host name has another case", "dinis.lan", "ftp://DINIS.lan"},
		{"an Origin with a user name, the host name has another case", "dinis.lan", "http://user@Dinis.lan"},
		{"an Origin without a host", "dinis.lan", "http://"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, coord, cleanup := setupTestServer(t)
			defer cleanup()

			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, browserRequest(http.MethodPost, "/api/exclusions", tc.host, exclusionBody,
				map[string]string{"Origin": tc.origin}))
			if rec.Code != http.StatusForbidden {
				t.Errorf("expected 403, got %d: %s", rec.Code, rec.Body.String())
			}
			if n := len(coord.store.GetExclusions()); n != 0 {
				t.Errorf("the refused request changed the data: %d exclusion rules", n)
			}
		})
	}
}

// If the browser says that the request comes from another origin, DINIS does not compare
// the hosts.
func TestSecFetchSiteDecidesBeforeTheFormOfTheHost(t *testing.T) {
	for _, site := range []string{"cross-site", "same-site"} {
		srv, coord, cleanup := setupTestServer(t)

		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, browserRequest(http.MethodPost, "/api/exclusions", "Dinis.lan:80", exclusionBody,
			map[string]string{"Origin": "http://dinis.lan", "Sec-Fetch-Site": site}))
		if rec.Code != http.StatusForbidden {
			t.Errorf("Sec-Fetch-Site %s: expected 403, got %d: %s", site, rec.Code, rec.Body.String())
		}
		if n := len(coord.store.GetExclusions()); n != 0 {
			t.Errorf("Sec-Fetch-Site %s: the refused request changed the data: %d exclusion rules", site, n)
		}
		cleanup()
	}
}

// DINIS sends the CORS headers only to an allowed origin, so a response depends on the
// Origin header of the request. A response of a page or of the API must say this
// ("Vary: Origin"). Before, only a response with the CORS headers said it: a shared cache
// could keep a response without the CORS headers and give it to a page of an allowed origin.
func TestEachResponseVariesWithTheOrigin(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	srv.SetAllowedOrigins([]string{"https://dash.example"})

	for _, target := range []string{"/api/summary", "/app.js", "/"} {
		for _, origin := range []string{"", "https://evil.example", "https://dash.example"} {
			headers := map[string]string{}
			if origin != "" {
				headers["Origin"] = origin
			}
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, browserRequest(http.MethodGet, target, "dinis.lan", "", headers))
			if rec.Code != http.StatusOK {
				t.Errorf("GET %s with the Origin %q: expected 200, got %d", target, origin, rec.Code)
			}
			if got := rec.Header().Values("Vary"); len(got) != 1 || got[0] != "Origin" {
				t.Errorf("GET %s with the Origin %q: expected one header \"Vary: Origin\", got %q", target, origin, got)
			}
			// The response is not the same for each origin: only the allowed origin gets the
			// CORS headers
			wantCORS := ""
			if origin == "https://dash.example" {
				wantCORS = origin
			}
			if got := rec.Header().Get("Access-Control-Allow-Origin"); got != wantCORS {
				t.Errorf("GET %s with the Origin %q: expected Access-Control-Allow-Origin %q, got %q", target, origin, wantCORS, got)
			}
		}
	}
}

// The answers that DINIS sends after the CORS check without a call of a handler have the
// header too: a request without the token, a preflight, and a refused preflight.
func TestAnswersWithoutAHandlerVaryWithTheOrigin(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	srv.SetAPIToken("secret-token")
	srv.SetAllowedOrigins([]string{"https://dash.example"})

	for _, tc := range []struct {
		name, method, target, origin string
		want                         int
	}{
		{"no token", http.MethodGet, "/api/summary", "https://dash.example", http.StatusUnauthorized},
		{"no token and no Origin", http.MethodGet, "/api/summary", "", http.StatusUnauthorized},
		{"the event stream without a ticket", http.MethodGet, "/api/stream", "https://dash.example", http.StatusUnauthorized},
		{"preflight of an allowed origin", http.MethodOptions, "/api/exclusions", "https://dash.example", http.StatusOK},
		{"preflight of another origin", http.MethodOptions, "/api/exclusions", "https://evil.example", http.StatusForbidden},
	} {
		headers := map[string]string{}
		if tc.origin != "" {
			headers["Origin"] = tc.origin
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, browserRequest(tc.method, tc.target, "dinis.lan", "", headers))
		if rec.Code != tc.want {
			t.Errorf("%s: expected %d, got %d: %s", tc.name, tc.want, rec.Code, rec.Body.String())
		}
		if got := rec.Header().Values("Vary"); len(got) != 1 || got[0] != "Origin" {
			t.Errorf("%s: expected one header \"Vary: Origin\", got %q", tc.name, got)
		}
	}
}

// The event stream sets its own headers. It keeps "Vary: Origin".
func TestEventStreamVariesWithTheOrigin(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	ts := httptest.NewServer(srv)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", "https://evil.example")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected an event stream, got %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if got := resp.Header.Values("Vary"); len(got) != 1 || got[0] != "Origin" {
		t.Errorf("expected one header \"Vary: Origin\", got %q", got)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("expected no CORS header for an origin that is not allowed, got %q", got)
	}
}

// The CORS headers use the same comparison as the check of a request that changes data. The
// dashboard on the host of DINIS gets them, also if the host has another form.
func TestSameHostInAnotherFormGetsTheCORSHeaders(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	for _, tc := range []struct {
		name, host, origin string
		want               bool
	}{
		{"the same text", "dinis.lan", "http://dinis.lan", true},
		{"the host has the default port of HTTP", "dinis.lan:80", "http://dinis.lan", true},
		{"the host name has another case", "Dinis.LAN:8080", "http://dinis.lan:8080", true},
		{"HTTP origin, the host has the port of HTTPS", "dinis.lan:443", "http://dinis.lan", false},
		{"the host has another port", "dinis.lan:8080", "http://dinis.lan", false},
		{"another host", "dinis.lan", "http://evil.example", false},
		{"an origin that is not http or https", "dinis.lan", "ftp://dinis.lan", false},
		// A browser sends an origin without a path
		{"an Origin with a path", "dinis.lan", "http://dinis.lan/", false},
	} {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, browserRequest(http.MethodGet, "/api/summary", tc.host, "",
			map[string]string{"Origin": tc.origin}))
		if rec.Code != http.StatusOK {
			t.Errorf("%s: expected 200, got %d", tc.name, rec.Code)
		}
		want := ""
		if tc.want {
			want = tc.origin
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != want {
			t.Errorf("%s: expected Access-Control-Allow-Origin %q, got %q", tc.name, want, got)
		}
	}
}

// With a list of allowed hosts, an origin gets the CORS headers as "the host of the request"
// only if that host is in the list. ServeHTTP refuses a request to another host before the
// CORS headers, and isAllowedOrigin makes the same check.
func TestAllowedHostsLimitTheSameHostOrigin(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	srv.SetAllowedHosts([]string{"dinis.lan"})

	if !srv.isAllowedOrigin("http://dinis.lan", "dinis.lan:80") {
		t.Error("expected the origin on an allowed host to be allowed")
	}
	if srv.isAllowedOrigin("http://other.lan", "other.lan:80") {
		t.Error("expected the origin on a host that is not in the list to be refused")
	}

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, browserRequest(http.MethodGet, "/api/summary", "other.lan", "",
		map[string]string{"Origin": "http://other.lan"}))
	if rec.Code != http.StatusForbidden {
		t.Errorf("request to a host that is not in the list: expected 403, got %d", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("request to a host that is not in the list: expected no CORS header, got %q", got)
	}
}

// An empty item in the list of allowed hosts is not a host. main removes each empty item of
// -allowed-hosts, so only another caller of SetAllowedHosts can give such an item. Before,
// main kept the empty item that a comma at the end of the list makes. That item was equal to
// the empty host name of a Host header such as ":8080", and DINIS accepted that request.
func TestEmptyAllowedHostMatchesNoHost(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	check := func(list []string, host string, want int) {
		t.Helper()
		srv.SetAllowedHosts(list)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, browserRequest(http.MethodGet, "/api/summary", host, "", nil))
		if rec.Code != want {
			t.Errorf("allowed hosts %q, Host %q: expected %d, got %d", list, host, want, rec.Code)
		}
		// The 403 must be the answer of the host filter, not of another check
		if want == http.StatusForbidden && !strings.Contains(rec.Body.String(), "Invalid Host header") {
			t.Errorf("allowed hosts %q, Host %q: expected the answer of the host filter, got: %s", list, host, rec.Body.String())
		}
	}

	list := []string{"dinis.lan", ""}
	check(list, "dinis.lan", http.StatusOK)
	check(list, "dinis.lan:8080", http.StatusOK)
	check(list, "localhost:8080", http.StatusOK)
	check(list, "other.lan", http.StatusForbidden)
	check(list, ":8080", http.StatusForbidden)
	check(list, ":", http.StatusForbidden)
	check(list, "", http.StatusForbidden)

	// An item of only spaces is an empty item too. main removes the spaces around each
	// item, but another caller of SetAllowedHosts can give such an item.
	check([]string{"dinis.lan", " "}, "[ ]:8080", http.StatusForbidden)

	// A list with only an empty item is still a list: the filter stays on, and DINIS
	// accepts only the loopback names.
	list = []string{""}
	check(list, "localhost:8080", http.StatusOK)
	check(list, "dinis.lan", http.StatusForbidden)
	check(list, ":8080", http.StatusForbidden)

	// The item "*" accepts each host, also with an empty item in the list
	check([]string{"", "*"}, "other.lan", http.StatusOK)
}

// An empty item in the list of allowed origins is not an origin. A request that a browser
// marks as cross-site and that has no Origin header is not a request of a trusted origin.
func TestEmptyAllowedOriginMatchesNoOrigin(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	srv.SetAllowedOrigins([]string{"https://dash.example", ""})

	if srv.isTrustedOrigin("") {
		t.Error("expected a request without an Origin header to have no trusted origin")
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, browserRequest(http.MethodPost, "/api/exclusions", "dinis.lan", exclusionBody,
		map[string]string{"Content-Type": "application/json", "Sec-Fetch-Site": "cross-site"}))
	if rec.Code != http.StatusForbidden {
		t.Errorf("cross-site request without an Origin header: expected 403, got %d: %s", rec.Code, rec.Body.String())
	}
	if n := len(coord.store.GetExclusions()); n != 0 {
		t.Errorf("the refused request changed the data: %d exclusion rules", n)
	}

	// The origin of the list is still trusted
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, browserRequest(http.MethodPost, "/api/exclusions", "dinis.lan", exclusionBody,
		map[string]string{"Content-Type": "application/json", "Sec-Fetch-Site": "cross-site", "Origin": "https://dash.example"}))
	if rec.Code != http.StatusOK {
		t.Errorf("cross-site request of an allowed origin: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
}

// An OPTIONS request without an Origin header is not a preflight of a browser. DINIS gives
// an empty answer and does not call a handler, with a token and without one.
func TestOptionsWithoutOriginGetsAnEmptyAnswer(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	srv.SetAPIToken("secret-token")

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, browserRequest(http.MethodOptions, "/api/exclusions", "dinis.lan", exclusionBody, nil))
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Errorf("expected an empty 200 answer, got %d: %q", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("expected no CORS header, got %q", got)
	}
	if n := len(coord.store.GetExclusions()); n != 0 {
		t.Errorf("the OPTIONS request changed the data: %d exclusion rules", n)
	}
}

// A page of another origin cannot get a ticket for the event stream.
func TestCrossSiteStreamTicketIsRefused(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, browserRequest(http.MethodPost, "/api/stream/ticket", "dinis.lan", "",
		map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"}))
	if rec.Code != http.StatusForbidden {
		t.Errorf("expected 403, got %d: %s", rec.Code, rec.Body.String())
	}

	// The dashboard gets one
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, browserRequest(http.MethodPost, "/api/stream/ticket", "dinis.lan", "",
		map[string]string{"Origin": "https://dinis.lan", "Sec-Fetch-Site": "same-origin"}))
	if rec.Code != http.StatusOK {
		t.Errorf("same origin: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
}

// main checks the access lists with these functions before DINIS opens the data file. They
// accept and refuse the same lists as the setters of the server.
func TestCheckAccessLists(t *testing.T) {
	for _, rule := range []string{"10.0.0.0/33", "10.0.0.300", "office", "10.0.0.1-10.0.0.9"} {
		if err := CheckAllowedClientIPs([]string{"192.168.1.50", rule}); err == nil {
			t.Errorf("CheckAllowedClientIPs: expected an error for %q", rule)
		}
		if err := CheckTrustedProxies([]string{"172.30.0.0/24", rule}); err == nil {
			t.Errorf("CheckTrustedProxies: expected an error for %q", rule)
		}
	}
	// "docker" is a preset of the trusted proxies only
	if err := CheckAllowedClientIPs([]string{"docker"}); err == nil {
		t.Error("CheckAllowedClientIPs: expected an error for the preset \"docker\"")
	}
	if err := CheckAllowedClientIPs([]string{" 192.168.1.50 ", "10.0.0.0/24", "", "2001:db8::/32"}); err != nil {
		t.Errorf("CheckAllowedClientIPs: valid items gave an error: %v", err)
	}
	if err := CheckTrustedProxies([]string{"docker", "PRIVATE", " 172.30.0.0/24", "", "fd00::1"}); err != nil {
		t.Errorf("CheckTrustedProxies: valid items gave an error: %v", err)
	}
}
