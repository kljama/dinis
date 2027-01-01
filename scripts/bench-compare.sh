#!/usr/bin/env bash
# Compare the benchmarks of two commits on this machine, and fail on a regression.
#
#   scripts/bench-compare.sh BASE [HEAD]
#
# BASE and HEAD are commits (HEAD is the default for the second one). The script measures
# committed files only. It builds the test binaries of the two commits, then runs them in
# turn, BENCH_COUNT times, and gives the results to scripts/benchgate, which has the limits.
#
# Exit status: 0 if the head passes, 1 for a failed gate (a regression that
# scripts/bench-accepted.txt does not permit, a benchmark that is gone, skipped or has no
# result, a wrong line in scripts/bench-removed.txt), 2 if there is no valid comparison (an
# error of the build, a failed benchmark, no result, a wrong value of a variable).
#
# Variables: BENCH_COUNT (runs of each commit, default 8), BENCH_TIME (time or number of
# operations of one run of one benchmark, default 100ms), BENCH_GATE_FLAGS (more flags for
# benchgate, see docs/adr/0001-performance-benchmarks.md).
set -euo pipefail

# Each error of a command is "no valid comparison", not a regression
trap 'exit 2' ERR
set -E

if [ "$#" -lt 1 ] || [ "$#" -gt 2 ]; then
  echo "usage: $0 BASE [HEAD]" >&2
  exit 2
fi
count=${BENCH_COUNT:-8}
benchtime=${BENCH_TIME:-100ms}
if ! [[ $count =~ ^[1-9][0-9]*$ ]]; then
  echo "BENCH_COUNT must be a whole number above 0, not: $count" >&2
  exit 2
fi

# A git hook and "git rebase --exec" set GIT_DIR, GIT_INDEX_FILE and more. The script is
# for the repository of the current directory, and no process that it starts gets these
# variables.
# shellcheck disable=SC2046 # a list of names of variables
unset $(git rev-parse --local-env-vars)

cd "$(git rev-parse --show-toplevel)"
base=$(git rev-parse --verify "$1^{commit}")
head=$(git rev-parse --verify "${2:-HEAD}^{commit}")

work=$(mktemp -d)
# The directory for the files of the benchmarks. In memory if possible: the time of a disk
# changes much from one run to the next.
if [ -d /dev/shm ] && [ -w /dev/shm ]; then
  data=$(mktemp -d /dev/shm/dinis-bench.XXXXXX)
else
  data=$(mktemp -d)
fi
trap 'rm -rf "$work" "$data"' EXIT

go build -o "$work/benchgate" ./scripts/benchgate

for side in base head; do
  mkdir -p "$work/$side/src" "$work/$side/bin"
  git archive "${!side}" | tar -x -C "$work/$side/src"
  echo "Building the tests of the $side: ${!side}"
  (cd "$work/$side/src" && go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{printf "%s\t%s" .ImportPath .Dir}}{{end}}' ./...) > "$work/$side/packages"
  while IFS=$'\t' read -r pkg dir; do
    (cd "$work/$side/src" && go test -c -o "$work/$side/bin/${pkg//\//_}.test" "$pkg" < /dev/null)
  done < "$work/$side/packages"
  : > "$work/$side.txt"
done

# A tab separates the two columns: a directory can have a space in its name
packages=$(cut -f 1 "$work/base/packages" "$work/head/packages" | sort -u)
for ((i = 1; i <= count; i++)); do
  echo "Run $i of $count"
  # The two commits run one after the other for each package, and they change places in
  # each run: a change of the speed of the machine then hits the two.
  order="base head"
  if ((i % 2 == 0)); then order="head base"; fi
  for pkg in $packages; do
    for side in $order; do
      dir=$(awk -F '\t' -v pkg="$pkg" '$1 == pkg { print $2 }' "$work/$side/packages")
      if [ -z "$dir" ]; then continue; fi # the package is only in the other commit
      bin="$work/$side/bin/${pkg//\//_}.test"
      # -test.v: a benchmark that skips prints nothing without it. -test.paniconexit0: a
      # call of os.Exit(0) fails, as with "go test".
      if ! (cd "$dir" && TMPDIR="$data" "$bin" -test.v -test.paniconexit0 -test.run='^$' -test.bench=. \
        -test.benchmem -test.benchtime="$benchtime" -test.cpu=1 -test.timeout=5m) > "$work/out.txt" 2> "$work/err.txt"; then
        cat "$work/out.txt" "$work/err.txt"
        echo "The benchmarks of $pkg failed in the $side" >&2
        exit 2
      fi
      # The last line is "PASS" only if all benchmarks of the package ran
      if [ "$(tail -n 1 "$work/out.txt")" != PASS ]; then
        cat "$work/out.txt" "$work/err.txt"
        echo "The benchmarks of $pkg did not run to their end in the $side" >&2
        exit 2
      fi
      cat "$work/out.txt" >> "$work/$side.txt"
    done
  done
done

status=0
# The two reviewed lists, as the two commits have them: removed benchmarks and accepted
# regressions. A line counts only if the base does not have it.
lists=()
for list in removed accepted; do
  file=scripts/bench-$list.txt
  if [ -f "$work/head/src/$file" ]; then lists+=("-$list" "$work/head/src/$file"); fi
  if [ -f "$work/base/src/$file" ]; then lists+=("-$list-in-base" "$work/base/src/$file"); fi
done
# shellcheck disable=SC2086 # BENCH_GATE_FLAGS is a list of flags
"$work/benchgate" -count "$count" "${lists[@]}" ${BENCH_GATE_FLAGS:-} "$work/base.txt" "$work/head.txt" > "$work/report.txt" || status=$?
cat "$work/report.txt"
if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
  # Not "if ! { ...; } >> file": bash does not negate the status of a failed redirection
  { echo '```'; cat "$work/report.txt"; echo '```'; } >> "$GITHUB_STEP_SUMMARY" || {
    echo "Cannot write the step summary $GITHUB_STEP_SUMMARY" >&2
    exit 2
  }
fi
exit "$status"
