package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// DINIS does not start with an access list that has an invalid item, or with a port that is
// not in the range of a port. It checks these values before it opens the data file: a start
// that DINIS refuses must not make or change the data file. Before, DINIS made the data
// directory and the data file, and then it stopped.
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
		// A port that no system has. Before, DINIS made the data file, and then it could
		// not listen. The last -port on the command line is the one that DINIS uses.
		{"port that is too large", []string{"-port", "65536"},
			"Invalid port (-port, DINIS_PORT): 65536 is not in the range 0 to 65535"},
		{"negative port", []string{"-port", "-1"},
			"Invalid port (-port, DINIS_PORT): -1 is not in the range 0 to 65535"},
		// A URL of InfluxDB that DINIS cannot use. Before, DINIS started, wrote the URL with
		// its password to the log, and stored no probe result. The message gives the cause and
		// not the URL.
		{"InfluxDB URL with no scheme", []string{"-influxdb-url", "dbuser:dbpass@influxdb3:8181"},
			"Invalid InfluxDB URL (-influxdb-url, INFLUXDB3_URL): it does not start with http:// or https://"},
		{"InfluxDB URL of only a space", []string{"-influxdb-url", " "},
			"Invalid InfluxDB URL (-influxdb-url, INFLUXDB3_URL): it does not start with http:// or https://"},
		{"InfluxDB URL with a # in the password", []string{"-influxdb-url", "http://dbuser:12#dbpass@influxdb3:8181"},
			"Invalid InfluxDB URL (-influxdb-url, INFLUXDB3_URL): it has a ? or a #"},
		{"InfluxDB URL with a / in the password", []string{"-influxdb-url", "http://dbuser:12/dbpass@influxdb3:8181"},
			"Invalid InfluxDB URL (-influxdb-url, INFLUXDB3_URL): it has an @ after a /"},
		{"InfluxDB URL with a space in the port", []string{"-influxdb-url", "http://dbuser:dbpass@influxdb3:81 81"},
			"Invalid InfluxDB URL (-influxdb-url, INFLUXDB3_URL): it has a character"},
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
			if strings.Contains(string(out), "dbuser") || strings.Contains(string(out), "dbpass") {
				t.Errorf("the log has the user name or the password of the InfluxDB URL: %s", out)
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

// runningDINIS is a DINIS process that a test started with startDINIS. url is the URL of
// its log line "Web Dashboard listening at ...". exited is closed when the process has
// ended; stopErr is then the result of the process.
type runningDINIS struct {
	t       *testing.T
	cmd     *exec.Cmd
	url     string
	logPath string
	exited  chan struct{}
	stopErr error
}

// startDINIS starts main in a new process with these arguments, and it waits for the line
// "Web Dashboard listening at ..." of the log. The process does not run after the test.
func startDINIS(t *testing.T, args ...string) *runningDINIS {
	t.Helper()
	return startDINISWithEnv(t, nil, args...)
}

// startDINISWithEnv is startDINIS for a process that also has these variables in its
// environment. Each item is "NAME=value".
func startDINISWithEnv(t *testing.T, env []string, args ...string) *runningDINIS {
	t.Helper()
	d := &runningDINIS{t: t, logPath: filepath.Join(t.TempDir(), "dinis.log"), exited: make(chan struct{})}
	logFile, err := os.Create(d.logPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { logFile.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	t.Cleanup(cancel)
	d.cmd = mainCommand(ctx, args...)
	d.cmd.Env = append(d.cmd.Env, env...)
	d.cmd.Stdout, d.cmd.Stderr = logFile, logFile
	if err := d.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		d.stopErr = d.cmd.Wait()
		close(d.exited)
	}()
	// The test waits for the end of the process: the process must not write to the
	// directory of the test while the test removes it.
	t.Cleanup(func() {
		_ = d.cmd.Process.Kill()
		<-d.exited
	})

	for deadline := time.Now().Add(10 * time.Second); d.url == ""; {
		select {
		case <-d.exited:
			t.Fatalf("DINIS stopped before it listened (%v): %s", d.stopErr, d.output())
		case <-time.After(50 * time.Millisecond):
		}
		if d.url = loggedURL(d.output()); d.url == "" && time.Now().After(deadline) {
			t.Fatalf("the log has no line \"Web Dashboard listening at\" after 10 seconds: %s", d.output())
		}
	}
	return d
}

// output returns the log of the process.
func (d *runningDINIS) output() string {
	raw, _ := os.ReadFile(d.logPath)
	return string(raw)
}

// get sends a GET request to the URL of the log line, with this path. It returns the status
// and the body of the answer.
func (d *runningDINIS) get(path string) (int, string) {
	d.t.Helper()
	client := &http.Client{Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	resp, err := client.Get(d.url + path)
	if err != nil {
		select {
		case <-d.exited:
			d.t.Fatalf("DINIS wrote the URL %s to the log, and then it stopped (%v): %s", d.url, d.stopErr, d.output())
		case <-time.After(2 * time.Second):
			d.t.Fatalf("DINIS runs, but the URL of its log line does not answer (%v): %s", err, d.output())
		}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		d.t.Fatalf("GET %s%s: cannot read the answer: %v", d.url, path, err)
	}
	return resp.StatusCode, string(body)
}

// stop sends SIGTERM. DINIS must stop in the usual way, with the exit code 0. DINIS catches
// the signal before it starts to serve requests, so the signal cannot come too early after
// a request of the test.
func (d *runningDINIS) stop() {
	d.t.Helper()
	if err := d.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		d.t.Fatal(err)
	}
	select {
	case <-d.exited:
		if d.stopErr != nil {
			d.t.Errorf("expected DINIS to stop with the exit code 0, got %v: %s", d.stopErr, d.output())
		}
	case <-time.After(15 * time.Second):
		d.t.Errorf("DINIS did not stop in 15 seconds after SIGTERM: %s", d.output())
	}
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
			dataPath := filepath.Join(t.TempDir(), "dinis.json")
			if err := os.WriteFile(dataPath, []byte(noTargets), 0600); err != nil {
				t.Fatal(err)
			}
			d := startDINIS(t, "-host", tc.host, "-port", "0", "-data", dataPath)

			if status, _ := d.get("/api/health"); status != http.StatusOK {
				t.Errorf("GET %s/api/health: expected 200, got %d", d.url, status)
			}
			if !strings.HasPrefix(d.url, tc.wantURL) {
				t.Errorf("the log gives the URL %s, expected a URL that starts with %s", d.url, tc.wantURL)
			}
			d.stop()
		})
	}
}

