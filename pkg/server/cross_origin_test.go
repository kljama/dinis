package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// browserRequest builds a request with the Host header and the other headers that a browser
// (or a proxy) sends.
func browserRequest(method, target, host, body string, headers map[string]string) *http.Request {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Host = host
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return req
}

const exclusionBody = `{"rule":"10.0.0.0/8","reason":"cross-origin test"}`

// A browser request that changes data and comes from a page of another origin is refused.
// Before, DINIS only left out the CORS headers and made the change. With no API token, a web
// page of any site could thus change DINIS from the browser of an operator: a form post
// needs no preflight.
func TestCrossSiteWriteIsRefused(t *testing.T) {
	cases := []struct {
		name    string
		host    string
		headers map[string]string
	}{
		{"form post from another site to plain HTTP (no Sec-Fetch-Site)", "dinis.lan:8080",
			map[string]string{"Origin": "https://evil.example", "Content-Type": "text/plain"}},
		{"the browser says cross-site", "dinis.lan",
			map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site", "Content-Type": "text/plain"}},
		{"the browser says same-site: a different host of the same domain", "dinis.corp.example",
			map[string]string{"Origin": "https://wiki.corp.example", "Sec-Fetch-Site": "same-site"}},
		{"a different port of the same host", "dinis.lan:8080",
			map[string]string{"Origin": "http://dinis.lan:9000"}},
		{"sandboxed frame (Origin: null)", "dinis.lan:8080",
			map[string]string{"Origin": "null"}},
		{"the Host of the page does not help when the browser says cross-site", "dinis.lan",
			map[string]string{"Origin": "http://dinis.lan", "Sec-Fetch-Site": "cross-site"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, coord, cleanup := setupTestServer(t)
			defer cleanup()

			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, browserRequest(http.MethodPost, "/api/exclusions", tc.host, exclusionBody, tc.headers))
			if rec.Code != http.StatusForbidden {
				t.Errorf("expected 403, got %d: %s", rec.Code, rec.Body.String())
			}
			if n := len(coord.store.GetExclusions()); n != 0 {
				t.Errorf("the refused request changed the data: %d exclusion rules", n)
			}
			if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
				t.Errorf("expected no CORS header, got %q", got)
			}
		})
	}
}

// The other methods that change data are refused in the same way.
func TestCrossSiteWriteIsRefusedForEachUnsafeMethod(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	before := coord.store.GetSettings()

	headers := map[string]string{"Origin": "https://evil.example"}
	for _, tc := range []struct{ method, target, body string }{
		{http.MethodPut, "/api/settings", `{"intervalSec": 3600}`},
		{http.MethodPost, "/api/settings", `{"intervalSec": 3600}`},
		{http.MethodDelete, "/api/cidrs?cidr=127.0.0.1/32", ""},
		{http.MethodPost, "/api/discovery/run", `{}`},
		{http.MethodPut, "/api/config", `{"version":1,"cidrs":[],"exclusions":[]}`},
	} {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, browserRequest(tc.method, tc.target, "dinis.lan:8080", tc.body, headers))
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s: expected 403, got %d", tc.method, tc.target, rec.Code)
		}
	}
	if after := coord.store.GetSettings(); after != before {
		t.Errorf("a refused request changed the settings: %+v", after)
	}
	if n := len(coord.store.GetCIDRs()); n == 0 {
		t.Error("a refused request removed the CIDRs")
	}
}

