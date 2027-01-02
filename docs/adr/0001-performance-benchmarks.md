# ADR 0001: Performance benchmarks in pull requests

Date: 2027-01-01. Status: accepted.

## Context

DINIS can monitor some tens of thousands of hosts. A change can make DINIS much slower, or
make it use much more memory. But no test has a failure then. The tests of DINIS examine
results. They do not examine the time or the memory that a change uses.

The runners of GitHub are shared virtual machines with different CPUs. You cannot compare a
time from one runner with a time from a different runner. Thus, a baseline that you keep in a file is not satisfactory.

## Decision

### Benchmarks

Go `Benchmark...` functions measure the hot paths:

- How DINIS builds the target list again
- The CIDR parser, the index, and the exclusions
- The check of an imported file, and how DINIS saves the store
- The history (record, rollup, outliers, subnet matrix)
- The JSON responses of hosts, subnets, and outliers
- The probe schedule with the result of a probe
- The InfluxDB lines and the events.

Most of them operate with 1,000 and with 10,000 entries.

- The hosts of the server benchmarks are UP or DOWN, and in some benchmarks, some hosts are
  EXCLUDED. The DOWN hosts have the start time of their outage.
- The UP and DOWN hosts have a full latency history. The EXCLUDED hosts have no latency
  history.
- The benchmarks in `pkg/server/bench_subnets_test.go` are different: their hosts have no
  latency history. They operate with 10,000 and with 100,000 hosts.
  `BenchmarkMatrixOfLargeSubnetJSON` is different: it operates with 10,000 and with 65,000 hosts
  in one /16 subnet. These benchmarks measure how DINIS counts hosts, finds text in their
  fields, and sorts them, and how it makes the heatmap of one subnet. Their results do not include
  the time and the memory of the latency history.
- For an outage, there are benchmarks of probe failures and of a host that goes DOWN and
  comes back. The benchmark of the target list operates with DOWN hosts.
- No benchmark sends a packet to a different computer. It is not necessary to start a benchmark
  at a specified time of day.
- No benchmark skips, also not for one platform. A skip causes a failure of the job.

### Job

The job `Performance Benchmarks` starts for each pull request. It uses
`scripts/bench-compare.sh HEAD^1 HEAD`. Thus, it compares the base and the head of the pull
request on the same runner.

The script does these steps:

1. It builds the test binaries of the two commits.
2. It runs them one after the other, 8 times each. Each benchmark gets 100 ms in each run, on
   one CPU (`-cpu=1`). In each run, the script changes the sequence of the two commits. The files of the benchmarks
   are in memory (`/dev/shm`).
3. `scripts/benchgate` compares the medians of the 8 runs.

The job is not a mandatory check.

We did not use `benchstat` (golang.org/x/perf). It compares the results, but it has no limit and
no exit status for a regression. With it, a script must read its text, and `tools/go.mod` gets
more modules. `scripts/benchgate` is small, uses only the standard library, and has a test
for each type of failure. It uses the same statistical test as `benchstat`
(Mann-Whitney U), and it calculates it accurately.

## Limits

