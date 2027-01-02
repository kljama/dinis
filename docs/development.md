# Development

This manual is for a person who changes the code of DINIS. Back to the [README](../README.md).

## Requirements

Linux, `git` and Go (refer to [Prerequisites](../README.md#prerequisites) in the README). The test scripts for Docker also need Docker, Docker Compose and `jq`. DINIS uses only the standard library of Go.

## Build

```bash
go build -o dinis .
docker build -t dinis .
```

To run your changes in the Compose stack, use `docker compose up -d --build`.

## Tests

```bash
go test ./...
go vet ./...
gofmt -l .
go tool -modfile=tools/go.mod staticcheck ./...
go tool -modfile=tools/go.mod govulncheck ./...
```

- `gofmt -l .` must show no file.
- `go test` includes `scripts/doccheck`: it fails if a relative link or an anchor in a Markdown file has no target.
- The two `go tool` commands download the tools the first time.

Some tests need more than `go test`:

| Command | What it tests | It needs |
|---|---|---|
| `scripts/netns-test.sh` | The probe engine with real ICMP sockets | `unshare`, `ip`, and a permission to make user namespaces |
| `scripts/nginx-headers-test.sh` | The headers and the access log of Nginx | Docker |
| `scripts/influxdb3-start-test.sh` | The start script of InfluxDB | Docker |
| `scripts/influxdb3-token-test.sh` | The admin tokens of InfluxDB | Docker |
| `scripts/docker-health-test.sh <image>` | The health check of the DINIS image | Docker |
| `scripts/docker-user-test.sh` | The user of the DINIS container, and an update from a version that ran as root | Docker |
| `python3 verify_e2e.py` | The API of a DINIS that runs | Python 3. The variables are in the first lines of the script. It sends no API token. |

**CAUTION:** `verify_e2e.py` changes the configuration of the DINIS that it tests, and does not restore it. Use it only on a test installation.

## Benchmarks

```bash
scripts/bench-compare.sh origin/main
```

This compares the benchmarks of `origin/main` and of your last commit, and fails on a regression. Refer to [ADR 0001](adr/0001-performance-benchmarks.md).

## Rules that CI checks

- The README has the Go version of the `go` line of `go.mod`.
- The first section of `CHANGELOG.md` is the version in `main.go`. With a version that ends with `-dev`, its name is `Unreleased`.

## Decisions

- [ADR 0001: Performance benchmarks in pull requests](adr/0001-performance-benchmarks.md)
- [ADR 0002: Remove alerting](adr/0002-remove-alerting.md)

## Project structure

```
.
├── README.md             # First start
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
├── data/                 # Default directory for the data file, the state file and the fleet history file
├── verify_e2e.py         # End-to-end API test script. CI runs it on the Compose stack.
├── scripts/              # Test scripts: the ICMP tests in a network namespace, the proxy headers of Nginx, the start script and the admin tokens of InfluxDB, the health check and the user of the DINIS container. go-line.sh raises the oldest permitted Go release. bench-compare.sh compares the benchmarks of two commits (benchgate/ has the limits). doccheck/ checks the links of the Markdown files.
├── docs/                 # The manuals. adr/ has the decisions about the project, with their reasons.
├── tools/                # The versions of staticcheck and govulncheck for CI. A Go module of its own: DINIS has no dependency.
├── .github/workflows/    # CI: gofmt, go vet, staticcheck, govulncheck, tests with the race detector and for a 32-bit platform, configuration checks, end-to-end test, benchmarks of a pull request against its base. go-line.yml opens a pull request if the oldest permitted Go release has a vulnerability.
└── pkg/
    ├── influxdb/         # InfluxDB 3 exporter for line protocol, with batches. SQL queries for the long history windows.
    ├── network/          # CIDR parser, IP expansion, exclusion rules
    ├── pinger/           # ICMP sockets, probe engine, probe schedule for each host, UP and DOWN status
    ├── server/           # Coordinator for the engine, the discovery, and the storage. REST API, SSE, health check, metrics, CSV and configuration file.
    │   └── web_dist/     # Built-in web dashboard. fonts/ has the fonts Inter and JetBrains Mono with their licenses (SIL Open Font License 1.1).
    ├── store/            # Data file, state file and fleet history file with atomic writes, lock for one process
    └── timeseries/       # Latency history in memory, rollups, outlier detection
```
