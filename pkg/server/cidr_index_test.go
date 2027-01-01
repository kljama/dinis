package server

import (
	"testing"

	"dinis/pkg/network"
	"dinis/pkg/store"
)

// The index finds the CIDR of each address that network.ParseCIDR gives for it: a sweep
// probes these addresses, and it saves only the hosts that the index finds.
func TestCIDRIndexReadsEachFormOfACIDR(t *testing.T) {
	for _, cidr := range []string{
		"192.0.2.0/24", " 192.0.2.0/24", "192.0.2.0/24\n", "192.0.2.9/24", "192.0.2.7/32", "192.0.2.7", "\t192.0.2.7 ",
		"192.0.2.6/31", "::ffff:192.0.2.7/128", " ::ffff:192.0.2.7/128 ", "10.1.0.0/16",
	} {
		info, err := network.ParseCIDR(cidr, true)
		if err != nil {
			t.Errorf("%q: %v", cidr, err)
			continue
		}
		index := newCIDRIndex([]store.CIDRConfig{{CIDR: cidr, Enabled: true}})
		for _, ip := range info.IPs {
			if got := index.lookup(ip); got != cidr {
				t.Errorf("%q has %s, but the index gives %q", cidr, ip, got)
				break
			}
		}
		if got := index.lookup("203.0.113.1"); got != "" {
			t.Errorf("%q does not have 203.0.113.1, but the index gives %q", cidr, got)
		}
	}
}

func TestCIDRIndexFindsTheLongestCIDR(t *testing.T) {
	cidrs := []store.CIDRConfig{
		{CIDR: "0.0.0.0/0", Enabled: true}, {CIDR: "192.0.2.0/24", Enabled: true}, {CIDR: "192.0.2.0/28"},
		{CIDR: "::ffff:192.0.2.7/128", Enabled: true}, {CIDR: "192.0.2.7/32", Enabled: true},
		{CIDR: "2001:db8::/32", Enabled: true}, {CIDR: "::/0", Enabled: true}, {CIDR: "", Enabled: true}, {CIDR: "x/24", Enabled: true},
	}
	for _, tt := range []struct{ ip, enabled, all string }{
		{"192.0.2.7", "::ffff:192.0.2.7/128", "::ffff:192.0.2.7/128"}, // the first of two equal ones
		{"::ffff:192.0.2.7", "::ffff:192.0.2.7/128", "::ffff:192.0.2.7/128"},
		{"192.0.2.8", "192.0.2.0/24", "192.0.2.0/28"},
		{"192.0.2.99", "192.0.2.0/24", "192.0.2.0/24"},
		{"203.0.113.1", "0.0.0.0/0", "0.0.0.0/0"},
		{"2001:db8::1", "", ""}, {"", "", ""}, {"host", "", ""},
	} {
		if got := newCIDRIndex(cidrs).lookup(tt.ip); got != tt.enabled {
			t.Errorf("%q: expected the enabled CIDR %q, got %q", tt.ip, tt.enabled, got)
		}
		if got := newCIDRIndexAll(cidrs).lookup(tt.ip); got != tt.all {
			t.Errorf("%q: expected the CIDR %q, got %q", tt.ip, tt.all, got)
		}
	}
}
