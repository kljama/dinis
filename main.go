package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"dinis/pkg/influxdb"
	"dinis/pkg/server"
	"dinis/pkg/store"
)

// version is the version of DINIS, or the next one with "-dev" between two versions. CI
// compares it with the first section of CHANGELOG.md.
const version = "2.0.0-dev"

// defaultRetentionDays is the retention period of a new InfluxDB database if the
// configuration has no value. An existing database then keeps its period.
const defaultRetentionDays = 7

func envOrDefault(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}

// envInt returns the whole number in the environment variable key. A variable that is not
// set or that is empty gives fallback. If DINIS cannot read the value as a whole number, or
// if the number does not fit an int, envInt returns fallback and an error. main does not
// start with such a variable, unless the flag of the variable is on the command line.
// Before, DINIS used fallback and said nothing: INFLUXDB3_RETENTION_DAYS=365d gave 60 days.
//
// The number of a value is the same as before. DINIS reads it with strconv.Atoi: digits,
// with a sign before them or not, always as a decimal number.
func envInt(key string, fallback int) (int, error) {
	val := os.Getenv(key)
	if val == "" {
		return fallback, nil
	}
	i, err := strconv.Atoi(val)
	switch {
	case err == nil:
		return i, nil
	case isWholeNumber(val):
		// strconv.Atoi reads each whole number that fits an int
		size := "large"
		if val[0] == '-' {
			size = "small"
		}
		return fallback, fmt.Errorf("the value %q is too %s for DINIS", val, size)
	default:
		return fallback, fmt.Errorf("DINIS cannot read the value %q as a whole number (use only digits)", val)
	}
}

