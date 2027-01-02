# Development

This manual is for a person who changes the code of DINIS. Back to the [README](../README.md).

## Requirements

You must have Linux, `git`, and Go (refer to [Prerequisites](../README.md#prerequisites) in the README). For the Docker test scripts, you must also have Docker, Docker Compose, and `jq`. DINIS uses only the standard library of Go.

## Build

```bash
go build -o dinis .
docker build -t dinis .
```

To use your changes in the Compose stack, enter `docker compose up -d --build`.

## Tests

```bash
go test ./...
go vet ./...
gofmt -l .
go tool -modfile=tools/go.mod staticcheck ./...
go tool -modfile=tools/go.mod govulncheck ./...
```

- `gofmt -l .` must show no file.
- `go test` includes `scripts/doccheck`. It gives a failure if a relative link or an anchor in a Markdown file has no target.
- `go test` also includes `scripts/stecheck`. Refer to [Documentation language](#documentation-language).
- The two `go tool` commands download the tools the first time.

**CAUTION:** Use `verify_e2e.py` only on a test installation. It changes the configuration of the DINIS that it examines, and does not restore it.

For some tests, `go test` is not sufficient:

| Command | Subject of the test | Requirements |
|---|---|---|
| `scripts/netns-test.sh` | The probe engine with ICMP sockets of the Linux kernel | `unshare`, `ip`, and a permission to make user namespaces |
| `scripts/nginx-headers-test.sh` | The headers and the access log of Nginx | Docker |
| `scripts/influxdb3-start-test.sh` | The start script of InfluxDB | Docker |
| `scripts/influxdb3-token-test.sh` | The admin tokens of InfluxDB | Docker |
| `scripts/docker-health-test.sh <image>` | The health check of the DINIS image | Docker |
| `scripts/docker-user-test.sh` | The user of the DINIS container, and an update from a version that operated as root | Docker |
| `python3 verify_e2e.py` | The API of a DINIS that operates | Python 3. The variables are in the first lines of the script. It sends no API token. |

## Dashboard tests

`go test` does not run the JavaScript of the dashboard. The behavior tests are in `test/ui`. For them, you must have Node.js (refer to `engines` in `test/ui/package.json`).

```bash
cd test/ui
npm ci --ignore-scripts
npm test
```

The tests run the scripts of the dashboard in jsdom. No DINIS and no browser are necessary. jsdom is not a part of DINIS: refer to [ADR 0004](adr/0004-dashboard-v4.md).

jsdom does not run JavaScript modules. Thus `harness.js` runs them with the module `vm` of Node.js, and `npm test` sets the flag `--experimental-vm-modules` for this.

- The test gives each response of `fetch` (`harness.js`).
- The harness gives the page its clock (`Date` and the timers). The time continues only when the test calls `t.advance(ms)`. Do not use a timer of Node.js to wait in a test.
- The page has the language `en-US` and the time zone UTC, not those of your computer. For a different language, use `open({ locale: 'de-DE' })`. CI also runs the tests with a German locale.
- `requests.expected.json` has the requests of each test in `requests.test.js`. Change it only for an intentional change of a request. A failure of such a test shows the new requests after the word `GOT`.

Each new test must be able to find a fault. To make sure of this:

1. Copy `pkg/server/web_dist`.
2. Change one line in the copy.
3. Set `DASHBOARD_DIR` to the copy.
4. Run the tests again. The new test must show a failure.

jsdom does not make a layout. After a change of the style sheet or of the HTML, examine the dashboard in a browser. Use a narrow screen also, and the two themes.

## Benchmarks

```bash
scripts/bench-compare.sh origin/main
```

This compares the benchmarks of `origin/main` and of your last commit, and gives a failure on a regression. Refer to [ADR 0001](adr/0001-performance-benchmarks.md).

## Rules that CI checks

- The README has the Go version of the `go` line of `go.mod`.
- The first section of `CHANGELOG.md` is the version in `main.go`. With a version that has `-dev` at the end, its name is `Unreleased`.

## Documentation language

All documentation must be in ASD-STE100 Simplified Technical English (STE). This rule is applicable to all Markdown files. In `CHANGELOG.md`, it is not applicable to the sections of released versions, which do not change.

We use Issue 9 of the standard (January 2025). You can get a free copy from the [official website](https://www.asd-ste100.org). The copy has the rules and the dictionary. Do not use your memory. Find each word in the dictionary.

### Checks of the program

The test in `scripts/stecheck` does these checks:

- A procedural sentence has a maximum of 20 words. A sentence is procedural if one of these conditions occurs:
  - It is a part of a numbered step, also after a code block.
  - It is in a `CAUTION` or a `WARNING`.
  - It has one of the usual instruction verbs at its start or after a condition.
- A descriptive sentence has a maximum of 25 words.
- A paragraph or a list item has a maximum of 6 sentences.
- There are no contractions and no semicolons.
- No word is on the list of words that are not approved. The list is not the full dictionary.
- "work", "test", "end", and "restart" are not verbs. The program finds only the usual constructions.
- A word with "-ing" at the end is permitted only if it is on the list of the program.
- There is no perfect tense after "has", "have", or "had".
- There is no passive voice with "by" and an agent.

The program does not read code blocks, code spans, HTML comments, link targets, and quoted text. A code block has fences or an indent.

If a check gives a problem for a correct text, change the list in `scripts/stecheck`. Then give the cause in the pull request. Add a word to that list only after you find its "not approved" entry in the dictionary.

### Checks by a person

A test without a failure does not show that a text is in STE. A person must do these checks:

- Each word has its "approved meaning" and part of speech of the dictionary, or it is a technical noun or verb.
- Each thing has only one term.
- No noun cluster has more than three words.
- A procedure uses the imperative, and each sentence has only one instruction.
- A description does not use the imperative, and uses the passive voice only if the agent is unknown.
- A paragraph has only one topic.
- Articles are there where they are necessary.
- A `WARNING` is for a risk of injury, and a `CAUTION` is for a risk of damage. Each one starts with a command or a condition, is before its step, and gives the risk.
- A note gives information only.
- "as" is not a conjunction.
- Each sentence is correct for the software.

### Term list

Use these technical nouns (rule 1.5) for these things. Use only one term for each thing.

| Technical noun | Description |
|---|---|
| host | A device that has an IPv4 address and that DINIS monitors. |
| target | A CIDR range or a single address that you give to DINIS. |
| subnet | A configured CIDR and its hosts. |
| probe | One ICMP echo request that DINIS sends to a host. |
| reply | The ICMP echo reply to a probe. |
| request, response | An HTTP request, and the HTTP message that the server sends back. |
| sweep | A discovery sweep: one probe run through the addresses of the targets. |
| status | The value `UP`, `DOWN`, `PENDING`, or `EXCLUDED` of a host. |
| outage | The time during which a host is `DOWN`. |
| data file, state file, fleet history file, alert file, lock file | The files of DINIS in the data directory. |
| fleet history | The number of hosts for each status at different times. |
| fleet sample | One entry of the fleet history. |
| settings | The runtime values that `/api/settings` gives. |
| configuration | The CIDRs, the exclusion rules, and the settings. |
| exclusion rule | An address or a range to which DINIS sends no probes. |
| stack | The containers and the network of `docker-compose.yml`. |
| export | The data that DINIS writes to InfluxDB or to a file. |
| monitoring | The probes that DINIS sends to a host at its interval, and their results. |
| intentional regression | A change that makes the code slower or larger, and that you want. |
| run | One operation of a script, a CI job, or a benchmark. |
| failure | A performance error, or a loss of serviceability. |
| size | The quantity of bytes of a file or a request. |
| exclusion reason | The field `reason` of an exclusion rule. |

Other technical nouns of this project are the names of products, protocols, file formats, and parts of the user interface. Examples are container, image, volume, token, dashboard, endpoint, latency, packet loss, benchmark, and pull request.

Use these technical verbs (rule 1.12, computer processes and applications) only for computer operations:

- Build, configure, run (a script, a command, or a query)
- Install, load, update, upgrade, download
- Click, type, press, enter, select, filter, sort, delete, save, copy
- Import, export, back up, restore
- Listen, connect, trust, reply, probe, ping, monitor
- Enroll, un-enroll, promote, exclude, acknowledge, resolve
- Enable, disable, return (an HTTP status or data)
- Fire (an alert rule), skip (a benchmark)
- Commit, merge, push, pull, rename.

## Decisions

- [ADR 0001: Performance benchmarks in pull requests](adr/0001-performance-benchmarks.md)
- [ADR 0002: Remove alerting](adr/0002-remove-alerting.md)
- [ADR 0003: Keep the probe results for 7 days by default](adr/0003-retention-7-days.md)
- [ADR 0004: Dashboard design version 4, and jsdom for its tests](adr/0004-dashboard-v4.md)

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
├── data/                 # Default directory for the data file, the state file, and the fleet history file
├── verify_e2e.py         # End-to-end API test script. CI runs it on the Compose stack.
├── scripts/              # Test scripts: the ICMP tests in a network namespace, the proxy headers of Nginx, the start script and the admin tokens of InfluxDB, the health check and the user of the DINIS container. go-line.sh raises the oldest permitted Go release. bench-compare.sh compares the benchmarks of two commits (benchgate/ has the limits). doccheck/ checks the links of the Markdown files. stecheck/ checks them for some rules of ASD-STE100.
├── docs/                 # The manuals. adr/ has the decisions about the project, with their reasons.
├── test/ui/              # Behavior tests of the dashboard (Node.js and jsdom). Not a part of the Go module or of the Docker image.
├── tools/                # The versions of staticcheck and govulncheck for CI. A Go module of its own: DINIS has no dependency.
├── .github/workflows/    # CI: gofmt, go vet, staticcheck, govulncheck, tests with the race detector and for a 32-bit platform, dashboard tests, configuration checks, end-to-end test, benchmarks of a pull request against its base. go-line.yml opens a pull request if the oldest permitted Go release has a vulnerability.
└── pkg/
    ├── influxdb/         # InfluxDB 3 exporter for line protocol, with batches. SQL queries for the long history windows.
    ├── network/          # CIDR parser, IP expansion, exclusion rules
    ├── pinger/           # ICMP sockets, probe engine, probe schedule for each host, UP and DOWN status
    ├── server/           # Coordinator for the engine, the discovery, and the storage. REST API, SSE, health check, metrics, CSV and configuration file.
    │   └── web_dist/     # Built-in web dashboard. app.js imports the modules routes.js (addresses) and search.js (search). fonts/ has the fonts Inter and JetBrains Mono with their licenses (SIL Open Font License 1.1).
    ├── store/            # Data file, state file, and fleet history file with atomic writes, lock for one process
    └── timeseries/       # Latency history in memory, rollups, outlier detection
```
