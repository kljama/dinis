#!/bin/sh
# Tests docker/influxdb3/start.sh, the start script of the influxdb3 service.
#
# DINIS and this script read the same INFLUXDB3_RETENTION_DAYS. The test makes sure that the
# two get the same number from a value, and that the script does not start InfluxDB with a
# value that DINIS refuses. A stand-in takes the place of the influxdb3 program and prints
# its arguments.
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

docker run --rm --user 0:0 \
  -v "$START:/start.sh:ro" \
  --entrypoint /bin/sh "$IMAGE" -c '
set -eu
mkdir /tmp/bin
cat > /tmp/bin/influxdb3 <<"EOF"
#!/bin/sh
echo "started: $*"
EOF
chmod +x /tmp/bin/influxdb3
PATH=/tmp/bin:$PATH
export PATH
TOKEN_FILE=/var/lib/influxdb3/admin-token.json
unset INFLUXDB3_RETENTION_DAYS INFLUXDB3_NODE_ID INFLUXDB3_TOKEN
fail=0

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
        echo "FAIL  $desc"
        echo "      expected: $want"
        echo "      received: $got"
        fail=1
    fi
}

SERVE="started: serve --node-id=dinis-node --object-store=file --data-dir=/var/lib/influxdb3/data"

# limits <value> <days>: InfluxDB starts with the limits for this number of days
limits() {
    files=$(($2 * 288))
    [ "$files" -ge 432 ] || files=432
    check "the value \"$1\" is $2 days" 0 \
        "$SERVE --gen1-lookback-duration=$2d --query-file-limit=$files --without-auth" \
        "INFLUXDB3_RETENTION_DAYS=$1"
}

# no_limits <value>: DINIS does not set a retention period, and InfluxDB keeps its defaults
no_limits() {
    check "the value \"$1\" sets no limits" 0 "$SERVE --without-auth" "INFLUXDB3_RETENTION_DAYS=$1"
}

# refused <value>: DINIS does not start with this value, and InfluxDB must not start
refused() {
    check "the value \"$1\" is refused" 1 \
        "influxdb3: INFLUXDB3_RETENTION_DAYS is \"$1\", which is not a whole number of days (use only digits)." \
        "INFLUXDB3_RETENTION_DAYS=$1"
}

check "no variable is 60 days" 0 \
    "$SERVE --gen1-lookback-duration=60d --query-file-limit=17280 --without-auth"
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
check "a number that is too large is refused" 1 \
    "influxdb3: INFLUXDB3_RETENTION_DAYS is \"1000000000000000\", which is too large." \
    INFLUXDB3_RETENTION_DAYS=1000000000000000

[ ! -e "$TOKEN_FILE" ] || { echo "FAIL  a start without a token made $TOKEN_FILE"; fail=1; }
check "a start with a token and a node" 0 \
    "started: serve --node-id=node-2 --object-store=file --data-dir=/var/lib/influxdb3/data --admin-token-file=$TOKEN_FILE --gen1-lookback-duration=60d --query-file-limit=17280 --disable-authz health,ping" \
    INFLUXDB3_TOKEN=apiv3_test INFLUXDB3_NODE_ID=node-2
got=$(stat -c %a "$TOKEN_FILE" && cat "$TOKEN_FILE") || got="no file"
want="600
{\"token\": \"apiv3_test\", \"name\": \"admin\"}"
if [ "$got" = "$want" ]; then
    echo "ok    the token file"
else
    echo "FAIL  the token file"
    echo "      expected: $want"
    echo "      received: $got"
    fail=1
fi

if [ "$fail" -ne 0 ]; then
    echo "the start script of the influxdb3 service is not correct"
    exit 1
fi
echo "the start script of the influxdb3 service is correct"
'