// The flag -max-metric-hosts gives the limit of the latency history. A value outside the
// range of the setting (500 to 500000) becomes the nearest value in the range, and the log
// says it. The API and the data file then have the limit that DINIS uses.
//
// Before, DINIS saved the value of the flag as it was: with the flag 100, the API and the
// data file had 100, and the latency history used 500.
func TestStartBringsTheLimitOfTheFlagIntoItsRange(t *testing.T) {
	dataPath := filepath.Join(t.TempDir(), "dinis.json")
	if err := os.WriteFile(dataPath, []byte(noTargets), 0600); err != nil {
		t.Fatal(err)
	}
	d := startDINIS(t, "-host", "127.0.0.1", "-port", "0", "-data", dataPath, "-max-metric-hosts", "100")

	var settings struct {
		MaxMetricHosts int `json:"maxMetricHosts"`
	}
	status, body := d.get("/api/settings")
	if err := json.Unmarshal([]byte(body), &settings); status != http.StatusOK || err != nil || settings.MaxMetricHosts != 500 {
		t.Errorf("GET /api/settings: expected 200 and the limit 500, got %d, %v: %s", status, err, body)
	}
	// The limit that the latency history uses
	status, body = d.get("/metrics")
	limit := ""
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "dinis_history_hosts_max ") {
			limit = line
		}
	}
	if status != http.StatusOK || limit != "dinis_history_hosts_max 500" {
		t.Errorf("GET /metrics: expected 200 and the line \"dinis_history_hosts_max 500\", got %d and the line %q", status, limit)
	}
	if want := "-max-metric-hosts 100 is outside the range of maxMetricHosts (500 to 500000). DINIS uses 500."; !strings.Contains(d.output(), want) {
		t.Errorf("expected the log to have %q, got: %s", want, d.output())
	}

	d.stop()
	var saved struct {
		Settings struct {
			MaxMetricHosts int `json:"maxMetricHosts"`
		} `json:"settings"`
	}
	raw, err := os.ReadFile(dataPath)
	if err == nil {
		err = json.Unmarshal(raw, &saved)
	}
	if err != nil || saved.Settings.MaxMetricHosts != 500 {
		t.Errorf("expected the limit 500 in the data file, got %v: %s", err, raw)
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

// DINIS reads three numbers from the environment: DINIS_PORT, DINIS_MAX_METRIC_HOSTS and
// INFLUXDB3_RETENTION_DAYS. It checks each of them, unless the flag of the variable is on
// the command line. If it cannot read a value as a whole number, it does not start, and it
// says which variable is wrong. Before, DINIS used the default and said nothing: with
// INFLUXDB3_RETENTION_DAYS=365d, it used 60 days.
//
// DINIS stops before it opens the data file, as for an access list that is not valid.
func TestStartStopsForAnEnvironmentVariableThatIsNotAWholeNumber(t *testing.T) {
	cannotRead := func(key, value string) string {
		return fmt.Sprintf("Invalid environment variable %s: DINIS cannot read the value %q as a whole number (use only digits)", key, value)
	}
	for _, tc := range []struct {
		name string
		env  []string
		args []string
		want []string
	}{
		{"the port", []string{"DINIS_PORT=80a"}, nil,
			[]string{cannotRead("DINIS_PORT", "80a")}},
		{"the limit of hosts", []string{"DINIS_MAX_METRIC_HOSTS=10k"}, nil,
			[]string{cannotRead("DINIS_MAX_METRIC_HOSTS", "10k")}},
		// DINIS checks the retention days also while the InfluxDB export is off
		{"the retention days", []string{"INFLUXDB3_RETENTION_DAYS=365d"}, nil,
			[]string{cannotRead("INFLUXDB3_RETENTION_DAYS", "365d")}},
		{"a number with a space before it", []string{"DINIS_PORT= 8080"}, nil,
			[]string{cannotRead("DINIS_PORT", " 8080")}},
		{"a number that is too large", []string{"DINIS_PORT=99999999999999999999"}, nil,
			[]string{`Invalid environment variable DINIS_PORT: the value "99999999999999999999" is too large for DINIS`}},
		{"two variables", []string{"DINIS_MAX_METRIC_HOSTS=10k", "INFLUXDB3_RETENTION_DAYS=60d"}, nil,
			[]string{cannotRead("DINIS_MAX_METRIC_HOSTS", "10k"), cannotRead("INFLUXDB3_RETENTION_DAYS", "60d")}},
		// A flag on the command line is first only for its own variable
		{"the flag of another number", []string{"DINIS_PORT=80a"}, []string{"-max-metric-hosts", "2000"},
			[]string{cannotRead("DINIS_PORT", "80a")}},
		{"the flag of one of two variables", []string{"DINIS_PORT=80a", "DINIS_MAX_METRIC_HOSTS=10k"}, []string{"-port", "0"},
			[]string{cannotRead("DINIS_MAX_METRIC_HOSTS", "10k")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := filepath.Join(t.TempDir(), "data")
			// The host is an address for documentation (RFC 5737), which a system does not
			// have. If a later change makes main accept the value, DINIS goes on: it makes
			// the data file, and then it cannot listen on this host and stops, before it
			// starts the probes (TestStartStopsIfItCannotListen). On a system that has this
			// address, or that permits a listener on each address, DINIS would run until
			// the test stops it after 10 seconds.
			args := append([]string{"-host", "192.0.2.1", "-data", filepath.Join(dataDir, "dinis.json")}, tc.args...)

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := mainCommand(ctx, args...)
			cmd.Env = append(cmd.Env, tc.env...)
			out, err := cmd.CombinedOutput()

			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 {
				t.Fatalf("expected the exit code 1, got %v: %s", err, out)
			}
			for _, want := range tc.want {
				if !strings.Contains(string(out), want) {
					t.Errorf("expected the message %q, got: %s", want, out)
				}
			}
			if lines := strings.Count(string(out), "Invalid environment variable"); lines != len(tc.want) {
				t.Errorf("expected %d line(s) about an environment variable, got %d: %s", len(tc.want), lines, out)
			}
			if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
				entries, _ := os.ReadDir(dataDir)
				t.Errorf("the start that DINIS refused made the data directory, with %d entries", len(entries))
			}
		})
	}
}

