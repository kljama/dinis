# Development

This manual is for a person who changes the code of DINIS. Back to the [README](../README.md).

## Project structure

```
.
├── CHANGELOG.md          # The changes of each version, and what to do before an update
├── SECURITY.md           # How to report a vulnerability
├── main.go               # Entry point. Reads the flags and the environment variables, and connects the components.
├── Dockerfile            # Multi-stage build with an Alpine runtime image
├── .dockerignore         # The Docker build gets only go.mod, the Go files of this directory, and pkg/
├── docker-compose.yml    # DINIS, InfluxDB 3 Core, InfluxDB 3 Explorer, and Nginx
├── .env.example          # Template for the Docker Compose settings. Copy it to .env.
├── docker/
│   ├── influxdb3/        # Start script of the InfluxDB service. It sets the limits for the retention period.
│   └── nginx/            # Configuration of the Nginx reverse proxy. certs/ holds tls.crt and tls.key.
├── data/                 # Default directory for the data file and the state file
├── verify_e2e.py         # End-to-end API test script. CI runs it on the Compose stack.
├── scripts/              # Test scripts: the ICMP tests in a network namespace, the proxy headers of Nginx, the start script and the admin tokens of InfluxDB, the health check and the user of the DINIS container. go-line.sh raises the oldest permitted Go release. bench-compare.sh compares the benchmarks of two commits (benchgate/ has the limits).
├── docs/adr/             # Decisions about the project, with their reasons
├── tools/                # The versions of staticcheck and govulncheck for CI. A Go module of its own: DINIS has no dependency.
├── .github/workflows/    # CI: gofmt, go vet, staticcheck, govulncheck, tests with the race detector and for a 32-bit platform, configuration checks, end-to-end test, benchmarks of a pull request against its base. go-line.yml opens a pull request if the oldest permitted Go release has a vulnerability.
└── pkg/
    ├── influxdb/         # InfluxDB 3 exporter for line protocol, with batches. SQL queries for the long history windows.
    ├── network/          # CIDR parser, IP expansion, exclusion rules
    ├── pinger/           # ICMP sockets, probe engine, probe schedule for each host, UP and DOWN status
    ├── server/           # Coordinator for the engine, the discovery, and the storage. REST API, SSE, health check, metrics, CSV and configuration file.
    │   └── web_dist/     # Built-in web dashboard. fonts/ has the fonts Inter and JetBrains Mono with their licenses (SIL Open Font License 1.1).
    ├── store/            # Data file and state file with atomic writes, lock for one process
    └── timeseries/       # Latency history in memory, rollups, outlier detection
```