// The requests of the dashboard, and of clients that are not a browser, are accepted.
func TestSameOriginWriteIsAccepted(t *testing.T) {
	cases := []struct {
		name    string
		host    string
		headers map[string]string
	}{
		{"not a browser (curl, a script): no Origin and no Sec-Fetch-Site", "dinis.lan:8080", nil},
		{"dashboard on plain HTTP: the Origin is equal to the Host", "dinis.lan:8080",
			map[string]string{"Origin": "http://dinis.lan:8080"}},
		{"dashboard on HTTPS: the browser says same-origin", "dinis.lan",
			map[string]string{"Origin": "https://dinis.lan", "Sec-Fetch-Site": "same-origin"}},
		{"a proxy changed the Host, but the browser says same-origin", "dinis:8080",
			map[string]string{"Origin": "https://dinis.lan:8443", "Sec-Fetch-Site": "same-origin"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, coord, cleanup := setupTestServer(t)
			defer cleanup()

			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, browserRequest(http.MethodPost, "/api/exclusions", tc.host, exclusionBody, tc.headers))
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
			}
			if n := len(coord.store.GetExclusions()); n != 1 {
				t.Errorf("expected 1 exclusion rule, got %d", n)
			}
		})
	}
}

// A read from another site is not refused. The page cannot see the response, because DINIS
// sends no CORS header for its origin.
func TestCrossSiteReadIsAnsweredWithoutCORSHeader(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, browserRequest(http.MethodGet, "/api/summary", "dinis.lan", "",
		map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"}))
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("expected no CORS header, got %q", got)
	}
}

// Behind a trusted proxy that changes the Host header, DINIS compares the Origin with
// X-Forwarded-Host. Only a trusted proxy can set this header.
func TestSameOriginWriteBehindProxyUsesForwardedHost(t *testing.T) {
	headers := map[string]string{
		"Origin":           "http://dinis.lan:8088",
		"X-Forwarded-Host": "dinis.lan:8088",
	}
	for _, tc := range []struct {
		name       string
		remoteAddr string
		want       int
	}{
		{"from the trusted proxy", "172.30.0.5:40000", http.StatusOK},
		{"from a client that is not a trusted proxy", "198.51.100.7:40000", http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, cleanup := setupTestServer(t)
			defer cleanup()
			if err := srv.SetTrustedProxies([]string{"172.30.0.5"}); err != nil {
				t.Fatal(err)
			}

			req := browserRequest(http.MethodPost, "/api/exclusions", "dinis:8080", exclusionBody, headers)
			req.RemoteAddr = tc.remoteAddr
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Errorf("expected %d, got %d: %s", tc.want, rec.Code, rec.Body.String())
			}
		})
	}
}

// An empty first value of X-Forwarded-Host does not replace the Host header. With an empty
// host, the request of a sandboxed frame (Origin: null) would look like a same-origin
// request.
func TestEmptyForwardedHostIsIgnored(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	if err := srv.SetTrustedProxies([]string{"172.30.0.5"}); err != nil {
		t.Fatal(err)
	}

	req := browserRequest(http.MethodPost, "/api/exclusions", "dinis:8080", exclusionBody,
		map[string]string{"Origin": "null", "X-Forwarded-Host": " , dinis.lan"})
	req.RemoteAddr = "172.30.0.5:40000"
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("expected 403, got %d: %s", rec.Code, rec.Body.String())
	}
	if n := len(coord.store.GetExclusions()); n != 0 {
		t.Errorf("the refused request changed the data: %d exclusion rules", n)
	}
}

// A page of an origin in the allowed origins can change data: this is the purpose of the
// list. Origins on localhost are always accepted, as for CORS.
func TestCrossSiteWriteFromAllowedOriginIsAccepted(t *testing.T) {
	for _, origin := range []string{"https://dash.example", "http://localhost:3000"} {
		t.Run(origin, func(t *testing.T) {
			srv, coord, cleanup := setupTestServer(t)
			defer cleanup()
			srv.SetAllowedOrigins([]string{"https://dash.example"})

			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, browserRequest(http.MethodPost, "/api/exclusions", "dinis.lan", exclusionBody,
				map[string]string{"Origin": origin, "Sec-Fetch-Site": "cross-site"}))
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("Access-Control-Allow-Origin"); got != origin {
				t.Errorf("expected the CORS header %q, got %q", origin, got)
			}
			if n := len(coord.store.GetExclusions()); n != 1 {
				t.Errorf("expected 1 exclusion rule, got %d", n)
			}
		})
	}
}

