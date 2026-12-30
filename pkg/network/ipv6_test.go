package network

import (
	"strings"
	"testing"
)

func TestParseCIDRRefusesIPv6(t *testing.T) {
	for _, input := range []string{"2001:db8::1", " 2001:db8::1 ", "2001:db8::1/128", "2001:db8::/64", "::1", "::/0"} {
		info, err := ParseCIDR(input, false)
		if err == nil {
			t.Errorf("%q: expected an error, got %+v", input, info)
		} else if !strings.Contains(err.Error(), "DINIS monitors only IPv4 addresses") {
			t.Errorf("%q: the error does not give the reason: %v", input, err)
		}
	}

	// An IPv4 address in the IPv6 form with /128 is one IPv4 host
	info, err := ParseCIDR("::ffff:192.0.2.1/128", false)
	if err != nil {
		t.Fatal(err)
	}
	if info.TotalHosts != 1 || info.IPs[0] != "192.0.2.1" || info.CIDR != "::ffff:192.0.2.1/128" {
		t.Errorf("::ffff:192.0.2.1/128 gives %+v", info)
	}
	// The other forms of such an address are not targets. The error gives the correct form.
	for _, input := range []string{"::ffff:192.0.2.1", "::ffff:192.0.2.0/120"} {
		if _, err := ParseCIDR(input, false); err == nil || !strings.Contains(err.Error(), "use the IPv4 form") {
			t.Errorf("%q: expected an error with the correct form, got %v", input, err)
		}
	}
}

func TestIsIPv6(t *testing.T) {
	for target, want := range map[string]bool{
		"2001:db8::1": true, "2001:db8::1/128": true, "2001:db8::/64": true, "::1": true, " 2001:db8::1/128 ": true,
		"192.0.2.1": false, "192.0.2.0/24": false, "::ffff:192.0.2.1": false, "::ffff:192.0.2.1/128": false,
		"": false, "not an address": false, "2001:db8::1/129": false, "2001:db8::x": false,
	} {
		if got := IsIPv6(target); got != want {
			t.Errorf("IsIPv6(%q) = %v, expected %v", target, got, want)
		}
	}
}
