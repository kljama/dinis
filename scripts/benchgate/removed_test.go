package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// listFile writes a list of removed benchmarks into a temporary file.
func listFile(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bench-removed.txt")
	writeFile(t, path, text, 0600)
	return path
}

func TestGateWithAListOfRemovedBenchmarks(t *testing.T) {
	a := output("BenchmarkA", 1000, 10, steady...)
	b := output("BenchmarkB", 0, 0, steady...)
	sub1 := output("BenchmarkP/n=1", 0, 0, steady...)
	sub2 := output("BenchmarkP/n=2", 0, 0, steady...)
	// a parent that has a result of its own did not run a sub-benchmark
	parent := output("BenchmarkP", 0, 0, steady...)
	const line = "pkg/x B the package x has no B in 2.0.0\n"
	const subLines = "pkg/x P/n=1 smaller set\npkg/x P/n=2 smaller set\n"
	const gone = "GONE, in the base and not in the head (fails): pkg/x B"
	const wrong = "WRONG LINE in the list, the head has this benchmark (fails): pkg/x B"
	for _, c := range []struct {
		name               string
		base, head         string
		baseList, headList string
		status             int
		want               string // in the output
	}{
		{"a removal with a line", a + b, a, "", line, 0, "removed on purpose: pkg/x B: the package x has no B in 2.0.0"},
		{"the footer counts it", a + b, a, "", line, 0, "Gone: 0. Regressions: 0. Not measured: 0. Removed on purpose: 1. Wrong lines: 0."},
		{"a new name with a line for the old one", a + b, a + output("BenchmarkC", 0, 0, steady...), "", line, 0, "new, only in the head (not compared): pkg/x C"},
		{"a removal with no line", a + b, a, "", "# no line\n\n", 1, gone},
		{"a line for another package", a + b, a, "", "pkg/y B moved\n", 1, gone},
		{"a line does not permit a regression", a + b, output("BenchmarkA", 1000, 11, steady...), "", line, 1, "MORE ALLOCATIONS"},
		// The list is for a benchmark that the head no longer has, and for nothing else
		{"a line for a benchmark that runs", a + b, a + b, "", line, 1, wrong},
		{"a line for a benchmark that skips", a + b, a + "BenchmarkB\n--- SKIP: BenchmarkB\n", "", line, 1, wrong},
		{"a line for a benchmark that gives no result", a + b, a + "BenchmarkB\n", "", line, 1, wrong},
		{"a line for a benchmark that fails", a + b, a + "--- FAIL: BenchmarkB\n", "", line, 2, "a benchmark failed"},
		{"a line for a benchmark with a missing run", a + b, a + output("BenchmarkB", 0, 0, steady[1:]...), "", line, 2, "has 4 samples"},
		// A line counts only in the change that adds it
		{"an older line", a + b, a, line, line, 1, gone + " (the base has the same line in its list)"},
		{"an older line with a new reason", a + b, a, line, "pkg/x B removed again\n", 0, "Removed on purpose: 1."},
		{"an older line for a benchmark that is gone since then", a, a, line, line, 0, "Removed on purpose: 0. Wrong lines: 0."},
		{"an older line for a benchmark that is back", a, a + b, line, line, 1, wrong},
		// Sub-benchmarks
		{"one size less", a + sub1 + sub2, a + sub1, "", "pkg/x P/n=2 too slow\n", 0, "Removed on purpose: 1."},
		{"a line for a parent does not cover its sub-benchmarks", a + sub1, a, "", "pkg/x P gone\n", 1, "GONE, in the base and not in the head (fails): pkg/x P/n=1"},
		{"a parent that returns before its sub-benchmarks", a + sub1 + sub2, a + parent, "", subLines, 1, "GONE, in the base and not in the head (fails): pkg/x P/n=1"},
		{"a parent that skips", a + sub1 + sub2, a + "BenchmarkP\n--- SKIP: BenchmarkP\n", "", subLines, 1, "NOT MEASURED in the head, skipped or no result (fails): pkg/x P"},
		// A list that cannot be read is no list
		{"a line with no reason", a + b, a, "", "pkg/x B\n", 2, "line 1: expected a package, a name and a reason"},
		{"two lines for one benchmark", a + b, a, "", line + line, 2, "line 2: a second line for pkg/x B"},
		{"a wrong list in the base", a + b, a, "pkg/x\n", line, 2, "line 1: expected"},
	} {
		t.Run(c.name, func(t *testing.T) {
			status, out, errs := gate(t, c.base, c.head,
				"-removed", listFile(t, c.headList), "-removed-in-base", listFile(t, c.baseList))
			if status != c.status || !strings.Contains(out+errs, c.want) {
				t.Errorf("status %d, expected %d with %q\n%s%s", status, c.status, c.want, out, errs)
			}
		})
	}
	t.Run("a list that is not there", func(t *testing.T) {
		status, _, errs := gate(t, a, a, "-removed", filepath.Join(t.TempDir(), "none"))
		if status != 2 || !strings.Contains(errs, "no such file") {
			t.Errorf("status %d, expected 2\n%s", status, errs)
		}
	})
}

