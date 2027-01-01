package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The tests of scripts/bench-compare.sh run the script in a small repository of its own,
// with a copy of this program.

const fixtureBenchmark = `package fixture

import "testing"

var sink []byte

func work(n, size int) {
	for range n {
		sink = make([]byte, size)
	}
}

func BenchmarkWork(b *testing.B) {
	b.ReportAllocs()
	for range b.N {
		work(ROUNDS, SIZE)
	}
}
`

func benchmarkFile(rounds, size string) string {
	return strings.NewReplacer("ROUNDS", rounds, "SIZE", size).Replace(fixtureBenchmark)
}

// script makes a repository with one commit for the base and one for the head, runs
// bench-compare.sh and gives its exit status and output. A file with no text is deleted.
func script(t *testing.T, base, head map[string]string, gateFlags string) (int, string) {
	t.Helper()
	repo := t.TempDir()
	env := append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
		// The other packages of "go test ./..." run at the same time
		"GOFLAGS=-p=1 -buildvcs=false", "GOWORK=off",
		"BENCH_COUNT=5", "BENCH_TIME=200x", "BENCH_GATE_FLAGS="+gateFlags, "GITHUB_STEP_SUMMARY=")
	command := func(name string, args ...string) (string, error) {
		cmd := exec.Command(name, args...)
		cmd.Dir, cmd.Env = repo, env
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	write := func(path, text string) {
		path = filepath.Join(repo, path)
		if text == "" {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			return
		}
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(files map[string]string) {
		for path, text := range files {
			write(path, text)
		}
		for _, args := range [][]string{{"add", "-A"}, {"commit", "--allow-empty", "-m", "x"}} {
			if out, err := command("git", args...); err != nil {
				t.Fatalf("git %s: %v\n%s", args, err, out)
			}
		}
	}

	if out, err := command("git", "init", "-q"); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	write("go.mod", "module fixture\n\ngo 1.24\n")
	for _, path := range []string{"scripts/bench-compare.sh", "scripts/benchgate/main.go", "scripts/benchgate/gate.go"} {
		text, err := os.ReadFile(filepath.Join("..", "..", path))
		if err != nil {
			t.Fatal(err)
		}
		write(path, string(text))
	}
	commit(base)
	commit(head)

	out, err := command("bash", "scripts/bench-compare.sh", "HEAD^", "HEAD")
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), out
	}
	if err != nil {
		t.Fatal(err)
	}
	return 0, out
}

func TestScript(t *testing.T) {
	const file = "fixture_test.go"
	good := map[string]string{file: benchmarkFile("100", "64")}
	// The times of this small benchmark are not stable, above all while other tests run.
	// Only the case "slower" looks at them.
	const noTimeLimit = "-time-percent=100000"
	for _, c := range []struct {
		name       string
		base, head map[string]string
		flags      string
		status     int
		want       string
	}{
		{"same code", good, nil, noTimeLimit, 0, "Compared: 1. New: 0. Gone: 0. Regressions: 0."},
		{"more allocations", good, map[string]string{file: benchmarkFile("120", "64")}, noTimeLimit, 1, "MORE BYTES, MORE ALLOCATIONS"},
		{"slower", good, map[string]string{file: benchmarkFile("2000", "64")}, "-allocs-percent=100000 -bytes-percent=100000", 1, "SLOWER"},
		{"build error of the head", good, map[string]string{file: "package fixture\nbroken"}, "", 2, "found broken"},
		{"build error of the base", map[string]string{file: "package fixture\nbroken"}, good, "", 2, "found broken"},
		{"a benchmark fails", good, map[string]string{file: benchmarkFile("100", "64") + "\nfunc BenchmarkFails(b *testing.B) { b.Fatal(\"no\") }\n"},
			"", 2, "The benchmarks of fixture failed in the head"},
		{"a benchmark panics", good, map[string]string{file: benchmarkFile("100", "64") + "\nfunc BenchmarkPanics(b *testing.B) { panic(\"no\") }\n"},
			"", 2, "The benchmarks of fixture failed in the head"},
		{"no benchmark left", good, map[string]string{file: "package fixture\n"}, "", 2, "the head has no benchmark result"},
		{"no test file left", good, map[string]string{file: "", "fixture.go": "package fixture\n"}, "", 2, "the head has no benchmark result"},
	} {
		t.Run(c.name, func(t *testing.T) {
			status, out := script(t, c.base, c.head, c.flags)
			if status != c.status || !strings.Contains(out, c.want) {
				t.Errorf("status %d, expected %d with %q\n%s", status, c.status, c.want, out)
			}
		})
	}
}