A benchmark has a failure if one of these conditions occurs, and the change does not accept
this value (refer to [Accept an intentional regression](#accept-an-intentional-regression)):

| Value | Failure if the median of the head is |
|---|---|
| ns/op | more than 30% above the base, **and** p < 0.01 (one-sided Mann-Whitney U test) |
| B/op | more than 10% above the base, and 64 bytes or more above it |
| allocs/op | more than 5% above the base, and 1 or more above it |

With a base of 0 allocations, one allocation causes a failure.

The job also has a failure (exit status 1 of the script) in these conditions:

- A benchmark of the base is not in the head (`GONE`), also after a new name. This causes a
  failure if the pull request adds no line for it to `scripts/bench-removed.txt` (refer to
  [Remove or rename a benchmark](#remove-or-rename-a-benchmark)).
- A benchmark of the head skips, or starts and gives no result (`NOT MEASURED`), also if the
  base does the same.
- `scripts/bench-removed.txt` gives a benchmark that the head has (`WRONG LINE`).

The script cannot compare the results (exit status 2) after one of these:

- A build error
- A benchmark failure
- A process that stops before its last benchmark
- A missing sample
- A value that is no measurement (`NaN`, `Inf`, a negative number, 0 ns/op)
- A list that the script cannot read
- No result in the base or in the head
- No benchmark that is in the two.

A new benchmark is in the report, and it does not cause a failure.

## Measurements

We made all measurements on `ubuntu-latest` runners of GitHub. We made them before version
2.0.0. DINIS then had alerting, with the package `pkg/alerts` and its benchmarks
([ADR 0002](0002-remove-alerting.md)).

### A/A measurement

In an A/A measurement, the same commit is the base and the head. We used
[5 jobs of one run](https://github.com/kljama/dinis/actions/runs/53175967641), with 53 results
in each job (265 in total). It is the run of commit `d56fd7f`, with the benchmarks and the
fixtures of this decision. All 5 jobs had no failure.

| Value | Change of the median from base to head | Limit |
|---|---|---|
| ns/op | -23.1% (`GetAllHosts/hosts=10000`) to +17.3% (`BroadcastEvent/clients=100`) | +30% with p < 0.01 |
| B/op | -0.1% to +0.2% | +10% and 64 bytes |
| allocs/op | 0% (a maximum of 0.01%) | +5% and 1 |

Three of these results had more than 5% in ns/op with p < 0.01: `PlanHostImport` +6.8% and +8.0%,
and `BroadcastEvent/clients=100` +17.3%. Thus, the time of the same code can be different with
a small p. The limit of 30% prevents a failure because of this noise. The p-value is not sufficient for this. The highest of these
values is 13 points below the limit. These are the numbers of one day.

### Garbage collection

The benchmarks of the JSON responses operate without garbage collection. A
[previous A/A run](https://github.com/kljama/dinis/actions/runs/53164930522) showed the cause.
The garbage collection removed the data from the buffer pool of `encoding/json` at random times, and
`HostsJSON/hosts=10000` had 9.1, 10.3, or 11.9 MB for each operation. From 9.1 to 11.9 MB, the
value increases by 30%. This causes an incorrect failure.

### Intentional regressions

An intentional regression makes the code slower, or makes it use more memory. It causes a
failure of the job. These runs used previous versions of the benchmarks and the same limits:

- [A pull request run](https://github.com/kljama/dinis/actions/runs/53166711891):
  `StoreRecord` +139% ns/op, `GetActiveAlertsCleanupBaseline` +100% allocs/op.
- [A run with all benchmarks](https://github.com/kljama/dinis/actions/runs/53166709180):
  `CIDRIndexLookup` +215% ns/op, `ParseCIDR` +99% allocs/op, `RebuildTargetList` +55%
  allocs/op.

The job was completed in 2 to 4 minutes.

## What the gate does not find

- A regression below the limits. The gate compares each pull request only with its base, and
  thus the total of many small ones can be large.
- Problems that occur only with more than one CPU: lock contention, and work in parallel.
  `BenchmarkWriteProbe` writes from more than one goroutine only with more than one CPU. Thus,
  it does not do this in the job.
- The time of the garbage collection in the benchmarks of the JSON responses.
- Parts of an outage: how DINIS saves the state file and the last reply times. Also timeouts
  and ICMP errors of a network, and InfluxDB write failures.
- The network, ICMP sockets, the speed of a disk, InfluxDB, and the code of the dashboard.
- Code without a benchmark, for example the discovery sweep, the start of DINIS, and the code
  that reads ICMP replies.
- Memory that stays in use. The gate measures only allocations.
- A benchmark that returns before its loop, without a skip. Its result shows a shorter time than
  the full operation.
- A pull request that changes the gate. The script, the limits, the benchmarks, and the two
  lists come from the head of the pull request. A review must examine these changes.

A change of a benchmark also changes its numbers. If you cannot compare the previous and the
new numbers, give the benchmark a new name. Then add a line for the previous name.

## Remove or rename a benchmark

A change can remove code with its benchmarks. The pull request then adds one line for each
benchmark name to `scripts/bench-removed.txt`, with the package, the name, and the cause:

```text
pkg/example SomeWork/hosts=1000 the package example is removed in 9.0.0
```

The package and the name are the ones of the report. Start the job or the script. Then
copy them from the `GONE` lines. A review reads each new line. The job then has no failure, and its report
has the line and the cause. For a new name, add a line for the previous name.

The list accepts only these conditions:

- The head does not have the benchmark at all. A line for a benchmark that operates, skips, or
  gives no result causes a failure of the job. A line does not accept a benchmark failure, a
  process that stops before its end, or a regression.
- The pull request adds the line. A line that the base has too does not count. Thus, a previous
  line has no effect if you subsequently remove a benchmark with the same name. Delete the
  previous lines when you add new ones.
- A line gives one benchmark. It has no patterns, and a line for a parent does not include
  its sub-benchmarks. A parent can have a result in the head, but no result in the base. Then it
  returned before its sub-benchmarks, and their lines do not count.

## Accept an intentional regression

Some changes increase time or memory, and you want this. The pull request then adds one line
for each benchmark and value to `scripts/bench-accepted.txt`, with the package, the name, the
value, and the cause:

```text
pkg/example SomeWork/hosts=1000 allocs/op each host has one more field in 9.0.0
```

The value is `ns/op`, `B/op`, or `allocs/op`. Copy the package and the name from the report.
The job then has no failure. Its report and its summary show each accepted regression with the change
in percent and the cause.

The list accepts only these conditions:

- A measured regression of this value of this benchmark. A different value that is more than
  its limit continues to cause a failure.
- The list does not accept a benchmark that skips, has a failure, is not in the head, or has no
  result. It also does not accept a value that is no measurement.
- The pull request adds the line. A line that the base has too does not count, and thus previous
  lines have no effect. A line with a new cause is a new line. Delete the previous lines when
  you add new ones.
- A new line that is not necessary does not cause a failure of the job. The cause is that ns/op has
  much noise, and one run can be below the limit. The report gives the line.

A line does not tell how much the value can increase. A review must read the number in the
report.

For the two lists, we did not use a label of the pull request or a variable of the workflow.
A list is a change of a file: a review sees it, and it stays in the history with its cause.
Do not increase a limit for one change.

## Run it on your computer

You must have Linux with Go, git, bash, tar, and awk. The script compares commits: it does not
measure changes that are not committed. Other programs that operate at the same time make the
times less accurate.

```sh
git fetch origin
scripts/bench-compare.sh origin/main          # the base against HEAD
BENCH_COUNT=12 scripts/bench-compare.sh main  # more runs
```

The variables of the script are in its first lines. To run only one benchmark:

```sh
go test -run '^$' -bench RebuildTargetList -benchmem -cpu=1 ./pkg/server
```
