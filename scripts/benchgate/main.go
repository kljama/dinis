// Command benchgate compares the benchmark results of two commits and fails on a
// regression. scripts/bench-compare.sh runs the benchmarks and calls it.
//
// It exists because benchstat, the usual tool for such a comparison, only reports: it has
// no limits and no exit status for a regression. A gate on its output would read a text
// or CSV format and would add the modules of golang.org/x/perf. This program uses only the
// standard library.
//
// Exit status: 0 for no regression, 1 for a regression, 2 if there is no valid comparison
// (a file with no result, a failed benchmark, a missing sample).
package main

import (
	"flag"
	"fmt"
	"io"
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
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 2 {
		fmt.Fprintln(stderr, "usage: benchgate -count N [flags] BASE-RESULTS HEAD-RESULTS")
		return 2
	}

	results := make([]results, 2)
	for i, path := range flags.Args() {
		f, err := os.Open(path)
		if err != nil {
			fmt.Fprintln(stderr, "benchgate:", err)
			return 2
		}
		results[i], err = parse(f)
		_ = f.Close()
		if err != nil {
			fmt.Fprintf(stderr, "benchgate: %s: %v\n", path, err)
			return 2
		}
	}

	report, err := compare(results[0], results[1], *count, l)
	if err != nil {
		fmt.Fprintln(stderr, "benchgate:", err)
		return 2
	}
	report.write(stdout, l)
	if report.regressions() > 0 {
		return 1
	}
	return 0
}
