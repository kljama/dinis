package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// output gives the output of "go test -bench" with one line for each value of ns.
func output(name string, bytes, allocs int, ns ...float64) string {
	var b strings.Builder
	b.WriteString("goos: linux\npkg: dinis/pkg/x\n")
	for _, v := range ns {
		fmt.Fprintf(&b, "%s \t 100\t %g ns/op\t %d B/op\t %d allocs/op\n", name, v, bytes, allocs)
	}
	b.WriteString("PASS\n")
	return b.String()
}

var (
	steady = []float64{100, 101, 99, 102, 100}
	// slower by 50%, no overlap with steady
	slower = []float64{150, 151, 149, 152, 150}
	// median 50% above steady, but the two sets overlap: noise
	noisy = []float64{99, 150, 100, 151, 152}
	// 10% slower: significant, but below the limit
	slightly = []float64{110, 111, 109, 112, 110}
)

// gate runs benchgate on two texts.
func gate(t *testing.T, base, head string, flags ...string) (status int, stdout, stderr string) {
	t.Helper()
	dir := t.TempDir()
	paths := []string{filepath.Join(dir, "base"), filepath.Join(dir, "head")}
	for i, text := range []string{base, head} {
		if err := os.WriteFile(paths[i], []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var out, errs strings.Builder
	status = run(append(append([]string{"-count", "5"}, flags...), paths...), &out, &errs)
	return status, out.String(), errs.String()
}

func TestGate(t *testing.T) {
	a := output("BenchmarkA", 1000, 10, steady...)
	other := output("BenchmarkB", 0, 0, steady...)
	for _, c := range []struct {
		name, base, head string
		status           int
		want             string // in the output
	}{
		{"same results", a, a, 0, "Regressions: 0."},
		{"slower", a, output("BenchmarkA", 1000, 10, slower...), 1, "SLOWER"},
		{"a higher median with overlap is noise", a, output("BenchmarkA", 1000, 10, noisy...), 0, "+50.0%"},
		{"slower, below the limit", a, output("BenchmarkA", 1000, 10, slightly...), 0, "+10.0%"},
		{"faster", output("BenchmarkA", 1000, 10, slower...), a, 0, "-33.3%"},
		{"more bytes", a, output("BenchmarkA", 1200, 10, steady...), 1, "MORE BYTES"},
		{"bytes below the limit", a, output("BenchmarkA", 1090, 10, steady...), 0, "Regressions: 0."},
		{"few bytes more than zero", other, output("BenchmarkB", 63, 0, steady...), 0, "Regressions: 0."},
		{"64 bytes more than zero", other, output("BenchmarkB", 64, 0, steady...), 1, "MORE BYTES"},
		{"more allocations", a, output("BenchmarkA", 1000, 11, steady...), 1, "MORE ALLOCATIONS"},
		{"one allocation more than zero", other, output("BenchmarkB", 0, 1, steady...), 1, "MORE ALLOCATIONS"},
		{"allocations below the limit", output("BenchmarkA", 1000, 100, steady...), output("BenchmarkA", 1000, 105, steady...), 0, "Regressions: 0."},
		{"one of two is worse", a + other, a + output("BenchmarkB", 0, 2, steady...), 1, "Compared: 2. New: 0. Gone: 0. Regressions: 1."},
		{"a new benchmark is reported", a, a + other, 0, "new, only in the head (not compared): pkg/x B"},
		{"a benchmark that is gone is reported", a + other, a, 0, "GONE, only in the base (not compared): pkg/x B"},
		{"the same name in another package is another benchmark", a + other,
			a + strings.ReplaceAll(other, "pkg/x", "pkg/y"), 0, "Compared: 1. New: 1. Gone: 1."},
	} {
		t.Run(c.name, func(t *testing.T) {
			status, out, errs := gate(t, c.base, c.head)
			if status != c.status || !strings.Contains(out, c.want) {
				t.Errorf("status %d, expected %d with %q\n%s%s", status, c.status, c.want, out, errs)
			}
		})
	}
}

// The gate must never pass without a comparison.
func TestGateWithoutValidData(t *testing.T) {
	a := output("BenchmarkA", 1000, 10, steady...)
	other := output("BenchmarkB", 0, 0, steady...)
	for _, c := range []struct {
		name, base, head, want string
	}{
		{"empty base", "", a, "the base has no benchmark result"},
		{"empty head", a, "", "the head has no benchmark result"},
		{"only PASS lines", "PASS\n", "PASS\n", "the base has no benchmark result"},
		{"nothing in common", a, other, "no benchmark is in the base and in the head"},
		{"a failed benchmark", a, a + "--- FAIL: BenchmarkC\n", "a benchmark failed"},
		{"a failed sub-benchmark", a, a + "    --- FAIL: BenchmarkC/x\n", "a benchmark failed"},
		{"a failed package", a, a + "FAIL\n", "a benchmark failed"},
		{"a missing sample", a, output("BenchmarkA", 1000, 10, steady[1:]...), "the head has 4 samples"},
		{"a missing sample of a new benchmark", a, a + output("BenchmarkB", 0, 0, 1), "the head has 1 samples"},
		{"a line that is cut", a, a + "BenchmarkC \t\n", "cannot read the result"},
		{"a value that is not a number", a, a + "BenchmarkC 1 x ns/op\n", "cannot read the result"},
		{"no -benchmem", a, a + "BenchmarkC 1 5 ns/op\n", "has no B/op"},
	} {
		t.Run(c.name, func(t *testing.T) {
			status, out, errs := gate(t, c.base, c.head)
			if status != 2 || !strings.Contains(errs, c.want) {
				t.Errorf("status %d, expected 2 with %q\n%s%s", status, c.want, out, errs)
			}
		})
	}
}

func TestGateArguments(t *testing.T) {
	a := output("BenchmarkA", 1000, 10, steady...)
	if status, _, errs := gate(t, a, a, "-count", "4"); status != 2 || !strings.Contains(errs, "5 or more samples") {
		t.Errorf("-count 4: status %d, %s", status, errs)
	}
	var out, errs strings.Builder
	for _, args := range [][]string{{}, {"-count", "5", "one"}, {"-count", "5", "no file", "no file"}, {"-no-such-flag"}} {
		if status := run(args, &out, &errs); status != 2 {
			t.Errorf("%q: status %d, expected 2", args, status)
		}
	}
	if status, _, _ := gate(t, a, output("BenchmarkA", 1000, 10, slower...), "-time-percent", "60"); status != 0 {
		t.Errorf("-time-percent 60: status %d, expected 0", status)
	}
}

func TestPValue(t *testing.T) {
	for _, c := range []struct {
		name       string
		base, head []float64
		want       float64
	}{
		{"all higher: 1 of C(10,5)", steady, slower, 1.0 / 252},
		{"all lower", slower, steady, 1},
		{"all equal", []float64{1, 1, 1}, []float64{1, 1, 1}, 1},
		// ranks 1 to 4: the head has 2 and 4. The sets {2,4} and {3,4} reach 6.
		{"mixed", []float64{1, 3}, []float64{2, 4}, 2.0 / 6},
		// the head has the ranks of 2 and 2: mean rank 3. 3 of 6 sets reach 6.
		{"ties", []float64{1, 2}, []float64{2, 2}, 3.0 / 6},
	} {
		if got := pHigher(c.base, c.head); math.Abs(got-c.want) > 1e-12 {
			t.Errorf("%s: p = %v, expected %v", c.name, got, c.want)
		}
	}
}

func TestMedian(t *testing.T) {
	if got := median([]float64{5, 1, 3}); got != 3 {
		t.Errorf("median of 3 values: %v", got)
	}
	if got := median([]float64{4, 1, 3, 2}); got != 2.5 {
		t.Errorf("median of 4 values: %v", got)
	}
}