// A start with numbers in the environment works as before. DINIS uses the number of a
// variable, and it uses the default for a variable that is empty (Docker Compose gives DINIS
// an empty DINIS_MAX_METRIC_HOSTS by default). The value of a flag on the command line is
// first: DINIS does not use the variable of that flag, so a wrong value in that variable
// does not stop the start.
func TestStartUsesTheNumbersOfTheEnvironment(t *testing.T) {
	// The InfluxDB URL is on the loopback address. DINIS has no targets in this test, so it
	// has no probe results to write to InfluxDB.
	const influxURL = "INFLUXDB3_URL=http://127.0.0.1:9"
	for _, tc := range []struct {
		name          string
		env           []string
		args          []string
		wantHosts     int    // maxMetricHosts of GET /api/settings
		wantRetention string // in the log line of the InfluxDB export
	}{
		{"each variable has a whole number",
			[]string{"DINIS_PORT=0", "DINIS_MAX_METRIC_HOSTS=2000", influxURL, "INFLUXDB3_RETENTION_DAYS=30"}, nil,
			2000, "retention: 30 days"},
		{"the variables of the limit and of the retention days are empty",
			[]string{"DINIS_MAX_METRIC_HOSTS=", influxURL, "INFLUXDB3_RETENTION_DAYS="}, []string{"-port", "0"},
			10000, "retention: not set, 7 days for a new database)"},
		{"the flags are on the command line, and their variables have wrong values",
			[]string{"DINIS_PORT=80a", "DINIS_MAX_METRIC_HOSTS=10k", influxURL, "INFLUXDB3_RETENTION_DAYS=365d"},
			[]string{"-port", "0", "-max-metric-hosts", "3000", "-influxdb-retention-days", "90"},
			3000, "retention: 90 days"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataPath := filepath.Join(t.TempDir(), "dinis.json")
			if err := os.WriteFile(dataPath, []byte(noTargets), 0600); err != nil {
				t.Fatal(err)
			}
			d := startDINISWithEnv(t, tc.env, append([]string{"-host", "127.0.0.1", "-data", dataPath}, tc.args...)...)

			if status, _ := d.get("/api/health"); status != http.StatusOK {
				t.Errorf("GET %s/api/health: expected 200, got %d", d.url, status)
			}
			// Each row gives the port 0, in the variable or in the flag: DINIS listens on a
			// free port, not on its default port
			if strings.HasSuffix(d.url, ":8080") {
				t.Errorf("the log gives the URL %s, expected a free port and not the default port 8080", d.url)
			}
			var settings struct {
				MaxMetricHosts int `json:"maxMetricHosts"`
			}
			status, body := d.get("/api/settings")
			if err := json.Unmarshal([]byte(body), &settings); status != http.StatusOK || err != nil || settings.MaxMetricHosts != tc.wantHosts {
				t.Errorf("GET /api/settings: expected 200 and the limit %d, got %d, %v: %s", tc.wantHosts, status, err, body)
			}
			if !strings.Contains(d.output(), tc.wantRetention) {
				t.Errorf("expected the log to have %q, got: %s", tc.wantRetention, d.output())
			}
			if strings.Contains(d.output(), "Invalid environment variable") {
				t.Errorf("DINIS started, but its log has a line about a wrong environment variable: %s", d.output())
			}
			d.stop()
		})
	}
}

