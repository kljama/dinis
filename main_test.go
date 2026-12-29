package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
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
			out, err := mainCommand(ctx, args...).CombinedOutput()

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

// mainCommand returns the command that runs main with these arguments in a new process.
// The new process is this test binary: there, TestRefusedStartDoesNotMakeTheDataFile calls
// main (see the start of that test).
func mainCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRefusedStartDoesNotMakeTheDataFile$")
	// The new process gets no DINIS_ variable from the environment of the test
	cmd.Env = []string{
		"DINIS_TEST_MAIN_ARGS=" + strings.Join(args, "\n"),
		"DINIS_TEST_MAIN_PARENT=" + strconv.Itoa(os.Getpid()),
	}
	// Do not wait for a process that DINIS started and that still has the output open
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

// noTargets is a data file without CIDRs. A DINIS process that starts with it sends no
// probes.
const noTargets = `{"cidrs":[]}`

// loggedURL returns the first URL of the line "Web Dashboard listening at ..." in the log of
// DINIS. It returns "" if the log does not have the complete line.
func loggedURL(log string) string {
	const mark = "Web Dashboard listening at "
	i := strings.Index(log, mark)
	if i < 0 {
		return ""
	}
	line, _, complete := strings.Cut(log[i+len(mark):], "\n")
	if !complete {
		return ""
	}
	url, _, _ := strings.Cut(line, " ")
	return url
}

// DINIS listens on the address of -host. An IPv6 address can have brackets or not. Before,
// DINIS made the listen address as host:port: "-host ::1" gave "::1:8080", and DINIS
// stopped with "too many colons in address".
//
// The line "Web Dashboard listening at ..." of the log gives the address. DINIS must write
// it only when the listener is open, and with the port of the listener. The test starts
// DINIS with the port 0, reads the URL from the line, and sends a request to it. Before,
// DINIS wrote the line before it opened the listener, and the line gave the port 0.
func TestStartListensOnTheHost(t *testing.T) {
	for _, tc := range []struct {
		name, host, wantURL string
	}{
		{"IPv4 address", "127.0.0.1", "http://127.0.0.1:"},
		{"IPv6 address without brackets", "::1", "http://[::1]:"},
		{"IPv6 address with brackets", "[::1]", "http://[::1]:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(tc.host, ":") {
				probe, err := net.Listen("tcp", "[::1]:0")
				if err != nil {
					t.Skipf("this system has no IPv6 loopback address: %v", err)
				}
				probe.Close()
			}
			dir := t.TempDir()
			dataPath := filepath.Join(dir, "dinis.json")
			if err := os.WriteFile(dataPath, []byte(noTargets), 0600); err != nil {
				t.Fatal(err)
			}
			logPath := filepath.Join(dir, "dinis.log")
			logFile, err := os.Create(logPath)
			if err != nil {
				t.Fatal(err)
			}
			defer logFile.Close()
			output := func() string {
				raw, _ := os.ReadFile(logPath)
				return string(raw)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			cmd := mainCommand(ctx, "-host", tc.host, "-port", "0", "-data", dataPath)
			cmd.Stdout, cmd.Stderr = logFile, logFile
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			// exited is closed when the process has ended. stopErr is then its result.
			exited := make(chan struct{})
			var stopErr error
			go func() {
				stopErr = cmd.Wait()
				close(exited)
			}()
			// The process must not run after the test. The test waits for its end: the process
			// must not write to the directory of the test while the test removes it.
			defer func() {
				_ = cmd.Process.Kill()
				<-exited
			}()

			url := ""
			for deadline := time.Now().Add(10 * time.Second); url == ""; {
				select {
				case <-exited:
					t.Fatalf("DINIS stopped before it listened (%v): %s", stopErr, output())
				case <-time.After(50 * time.Millisecond):
				}
				if url = loggedURL(output()); url == "" && time.Now().After(deadline) {
					t.Fatalf("the log has no line \"Web Dashboard listening at\" after 10 seconds: %s", output())
				}
			}

			client := &http.Client{Timeout: 5 * time.Second}
			resp, err := client.Get(url + "/api/health")
			if err != nil {
				select {
				case <-exited:
					t.Fatalf("DINIS wrote the URL %s to the log, and then it stopped (%v): %s", url, stopErr, output())
				case <-time.After(2 * time.Second):
					t.Fatalf("DINIS runs, but the URL of its log line does not answer (%v): %s", err, output())
				}
			}
			resp.Body.Close()
			client.CloseIdleConnections()
			if resp.StatusCode != http.StatusOK {
				t.Errorf("GET %s/api/health: expected 200, got %d", url, resp.StatusCode)
			}
			if !strings.HasPrefix(url, tc.wantURL) {
				t.Errorf("the log gives the URL %s, expected a URL that starts with %s", url, tc.wantURL)
			}

			// SIGTERM stops DINIS in the usual way, with the exit code 0. DINIS catches the
			// signal before it starts to serve requests, so the signal cannot come too early.
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			select {
			case <-exited:
				if stopErr != nil {
					t.Errorf("expected DINIS to stop with the exit code 0, got %v: %s", stopErr, output())
				}
			case <-time.After(15 * time.Second):
				t.Errorf("DINIS did not stop in 15 seconds after SIGTERM: %s", output())
			}
		})
	}
}

// If DINIS cannot listen (here: another listener has the port), it stops with the exit code
// 1 and says why. It does not say that it listens, and it does not start the probe engine:
// DINIS opens the listener before it starts the monitoring. Before, DINIS started the
// monitoring, wrote "Web Dashboard listening at ..." to the log, and then it stopped.
func TestStartStopsIfItCannotListen(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	port := strconv.Itoa(busy.Addr().(*net.TCPAddr).Port)

	dataPath := filepath.Join(t.TempDir(), "dinis.json")
	if err := os.WriteFile(dataPath, []byte(noTargets), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := mainCommand(ctx, "-host", "127.0.0.1", "-port", port, "-data", dataPath).CombinedOutput()

	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("expected the exit code 1, got %v: %s", err, out)
	}
	if want := `Cannot listen on "127.0.0.1:` + port + `"`; !strings.Contains(string(out), want) {
		t.Errorf("expected the message %s, got: %s", want, out)
	}
	if strings.Contains(string(out), "listening at") {
		t.Errorf("DINIS said that it listens, but it could not listen: %s", out)
	}
	// Each line that Coordinator.Start writes about the probes has one of these texts
	for _, text := range []string{"ICMP probes use", "ICMP socket"} {
		if strings.Contains(string(out), text) {
			t.Errorf("DINIS started the probe engine before it opened the listener (a log line has %q): %s", text, out)
		}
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
