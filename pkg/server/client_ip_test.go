package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// A client can send its own X-Forwarded-For and X-Real-IP headers. DINIS must use the address
// that the trusted proxy (10.0.0.1) added, not an address that the client wrote.
func TestClientAddressBehindAProxy(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	if err := srv.SetTrustedProxies([]string{"10.0.0.1", "10.0.0.2", "fd00::1"}); err != nil {
		t.Fatal(err)
	}
	const user, forged = "203.0.113.9", "192.168.1.50"
	for _, tc := range []struct {
		name   string
		xff    []string // one item for each header line
		realIP []string
		want   string
	}{
		{"no header", nil, nil, "10.0.0.1"},
		{"the proxy replaces the header", []string{user}, nil, user},
		{"the proxy adds to the line of the client", []string{forged + ", " + user}, nil, user},
		{"the proxy adds a line", []string{forged, user}, nil, user}, // for example HAProxy
		{"two proxies, each adds a line", []string{forged, user, "10.0.0.2"}, nil, user},
		{"two proxies, one line", []string{forged + ", " + user + ", 10.0.0.2"}, nil, user},
		{"the proxy adds an address with a port", []string{forged + ", " + user + ":51234"}, nil, user},
		{"IPv6", []string{forged + ", 2001:db8::9"}, nil, "2001:db8::9"},
		{"IPv6 with a port", []string{forged + ", [2001:db8::9]:51234"}, nil, "2001:db8::9"},
		{"IPv6 in brackets", []string{forged + ", [2001:db8::9]"}, nil, "2001:db8::9"},
		{"empty items", []string{forged + ", " + user + ", ,", ""}, nil, user},
		{"only empty items", []string{" , "}, []string{user}, user},
		// The proxy does not know the address: the items before it can be false, and the address
		// of the proxy is not the client
		{"unknown", []string{forged + ", unknown"}, nil, "<nil>"},
		{"unknown before a second proxy", []string{forged + ", unknown, 10.0.0.2"}, nil, "<nil>"},
		{"unknown, and X-Real-IP", []string{"unknown"}, []string{forged}, "<nil>"},
		{"only trusted addresses", []string{"10.0.0.2, 10.0.0.1"}, nil, "10.0.0.2"},
		{"only trusted addresses, and X-Real-IP", []string{"10.0.0.2"}, []string{forged}, "10.0.0.2"},
		{"X-Real-IP", nil, []string{user}, user},
		{"the proxy adds a line with X-Real-IP", nil, []string{forged, user}, user},
		{"two proxies, each adds a line with X-Real-IP", nil, []string{user, "10.0.0.2"}, user},
		{"X-Real-IP is not an address", nil, []string{"unknown"}, "<nil>"},
		{"X-Real-IP is empty", nil, []string{""}, "10.0.0.1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/api/summary", nil)
			req.RemoteAddr = "10.0.0.1:40000"
			req.Header["X-Forwarded-For"] = tc.xff
			req.Header["X-Real-Ip"] = tc.realIP
			if got := srv.getClientIP(req).String(); got != tc.want {
				t.Errorf("client %s, expected %s", got, tc.want)
			}
			// A system that is not a trusted proxy cannot set its address
			req.RemoteAddr = "198.51.100.7:40000"
			if got := srv.getClientIP(req).String(); got != "198.51.100.7" {
				t.Errorf("not a trusted proxy: client %s", got)
			}
		})
	}

	// A proxy with an IPv6 address, as the sender of the request and in the header
	for remote, want := range map[string]string{
		"[fd00::1]:40000": user,
		"10.0.0.1:40000":  user,
		"[fd00::2]:40000": "fd00::2", // not a trusted proxy
	} {
		req := httptest.NewRequest("GET", "/api/summary", nil)
		req.RemoteAddr = remote
		req.Header["X-Forwarded-For"] = []string{forged + ", " + user + ", fd00::1"}
		if got := srv.getClientIP(req).String(); got != want {
			t.Errorf("IPv6 proxy, request from %s: client %s, expected %s", remote, got, want)
		}
	}
}

// The filter always permits loopback. A proxy on the same system has such an address: the filter
// must not use it for a user whose address the proxy does not know.
func TestFilterBehindAProxyOnTheSameSystem(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	if err := srv.SetTrustedProxies([]string{"127.0.0.1"}); err != nil {
		t.Fatal(err)
	}
	if err := srv.SetAllowedClientIPs([]string{"192.168.1.0/24"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		header string
		lines  []string
		want   int
	}{
		{"X-Forwarded-For", []string{"192.168.1.50"}, http.StatusOK},
		{"X-Forwarded-For", []string{"203.0.113.9"}, http.StatusForbidden},
		{"X-Forwarded-For", []string{"203.0.113.9", "127.0.0.1"}, http.StatusForbidden},
		{"X-Forwarded-For", []string{"203.0.113.9, unix:"}, http.StatusForbidden}, // Nginx behind a unix socket
		{"X-Forwarded-For", []string{"203.0.113.9, unknown, 127.0.0.1"}, http.StatusForbidden},
		{"X-Forwarded-For", []string{"192.168.1.50, unknown"}, http.StatusForbidden},
		{"X-Forwarded-For", []string{"unknown"}, http.StatusForbidden},
		{"X-Real-Ip", []string{"192.168.1.50"}, http.StatusOK},
		{"X-Real-Ip", []string{"203.0.113.9", "127.0.0.1"}, http.StatusForbidden},
		{"X-Real-Ip", []string{"unknown"}, http.StatusForbidden},
		{"X-Other", []string{"a program on this system"}, http.StatusOK},
	} {
		req := httptest.NewRequest("GET", "/api/summary", nil)
		req.RemoteAddr = "127.0.0.1:40000"
		req.Header[tc.header] = tc.lines
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s: %q: status %d, expected %d", tc.header, tc.lines, rec.Code, tc.want)
		}
	}
}

// With a preset, the address of a user in a private network is also the one of a trusted proxy.
func TestPrivateClientWithAPreset(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	if err := srv.SetTrustedProxies([]string{"docker"}); err != nil {
		t.Fatal(err)
	}
	for _, header := range []string{"X-Forwarded-For", "X-Real-IP"} {
		req := httptest.NewRequest("GET", "/api/summary", nil)
		req.RemoteAddr = "172.30.0.5:40000"
		req.Header.Set(header, "192.168.1.50")
		if got := srv.getClientIP(req).String(); got != "192.168.1.50" {
			t.Errorf("%s: client %s", header, got)
		}
	}
}
