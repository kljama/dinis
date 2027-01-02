#!/bin/sh
# Tests docker/influxdb3/start.sh, the start script of the influxdb3 service.
#
# DINIS and this script read the same INFLUXDB3_RETENTION_DAYS. The test makes sure that the
# two get the same number from a value, and that the script does not start InfluxDB with a
# value that DINIS refuses. A stand-in takes the place of the influxdb3 program and prints
# each argument in brackets.
#
# The test needs Docker and jq. It uses the image of docker-compose.yml, so the script runs
# in the shell that it has in the Compose stack. The container is removed at the end.
#
# Usage: scripts/influxdb3-start-test.sh [start script]
set -eu
# With CDPATH, "cd" can print the directory: the script must not get that text.
START=${1:-$(dirname -- "$0")/../docker/influxdb3/start.sh}
START=$(CDPATH= cd -- "$(dirname -- "$START")" && pwd)/$(basename -- "$START")
CDPATH= cd -- "$(dirname -- "$0")/.."

IMAGE=$(docker compose config --format json | jq -er '.services.influxdb3.image')
echo "influxdb3 image: $IMAGE"

# Without a value in .env, the two services must get an empty variable. A default in
# docker-compose.yml is a value for DINIS, and DINIS applies a value to an existing database.
ENV_FILE=$(mktemp)
trap 'rm -f "$ENV_FILE"' EXIT
# compose_days <line of .env>: the values that influxdb3 and dinis get
compose_days() {
  printf '%s\n' "$1" > "$ENV_FILE"
  env -u INFLUXDB3_RETENTION_DAYS docker compose --env-file "$ENV_FILE" config --format json |
    jq -r '"[\(.services.influxdb3.environment.INFLUXDB3_RETENTION_DAYS)] [\(.services.dinis.environment.INFLUXDB3_RETENTION_DAYS)]"'
}
for case in ":[] []" "INFLUXDB3_RETENTION_DAYS=:[] []" "INFLUXDB3_RETENTION_DAYS=90:[90] [90]" \
  "$(grep '^INFLUXDB3_RETENTION_DAYS=' .env.example):[7] [7]"; do
  got=$(compose_days "${case%%:*}")
  if [ "$got" != "${case#*:}" ]; then
    echo "FAIL  .env with \"${case%%:*}\": expected ${case#*:}, received $got"
    exit 1
  fi
  echo "ok    .env with \"${case%%:*}\" gives $got"
done

docker run --rm --user 0:0 \
  -v "$START:/start.sh:ro" \
  --entrypoint /bin/sh "$IMAGE" -c '
set -eu
mkdir /tmp/bin
cat > /tmp/bin/influxdb3 <<"EOF"
#!/bin/sh
printf "started:"
printf " [%s]" "$@"
EOF
chmod +x /tmp/bin/influxdb3
PATH=/tmp/bin:$PATH
export PATH
TOKEN_FILE=/var/lib/influxdb3/admin-token.json
unset INFLUXDB3_RETENTION_DAYS INFLUXDB3_NODE_ID INFLUXDB3_TOKEN
failed=0

# fail <description>: prints $want and $got. echo changes a backslash in them, printf does not.
fail() {
    printf "FAIL  %s\n      expected: %s\n      received: %s\n" "$1" "$want" "$got"
    failed=1
}

# check <description> <expected exit code> <expected output> [NAME=value ...]
check() {
    desc=$1
    want="exit code $2: $3"
    shift 3
    code=0
    out=$(env "$@" /bin/sh /start.sh 2>&1) || code=$?
    got="exit code $code: $out"
    if [ "$got" = "$want" ]; then
        echo "ok    $desc"
    else
        fail "$desc"
    fi
}

SERVE="started: [serve] [--node-id=dinis-node] [--object-store=file] [--data-dir=/var/lib/influxdb3/data]"

# limits <value> <days>: InfluxDB starts with the limits for this number of days
limits() {
    files=$(($2 * 288))
    [ "$files" -ge 432 ] || files=432
    check "the value \"$1\" is $2 days" 0 \
        "$SERVE [--gen1-lookback-duration=$2d] [--query-file-limit=$files] [--without-auth]" \
        "INFLUXDB3_RETENTION_DAYS=$1"
}

# no_limits <value>: DINIS does not set a retention period, and InfluxDB keeps its defaults
no_limits() {
    check "the value \"$1\" sets no limits" 0 "$SERVE [--without-auth]" "INFLUXDB3_RETENTION_DAYS=$1"
}

# refused <value>: DINIS does not start with this value, and InfluxDB must not start
refused() {
    check "the value \"$1\" is refused" 1 \
        "influxdb3: INFLUXDB3_RETENTION_DAYS is \"$1\", which is not a whole number of days (use only digits)." \
        "INFLUXDB3_RETENTION_DAYS=$1"
}

check "no variable gives the limits for 60 days" 0 \
    "$SERVE [--gen1-lookback-duration=60d] [--query-file-limit=17280] [--without-auth]"
