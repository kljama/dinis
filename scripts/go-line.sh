#!/usr/bin/env bash
# The go line of go.mod is the oldest release of Go for DINIS. This script raises it if that
# release has a known vulnerability in code that DINIS calls. The workflow go-line.yml uses it.
#
#   scripts/go-line.sh check         writes the release that go.mod needs, or nothing if the
#                                    go line can stay. It changes no file.
#   scripts/go-line.sh set 1.27.6    writes this release into go.mod and README.md. It needs no
#                                    Go and starts no other program of the repository.
#
# "check" stops with an error if no release of the same Go line corrects the vulnerability.
# A person must then decide, for example to use the next Go line.
set -euo pipefail
cd "$(dirname "$0")/.."

RELEASE='^[0-9]+\.[0-9]+\.[0-9]+$'
OLD=$(sed -n 's/^go //p' go.mod)
if [[ ! "$OLD" =~ $RELEASE ]]; then
  echo "The go line of go.mod must have a full release of Go. It has \"$OLD\"." >&2
  exit 1
fi

# True if $1 is a full release of Go and newer than the go line
newer() {
  [[ "$1" =~ $RELEASE ]] && [ "$1" != "$OLD" ] &&
    [ "$(printf '%s\n' "$OLD" "$1" | sort -V | tail -n 1)" = "$1" ]
}

# 0: no known vulnerability, 3: DINIS calls code with one. Each other code is an error, for
# example if the database does not answer.
scan() {
  local code=0
  GOTOOLCHAIN="go$1" go tool -modfile=tools/go.mod govulncheck ./... >&2 || code=$?
  echo "govulncheck with Go $1: exit code $code" >&2
  return "$code"
}

check() {
  local code=0 new
  scan "$OLD" || code=$?
  if [ "$code" = 0 ]; then return 0; fi
  if [ "$code" != 3 ]; then return 1; fi

  # The newest release of the same Go line. The list has only the lines that Go supports.
  new=$(curl -fsS --retry 3 --max-time 60 'https://go.dev/dl/?mode=json' |
    jq -r --arg line "go${OLD%.*}." '[.[] | select(.stable) | .version | select(startswith($line))][0] // "" | ltrimstr("go")')
  if ! newer "$new"; then
    echo "Go $OLD has a known vulnerability, and go.dev has no newer release of Go ${OLD%.*} in its list." >&2
    return 1
  fi
  code=0
  scan "$new" || code=$?
  if [ "$code" = 3 ]; then
    echo "Go $new does not correct each known vulnerability of Go $OLD." >&2
  fi
  if [ "$code" != 0 ]; then return 1; fi
  echo "$new"
}

set_release() {
  local new=$1 old_text="**Go $OLD or a newer version.**" readme
  if ! newer "$new"; then
    echo "\"$new\" is not a full release of Go that is newer than $OLD" >&2
    return 1
  fi
  readme=$(cat README.md)
  if [[ "$readme" != *"$old_text"* ]]; then
    echo "README.md does not have the text \"$old_text\"" >&2
    return 1
  fi
  printf '%s\n' "${readme/"$old_text"/"**Go $new or a newer version.**"}" >README.md
  sed -i "s/^go .*/go $new/" go.mod
}

case "${1:-}" in
  check) check ;;
  set) set_release "${2:-}" ;;
  *)
    echo "usage: $0 check | set RELEASE" >&2
    exit 2
    ;;
esac