// The log line of the InfluxDB export gives the address, but not the user name and the
// password of the URL. Before, each start wrote the password to the log.
func TestStartDoesNotLogThePasswordOfTheInfluxDBURL(t *testing.T) {
	dataPath := filepath.Join(t.TempDir(), "dinis.json")
	if err := os.WriteFile(dataPath, []byte(noTargets), 0600); err != nil {
		t.Fatal(err)
	}
	d := startDINISWithEnv(t, []string{"INFLUXDB3_URL=http://dbuser:dbpass%2F1@127.0.0.1:9/influx"},
		"-host", "127.0.0.1", "-port", "0", "-data", dataPath)
	d.stop()
	if want := "InfluxDB export enabled -> http://127.0.0.1:9/influx (bucket: dinis"; !strings.Contains(d.output(), want) {
		t.Errorf("expected the log to have %q, got: %s", want, d.output())
	}
	if strings.Contains(d.output(), "dbuser") || strings.Contains(d.output(), "dbpass") {
		t.Errorf("the log has the user name or the password of the InfluxDB URL: %s", d.output())
	}
}

// DINIS shows its flags with their defaults for -h and for a flag that it cannot read. The
// defaults must not have the secrets of the environment: in a container, this text goes to
// the log. Before, it had the two tokens and the InfluxDB URL.
func TestTheListOfTheFlagsHasNoSecrets(t *testing.T) {
	for _, args := range [][]string{{"-h"}, {"-port", "80a"}, {"-no-such-flag"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := mainCommand(ctx, args...)
			cmd.Env = append(cmd.Env, "INFLUXDB3_URL=http://dbuser:secret-url@influxdb3:8181",
				"INFLUXDB3_TOKEN=secret-influxdb", "DINIS_API_TOKEN=secret-api")
			out, _ := cmd.CombinedOutput()
			for _, name := range []string{"-influxdb-url", "-influxdb-token", "-api-token"} {
				if !strings.Contains(string(out), name) {
					t.Errorf("expected the list of the flags with %s, got: %s", name, out)
				}
			}
			if i := strings.Index(string(out), "secret-"); i >= 0 {
				t.Errorf("the list of the flags has a secret: %.60q", string(out)[i:])
			}
		})
	}
}