// A browser sends the CORS preflight without the API token. Before, DINIS answered it with
// 401, so a page of an allowed origin could not use an API with a token.
func TestPreflightDoesNotNeedTheAPIToken(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	srv.SetAPIToken("secret-token")
	srv.SetAllowedOrigins([]string{"https://dash.example"})

	preflight := func(origin string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, browserRequest(http.MethodOptions, "/api/exclusions", "dinis.lan", "", map[string]string{
			"Origin":                         origin,
			"Access-Control-Request-Method":  "POST",
			"Access-Control-Request-Headers": "authorization,content-type",
		}))
		return rec
	}

	rec := preflight("https://dash.example")
	if rec.Code != http.StatusOK {
		t.Errorf("preflight of an allowed origin: expected 200, got %d", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://dash.example" {
		t.Errorf("preflight of an allowed origin: expected the CORS header, got %q", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Headers"); !strings.Contains(got, "Authorization") {
		t.Errorf("preflight of an allowed origin: expected Authorization in the allowed headers, got %q", got)
	}

	if rec := preflight("https://evil.example"); rec.Code != http.StatusForbidden {
		t.Errorf("preflight of another origin: expected 403, got %d", rec.Code)
	}

	// The request after the preflight still needs the token. The 401 has the CORS header, so
	// the page can read the status.
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, browserRequest(http.MethodPost, "/api/exclusions", "dinis.lan", exclusionBody,
		map[string]string{"Origin": "https://dash.example", "Sec-Fetch-Site": "cross-site"}))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("request without the token: expected 401, got %d", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://dash.example" {
		t.Errorf("request without the token: expected the CORS header on the 401, got %q", got)
	}
	if n := len(coord.store.GetExclusions()); n != 0 {
		t.Errorf("the request without the token changed the data: %d exclusion rules", n)
	}

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, browserRequest(http.MethodPost, "/api/exclusions", "dinis.lan", exclusionBody, map[string]string{
		"Origin": "https://dash.example", "Sec-Fetch-Site": "cross-site", "Authorization": "Bearer secret-token",
	}))
	if rec.Code != http.StatusOK {
		t.Errorf("request with the token: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
}

// An item that is not an IP address or a CIDR is an error. Before, DINIS ignored such an
// item: a client IP filter with only a typing error accepted all clients.
func TestInvalidAccessRulesAreErrors(t *testing.T) {
	for _, rule := range []string{"10.0.0.0/33", "10.0.0.300", "office", "10.0.0.1-10.0.0.9", "10.0.0.0/24/1"} {
		srv, _, cleanup := setupTestServer(t)
		if err := srv.SetAllowedClientIPs([]string{"192.168.1.50", rule}); err == nil {
			t.Errorf("SetAllowedClientIPs: expected an error for %q", rule)
		}
		if err := srv.SetTrustedProxies([]string{"172.30.0.0/24", rule}); err == nil {
			t.Errorf("SetTrustedProxies: expected an error for %q", rule)
		}
		cleanup()
	}

	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	if err := srv.SetAllowedClientIPs([]string{" 192.168.1.50 ", "10.0.0.0/24", "", "2001:db8::/32", "::1"}); err != nil {
		t.Errorf("SetAllowedClientIPs: valid items gave an error: %v", err)
	}
	if err := srv.SetTrustedProxies([]string{"docker", "PRIVATE", " 172.30.0.0/24", "", "fd00::1"}); err != nil {
		t.Errorf("SetTrustedProxies: valid items gave an error: %v", err)
	}
}

// After an error, the filter of before stays in use. A list with an error is never used in
// part.
func TestInvalidClientIPRuleDoesNotOpenTheFilter(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	if err := srv.SetAllowedClientIPs([]string{"192.168.1.50"}); err != nil {
		t.Fatal(err)
	}
	if err := srv.SetAllowedClientIPs([]string{"10.0.0.0/33"}); err == nil {
		t.Fatal("expected an error")
	}

	for remoteAddr, want := range map[string]int{
		"192.168.1.50:40000": http.StatusOK,
		"203.0.113.9:40000":  http.StatusForbidden,
		"10.0.0.7:40000":     http.StatusForbidden,
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/summary", nil)
		req.RemoteAddr = remoteAddr
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("client %s: expected %d, got %d", remoteAddr, want, rec.Code)
		}
	}
}

