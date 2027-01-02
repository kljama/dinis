# ADR 0001: Performance benchmarks in pull requests

Date: 2027-01-01. Status: accepted.

## Context

DINIS monitors up to some ten thousand hosts. A change can make it much slower, or make it
allocate much more memory, and all tests still pass. The tests of DINIS look at results,
not at cost.

The runners of GitHub are shared virtual machines with different CPUs. A time from one
runner cannot be compared with a time from another one. So a stored baseline does not work.

## Decision

- Go `Benchmark...` functions measure the hot paths: the rebuild of the target list, CIDR
  parser, index and exclusions, the check of an imported file, the save of the store, the
  history (record, rollup, outliers, subnet matrix), the JSON answers of hosts, subnets and
  outliers, the probe schedule with the result of a probe, the InfluxDB lines and the
  events. Most of them run with 1,000 and with 10,000 entries.
- The hosts of the server benchmarks are UP or DOWN, with a full latency history. The DOWN
  hosts have the start time of their outage.
- For an outage there are benchmarks of failed probes and of a host that goes DOWN and
  comes back. The rebuild runs with DOWN hosts.
- No benchmark sends a packet to another host. No benchmark needs a certain time of day.
- No benchmark skips, also not for one platform. A skip fails the job.
- The job `Performance Benchmarks` runs for each pull request. It runs
  `scripts/bench-compare.sh HEAD^1 HEAD`: the base and the head of the pull request on the
  same runner.
- The script builds the test binaries of the two commits first. Then it runs them in turn,
  8 times each, 100 ms for each benchmark and run, on one CPU (`-cpu=1`). The two commits
  change places in each run. The files of the benchmarks are in memory (`/dev/shm`).
- `scripts/benchgate` compares the medians of the 8 runs.
- The job is not a required check.

We did not use `benchstat` (golang.org/x/perf). It reports a comparison, but it has no limit
and no exit status for a regression. A script would have to read its text, and `tools/go.mod`
would get more modules. `scripts/benchgate` is small, uses only the standard library and has
tests for each way to fail. It uses the same statistical test as `benchstat`
(Mann-Whitney U), computed exactly.

## Limits

A benchmark fails if one of these is true, and the change does not accept this value (see
below):

| Value | Fails if the median of the head is |
|---|---|
| ns/op | more than 30% above the base, **and** p < 0.01 (one-sided Mann-Whitney U test) |
| B/op | more than 10% above the base, and 64 bytes or more above it |
| allocs/op | more than 5% above the base, and 1 or more above it |

With a base of 0 allocations, one allocation fails.

The job also fails (exit status 1 of the script) if:

- a benchmark of the base is not in the head (`GONE`), also after a new name, and the pull
  request adds no line for it to `scripts/bench-removed.txt` (see below);
- a benchmark of the head skips, or starts and gives no result (`NOT MEASURED`), also if
  the base does the same;
- `scripts/bench-removed.txt` names a benchmark that the head has (`WRONG LINE`).

There is no valid comparison (exit status 2) after a build error, a failed benchmark, a
process that ends before its last benchmark, a missing sample, a value that is no
measurement (`NaN`, `Inf`, a negative number, 0 ns/op), a list that cannot be read, no
result in the base or in the head, or no benchmark that is in the two.

A new benchmark is in the report, and it does not fail.

## Measurements

All on `ubuntu-latest` runners of GitHub. They are from before 2.0.0: DINIS still had
alerting then, with the package `pkg/alerts` and its benchmarks ([ADR 0002](0002-remove-alerting.md)).

