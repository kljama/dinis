package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// extraFile is a second test file of the fixture, with more benchmarks.
func extraFile(imports, code string) string {
	return "package fixture\n\nimport (\n\t\"testing\"\n" + imports + ")\n\n" + code
}

const fixtureSubBenchmarks = `func BenchmarkSub(b *testing.B) {
	for _, name := range []string{"first", "second"} {
		b.Run(name, func(b *testing.B) {
			SKIP
			for range b.N {
				work(1, 64)
			}
		})
	}
}
`

// A benchmark that does not run must not pass as one that is fast.
func TestScriptFailsForABenchmarkThatIsNotMeasured(t *testing.T) {
	// The name sorts after fixture_test.go, so the benchmarks of this file run last
	const file, extra = "fixture_test.go", "zextra_test.go"
	good := map[string]string{file: benchmarkFile("100", "64")}
	other := func(body string) string {
		return extraFile("", "func BenchmarkOther(b *testing.B) {\n"+body+"\n\tfor range b.N {\n\t\twork(1, 64)\n\t}\n}\n")
	}
	two := map[string]string{file: good[file], extra: other("")}
	subs := func(skip string) string {
		return extraFile("", strings.Replace(fixtureSubBenchmarks, "SKIP", skip, 1))
	}
	withSubs := map[string]string{file: good[file], extra: subs("")}
	const notMeasured = "NOT MEASURED in the head, skipped or no result (fails): "
	for _, c := range []struct {
		name       string
		base, head map[string]string
		status     int
		want       string
	}{
		{"removed", two, map[string]string{extra: ""}, 1, "GONE, in the base and not in the head (fails): fixture Other"},
		{"skips", two, map[string]string{extra: other(`b.Skip("no")`)}, 1, notMeasured + "fixture Other"},
		{"skips after its loop", two, map[string]string{extra: other(`defer b.Skip("no")`)}, 1, notMeasured + "fixture Other"},
		{"a sub-benchmark skips", withSubs,
			map[string]string{extra: subs("if name == \"second\" {\n\t\t\t\tb.SkipNow()\n\t\t\t}")}, 1, notMeasured + "fixture Sub/second"},
		{"skips in the base and in the head", map[string]string{file: good[file], extra: other(`b.Skip("no")`)}, nil, 1,
			notMeasured + "fixture Other"},
		{"ends its goroutine", good, map[string]string{extra: extraFile("\t\"runtime\"\n",
			"func BenchmarkExit(b *testing.B) {\n\truntime.Goexit()\n}\n")}, 2, "has a value that is no measurement"},
		{"calls os.Exit(0)", good, map[string]string{extra: extraFile("\t\"os\"\n",
			"func BenchmarkExit(b *testing.B) {\n\tos.Exit(0)\n}\n")}, 2, "unexpected call to os.Exit(0)"},
		{"ends the process", good, map[string]string{extra: extraFile("\t\"syscall\"\n",
			"func BenchmarkExit(b *testing.B) {\n\tsyscall.Exit(0)\n}\n")}, 2, "did not run to their end"},
		{"a new package runs no benchmark", good, map[string]string{"other/other_test.go": extraFile("",
			"func TestMain(*testing.M) {}\n\nfunc BenchmarkOther(b *testing.B) {}\n")}, 2, "did not run to their end"},
	} {
		t.Run(c.name, func(t *testing.T) {
			status, out := script(t, c.base, c.head, "-time-percent=100000")
			if status != c.status || !strings.Contains(out, c.want) {
				t.Errorf("status %d, expected %d with %q\n%s", status, c.status, c.want, out)
			}
		})
	}
}

// Exit status 1 is for a regression only.
func TestScriptWithoutAValidRun(t *testing.T) {
	good := map[string]string{"fixture_test.go": benchmarkFile("100", "64")}
	for _, count := range []string{"x", "0", "-1", "08", "5 5"} {
		t.Run("BENCH_COUNT="+count, func(t *testing.T) {
			status, out := script(t, good, nil, "", "BENCH_COUNT="+count)
			if status != 2 || !strings.Contains(out, "BENCH_COUNT must be") {
				t.Errorf("status %d, expected 2\n%s", status, out)
			}
		})
	}
	t.Run("the step summary cannot be written", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "no such directory", "summary")
		status, out := script(t, good, nil, "-time-percent=100000", "GITHUB_STEP_SUMMARY="+path)
		if status != 2 || !strings.Contains(out, "Cannot write the step summary") {
			t.Errorf("status %d, expected 2\n%s", status, out)
		}
	})
	t.Run("the step summary has the report", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "summary")
		status, out := script(t, good, nil, "-time-percent=100000", "GITHUB_STEP_SUMMARY="+path)
		summary, err := os.ReadFile(path)
		if status != 0 || err != nil || !strings.Contains(string(summary), "Compared: 1.") {
			t.Errorf("status %d, expected 0; summary %q, error %v\n%s", status, summary, err, out)
		}
	})
}

func TestScriptWithASpaceInThePathOfItsFiles(t *testing.T) {
	good := map[string]string{"fixture_test.go": benchmarkFile("100", "64")}
	dir := filepath.Join(t.TempDir(), "with space")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	status, out := script(t, good, nil, "-time-percent=100000", "TMPDIR="+dir)
	if status != 0 || !strings.Contains(out, "Compared: 1.") {
		t.Errorf("status %d, expected 0 with a comparison\n%s", status, out)
	}
}
