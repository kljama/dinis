package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGateWithAListOfAcceptedRegressions(t *testing.T) {
	a := output("BenchmarkA", 1000, 10, steady...)
	b := output("BenchmarkB", 1000, 10, steady...)
	base := a + b
	// what is worse in the head
	slow := a + output("BenchmarkB", 1000, 10, slower...)
	bytes := a + output("BenchmarkB", 1200, 10, steady...)
	allocs := a + output("BenchmarkB", 1000, 11, steady...)
	both := a + output("BenchmarkB", 1200, 11, steady...)
	const ns = "pkg/x B ns/op the check of each address is new\n"
	const bop = "pkg/x B B/op one more field\n"
	const aop = "pkg/x B allocs/op one more field\n"
	const noEffect = "line of the accepted list with no effect: "
	for _, c := range []struct {
		name               string
		base, head         string
		baseList, headList string
		status             int
		want               []string // in the output
	}{
		{"slower", base, slow, "", ns, 0, []string{"ACCEPTED regression: pkg/x B ns/op +50.0%: the check of each address is new",
			"SLOWER (accepted)", "Regressions: 0.", "Accepted: 1."}},
		{"more bytes", base, bytes, "", bop, 0, []string{"ACCEPTED regression: pkg/x B B/op +20.0%: one more field", "MORE BYTES (accepted)"}},
		{"more allocations", base, allocs, "", aop, 0, []string{"ACCEPTED regression: pkg/x B allocs/op +10.0%: one more field"}},
		{"two values with two lines", base, both, "", bop + aop, 0, []string{"Accepted: 2."}},
		// A line is for one value of one benchmark
		{"a line for one of two values", base, both, "", bop, 1, []string{"MORE BYTES (accepted), MORE ALLOCATIONS", "Regressions: 1.", "Accepted: 1."}},
		{"a line for another value", base, allocs, "", ns, 1, []string{"MORE ALLOCATIONS", "Accepted: 0.", noEffect + "pkg/x B ns/op"}},
		{"a line for another benchmark", base, allocs, "", "pkg/x A allocs/op x\n", 1, []string{"MORE ALLOCATIONS", noEffect + "pkg/x A allocs/op"}},
		{"a line for another package", base, allocs, "", "pkg/y B allocs/op x\n", 1, []string{"MORE ALLOCATIONS"}},
		{"a line with no regression", base, base, "", ns, 0, []string{"Accepted: 0.", noEffect + "pkg/x B ns/op"}},
		// A line counts only in the change that adds it
		{"an older line", base, allocs, aop, aop, 1, []string{"MORE ALLOCATIONS", "not accepted, the base has the same line in its list: pkg/x B allocs/op"}},
		{"an older line with a new reason", base, allocs, aop, "pkg/x B allocs/op a second field\n", 0, []string{"Accepted: 1."}},
		{"an older line with nothing to accept", base, base, aop, aop, 0, []string{"Accepted: 0."}},
		// A line is only for a measured regression
		{"a skip", base, a + "BenchmarkB\n--- SKIP: BenchmarkB\n", "", ns, 1, []string{"NOT MEASURED", "Accepted: 0."}},
		{"no result", base, a + "BenchmarkB\n", "", ns, 1, []string{"NOT MEASURED", "Accepted: 0."}},
		{"a failed benchmark", base, slow + "--- FAIL: BenchmarkB\n", "", ns, 2, []string{"a benchmark failed"}},
		{"a missing run", base, a + output("BenchmarkB", 1000, 10, slower[1:]...), "", ns, 2, []string{"has 4 samples"}},
		{"a value that is no measurement", base, a + output("BenchmarkB", 1000, 10, 0, 0, 0, 0, 0), "", ns, 2, []string{"no measurement"}},
		{"a benchmark that is gone", base, a, "", ns + bop + aop, 1, []string{"GONE, in the base and not in the head (fails): pkg/x B"}},
		// A list that cannot be read is no list
		{"a line with no reason", base, base, "", "pkg/x B ns/op\n", 2, []string{"line 1: expected a package, a name, a value and a reason"}},
		{"a line with no value", base, base, "", "pkg/x B slower now\n", 2, []string{`line 1: "slower" is not ns/op, B/op or allocs/op`}},
		{"two lines for one value", base, base, "", ns + ns, 2, []string{"line 2: a second line for pkg/x B ns/op"}},
		{"a wrong list in the base", base, base, "pkg/x\n", ns, 2, []string{"line 1: expected"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			status, out, errs := gate(t, c.base, c.head,
				"-accepted", listFile(t, c.headList), "-accepted-in-base", listFile(t, c.baseList))
			for _, want := range c.want {
				if status != c.status || !strings.Contains(out+errs, want) {
					t.Errorf("status %d, expected %d with %q\n%s%s", status, c.status, want, out, errs)
				}
			}
		})
	}
	// Old lines that have nothing to do must not fill the report of each change
	t.Run("an older line is not reported", func(t *testing.T) {
		_, out, _ := gate(t, base, base, "-accepted", listFile(t, aop), "-accepted-in-base", listFile(t, aop))
		if strings.Contains(out, "pkg/x B allocs/op") {
			t.Errorf("the report names the line\n%s", out)
		}
	})
}

