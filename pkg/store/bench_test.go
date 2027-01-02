package store

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// One operation is a change of an operator: the store copies its data, writes the JSON file
// and calls fsync. scripts/bench-compare.sh puts the file in memory (/dev/shm) if it can,
// so the time of a disk is not part of the result.
func BenchmarkSaveChange(b *testing.B) {
	for _, n := range []int{1000, 10000} {
		b.Run(fmt.Sprintf("hosts=%d", n), func(b *testing.B) {
			s, err := NewStore(filepath.Join(b.TempDir(), "dinis.json"))
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = s.Close() })

			at := time.Unix(1700000000, 0).UTC()
			hosts := make([]DiscoveredHost, n)
			metas := make([]HostMeta, n/10)
			for i := range hosts {
				ip := fmt.Sprintf("10.%d.%d.%d", i>>16&255, i>>8&255, i&255)
				hosts[i] = DiscoveredHost{IP: ip, CIDR: "10.0.0.0/8", DiscoveredAt: at, LastDiscovered: at}
				if i < len(metas) {
					metas[i] = HostMeta{IP: ip, Alias: fmt.Sprintf("host-%d", i), Notes: "rack 1"}
				}
			}
			if err := s.AddOrUpdateDiscoveredHostsBatch(hosts); err != nil {
				b.Fatal(err)
			}
			if err := s.SetHostMetaBatch(metas); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if err := s.SetHostMeta(HostMeta{IP: "10.0.0.1", Alias: "changed"}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
