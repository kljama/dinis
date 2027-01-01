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
  outliers, the probe schedule with the result of a probe, the InfluxDB lines, the alerts
  and the events. Most of them run with 1,000 and with 10,000 entries.
- The hosts of the server benchmarks are UP or DOWN, with a full latency history. The DOWN
  hosts have an active alert.
- For an outage there are benchmarks of failed probes and of a host that goes DOWN and
  comes back. The rebuild runs with active alerts.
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

A benchmark fails if one of these is true:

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
measurement (`NaN`, `Inf`, a negative number, 0 ns/op), a list of removed benchmarks that
cannot be read, no result in the base or in the head, or no benchmark that is in the two.

A new benchmark is in the report, and it does not fail.

## Measurements

All on `ubuntu-latest` runners of GitHub (4 CPUs; AMD EPYC 7763, 9V45 and 9V74, Intel Xeon
6973P-C and 6975P-C).

A/A: the same commit as base and head. Change of the median from base to head:

| Run | Jobs | ns/op | B/op | allocs/op | Result |
|---|---|---|---|---|---|
| [1](https://github.com/kljama/dinis/actions/runs/53164930522) | 5 | -10.8% to +11.5% | -10.8% to +0.5% | -8.0% to 0% | 5 of 5 passed |
| [2](https://github.com/kljama/dinis/actions/runs/53166016565) | 5 | -7.7% to +8.3% | -0.01% to +0.09% | 0% to +0.01% | 5 of 5 passed |

**These two runs are older than the current benchmarks and the current gate.** They had 49
results. Now there are 53, and the fixtures of the server benchmarks have more data. There
is no A/A run of the current code yet. Do one before the job counts for a decision: a
temporary branch whose workflow runs `scripts/bench-compare.sh HEAD HEAD` in several jobs.

Run 1 found a fault of a benchmark. The garbage collection emptied the buffer pool of
`encoding/json` at random times, and `HostsJSON/hosts=10000` had 9.1, 10.3 or 11.9 MB for
each operation. From 9.1 to 11.9 MB is +30%: a false failure. Since then, the benchmarks of
the JSON answers run without garbage collection. Run 2 is the code with this correction.

[One run of the current code](https://github.com/kljama/dinis/actions/runs/53172370284)
compares it with `main`, which has 5 of the benchmarks. It passed. This is not an A/A run.

Code that is slower or allocates more on purpose fails the job (runs with the older
benchmarks, same limits):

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
- Parts of an outage: the events of the alert manager, the save of the alert state and of
  the last reply times, real timeouts and ICMP errors, and InfluxDB writes that fail.
- The network, ICMP sockets, the speed of a disk, InfluxDB and the code of the dashboard.
- Code without a benchmark, for example the discovery sweep, the start of DINIS and the
  reading of ICMP replies.
- Memory that stays in use. Only allocations are measured.
- A benchmark that returns before its loop, without a skip. It has a result and looks
  faster.
- A pull request that changes the gate. The script, the limits and the benchmarks come from
  the head of the pull request. A review must look at these changes.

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

We did not make the removal pass in another way, for example with a label of the pull
request or a variable of the workflow. The list is a change of a file: a review sees it,
and it stays in the history with its reason.

## An intended regression

Some changes cost time or memory for a good reason. **The gate has no way to accept this.**
The list above is for removed benchmarks only. If a pull request may only be merged with
a green CI, such a change needs a decision of the project first. Do not raise a limit or
remove a benchmark to pass one change.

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
