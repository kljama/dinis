package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
)

// limits are the highest increases that pass. docs/adr/0001-performance-benchmarks.md has
// the measurements behind them.
type limits struct {
	timePercent   float64
	alpha         float64
	bytesPercent  float64
	allocsPercent float64
}

var defaultLimits = limits{timePercent: 30, alpha: 0.01, bytesPercent: 10, allocsPercent: 5}

// An increase of B/op below this number of bytes passes: a buffer that grows one time
// during a run adds a few bytes to an operation.
const bytesFloor = 64

// With fewer samples, even two results with no overlap give a p-value above 0.01.
const minCount = 5

// samples are the results of one benchmark, one value for each run.
type samples struct {
	ns, bytes, allocs []float64
}

// results has the samples of each benchmark. The key is the package and the name.
type results map[string]*samples

// parse reads the output of "go test -bench -benchmem".
func parse(r io.Reader) (results, error) {
	res := results{}
	pkg := ""
	scanner := bufio.NewScanner(r)
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		line := scanner.Text()
		if name, ok := strings.CutPrefix(line, "pkg: "); ok {
			pkg = name
			continue
		}
		if strings.HasPrefix(line, "FAIL") || strings.HasPrefix(strings.TrimSpace(line), "--- FAIL") {
			return nil, fmt.Errorf("a benchmark failed: %q", line)
		}
		if !strings.HasPrefix(line, "Benchmark") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 4 || len(fields)%2 != 0 {
			return nil, fmt.Errorf("cannot read the result %q", line)
		}
		values := map[string]float64{}
		for i := 2; i < len(fields); i += 2 {
			v, err := strconv.ParseFloat(fields[i], 64)
			if err != nil {
				return nil, fmt.Errorf("cannot read the result %q: %w", line, err)
			}
			values[fields[i+1]] = v
		}
		for _, unit := range []string{"ns/op", "B/op", "allocs/op"} {
			if _, ok := values[unit]; !ok {
				return nil, fmt.Errorf("the result %q has no %s", line, unit)
			}
		}
		key := pkg + " " + fields[0]
		s := res[key]
		if s == nil {
			s = &samples{}
			res[key] = s
		}
		s.ns = append(s.ns, values["ns/op"])
		s.bytes = append(s.bytes, values["B/op"])
		s.allocs = append(s.allocs, values["allocs/op"])
	}
	return res, scanner.Err()
}

// row is the comparison of one benchmark.
type row struct {
	name                          string
	baseNs, headNs, p             float64
	baseBytes, headBytes          float64
	baseAllocs, headAllocs        float64
	slower, moreBytes, moreAllocs bool
}

type report struct {
	rows              []row
	added, removed    []string
	samplesPerCommits int
}

func (r report) regressions() int {
	n := 0
	for _, w := range r.rows {
		if w.slower || w.moreBytes || w.moreAllocs {
			n++
		}
	}
	return n
}

// compare compares the results of the base with the results of the head. Each benchmark
// must have count samples. It returns an error if there is nothing to compare.
func compare(base, head results, count int, l limits) (report, error) {
	rep := report{samplesPerCommits: count}
	if count < minCount {
		return rep, fmt.Errorf("a comparison needs %d or more samples of each benchmark, not %d", minCount, count)
	}
	if len(base) == 0 {
		return rep, errors.New("the base has no benchmark result")
	}
	if len(head) == 0 {
		return rep, errors.New("the head has no benchmark result")
	}
	for side, res := range map[string]results{"base": base, "head": head} {
		for name, s := range res {
			if len(s.ns) != count {
				return rep, fmt.Errorf("the %s has %d samples of %s, expected %d", side, len(s.ns), name, count)
			}
		}
	}
	for name, h := range head {
		b, ok := base[name]
		if !ok {
			rep.added = append(rep.added, name)
			continue
		}
		w := row{
			name:   name,
			baseNs: median(b.ns), headNs: median(h.ns), p: pHigher(b.ns, h.ns),
			baseBytes: median(b.bytes), headBytes: median(h.bytes),
			baseAllocs: median(b.allocs), headAllocs: median(h.allocs),
		}
		w.slower = above(w.baseNs, w.headNs, l.timePercent) && w.p < l.alpha
		w.moreBytes = above(w.baseBytes, w.headBytes, l.bytesPercent) && w.headBytes-w.baseBytes >= bytesFloor
		w.moreAllocs = above(w.baseAllocs, w.headAllocs, l.allocsPercent) && w.headAllocs-w.baseAllocs >= 1
		rep.rows = append(rep.rows, w)
	}
	for name := range base {
		if _, ok := head[name]; !ok {
			rep.removed = append(rep.removed, name)
		}
	}
	if len(rep.rows) == 0 {
		return rep, errors.New("no benchmark is in the base and in the head")
	}
	slices.SortFunc(rep.rows, func(a, b row) int { return strings.Compare(a.name, b.name) })
	slices.Sort(rep.added)
	slices.Sort(rep.removed)
	return rep, nil
}

