package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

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
		}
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
