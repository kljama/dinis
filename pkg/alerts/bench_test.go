package alerts

import (
	"fmt"
	"testing"
)

// One operation resolves one alert and starts a new one for the same host. The history is
// full, as after a long time of operation.
func BenchmarkResolveAndTrigger(b *testing.B) {
	for _, n := range []int{1000, 10000} {
		b.Run(fmt.Sprintf("active=%d", n), func(b *testing.B) {
			m := NewManager(500) // as NewCoordinator
			ips := make([]string, n)
			for i := range ips {
				ips[i] = fmt.Sprintf("10.%d.%d.%d", i>>16&255, i>>8&255, i&255)
				m.Trigger(ips[i], "host", "10.0.0.0/8", "timeout")
			}
			i := 0
			next := func() {
				ip := ips[i%n]
				i++
				if _, ok := m.Resolve(ip, ResolveRecovered); !ok {
					b.Fatal("no active alert for " + ip)
				}
				m.Trigger(ip, "host", "10.0.0.0/8", "timeout")
			}
			for range 1000 {
				next() // fill the history
			}
			b.ReportAllocs()
			for b.Loop() {
				next()
			}
		})
	}
}
