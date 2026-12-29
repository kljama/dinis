package main

import (
	"net"
	"testing"
)

// listenAddress makes the address of the listener from -host and -port. A host with a colon
// and no bracket at the start gets brackets: this is the address for an IPv6 address
// without brackets. Each other host is used as it is, also if it is not valid: the listener
// then refuses it, as before.
func TestListenAddress(t *testing.T) {
	for _, tc := range []struct {
		host string
		port int
		want string
	}{
		{"0.0.0.0", 8080, "0.0.0.0:8080"},
		{"127.0.0.1", 9000, "127.0.0.1:9000"},
		{"localhost", 8080, "localhost:8080"},
		// No host: all interfaces
		{"", 8080, ":8080"},
		// An IPv6 address without brackets gets brackets
		{"::1", 8080, "[::1]:8080"},
		{"::", 80, "[::]:80"},
		{"fe80::1%eth0", 8080, "[fe80::1%eth0]:8080"},
		// A host that starts with a bracket is used as it is
		{"[::1]", 8080, "[::1]:8080"},
		{"[::]", 80, "[::]:80"},
		{"[fe80::1%eth0]", 8080, "[fe80::1%eth0]:8080"},
		{"[127.0.0.1]", 8080, "[127.0.0.1]:8080"},
		{"[]", 8080, "[]:8080"},
		{"[[]]", 8080, "[[]]:8080"},
		{"[[127.0.0.1]]", 8080, "[[127.0.0.1]]:8080"},
		{"[[::1]]", 8080, "[[::1]]:8080"},
		{"[::1", 8080, "[::1:8080"},
		// listenAddress does not remove spaces
		{" 127.0.0.1", 8080, " 127.0.0.1:8080"},
		{" ", 8080, " :8080"},
		// A host with a port is not an address. It has a colon, so it gets brackets, and the
		// listener then looks for a host with the name "127.0.0.1:9000".
		{"127.0.0.1:9000", 8080, "[127.0.0.1:9000]:8080"},
		// A host with a colon and a bracket in it also gets brackets. The listener refuses
		// this address: net.SplitHostPort does not accept a text after the first "]".
		{"::1]", 8080, "[::1]]:8080"},
	} {
		if got := listenAddress(tc.host, tc.port); got != tc.want {
			t.Errorf("listenAddress(%q, %d) = %q, expected %q", tc.host, tc.port, got, tc.want)
		}
	}
}

// FuzzListenAddress checks that listenAddress never gives the listener another host than
// the host of the operator. For example, it must not make an address with no host from a
// host that DINIS refused: no host is all interfaces, and by default DINIS has no
// authentication.
//
// The test compares the address with the address that DINIS made before (host:port). The
// two can be different only if net.SplitHostPort refuses the old address, as for
// "-host ::1": DINIS did not start with such a host. net.SplitHostPort then also refuses
// the new address, or the host of the new address is exactly the text of the operator.
//
// A first version of listenAddress removed a pair of brackets around each host. With
// "-host [[]]" the address was then "[]:8080", which has no host, and DINIS listened on
// all interfaces. With the old address "[[]]:8080", DINIS does not start.
//
// go test runs the hosts of the list. To look for more hosts:
//
//	go test -run '^$' -fuzz '^FuzzListenAddress$' -fuzztime 30s .
func FuzzListenAddress(f *testing.F) {
	for _, host := range []string{
		// Hosts that worked before
		"", "0.0.0.0", "127.0.0.1", "192.0.2.10", "localhost", "dinis.example",
		"[::1]", "[::]", "[fe80::1%eth0]", "[2001:db8::1]",
		"[]", "[0.0.0.0]", "[127.0.0.1]", "[localhost]",
		// IPv6 addresses without brackets. The last two are other texts for all interfaces.
		"::1", "::", "fe80::1%eth0", "2001:db8::1", "::ffff:192.0.2.1",
		"::ffff:0.0.0.0", "0:0:0:0:0:0:0:0",
		// Spaces and a tab
		" ", "  ", " 127.0.0.1", "127.0.0.1 ", " ::1", "::1 ", " [::1]", "[::1] ", "\u0009",
		// More than one pair of brackets, and brackets with no pair
		"[[]]", "[[0.0.0.0]]", "[[127.0.0.1]]", "[[localhost]]", "[[::1]]", "[[[]]]",
		"[", "]", "][", "[::1", "::1]", "[]]", "[[]", "[::1]]", "[[::1]",
		// A host with a port, a path, a list or a scheme
		"127.0.0.1:9000", "[::1]:9000", "localhost:8080", ":", ":8080", "[]:8080",
		"127.0.0.1/8", "127.0.0.1,::1", "http://127.0.0.1", "a:b", "[a:b]", "[:]", "a]:b[c",
	} {
		f.Add(host)
	}
	f.Fuzz(func(t *testing.T, host string) {
		before := host + ":8080"
		got := listenAddress(host, 8080)
		if got == before {
			return
		}
		if _, _, err := net.SplitHostPort(before); err == nil {
			t.Fatalf("listenAddress(%q, 8080) = %q. The address before was %q, and net.SplitHostPort accepts it, so the address must not change", host, got, before)
		}
		gotHost, gotPort, err := net.SplitHostPort(got)
		if err != nil {
			return
		}
		if gotHost != host || gotPort != "8080" {
			t.Fatalf("listenAddress(%q, 8080) = %q: the listener gets the host %q and the port %q, expected the host %q and the port 8080", host, got, gotHost, gotPort, host)
		}
	})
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
