package network

import (
	"fmt"
	"testing"
)

// benchIP gives the i-th address of 10.0.0.0/8.
func benchIP(i int) string {
	return fmt.Sprintf("10.%d.%d.%d", i>>16&255, i>>8&255, i&255)
}

// A rebuild of the target list parses each configured CIDR.
func BenchmarkParseCIDR(b *testing.B) {
	// 1,022 and 16,382 host addresses
	for _, cidr := range []string{"10.0.0.0/22", "10.0.0.0/18"} {
		b.Run("cidr="+cidr[len(cidr)-2:], func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := ParseCIDR(cidr, false); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// One operation checks 1,000 addresses. Half of the rules are single addresses, half are
// subnets. No address matches, so each check reads all subnet rules.
func BenchmarkExclusionMatches(b *testing.B) {
	for _, rules := range []int{10, 1000} {
		b.Run(fmt.Sprintf("rules=%d", rules), func(b *testing.B) {
			m := NewExclusionMatcher()
			for i := range rules / 2 {
				if err := m.AddExclusion(fmt.Sprintf("172.16.%d.%d", i>>8, i&255), "single"); err != nil {
					b.Fatal(err)
				}
				if err := m.AddExclusion(fmt.Sprintf("192.168.%d.%d/30", i>>6, (i&63)*4), "subnet"); err != nil {
					b.Fatal(err)
				}
			}
			ips := make([]string, 1000)
			for i := range ips {
				ips[i] = benchIP(i)
			}
			b.ReportAllocs()
			for b.Loop() {
				for _, ip := range ips {
					if matched, _, _ := m.Matches(ip); matched {
						b.Fatal("unexpected match of " + ip)
					}
				}
			}
		})
	}
}