// A mistake in a list of this repository must show in each run of the tests.
func TestListOfTheRepository(t *testing.T) {
	same := output("BenchmarkA", 0, 0, steady...)
	for name, flag := range map[string]string{"../bench-removed.txt": "-removed", "../bench-accepted.txt": "-accepted"} {
		text, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if status, _, errs := gate(t, same, same, flag, listFile(t, string(text))); status != 0 {
			t.Errorf("%s: status %d\n%s", name, status, errs)
		}
	}
}

// The script reads the list of each commit. The fixture is the removal of a whole package
// with its benchmarks.
func TestScriptWithAListOfRemovedBenchmarks(t *testing.T) {
	const file, extra, list = "fixture_test.go", "old/old_test.go", "scripts/bench-removed.txt"
	const line = "fixture/old Old the package old is removed\n"
	oldPackage := "package old\n\nimport \"testing\"\n\nfunc BenchmarkOld(b *testing.B) {\n\tfor range b.N {\n\t}\n}\n"
	good := map[string]string{file: benchmarkFile("100", "64"), extra: oldPackage}
	withLine := map[string]string{file: good[file], extra: oldPackage, list: line}
	skips := strings.Replace(oldPackage, "\tfor range", "\tb.Skip()\n\tfor range", 1)
	exits := "package old\n\nimport (\n\t\"syscall\"\n\t\"testing\"\n)\n\nfunc BenchmarkOld(b *testing.B) {\n\tsyscall.Exit(0)\n}\n"
	for _, c := range []struct {
		name       string
		base, head map[string]string
		status     int
		want       string
	}{
		{"removed with a line", good, map[string]string{extra: "", list: line}, 0, "removed on purpose: fixture/old Old: the package old is removed"},
		{"removed with no line", good, map[string]string{extra: ""}, 1, "GONE, in the base and not in the head (fails): fixture/old Old"},
		{"removed with the line of an older change", withLine, map[string]string{extra: ""}, 1, "(the base has the same line in its list)"},
		{"a later change with an older line", map[string]string{file: good[file], list: line}, nil, 0, "Removed on purpose: 0."},
		{"a line, and the benchmark skips", good, map[string]string{extra: skips, list: line}, 1, "WRONG LINE in the list"},
		{"a line, and the benchmark ends the process", good, map[string]string{extra: exits, list: line}, 2, "did not run to their end"},
		{"a wrong list", good, map[string]string{extra: "", list: "fixture/old Old\n"}, 2, "expected a package, a name and a reason"},
	} {
		t.Run(c.name, func(t *testing.T) {
			status, out := script(t, c.base, c.head, "-time-percent=100000")
			if status != c.status || !strings.Contains(out, c.want) {
				t.Errorf("status %d, expected %d with %q\n%s", status, c.status, c.want, out)
			}
		})
	}
}
