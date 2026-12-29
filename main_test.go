package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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
	// The new process has the process ID of this test and the arguments of main in its
	// environment. It calls main only if this test is its parent. A DINIS_TEST_MAIN_ARGS
	// variable that comes from another place (for example the shell of a developer) does
	// not start main in the test process.
	if parent := os.Getenv("DINIS_TEST_MAIN_PARENT"); parent != "" {
		// A process with this variable starts no more processes: it calls main, or it
		// stops here.
		args := os.Getenv("DINIS_TEST_MAIN_ARGS")
		if parent != strconv.Itoa(os.Getppid()) || args == "" {
			t.Fatalf("DINIS_TEST_MAIN_PARENT is %q, the parent of this process is %d, and DINIS_TEST_MAIN_ARGS is %q. This test sets the two variables for the process that it starts. Remove them from the environment.", parent, os.Getppid(), args)
		}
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
		// A filter that is set and has no item. Before, DINIS started without the client IP
		// filter, and the log said that the filter was configured.
		{"client IP filter with no item", []string{"-allowed-client-ips", ","},
			`Invalid client IP filter (-allowed-client-ips, DINIS_ALLOWED_CLIENT_IPS): the value "," has no item`},
		{"client IP filter of only a space", []string{"-allowed-client-ips", " "},
			`Invalid client IP filter (-allowed-client-ips, DINIS_ALLOWED_CLIENT_IPS): the value " " has no item`},
		{"allowed hosts with no item", []string{"-allowed-hosts", " , "},
			`Invalid allowed hosts (-allowed-hosts, DINIS_ALLOWED_HOSTS): the value " , " has no item`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := filepath.Join(t.TempDir(), "data")
			// If a later change makes main accept the list, DINIS starts in the new process.
			// It then listens only on the loopback address, on a free port, and the test
			// stops it after 10 seconds.
			args := append([]string{"-host", "127.0.0.1", "-port", "0", "-data", filepath.Join(dataDir, "dinis.json")}, tc.args...)

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRefusedStartDoesNotMakeTheDataFile$")
			// The new process gets no DINIS_ variable from the environment of the test
			cmd.Env = []string{
				"DINIS_TEST_MAIN_ARGS=" + strings.Join(args, "\n"),
				"DINIS_TEST_MAIN_PARENT=" + strconv.Itoa(os.Getpid()),
			}
			// Do not wait for a process that DINIS started and that still has the output open
			cmd.WaitDelay = 2 * time.Second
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

// The lists of the two access filters (allowed hosts, allowed client IPs) use filterFlag. A
// filter that is set must have an item: a value such as "," or " " is an error. An empty
// value is a filter that is not set.
func TestFilterFlag(t *testing.T) {
	for _, tc := range []struct {
		value   string
		items   int
		wantErr bool
	}{
		{"", 0, false},
		{"a", 1, false},
		{"a, b,", 2, false},
		{",a", 1, false},
		{"*,", 1, false},
		{",", 0, true},
		{" ", 0, true},
		{" , ,", 0, true},
		// strings.TrimSpace also removes a tab (U+0009), a line end and a no-break space
		{"\u0009", 0, true},
		{"\n", 0, true},
		{"\u00a0", 0, true},
		{" ,\u0009,\u00a0", 0, true},
		// It does not remove a zero-width space, so this value has one item. As a client IP,
		// CheckAllowedClientIPs refuses the item. In the list of hosts, the item keeps the
		// filter on.
		{"\u200b", 1, false},
	} {
		items, err := filterFlag(tc.value)
		if (err != nil) != tc.wantErr || len(items) != tc.items {
			t.Errorf("filterFlag(%q) = %q, %v; expected %d item(s) and an error: %v", tc.value, items, err, tc.items, tc.wantErr)
		}
		if err != nil && !strings.Contains(err.Error(), "has no item") {
			t.Errorf("filterFlag(%q): expected the error to say that the value has no item, got: %v", tc.value, err)
		}
	}
}

// The four lists of main (allowed hosts, allowed origins, client IPs, trusted proxies) use
// splitList. It removes the spaces around each item, and it removes an empty item: a comma
// at the end of a list does not make an item.
func TestSplitList(t *testing.T) {
	for _, tc := range []struct {
		list string
		want []string
	}{
		{"a", []string{"a"}},
		{"a, b", []string{"a", "b"}},
		{" a , b\n", []string{"a", "b"}},
		{"a,,b", []string{"a", "b"}},
		{"a,", []string{"a"}},
		{",", nil},
		{" ", nil},
		{"", nil},
	} {
		got := splitList(tc.list)
		if len(got) != len(tc.want) {
			t.Errorf("splitList(%q) = %q, expected %q", tc.list, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("splitList(%q) = %q, expected %q", tc.list, got, tc.want)
				break
			}
		}
	}
}