// The secrets come from the environment, and a flag on the command line is first, also with
// an empty value.
func TestStartUsesTheSecretsOfTheEnvironment(t *testing.T) {
	sent := make(chan string, 10)
	influx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only the history query. The request for the retention period comes before it.
		if body, _ := io.ReadAll(r.Body); !strings.Contains(string(body), `"db":"_internal"`) {
			sent <- r.Header.Get("Authorization")
		}
		_, _ = w.Write([]byte("[]"))
	}))
	defer influx.Close()
	env := []string{"INFLUXDB3_URL=" + influx.URL, "INFLUXDB3_TOKEN=token-of-env", "DINIS_API_TOKEN=api-of-env"}
	const history = "/api/hosts/192.0.2.9/history?window=24h"

	for _, tc := range []struct {
		name       string
		args       []string
		wantStatus int
		wantSent   string // the Authorization header of the request to InfluxDB
	}{
		{"environment", nil, http.StatusUnauthorized, ""},
		{"no API token on the command line", []string{"-api-token", ""}, http.StatusOK, "Bearer token-of-env"},
		{"InfluxDB token on the command line", []string{"-api-token", "", "-influxdb-token", "token-of-flag"},
			http.StatusOK, "Bearer token-of-flag"},
		{"no InfluxDB token on the command line", []string{"-influxdb-token", "", "-api-token", ""}, http.StatusOK, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataPath := filepath.Join(t.TempDir(), "dinis.json")
			if err := os.WriteFile(dataPath, []byte(noTargets), 0600); err != nil {
				t.Fatal(err)
			}
			d := startDINISWithEnv(t, env, append([]string{"-host", "127.0.0.1", "-port", "0", "-data", dataPath}, tc.args...)...)
			status, body := d.get(history)
			if status != tc.wantStatus {
				t.Errorf("expected the status %d, got %d: %s", tc.wantStatus, status, body)
			}
			if status == http.StatusOK {
				select {
				case got := <-sent:
					if got != tc.wantSent {
						t.Errorf("expected DINIS to send %q to InfluxDB, got %q", tc.wantSent, got)
					}
				default:
					t.Error("DINIS sent no request to InfluxDB")
				}
			}
			d.stop()
		})
	}
}

// -version shows the version with each environment. DINIS does not start with -version, so
// it does not check the variables.
func TestVersionWorksWithAWrongEnvironmentVariable(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := mainCommand(ctx, "-version")
	cmd.Env = append(cmd.Env, "DINIS_PORT=80a")
	out, err := cmd.CombinedOutput()
	if want := "DINIS ICMP Network Monitor v" + version; err != nil || !strings.Contains(string(out), want) {
		t.Errorf("expected the exit code 0 and the text %q, got %v: %s", want, err, out)
	}
}

// The two limits of the range are ports that DINIS accepts. With the port 0, the system
// gives DINIS a free port.
func TestCheckPort(t *testing.T) {
	for port, ok := range map[int]bool{-1: false, 0: true, 1: true, 8080: true, 65535: true, 65536: false} {
		if err := checkPort(port); (err == nil) != ok {
			t.Errorf("checkPort(%d) = %v; expected that DINIS accepts the port: %v", port, err, ok)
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