// isWholeNumber reports if s has the form of a whole number for strconv.Atoi: one or more
// of the digits 0 to 9, with one sign before them or not. envInt does not use the kind of
// the error of strconv.Atoi for this: for a value such as 99999999999999999999abc, that
// error says "out of range", because the number is too large before the letters come.
func isWholeNumber(s string) bool {
	if s != "" && (s[0] == '+' || s[0] == '-') {
		s = s[1:]
	}
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// checkPort returns an error for a number that is not a port. The port 0 is permitted: the
// system then gives DINIS a free port.
func checkPort(port int) error {
	if port < 0 || port > 65535 {
		return fmt.Errorf("%d is not in the range 0 to 65535", port)
	}
	return nil
}

// envProblem is an environment variable whose value DINIS cannot read, with the name of the
// flag that gets its default from the variable.
type envProblem struct {
	flagName, key string
	err           error
}

// secretFlag is a flag whose value can be or have a secret, with the environment variable
// that gives its value if the flag is not on the command line.
type secretFlag struct {
	name, key string
	value     *string
}

// splitList returns the items of a list with commas, without the spaces around each item.
// An empty item is not an item: a comma at the end of a list does not make one.
func splitList(list string) []string {
	var items []string
	for _, item := range strings.Split(list, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items
}

// filterFlag returns the items of the list of an access filter (allowed hosts, allowed
// client IPs). A filter that is set must have an item. A value such as "," or " " has none:
// DINIS would start without the filter, and the operator would think that it is on.
func filterFlag(value string) ([]string, error) {
	items := splitList(value)
	if value != "" && len(items) == 0 {
		return nil, fmt.Errorf("the value %q has no item", value)
	}
	return items, nil
}

// listenAddress returns the address on which DINIS listens. An IPv6 address can have
// brackets or not: "::1" and "[::1]" give "[::1]:port". Before, DINIS made the address as
// host:port, and "-host ::1" stopped it with "too many colons in address".
//
// The address is different from host:port only for a host that has a colon and does not
// start with a bracket. Before, DINIS always stopped with such a host. Now the host gets
// brackets. The listener then refuses the address (for a host with a bracket in it, such
// as "::1]"), or it gets exactly this host: an IPv6 address works, and the listener looks
// for each other text as a name. For each other host, also a host that is not valid, the
// address is the same as before. So listenAddress never gives the listener another host
// than the value of the operator. (A first version removed a pair of brackets around each
// host. "[[]]" then gave "[]:port", which is an address with no host: all interfaces.)
func listenAddress(host string, port int) string {
	if strings.HasPrefix(host, "[") {
		return host + ":" + strconv.Itoa(port)
	}
	// net.JoinHostPort puts a host with a colon in brackets
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// listenerURL returns the text of the log line for the address of the listener. For a
// listener on one address, the text is the URL of that address. A listener on all
// interfaces has no address for a URL, so the text is the URL for a browser on this system.
func listenerURL(addr net.Addr) string {
	if tcp, ok := addr.(*net.TCPAddr); ok && tcp.IP.IsUnspecified() {
		return fmt.Sprintf("http://localhost:%d (all interfaces)", tcp.Port)
	}
	// In a URL, the % before the zone of an IPv6 address is %25
	return "http://" + strings.ReplaceAll(addr.String(), "%", "%25")
}

func main() {
	// A flag for a number gets its default from its environment variable (envInt). If DINIS
	// cannot read the value of the variable, intFlag keeps the problem: main decides after
	// flag.Parse, when it knows the flags of the command line.
	var envProblems []envProblem
	intFlag := func(name, key string, fallback int, usage string) *int {
		value, err := envInt(key, fallback)
		if err != nil {
			envProblems = append(envProblems, envProblem{flagName: name, key: key, err: err})
		}
		return flag.Int(name, value, usage)
	}

	// The flag package shows the default of each flag for -h and for a flag that it cannot
	// read, and in a container this text goes to the log. So a flag for a secret has no
	// default: main reads its environment variable after flag.Parse.
	var secrets []secretFlag
	secretStringFlag := func(name, key, usage string) *string {
		value := flag.String(name, "", usage)
		secrets = append(secrets, secretFlag{name: name, key: key, value: value})
		return value
	}

	portFlag := intFlag("port", "DINIS_PORT", 8080, "HTTP Web UI and API listen port (DINIS_PORT)")
	hostFlag := flag.String("host", envOrDefault("DINIS_HOST", "0.0.0.0"), "HTTP listen host address (DINIS_HOST)")
	dataFlag := flag.String("data", envOrDefault("DINIS_DATA", "data/dinis.json"), "Path to persistent JSON database file (DINIS_DATA)")
	staticFlag := flag.String("static", envOrDefault("DINIS_STATIC", ""), "Optional path to static web assets directory (DINIS_STATIC)")
	influxURLFlag := secretStringFlag("influxdb-url", "INFLUXDB3_URL", "InfluxDB 3 Core URL (INFLUXDB3_URL). Empty disables InfluxDB export.")
	influxBucketFlag := flag.String("influxdb-bucket", envOrDefault("INFLUXDB3_BUCKET", "dinis"), "InfluxDB bucket/database name (INFLUXDB3_BUCKET)")
	influxTokenFlag := secretStringFlag("influxdb-token", "INFLUXDB3_TOKEN", "InfluxDB auth token (INFLUXDB3_TOKEN)")
	influxRetentionFlag := intFlag("influxdb-retention-days", "INFLUXDB3_RETENTION_DAYS", defaultRetentionDays, "Retention period in days that DINIS sets on the InfluxDB database before it writes; 0 leaves the database unchanged. Without a value, only a new database gets the default (INFLUXDB3_RETENTION_DAYS)")
	apiTokenFlag := secretStringFlag("api-token", "DINIS_API_TOKEN", "Optional API authentication token for REST endpoints (DINIS_API_TOKEN)")
	allowedHostsFlag := flag.String("allowed-hosts", os.Getenv("DINIS_ALLOWED_HOSTS"), "Comma-separated list of allowed HTTP Host header values (DINIS_ALLOWED_HOSTS)")
	allowedClientIPsFlag := flag.String("allowed-client-ips", os.Getenv("DINIS_ALLOWED_CLIENT_IPS"), "Comma-separated list of allowed client IPs/CIDRs for Web UI and API access (DINIS_ALLOWED_CLIENT_IPS)")
	trustedProxiesFlag := flag.String("trusted-proxies", os.Getenv("DINIS_TRUSTED_PROXIES"), "Comma-separated list of trusted proxy IPs/CIDRs or preset ('docker'/'private') permitted to provide X-Forwarded-For/Host (DINIS_TRUSTED_PROXIES)")
	allowedOriginsFlag := flag.String("allowed-origins", os.Getenv("DINIS_ALLOWED_ORIGINS"), "Comma-separated list of origins of other web pages that can read the API in a browser (CORS) and change data; '*' accepts all origins (DINIS_ALLOWED_ORIGINS)")
	maxMetricHostsFlag := intFlag("max-metric-hosts", "DINIS_MAX_METRIC_HOSTS", 0, "Maximum hosts retained in the in-memory metric store, 500 to 500000; 0 keeps the stored setting (DINIS_MAX_METRIC_HOSTS)")
	versionFlag := flag.Bool("version", false, "Print version and exit")
	flag.Parse()

	if *versionFlag {
		fmt.Printf("DINIS ICMP Network Monitor v%s\n", version)
		os.Exit(0)
	}

	// DINIS does not start with an environment variable for a number whose value it cannot
	// read: it does not use the default in place of the value. It checks each of the three
	// variables, also the retention days while the InfluxDB export is off. The value of a
	// flag on the command line is first, so DINIS does not use the variable of such a flag,
	// and its value does not stop the start. As for the access lists below, a start that
	// DINIS refuses must not open or change the data file.
	onCommandLine := map[string]bool{}
	flag.Visit(func(f *flag.Flag) { onCommandLine[f.Name] = true })
	for _, secret := range secrets {
		if !onCommandLine[secret.name] {
			*secret.value = os.Getenv(secret.key)
		}
	}
	refused := false
	for _, problem := range envProblems {
		if !onCommandLine[problem.flagName] {
			log.Printf("[DINIS] Invalid environment variable %s: %v", problem.key, problem.err)
			refused = true
		}
	}
	if refused {
		os.Exit(1)
	}
	if err := checkPort(*portFlag); err != nil {
		log.Fatalf("[DINIS] Invalid port (-port, DINIS_PORT): %v", err)
	}

	// Check the access lists. DINIS does not start with a list that has an invalid
	// item, or with a filter that is set and has no item. A start that DINIS refuses must
	// not open or change the data file.
	allowedHosts, err := filterFlag(*allowedHostsFlag)
	if err != nil {
		log.Fatalf("[DINIS] Invalid allowed hosts (-allowed-hosts, DINIS_ALLOWED_HOSTS): %v", err)
	}
	allowedClientIPs, err := filterFlag(*allowedClientIPsFlag)
	if err == nil {
		err = server.CheckAllowedClientIPs(allowedClientIPs)
	}
	if err != nil {
		log.Fatalf("[DINIS] Invalid client IP filter (-allowed-client-ips, DINIS_ALLOWED_CLIENT_IPS): %v", err)
	}
	// These two lists give trust. A value with no item gives trust to no origin and to no
	// proxy, the same as no value.
	allowedOrigins := splitList(*allowedOriginsFlag)
	trustedProxies := splitList(*trustedProxiesFlag)
	if err := server.CheckTrustedProxies(trustedProxies); err != nil {
		log.Fatalf("[DINIS] Invalid trusted proxies (-trusted-proxies, DINIS_TRUSTED_PROXIES): %v", err)
	}

	// With a URL of InfluxDB that it cannot use, DINIS would start and store no probe result.
	// The error does not have the URL, because the URL can have a password.
	if *influxURLFlag != "" {
		if err := influxdb.CheckURL(*influxURLFlag); err != nil {
			log.Fatalf("[DINIS] Invalid InfluxDB URL (-influxdb-url, INFLUXDB3_URL): %v", err)
		}
	}

	// Resolve data directory
	dataPath, err := filepath.Abs(*dataFlag)
	if err != nil {
		log.Fatalf("Invalid data path: %v", err)
	}

	log.Printf("[DINIS] Starting ICMP Network Monitor v%s", version)
	log.Printf("[DINIS] Data store file: %s", dataPath)

	// Initialize persistent store
	st, err := store.NewStore(dataPath)
	if err != nil {
		log.Fatalf("[DINIS] Failed to initialize storage: %v", err)
	}
	defer st.Close()

	// The flag -max-metric-hosts replaces the saved setting, with a value in the range of
	// the setting. Zero keeps the saved setting.
	server.OverrideMaxMetricHosts(st, *maxMetricHostsFlag)

	// Initialize coordinator (ICMP Engine, CIDR manager)
	coord := server.NewCoordinator(st)

	// Wire optional InfluxDB exporter
	var influxWriter *influxdb.Writer
	if *influxURLFlag != "" {
		// Without a value, DINIS must not change an existing database: a smaller period makes
		// InfluxDB delete data
		retentionSet := onCommandLine["influxdb-retention-days"] || os.Getenv("INFLUXDB3_RETENTION_DAYS") != ""
		retention := ""
		if *influxRetentionFlag > 0 {
			retention = fmt.Sprintf("%dd", *influxRetentionFlag)
		}
		configuredDays := 0
		retentionText := fmt.Sprintf("%d days", *influxRetentionFlag)
		if retentionSet {
			configuredDays = *influxRetentionFlag
		} else {
			retentionText = fmt.Sprintf("not set, %d days for a new database", defaultRetentionDays)
		}
		influxCfg := influxdb.Config{
			URL:             *influxURLFlag,
			Bucket:          *influxBucketFlag,
			Token:           *influxTokenFlag,
			RetentionPeriod: retention,
			KeepExisting:    !retentionSet,
		}
		influxWriter = influxdb.NewWriter(influxCfg)
		// History windows over 2 hours come from InfluxDB; DINIS keeps no hour history in memory
		coord.SetInfluxDB(influxWriter, influxdb.NewQuerier(influxCfg), configuredDays)
		coord.SetProbeExporter(func(ip, alias, subnet string, latencyMs float64, success bool, ts time.Time) {
			influxWriter.WriteProbe(ip, alias, subnet, latencyMs, success, ts)
		})
		log.Printf("[DINIS] InfluxDB export enabled -> %s (bucket: %s, retention: %s)", influxdb.URLForLog(*influxURLFlag), *influxBucketFlag, retentionText)
	}

	// Initialize HTTP server
	srvHandler := server.NewServer(coord, *staticFlag)
	srvHandler.SetVersion(version)
	if *apiTokenFlag != "" {
		srvHandler.SetAPIToken(*apiTokenFlag)
		log.Println("[DINIS] API token authentication enabled for REST endpoints")
	}
	if len(allowedHosts) > 0 {
		srvHandler.SetAllowedHosts(allowedHosts)
		log.Printf("[DINIS] Allowed hosts configured: %v", allowedHosts)
	}
	if len(allowedOrigins) > 0 {
		srvHandler.SetAllowedOrigins(allowedOrigins)
		log.Printf("[DINIS] Allowed CORS origins configured: %v", allowedOrigins)
	}
	if len(allowedClientIPs) > 0 {
		if err := srvHandler.SetAllowedClientIPs(allowedClientIPs); err != nil {
			log.Fatalf("[DINIS] Invalid client IP filter (-allowed-client-ips, DINIS_ALLOWED_CLIENT_IPS): %v", err)
		}
		log.Printf("[DINIS] Client IP filter configured: %v", allowedClientIPs)
	}
	if len(trustedProxies) > 0 {
		if err := srvHandler.SetTrustedProxies(trustedProxies); err != nil {
			log.Fatalf("[DINIS] Invalid trusted proxies (-trusted-proxies, DINIS_TRUSTED_PROXIES): %v", err)
		}
		log.Printf("[DINIS] Trusted proxies configured: %v", trustedProxies)
	}

	// Open the listener before the monitoring starts. If DINIS cannot listen (another process
	// has the port, or the host is not an address of this system), it stops here: it sends no
	// probe, and it does not say that it listens.
	addr := listenAddress(*hostFlag, *portFlag)
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatalf("[DINIS] Cannot listen on %q (-host, DINIS_HOST, -port, DINIS_PORT): %v", addr, err)
	}

	// Catch SIGINT and SIGTERM before the monitoring starts. A signal that comes during the
	// start then stops DINIS in the usual way, with the final save.
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)

	coord.Start()
	if influxWriter != nil {
		defer influxWriter.Stop()
	}
	defer coord.Stop()

	httpServer := srvHandler.HTTPServer()
	// SSE streams never end by themselves; close them when the shutdown starts, so it does not
	// wait for open dashboards
	httpServer.RegisterOnShutdown(coord.CloseStreams)

	// Background HTTP server. The log line gives the address of the open listener, with its
	// real port (for example with -port 0).
	log.Printf("[DINIS] Web Dashboard listening at %s", listenerURL(listener.Addr()))
	go func() {
		if err := httpServer.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[DINIS] HTTP server failed: %v", err)
		}
	}()

	// Graceful shutdown on SIGINT / SIGTERM
	<-sigChan

	log.Println("[DINIS] Shutting down gracefully...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("[DINIS] HTTP shutdown error: %v", err)
	}

	log.Println("[DINIS] Service stopped.")
}