// A client IP filter that has items must have a rule. Before, a list with only empty items
// gave a filter with no rule, and a filter with no rule accepts all clients. Such a list is
// an error now, and the filter of before stays in use.
func TestClientIPFilterWithOnlyEmptyItemsIsAnError(t *testing.T) {
	for _, rules := range [][]string{{""}, {" "}, {"", "  "}} {
		if err := CheckAllowedClientIPs(rules); err == nil {
			t.Errorf("CheckAllowedClientIPs(%q): expected an error", rules)
		}

		srv, _, cleanup := setupTestServer(t)
		if err := srv.SetAllowedClientIPs([]string{"192.168.1.50"}); err != nil {
			t.Fatal(err)
		}
		if err := srv.SetAllowedClientIPs(rules); err == nil {
			t.Errorf("SetAllowedClientIPs(%q): expected an error", rules)
		}
		for remoteAddr, want := range map[string]int{
			"192.168.1.50:40000": http.StatusOK,
			"203.0.113.9:40000":  http.StatusForbidden,
		} {
			req := httptest.NewRequest(http.MethodGet, "/api/summary", nil)
			req.RemoteAddr = remoteAddr
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != want {
				t.Errorf("after SetAllowedClientIPs(%q), client %s: expected %d, got %d", rules, remoteAddr, want, rec.Code)
			}
		}
		cleanup()
	}

	// No list is not an error. It is a filter that is not set: DINIS accepts all clients.
	if err := CheckAllowedClientIPs(nil); err != nil {
		t.Errorf("CheckAllowedClientIPs(nil): expected no error, got %v", err)
	}
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	if err := srv.SetAllowedClientIPs(nil); err != nil {
		t.Errorf("SetAllowedClientIPs(nil): expected no error, got %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	req.RemoteAddr = "203.0.113.9:40000"
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("no filter, client 203.0.113.9: expected 200, got %d", rec.Code)
	}

	// A list of trusted proxies with only empty items gives trust to no proxy. That is the
	// safe result, so it is not an error.
	if err := CheckTrustedProxies([]string{"", " "}); err != nil {
		t.Errorf("CheckTrustedProxies with only empty items: expected no error, got %v", err)
	}
	if err := srv.SetAllowedClientIPs([]string{"192.168.1.50"}); err != nil {
		t.Fatal(err)
	}
	if err := srv.SetTrustedProxies([]string{"", " "}); err != nil {
		t.Errorf("SetTrustedProxies with only empty items: expected no error, got %v", err)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	req.RemoteAddr = "172.30.0.5:40000"
	req.Header.Set("X-Forwarded-For", "192.168.1.50")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("no trusted proxy, client 172.30.0.5 with X-Forwarded-For of an allowed client: expected 403, got %d", rec.Code)
	}

	// With the proxy in the list, the same request is a request of the allowed client. So
	// the 403 above came from the list that gives trust to no proxy.
	if err := srv.SetTrustedProxies([]string{"172.30.0.5"}); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	req.RemoteAddr = "172.30.0.5:40000"
	req.Header.Set("X-Forwarded-For", "192.168.1.50")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("trusted proxy 172.30.0.5 with X-Forwarded-For of an allowed client: expected 200, got %d", rec.Code)
	}
}