// The script reads the list of each commit, and the step summary shows what was accepted.
func TestScriptWithAListOfAcceptedRegressions(t *testing.T) {
	const file, list = "fixture_test.go", "scripts/bench-accepted.txt"
	const lines = "fixture Work B/op more work\nfixture Work allocs/op more work\n"
	good := map[string]string{file: benchmarkFile("100", "64")}
	more := func(listText string) map[string]string {
		return map[string]string{file: benchmarkFile("120", "64"), list: listText}
	}
	for _, c := range []struct {
		name       string
		base, head map[string]string
		status     int
		want       string // in the output and in the step summary
	}{
		{"accepted", good, more(lines), 0, "ACCEPTED regression: fixture Work allocs/op +20.0%: more work"},
		{"one value only", good, more("fixture Work B/op more work\n"), 1, "MORE BYTES (accepted), MORE ALLOCATIONS"},
		{"the line of an older change", map[string]string{file: good[file], list: lines}, more(lines), 1,
			"not accepted, the base has the same line in its list: fixture Work allocs/op"},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "summary")
			status, out := script(t, c.base, c.head, "-time-percent=100000", "GITHUB_STEP_SUMMARY="+path)
			summary, err := os.ReadFile(path)
			if status != c.status || err != nil || !strings.Contains(out, c.want) || !strings.Contains(string(summary), c.want) {
				t.Errorf("status %d, expected %d with %q\n%s\nsummary %q, error %v", status, c.status, c.want, out, summary, err)
			}
		})
	}

	// Another benchmark stays, so that there is something to compare when Work skips
	base := map[string]string{file: good[file], "other_test.go": "package fixture\n\nimport \"testing\"\n\n" +
		"func BenchmarkOther(b *testing.B) {\n\tfor range b.N {\n\t}\n}\n"}
	inWork := func(call string) map[string]string {
		text := strings.Replace(benchmarkFile("120", "64"), "b.ReportAllocs()", call, 1)
		return map[string]string{file: text, list: lines}
	}
	for _, c := range []struct {
		name   string
		head   map[string]string
		status int
		want   string
	}{
		{"a line and a skip", inWork("b.Skip()"), 1, "NOT MEASURED"},
		{"a line and a failure", inWork("b.Fatal()"), 2, "failed in the head"},
		{"a wrong list", more("fixture Work B/op\n"), 2, "expected a package, a name, a value and a reason"},
	} {
		t.Run(c.name, func(t *testing.T) {
			status, out := script(t, base, c.head, "-time-percent=100000")
			if status != c.status || !strings.Contains(out, c.want) {
				t.Errorf("status %d, expected %d with %q\n%s", status, c.status, c.want, out)
			}
		})
	}
}