limits "" 60
limits 60 60
limits 1 1
limits 2 2
limits 365 365
# A shell calculates with 060 as the octal number 48, and it cannot calculate with 08
limits 060 60
limits 0060 60
limits 08 8
limits 090 90
limits +60 60
limits +060 60
limits 999999999999999 999999999999999

for value in 0 00 +0 -0 -1 -060; do
    no_limits "$value"
done
for value in 60d 60.0 0x3C " 60" "60 " "6 0" + - ++60 +-60 6-0 "*" "60
61"; do
    refused "$value"
done
for value in 1000000000000000 +1000000000000000 -99999999999999999999; do
    check "the value \"$value\" has too many digits" 1 \
        "influxdb3: INFLUXDB3_RETENTION_DAYS is \"$value\", which has more than 15 digits." \
        "INFLUXDB3_RETENTION_DAYS=$value"
done
no_limits -999999999999999

want="no token file"
got=$(ls "$TOKEN_FILE" 2>/dev/null) || got="no token file"
if [ "$got" = "$want" ]; then
    echo "ok    a start without a token makes no token file"
else
    fail "a start without a token makes no token file"
fi
mkdir -p "$(dirname "$TOKEN_FILE")/data"
# with_token <token> <token in the JSON file> <node>: a start with a token and a node name
with_token() {
    # With this file, the script does not start InfluxDB a first time to make the token "_admin".
    # scripts/influxdb3-token-test.sh tests that part with a real InfluxDB.
    mkdir -p "$(dirname "$TOKEN_FILE")/data/$3"
    : > "$(dirname "$TOKEN_FILE")/data/$3/.dinis-admin-token-made"
    # A file from an earlier start of the same container, with a mode that is too wide
    echo old > "$TOKEN_FILE"
    chmod 0644 "$TOKEN_FILE"
    check "a start with the token $1 and the node \"$3\"" 0 \
        "started: [serve] [--node-id=$3] [--object-store=file] [--data-dir=/var/lib/influxdb3/data] [--admin-token-file=$TOKEN_FILE] [--gen1-lookback-duration=60d] [--query-file-limit=17280] [--disable-authz] [health,ping]" \
        "INFLUXDB3_TOKEN=$1" "INFLUXDB3_NODE_ID=$3"
    got=$(stat -c %a "$TOKEN_FILE" && cat "$TOKEN_FILE") || got="no file"
    want=$(printf "600\n{\"token\": \"%s\", \"name\": \"admin\"}" "$2")
    if [ "$got" = "$want" ]; then
        echo "ok    the file for the token $1"
    else
        fail "the file for the token $1"
    fi
}
with_token apiv3_test apiv3_test node-2
with_token "apiv3_a\"b\\z" "apiv3_a\\\"b\\\\z" "node 2"

# The stand-in ends immediately, as an InfluxDB that does not start. The script must say that
# it did not make "_admin", and it must then start InfluxDB in the usual way.
check "InfluxDB does not start for the token _admin" 0 \
    "started: [serve] [--node-id=node-3] [--object-store=file] [--data-dir=/var/lib/influxdb3/data] [--admin-token-file=$TOKEN_FILE] [--gen1-lookback-duration=60d] [--query-file-limit=17280] [--http-bind=127.0.0.1:8182]influxdb3: WARNING: cannot make the admin token \"_admin\" (status 000). Each client that can connect to InfluxDB can possibly make it and get full access. The next start tries again.
started: [serve] [--node-id=node-3] [--object-store=file] [--data-dir=/var/lib/influxdb3/data] [--admin-token-file=$TOKEN_FILE] [--gen1-lookback-duration=60d] [--query-file-limit=17280] [--disable-authz] [health,ping]" \
    INFLUXDB3_TOKEN=apiv3_test INFLUXDB3_NODE_ID=node-3

# no_token_file <description> [NAME=value ...]: the script cannot write the token file, so
# it must not start InfluxDB. Its message is the last line: before it, a command that failed
# can write its own message.
no_token_file() {
    desc=$1
    shift
    want="exit code 1: influxdb3: cannot write the token file $TOKEN_FILE."
    code=0
    out=$(env INFLUXDB3_TOKEN=apiv3_test "$@" /bin/sh /start.sh 2>&1) || code=$?
    got="exit code $code: $(printf "%s\n" "$out" | tail -n 1)"
    if [ "$got" = "$want" ]; then
        echo "ok    $desc"
    else
        fail "$desc"
    fi
}
mkdir /tmp/broken
printf "#!/bin/sh\nexit 1\n" > /tmp/broken/sed
chmod +x /tmp/broken/sed
no_token_file "no start if sed fails" "PATH=/tmp/broken:$PATH"
rm -f "$TOKEN_FILE"
mkdir "$TOKEN_FILE"
no_token_file "no start if a directory has the name of the token file"

if [ "$failed" -ne 0 ]; then
    echo "the start script of the influxdb3 service is not correct"
    exit 1
fi
echo "the start script of the influxdb3 service is correct"
'
