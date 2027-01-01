package timeseries

import (
	"fmt"
	"testing"
	"time"
)

var benchSizes = []int{1000, 10000}

// benchStart is a fixed time at the start of a minute.
var benchStart = time.Unix(1699999980, 0)

func benchStore(n, samples int) (*Store, []string) {
	s := NewStoreWithLimit(n)
	ips := make([]string, n)
	for i := range n {
		ips[i] = fmt.Sprintf("10.%d.%d.%d", i>>16&255, i>>8&255, i&255)
		for j := range samples {
			// Each 20th host loses each 4th probe
			s.Record(ips[i], benchStart.Add(time.Duration(j)*time.Second), float64(1+(i+j)%50), i%20 != 0 || j%4 != 0)
		}
	}
	return s, ips
}

// One operation records one sample. The samples go to all hosts in turn, and each ring
// buffer is full.
func BenchmarkRecordManyHosts(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprintf("hosts=%d", n), func(b *testing.B) {
			s, ips := benchStore(n, RawSampleRetention)
			i := 0
			b.ReportAllocs()
			for b.Loop() {
				s.Record(ips[i%n], benchStart, 2.5, true)
				i++
			}
		})
	}
}

// The rollup that runs one time each minute, for all hosts.
func BenchmarkMinuteRollup(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprintf("hosts=%d", n), func(b *testing.B) {
			s, ips := benchStore(n, 6)
			// Full series: a series that still grows gives a number of allocations that
			// depends on the number of operations.
			for _, ip := range ips {
				series := s.getOrCreateMinuteSeries(ip)
				for range MinuteRollupRetention {
					series.Append(RollupPoint{Timestamp: benchStart})
				}
			}
			s.computeMinuteRollups(benchStart, benchStart.Add(time.Minute))
			b.ReportAllocs()
			for b.Loop() {
				s.computeMinuteRollups(benchStart, benchStart.Add(time.Minute))
			}
		})
	}
}

func BenchmarkTopOutliers(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprintf("hosts=%d", n), func(b *testing.B) {
			s, _ := benchStore(n, 20)
			b.ReportAllocs()
			for b.Loop() {
				if len(s.GetTopOutliers(50, nil)) != 50 {
					b.Fatal("wrong number of outliers")
				}
			}
		})
	}
}
