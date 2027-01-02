// Command benchgate compares the benchmark results of two commits and fails on a
// regression. scripts/bench-compare.sh runs the benchmarks and calls it.
//
// It exists because benchstat, the usual tool for such a comparison, only reports: it has
// no limits and no exit status for a regression. A gate on its output would read a text
// or CSV format and would add the modules of golang.org/x/perf. This program uses only the
// standard library.
//
// Exit status: 0 if the head passes, 1 for a regression that no new line of the list of
// accepted regressions permits, a benchmark of the base that is gone with no new line in
// the list of removed benchmarks, a benchmark of the head that skips or has no result, or
// a line of the list of removed benchmarks for a benchmark that the head has, 2 if there
// is no valid comparison (a file with no result, a failed benchmark, a missing sample, a
// value that is no measurement, a limit that is no number, a list that cannot be read).
package main

import (
	"flag"
	"fmt"
	"io"
	"math"
	"os"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	l := defaultLimits
	flags := flag.NewFlagSet("benchgate", flag.ContinueOnError)
	flags.SetOutput(stderr)
	count := flags.Int("count", 0, "number of samples of each benchmark")
	flags.Float64Var(&l.timePercent, "time-percent", l.timePercent, "highest increase of ns/op in percent")
	flags.Float64Var(&l.alpha, "alpha", l.alpha, "an increase of ns/op counts only with a p-value below this")
	flags.Float64Var(&l.bytesPercent, "bytes-percent", l.bytesPercent, "highest increase of B/op in percent")
	flags.Float64Var(&l.allocsPercent, "allocs-percent", l.allocsPercent, "highest increase of allocs/op in percent")
	headRemoved := flags.String("removed", "", "list of benchmarks that are removed on purpose, of the head")
	baseRemoved := flags.String("removed-in-base", "", "the same list of the base: its lines do not count")
	headAccepted := flags.String("accepted", "", "list of regressions that are accepted, of the head")
	baseAccepted := flags.String("accepted-in-base", "", "the same list of the base: its lines do not count")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	for _, v := range []float64{l.timePercent, l.bytesPercent, l.allocsPercent} {
		if !isNumberFromZero(v) {
			fmt.Fprintf(stderr, "benchgate: %v is not a limit in percent\n", v)
			return 2
		}
	}
	if math.IsNaN(l.alpha) || l.alpha <= 0 || l.alpha > 1 {
		fmt.Fprintf(stderr, "benchgate: %v is not a limit for p\n", l.alpha)
		return 2
	}
	if flags.NArg() != 2 {
		fmt.Fprintln(stderr, "usage: benchgate -count N [flags] BASE-RESULTS HEAD-RESULTS")
		return 2
	}

	var ls lists
	for _, file := range []struct {
		path  string
		parse func(io.Reader) (reviewedList, error)
		list  *reviewedList
	}{
		{*headRemoved, parseRemovals, &ls.removed},
		{*baseRemoved, parseRemovals, &ls.removedBase},
		{*headAccepted, parseAccepted, &ls.accepted},
		{*baseAccepted, parseAccepted, &ls.acceptedBase},
	} {
		if file.path == "" {
			continue // the commit has no list
		}
		if err := readFile(file.path, func(r io.Reader) (err error) {
			*file.list, err = file.parse(r)
			return err
		}); err != nil {
			fmt.Fprintln(stderr, "benchgate:", err)
			return 2
		}
	}

	results := make([]results, 2)
	for i, path := range flags.Args() {
		if err := readFile(path, func(r io.Reader) (err error) {
			results[i], err = parse(r)
			return err
		}); err != nil {
			fmt.Fprintln(stderr, "benchgate:", err)
			return 2
		}
	}

	report, err := compare(results[0], results[1], *count, l, ls)
	if err != nil {
		fmt.Fprintln(stderr, "benchgate:", err)
		return 2
	}
	report.write(stdout, l)
	if !report.passes() {
		return 1
	}
	return 0
}

// readFile reads the file with read. An error of read gets the path.
func readFile(path string, read func(io.Reader) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if err := read(f); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}
