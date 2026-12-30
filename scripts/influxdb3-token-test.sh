#!/bin/sh
# Tests with a real InfluxDB that a client without a token cannot make an admin token.
#
# InfluxDB gives the token "_admin" to the first client that asks for it, without a check of the
# client. The token of INFLUXDB3_TOKEN has the name "admin", so it does not stop this.
# docker/influxdb3/start.sh makes "_admin" itself before other systems can connect.
#
# The test needs Docker and jq. It uses the image of docker-compose.yml and publishes no port.
# It removes its container and its volumes at the end.
#
# Usage: scripts/influxdb3-token-test.sh [start script]
set -eu
START=${1:-$(dirname -- "$0")/../docker/influxdb3/start.sh}
START=$(CDPATH= cd -- "$(dirname -- "$START")" && pwd)/$(basename -- "$START")
CDPATH= cd -- "$(dirname -- "$0")/.."

IMAGE=$(docker compose config --format json | jq -er '.services.influxdb3.image')
echo "influxdb3 image: $IMAGE"
NAME=dinis-influxdb3-token-test-$$
TOKEN=apiv3_token_of_the_test
OTHER=apiv3_another_token_of_the_test
FAULTS=0

cleanup() {
    docker rm -f "$NAME" > /dev/null 2>&1 || true
    docker volume rm "$NAME-1" "$NAME-2" "$NAME-3" "$NAME-4" "$NAME-5" > /dev/null 2>&1 || true
}
trap cleanup EXIT
trap 'exit 1' INT TERM

# expect <description> <expected> <received>
expect() {
    if [ "$2" = "$3" ]; then
        echo "ok    $1"
    else
        printf 'FAIL  %s\n      expected: %s\n      received: %s\n' "$1" "$2" "$3"
        FAULTS=$((FAULTS + 1))
    fi
}

# start <volume> <token> [node]: the start script, as in the Compose stack. A client in the
# container asks for an admin token again and again, from the first moment, and writes each status.
start() {
    run "$@"
    ready
}
run() {
    docker rm -f "$NAME" > /dev/null 2>&1 || true
    docker run -d --name "$NAME" --user 0:0 -e "INFLUXDB3_TOKEN=$2" -e "INFLUXDB3_NODE_ID=${3:-}" \
        -v "$START:/start.sh:ro" -v "$NAME-$1:/var/lib/influxdb3/data" \
        --entrypoint /bin/sh "$IMAGE" -c '
            (for i in $(seq 1 600); do
                 curl -s -m 2 -o /dev/null -w "%{http_code}\n" -X POST http://127.0.0.1:8181/api/v3/configure/token/admin
                 sleep 0.05
             done > /tmp/asked.txt 2>/dev/null) &
            exec /bin/sh /start.sh' > /dev/null
}

# old_start <volume> <token>: InfluxDB as an earlier version of start.sh started it
old_start() {
    docker rm -f "$NAME" > /dev/null 2>&1 || true
    docker run -d --name "$NAME" --user 0:0 -v "$NAME-$1:/var/lib/influxdb3/data" \
        --entrypoint /bin/sh "$IMAGE" -c '
            umask 077
            printf "{\"token\": \"%s\", \"name\": \"admin\"}\n" "$0" > /var/lib/influxdb3/admin-token.json
            exec influxdb3 serve --node-id=dinis-node --object-store=file --data-dir=/var/lib/influxdb3/data \
                --admin-token-file=/var/lib/influxdb3/admin-token.json --disable-authz health,ping' "$2" > /dev/null
    ready
}

ready() {
    for _ in $(seq 1 60); do
        if docker exec "$NAME" curl -f -s -m 2 -o /dev/null http://127.0.0.1:8181/health 2> /dev/null; then return; fi
        sleep 1
    done
    echo "InfluxDB does not answer. Its log:"
    docker logs "$NAME" 2>&1 | tail -n 20
    exit 1
}