A/A: the same commit as base and head,
[5 jobs of one run](https://github.com/kljama/dinis/actions/runs/53175967641), 53 results in
each job (265 comparisons). It is the run of commit `d56fd7f`, with the benchmarks and the
fixtures of this decision. All 5 jobs passed.

| Value | Change of the median from base to head | Limit |
|---|---|---|
| ns/op | -23.1% (`GetAllHosts/hosts=10000`) to +17.3% (`BroadcastEvent/clients=100`) | +30% with p < 0.01 |
| B/op | -0.1% to +0.2% | +10% and 64 bytes |
| allocs/op | 0% (0.01% at most) | +5% and 1 |

Three comparisons had more than 5% in ns/op with p < 0.01: `PlanHostImport` +6.8% and +8.0%,
and `BroadcastEvent/clients=100` +17.3%. So the same code can differ in time with a small p.
The limit of 30% keeps this noise out, not the p-value alone. The highest of these values is
13 points below the limit. These are the numbers of one day.

The benchmarks of the JSON answers run without garbage collection. An
[earlier A/A run](https://github.com/kljama/dinis/actions/runs/53164930522) showed why: the
collection emptied the buffer pool of `encoding/json` at random times, and
`HostsJSON/hosts=10000` had 9.1, 10.3 or 11.9 MB for each operation. From 9.1 to 11.9 MB is
+30%: a false failure.

Code that is slower or allocates more on purpose fails the job (runs with older benchmarks,
same limits):

- [A pull request run](https://github.com/kljama/dinis/actions/runs/53166711891):
  `StoreRecord` +139% ns/op, `GetActiveAlertsCleanupBaseline` +100% allocs/op.
- [A run with all benchmarks](https://github.com/kljama/dinis/actions/runs/53166709180):
  `CIDRIndexLookup` +215% ns/op, `ParseCIDR` +99% allocs/op, `RebuildTargetList` +55%
  allocs/op.

The job took 2 to 4 minutes.

## What the gate does not catch

- A regression below the limits. Each pull request is compared only with its base, so many
  small ones add up.
- Problems that need more than one CPU: lock contention, and work in parallel.
  `BenchmarkWriteProbe` writes from several goroutines only with more than one CPU, so not
  in the job.
- The time of the garbage collection in the benchmarks of the JSON answers.
- Parts of an outage: the save of the state file and of the last reply times, real timeouts
  and ICMP errors, and InfluxDB writes that fail.
- The network, ICMP sockets, the speed of a disk, InfluxDB and the code of the dashboard.
- Code without a benchmark, for example the discovery sweep, the start of DINIS and the
  reading of ICMP replies.
- Memory that stays in use. Only allocations are measured.
- A benchmark that returns before its loop, without a skip. It has a result and looks
  faster.
- A pull request that changes the gate. The script, the limits, the benchmarks and the two
  lists come from the head of the pull request. A review must look at these changes.

A change of a benchmark itself also changes its numbers. If the old and the new numbers
cannot be compared, give the benchmark a new name, and add a line for the old one.

## Remove or rename a benchmark on purpose

A change can remove code with its benchmarks. The pull request then adds one line for each
benchmark name to `scripts/bench-removed.txt`, with the package, the name and the reason:

```text
pkg/example SomeWork/hosts=1000 the package example is removed in 9.0.0
```

The package and the name are the ones of the report: run the job or the script, and copy
them from the `GONE` lines. A review reads each new line. The job passes, and its report
has the line and the reason. For a new name, add a line for the old name.

The list permits only this:

- The head does not have the benchmark at all. A line for a benchmark that runs, skips or
  gives no result fails the job. A line never permits a failed benchmark, an early end of
  the process or a regression.
- The pull request adds the line. A line that the base has too does not count. So an old
  line cannot hide that a benchmark with the same name is lost later. Delete old lines when
  you add new ones.
- A line names one benchmark. It has no patterns, and a line for a parent does not cover
  its sub-benchmarks. If the parent has a result of its own in the head, and had none in
  the base, it returned before its sub-benchmarks: their lines do not count.

## Accept an intended regression

Some changes cost time or memory for a good reason. The pull request then adds one line for
each benchmark and value to `scripts/bench-accepted.txt`, with the package, the name, the
value and the reason:

```text
pkg/example SomeWork/hosts=1000 allocs/op each host has one more field in 9.0.0
```

The value is `ns/op`, `B/op` or `allocs/op`. Copy the package and the name from the report.
The job passes, and its report and its summary show each accepted regression with the change
in percent and the reason.

The list permits only this:

- A measured regression of this value of this benchmark. Another value that is over its
  limit still fails.
- Never a benchmark that skips, fails, is gone or has no result, and never a value that is
  no measurement.
- The pull request adds the line. A line that the base has too does not count, so old lines
  have no effect. A line with a new reason is a new line. Delete old lines when you add new
  ones.
- A new line that nothing needs does not fail the job, because ns/op is noisy and one run
  can be below the limit. The report names the line.

A line does not say how large the increase may be. A review must read the number in the
report.

For the two lists: we did not use a label of the pull request or a variable of the workflow.
A list is a change of a file: a review sees it, and it stays in the history with its reason.
Do not raise a limit for one change.

## Run it on your computer

It needs Linux with Go, git, bash, tar and awk. It compares commits: changes that are not
committed are not measured. Other programs that run at the same time make the times less
exact.

```sh
git fetch origin
scripts/bench-compare.sh origin/main          # the base against HEAD
BENCH_COUNT=12 scripts/bench-compare.sh main  # more runs
```

The variables of the script are in its first lines. To run one benchmark alone:

```sh
go test -run '^$' -bench RebuildTargetList -benchmem -cpu=1 ./pkg/server
```
