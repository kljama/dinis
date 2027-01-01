package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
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
	// skipped is true if a "--- SKIP" line names the benchmark, in one run or more.
	skipped bool
}

// measured reports whether the benchmark has results to compare.
func (s *samples) measured() bool { return !s.skipped && len(s.ns) > 0 }

// results has the samples of each benchmark that started. The key is the package and the
// name.
type results map[string]*samples

// parse reads the output of "go test -v -bench -benchmem" with one CPU. With -v, each
// benchmark that starts prints its name, and a benchmark that skips prints "--- SKIP".
// Without -v, a skip prints nothing.
func parse(r io.Reader) (results, error) {
	res := results{}
	pkg := ""
	get := func(name string) *samples {
		key := pkg + " " + name
		if res[key] == nil {
			res[key] = &samples{}
		}
		return res[key]
	}
	scanner := bufio.NewScanner(r)
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		line := scanner.Text()
		if name, ok := strings.CutPrefix(line, "pkg: "); ok {
			pkg = name
			continue
		}
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(line, "FAIL") || strings.HasPrefix(trimmed, "--- FAIL") {
			return nil, fmt.Errorf("a benchmark failed: %q", line)
		}
		if name, ok := strings.CutPrefix(trimmed, "--- SKIP: "); ok {
			get(name).skipped = true
			continue
		}
		if !strings.HasPrefix(line, "Benchmark") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 1 && line == fields[0] { // it started
			get(line)
			continue
		}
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
			v, ok := values[unit]
			if !ok {
				return nil, fmt.Errorf("the result %q has no %s", line, unit)
			}
			// Each comparison with NaN is false, so it would pass. A benchmark can have 0
			// B/op and 0 allocs/op, but it cannot take no time.
			if !isNumberFromZero(v) || (unit == "ns/op" && v == 0) {
				return nil, fmt.Errorf("the result %q has a value that is no measurement", line)
			}
		}
		s := get(fields[0])
		s.ns = append(s.ns, values["ns/op"])
		s.bytes = append(s.bytes, values["B/op"])
		s.allocs = append(s.allocs, values["allocs/op"])
	}
	// A benchmark with sub-benchmarks starts and has no result of its own
	for name, s := range res {
		if len(s.ns) == 0 && !s.skipped && hasSubBenchmarks(res, name) {
			delete(res, name)
		}
	}
	return res, scanner.Err()
}

func isNumberFromZero(v float64) bool { return v >= 0 && !math.IsInf(v, 1) }

func hasSubBenchmarks(res results, name string) bool {
	for other := range res {
		if strings.HasPrefix(other, name+"/") {
			return true
		}
	}
	return false
}