// above reports whether head is more than percent above base. With a base of 0, each head
// above 0 is.
func above(base, head, percent float64) bool {
	return head > base*(1+percent/100)
}

func median(v []float64) float64 {
	s := slices.Sorted(slices.Values(v))
	n := len(s)
	return (s[(n-1)/2] + s[n/2]) / 2
}

// pHigher is the one-sided Mann-Whitney U test, computed exactly: the probability that
// samples with no difference give head a rank sum as high as the one that it has, or
// higher. Equal values get the mean of their ranks.
func pHigher(base, head []float64) float64 {
	all := slices.Sorted(slices.Values(append(slices.Clone(base), head...)))
	// Twice the rank, so that a mean rank is a whole number
	rank := func(v float64) int {
		first, _ := slices.BinarySearch(all, v)
		last := first
		for last+1 < len(all) && all[last+1] == v {
			last++
		}
		return first + last + 2
	}
	observed := 0
	for _, v := range head {
		observed += rank(v)
	}
	// ways[k][sum]: the number of sets of k values of all with this rank sum
	total := len(all) * (len(all) + 1)
	ways := make([][]float64, len(head)+1)
	for k := range ways {
		ways[k] = make([]float64, total+1)
	}
	ways[0][0] = 1
	for _, v := range all {
		r := rank(v)
		for k := len(head); k > 0; k-- {
			for sum := total; sum >= r; sum-- {
				ways[k][sum] += ways[k-1][sum-r]
			}
		}
	}
	high, sets := 0.0, 0.0
	for sum, n := range ways[len(head)] {
		sets += n
		if sum >= observed {
			high += n
		}
	}
	return high / sets
}

// change is the difference of head and base in percent, as text.
func change(base, head float64) string {
	switch {
	case base == head:
		return "0%"
	case base == 0:
		return "from 0"
	}
	return fmt.Sprintf("%+.1f%%", (head-base)/base*100)
}

func shortName(name string) string {
	return strings.Replace(strings.TrimPrefix(name, "dinis/"), " Benchmark", " ", 1)
}

func (r report) write(out io.Writer, l limits) {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "benchmark\tns/op base\thead\tchange\tp\tB/op base\thead\tchange\tallocs/op base\thead\tchange\tresult")
	for _, x := range r.rows {
		var bad []string
		if x.slower {
			bad = append(bad, "SLOWER")
		}
		if x.moreBytes {
			bad = append(bad, "MORE BYTES")
		}
		if x.moreAllocs {
			bad = append(bad, "MORE ALLOCATIONS")
		}
		result := "ok"
		if len(bad) > 0 {
			result = strings.Join(bad, ", ")
		}
		fmt.Fprintf(w, "%s\t%.4g\t%.4g\t%s\t%.3f\t%.0f\t%.0f\t%s\t%.0f\t%.0f\t%s\t%s\n",
			shortName(x.name), x.baseNs, x.headNs, change(x.baseNs, x.headNs), x.p,
			x.baseBytes, x.headBytes, change(x.baseBytes, x.headBytes),
			x.baseAllocs, x.headAllocs, change(x.baseAllocs, x.headAllocs), result)
	}
	_ = w.Flush()
	for _, name := range r.added {
		fmt.Fprintf(out, "new, only in the head (not compared): %s\n", shortName(name))
	}
	for _, name := range r.removed {
		fmt.Fprintf(out, "GONE, only in the base (not compared): %s\n", shortName(name))
	}
	fmt.Fprintf(out, "Medians of %d runs of each commit. Limits: ns/op +%g%% with p < %g, B/op +%g%%, allocs/op +%g%%.\n",
		r.samplesPerCommits, l.timePercent, l.alpha, l.bytesPercent, l.allocsPercent)
	fmt.Fprintf(out, "Compared: %d. New: %d. Gone: %d. Regressions: %d.\n",
		len(r.rows), len(r.added), len(r.removed), r.regressions())
}