# status <token> <method> <path> [body]: the status of a request
status() {
    docker exec "$NAME" curl -s -m 10 -o /dev/null -w '%{http_code}' -X "$2" -H "Authorization: Bearer $1" \
        -H 'Content-Type: application/json' ${4:+-d "$4"} "http://127.0.0.1:8181$3"
}
databases() {
    docker exec "$NAME" curl -s -m 10 -H "Authorization: Bearer $1" \
        "http://127.0.0.1:8181/api/v3/configure/database?format=json" | jq -r '.[]["iox::database"]' | grep -c '^kept$' || true
}
ask() { docker exec "$NAME" curl -s -m 10 -o /dev/null -w '%{http_code}' -X POST http://127.0.0.1:8181/api/v3/configure/token/admin; }
asked() { docker exec "$NAME" grep -c '^201$' /tmp/asked.txt || true; }
warnings() { docker logs "$NAME" 2>&1 | grep -c 'influxdb3: WARNING' || true; }
list() { status "$1" GET '/api/v3/configure/database?format=json'; }

echo "== new data"
start 1 "$TOKEN"
expect "the token of INFLUXDB3_TOKEN works" 200 "$(list "$TOKEN")"
expect "a client without a token gets no admin token" 409 "$(ask)"
sleep 3
expect "a client that asks during the start gets no admin token" 0 "$(asked)"
expect "no warning" 0 "$(warnings)"

echo "== the second start"
start 1 "$TOKEN"
expect "the token works" 200 "$(list "$TOKEN")"
expect "a client without a token gets no admin token" 409 "$(ask)"
expect "no warning" 0 "$(warnings)"

echo "== data from an earlier version"
old_start 2 "$TOKEN"
expect "make a database" 200 "$(status "$TOKEN" POST /api/v3/configure/database '{"db":"kept"}')"
docker stop -t 20 "$NAME" > /dev/null
start 2 "$TOKEN"
expect "the token works" 200 "$(list "$TOKEN")"
expect "the database is there" 1 "$(databases "$TOKEN")"
expect "a client without a token gets no admin token" 409 "$(ask)"
expect "a client that asks during the start gets no admin token" 0 "$(asked)"
expect "no warning" 0 "$(warnings)"

echo "== data from an earlier version, and a client made an admin token"
old_start 3 "$TOKEN"
expect "a client without a token gets an admin token (the fault)" 201 "$(ask)"
docker stop -t 20 "$NAME" > /dev/null
start 3 "$TOKEN"
expect "the token works" 200 "$(list "$TOKEN")"
expect "the log has a warning" 1 "$(warnings)"

echo "== data without a token, then a token"
start 4 ""
expect "a request without a token works" 200 "$(docker exec "$NAME" curl -s -o /dev/null -w '%{http_code}' 'http://127.0.0.1:8181/api/v3/configure/database?format=json')"
start 4 "$OTHER"
expect "the token works" 200 "$(list "$OTHER")"
expect "another token does not work" 401 "$(list "$TOKEN")"
expect "a client without a token gets no admin token" 409 "$(ask)"

echo "== another node on the same data volume"
# Each node has its own tokens
start 1 "$TOKEN" node-2
expect "the token works" 200 "$(list "$TOKEN")"
expect "a client without a token gets no admin token" 409 "$(ask)"
sleep 3
expect "a client that asks during the start gets no admin token" 0 "$(asked)"
expect "no warning" 0 "$(warnings)"
start 1 "$TOKEN"
expect "the first node again: a client without a token gets no admin token" 409 "$(ask)"
expect "no warning" 0 "$(warnings)"

echo "== some time without a token, then the token again"
# InfluxDB without authentication refuses each request to make or change a token
start 1 ""
expect "without authentication: a client cannot make _admin" 405 "$(ask)"
expect "without authentication: a client cannot regenerate _admin" 405 "$(status none POST /api/v3/configure/token/admin/regenerate)"
expect "without authentication: a client cannot make a named admin token" 405 \
    "$(status none POST /api/v3/configure/token/named_admin '{"token_name":"unknown"}')"
expect "without authentication: a client cannot delete a token" 405 "$(status none DELETE '/api/v3/configure/token?token_name=_admin')"
start 1 "$TOKEN"
expect "the token works" 200 "$(list "$TOKEN")"
expect "a client without a token gets no admin token" 409 "$(ask)"
expect "no warning" 0 "$(warnings)"

echo "== a stop during the first start"
run 5 "$TOKEN"
# Wait for the InfluxDB of the first start. [2]: the pattern must not find this command.
for _ in $(seq 1 100); do
    if docker exec "$NAME" sh -c 'grep -q "127.0.0.1:818[2]" /proc/[0-9]*/cmdline' 2> /dev/null; then break; fi
    sleep 0.1
done
BEGIN=$(date +%s)
docker stop -t 30 "$NAME" > /dev/null
TIME=$(($(date +%s) - BEGIN))
expect "the script stops on the signal of Docker" yes "$([ "$TIME" -lt 25 ] && echo yes || echo "$TIME s")"
expect "the script had the signal in the first start" 143 "$(docker inspect -f '{{.State.ExitCode}}' "$NAME")"
start 5 "$TOKEN"
expect "the token works" 200 "$(list "$TOKEN")"
expect "a client without a token gets no admin token" 409 "$(ask)"

echo "== the stop"
BEGIN=$(date +%s)
docker stop -t 30 "$NAME" > /dev/null
SECONDS_TO_STOP=$(($(date +%s) - BEGIN))
expect "InfluxDB stops on the signal of Docker" yes "$([ "$SECONDS_TO_STOP" -lt 25 ] && echo yes || echo "$SECONDS_TO_STOP s")"

if [ "$FAULTS" != 0 ]; then
    echo "$FAULTS check(s) failed"
    exit 1
fi
echo "All checks passed"
