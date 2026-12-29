package main

import (
	"net"
	"testing"
)

// listenAddress makes the address of the listener from -host and -port. An IPv6 address
// can have brackets or not.
func TestListenAddress(t *testing.T) {
	for _, tc := range []struct {
		host string
		port int
		want string
		// valid: net.SplitHostPort accepts the address
		valid bool
	}{
		{"0.0.0.0", 8080, "0.0.0.0:8080", true},
		{"127.0.0.1", 9000, "127.0.0.1:9000", true},
		{"localhost", 8080, "localhost:8080", true},
		// No host: all interfaces
		{"", 8080, ":8080", true},
		{"::1", 8080, "[::1]:8080", true},
		{"[::1]", 8080, "[::1]:8080", true},
		{"::", 80, "[::]:80", true},
		{"[::]", 80, "[::]:80", true},
		{"fe80::1%eth0", 8080, "[fe80::1%eth0]:8080", true},
		{"[fe80::1%eth0]", 8080, "[fe80::1%eth0]:8080", true},
		// listenAddress does not remove spaces: the host is used as it is
		{" 127.0.0.1", 8080, " 127.0.0.1:8080", true},
		{" ", 8080, " :8080", true},
		// Only a complete pair of brackets is removed. This address is not valid, and the
		// listener refuses it.
		{"[::1", 8080, "[[::1]:8080", false},
	} {
		got := listenAddress(tc.host, tc.port)
		if got != tc.want {
			t.Errorf("listenAddress(%q, %d) = %q, expected %q", tc.host, tc.port, got, tc.want)
		}
		if _, _, err := net.SplitHostPort(got); (err == nil) != tc.valid {
			t.Errorf("listenAddress(%q, %d) = %q: net.SplitHostPort gives the error %v, expected a valid address: %v", tc.host, tc.port, got, err, tc.valid)
		}
	}
}

// listenerURL makes the text of the log line from the address of the listener. For a
// listener on one address, the text is the URL of that address: a URL with "localhost" is
// not always an address of such a listener. A listener on all interfaces has the address
// 0.0.0.0 or [::], which is not an address for a URL, so the text gives the URL for a
// browser on the same system.
func TestListenerURL(t *testing.T) {
	for _, tc := range []struct {
		addr net.Addr
		want string
	}{
		{&net.TCPAddr{IP: net.IPv4zero, Port: 8080}, "http://localhost:8080 (all interfaces)"},
		{&net.TCPAddr{IP: net.IPv6unspecified, Port: 8080}, "http://localhost:8080 (all interfaces)"},
		{&net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 9000}, "http://127.0.0.1:9000"},
		{&net.TCPAddr{IP: net.ParseIP("::1"), Port: 9000}, "http://[::1]:9000"},
		{&net.TCPAddr{IP: net.ParseIP("192.0.2.10"), Port: 80}, "http://192.0.2.10:80"},
		// An address with a zone: the % is %25 in a URL
		{&net.TCPAddr{IP: net.ParseIP("fe80::1"), Port: 8080, Zone: "eth0"}, "http://[fe80::1%25eth0]:8080"},
	} {
		if got := listenerURL(tc.addr); got != tc.want {
			t.Errorf("listenerURL(%v) = %q, expected %q", tc.addr, got, tc.want)
		}
	}
}