// unmeasured gives the names of the benchmarks that started and have nothing to compare,
// sorted.
func (r results) unmeasured() []string {
	var names []string
	for name, s := range r {
		if !s.measured() {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// row is the comparison of one benchmark.
type row struct {
	name                   string
	baseNs, headNs, p      float64
	baseBytes, headBytes   float64
	baseAllocs, headAllocs float64
	// The values that are worse than their limit: regressed has the ones that fail,
	// accepted the ones that a new line of the list of accepted regressions permits.
	regressed, accepted []string
}

// medians gives the medians of one value, of the base and of the head.
func (r row) medians(value string) (base, head float64) {
	switch value {
	case "ns/op":
		return r.baseNs, r.headNs
	case "B/op":
		return r.baseBytes, r.headBytes
	}
	return r.baseAllocs, r.headAllocs
}

type report struct {
	rows           []row
	added, removed []string // removed: gone, and no line of the list permits it
	notMeasured    []string // in the head
	// onPurpose: gone, and a line that this change adds to the list permits it. wrongLines:
	// the list of the head names a benchmark that the head still has. Both are sorted keys.
	onPurpose, wrongLines []string
	unused                []string // new lines for regressions that nothing needs, sorted
	lists                 lists
	samplesPerCommits     int
}

func (r report) regressions() int {
	n := 0
	for _, w := range r.rows {
		if len(w.regressed) > 0 {
			n++
		}
	}
	return n
}

// passes reports whether the head has no regression that fails, no benchmark that is gone
// or not measured, and no wrong line in the list of removed benchmarks.
func (r report) passes() bool {
	return r.regressions() == 0 && len(r.removed) == 0 && len(r.notMeasured) == 0 && len(r.wrongLines) == 0
}

// compare compares the results of the base with the results of the head. Each measured
// benchmark must have count samples. It returns an error if there is nothing to compare.
func compare(base, head results, count int, l limits, ls lists) (report, error) {
	rep := report{samplesPerCommits: count, notMeasured: head.unmeasured(), lists: ls}
	if count < minCount {
		return rep, fmt.Errorf("a comparison needs %d or more samples of each benchmark, not %d", minCount, count)
	}
	for _, side := range []struct {
		name string
		res  results
	}{{"base", base}, {"head", head}} {
		unmeasured := side.res.unmeasured()
		if len(unmeasured) == len(side.res) {
			why := ""
			if len(unmeasured) > 0 {
				why = " (skipped or no result: " + shortNames(unmeasured) + ")"
			}
			return rep, fmt.Errorf("the %s has no benchmark result%s", side.name, why)
		}
		for name, s := range side.res {
			if s.measured() && len(s.ns) != count {
				return rep, fmt.Errorf("the %s has %d samples of %s, expected %d", side.name, len(s.ns), name, count)
			}
		}
	}
	used := map[string]bool{} // lines of the list of accepted regressions
	for name, h := range head {
		if !h.measured() {
			continue
		}
		b, ok := base[name]
		if !ok || !b.measured() {
			rep.added = append(rep.added, name)
			continue
		}
		w := row{
			name:   name,
			baseNs: median(b.ns), headNs: median(h.ns), p: pHigher(b.ns, h.ns),
			baseBytes: median(b.bytes), headBytes: median(h.bytes),
			baseAllocs: median(b.allocs), headAllocs: median(h.allocs),
		}
		worse := map[string]bool{
			"ns/op":     above(w.baseNs, w.headNs, l.timePercent) && w.p < l.alpha,
			"B/op":      above(w.baseBytes, w.headBytes, l.bytesPercent) && w.headBytes-w.baseBytes >= bytesFloor,
			"allocs/op": above(w.baseAllocs, w.headAllocs, l.allocsPercent) && w.headAllocs-w.baseAllocs >= 1,
		}
		for _, value := range values {
			if !worse[value] {
				continue
			}
			key := shortName(name) + " " + value
			if permits(ls.accepted, ls.acceptedBase, key) {
				w.accepted = append(w.accepted, value)
				used[key] = true
			} else {
				w.regressed = append(w.regressed, value)
			}
		}
		rep.rows = append(rep.rows, w)
	}
	for key := range ls.accepted {
		if !used[key] && permits(ls.accepted, ls.acceptedBase, key) {
			rep.unused = append(rep.unused, key)
		}
	}
	// A benchmark that the head has in any way, also one that skips, is not removed
	for name := range head {
		if _, listed := ls.removed[shortName(name)]; listed {
			rep.wrongLines = append(rep.wrongLines, name)
		}
	}
	for name, b := range base {
		if _, ok := head[name]; ok || !b.measured() {
			continue
		}
		if permits(ls.removed, ls.removedBase, shortName(name)) && !parentRunsNothing(base, head, name) {
			rep.onPurpose = append(rep.onPurpose, name)
		} else {
			rep.removed = append(rep.removed, name)
		}
	}
	if len(rep.rows) == 0 {
		return rep, errors.New("no benchmark is in the base and in the head")
	}
	slices.SortFunc(rep.rows, func(a, b row) int { return strings.Compare(a.name, b.name) })
	for _, names := range [][]string{rep.added, rep.removed, rep.onPurpose, rep.wrongLines, rep.unused} {
		slices.Sort(names)
	}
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

func shortNames(names []string) string {
	short := make([]string, len(names))
	for i, name := range names {
		short[i] = shortName(name)
	}
	return strings.Join(short, ", ")
}

func (r report) write(out io.Writer, l limits) {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "benchmark\tns/op base\thead\tchange\tp\tB/op base\thead\tchange\tallocs/op base\thead\tchange\tresult")
	words := map[string]string{"ns/op": "SLOWER", "B/op": "MORE BYTES", "allocs/op": "MORE ALLOCATIONS"}
	for _, x := range r.rows {
		var bad []string
		for _, value := range values {
			if slices.Contains(x.regressed, value) {
				bad = append(bad, words[value])
			}
			if slices.Contains(x.accepted, value) {
				bad = append(bad, words[value]+" (accepted)")
			}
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
	accepted := 0
	for _, x := range r.rows {
		for _, value := range x.accepted {
			base, head := x.medians(value)
			fmt.Fprintf(out, "ACCEPTED regression: %s %s %s: %s\n", shortName(x.name), value,
				change(base, head), r.lists.accepted[shortName(x.name)+" "+value])
			accepted++
		}
		for _, value := range x.regressed {
			if key := shortName(x.name) + " " + value; older(r.lists.accepted, r.lists.acceptedBase, key) {
				fmt.Fprintf(out, "not accepted, the base has the same line in its list: %s\n", key)
			}
		}
	}
	for _, key := range r.unused {
		fmt.Fprintf(out, "line of the accepted list with no effect: %s\n", key)
	}
	for _, name := range r.onPurpose {
		fmt.Fprintf(out, "removed on purpose: %s: %s\n", shortName(name), r.lists.removed[shortName(name)])
	}
	for _, name := range r.removed {
		why := ""
		if older(r.lists.removed, r.lists.removedBase, shortName(name)) {
			why = " (the base has the same line in its list)"
		}
		fmt.Fprintf(out, "GONE, in the base and not in the head (fails): %s%s\n", shortName(name), why)
	}
	for _, name := range r.notMeasured {
		fmt.Fprintf(out, "NOT MEASURED in the head, skipped or no result (fails): %s\n", shortName(name))
	}
	for _, name := range r.wrongLines {
		fmt.Fprintf(out, "WRONG LINE in the list, the head has this benchmark (fails): %s\n", shortName(name))
	}
	fmt.Fprintf(out, "Medians of %d runs of each commit. Limits: ns/op +%g%% with p < %g, B/op +%g%%, allocs/op +%g%%.\n",
		r.samplesPerCommits, l.timePercent, l.alpha, l.bytesPercent, l.allocsPercent)
	fmt.Fprintf(out, "Compared: %d. New: %d. Gone: %d. Regressions: %d. Not measured: %d. Removed on purpose: %d. Wrong lines: %d. Accepted: %d.\n",
		len(r.rows), len(r.added), len(r.removed), r.regressions(), len(r.notMeasured), len(r.onPurpose), len(r.wrongLines), accepted)
}
