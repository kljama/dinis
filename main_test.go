package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// DINIS does not start with an access list that has an invalid item. It checks the lists
// before it opens the data file: a start that DINIS refuses must not make or change the data
// file. Before, DINIS made the data directory and the data file, and then it stopped.
//
// main ends the process, so the test runs it in a new process: the test binary starts
// again, and this test calls main there.
func TestRefusedStartDoesNotMakeTheDataFile(t *testing.T) {
	if args := os.Getenv("DINIS_TEST_MAIN_ARGS"); args != "" {
		os.Args = append([]string{"dinis"}, strings.Split(args, "\n")...)
		main()
		return
	}

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"client IP filter", []string{"-allowed-client-ips", "192.168.1.0/24, 10.0.0.0/33"}, "Invalid client IP filter"},
		{"trusted proxies", []string{"-trusted-proxies", "docker,nonsense"}, "Invalid trusted proxies"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := filepath.Join(t.TempDir(), "data")
			args := append([]string{"-data", filepath.Join(dataDir, "dinis.json")}, tc.args...)

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRefusedStartDoesNotMakeTheDataFile$")
			// The new process gets no DINIS_ variable from the environment of the test
			cmd.Env = []string{"DINIS_TEST_MAIN_ARGS=" + strings.Join(args, "\n")}
			out, err := cmd.CombinedOutput()

			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 {
				t.Fatalf("expected the exit code 1, got %v: %s", err, out)
			}
			if !strings.Contains(string(out), tc.want) {
				t.Errorf("expected the message %q, got: %s", tc.want, out)
			}
			if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
				entries, _ := os.ReadDir(dataDir)
				t.Errorf("the start that DINIS refused made the data directory, with %d entries", len(entries))
			}
		})
	}
}
