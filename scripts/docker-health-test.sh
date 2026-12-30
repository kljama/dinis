#!/bin/sh
# Tests the health check of the DINIS image, and the port of DINIS in the Compose stack.
#
# Usage: scripts/docker-health-test.sh <image>
#
# The health check must ask the address on which DINIS listens (DINIS_HOST, DINIS_PORT). In the
# Compose stack, Nginx sends the requests to dinis:8080, so a DINIS_PORT in .env must not
# change the port there.
#
# The script starts one container after the other, with no published port, and removes each one.
# It needs docker, docker compose and jq.
set -eu

IMAGE=${1:?Usage: scripts/docker-health-test.sh <image>}
cd "$(dirname "$0")/.."

ID=
FAULTS=0
cleanup() {
    if [ -n "$ID" ]; then docker rm -f "$ID" > /dev/null 2>&1 || true; fi
    ID=
}
trap cleanup EXIT
trap 'exit 1' INT TERM

# expect <state> <text> <arguments of docker run: options, the image, flags of DINIS>
# The health check of the image, with shorter times.
expect() {
    WANT=$1
    TEXT=$2
    shift 2
    ID=$(docker run -d --health-interval 1s --health-retries 5 "$@")
    STATE=starting
    TRIES=0
    while [ "$STATE" = starting ] && [ "$TRIES" -lt 60 ]; do
        sleep 1
        TRIES=$((TRIES + 1))
        STATE=$(docker inspect -f '{{if .State.Running}}{{.State.Health.Status}}{{else}}stopped{{end}}' "$ID")
    done
    if [ "$STATE" = "$WANT" ]; then
        echo "ok: $TEXT: $STATE"
    else
        echo "FAULT: $TEXT: expected $WANT, got $STATE. The last health check and the log of DINIS:"
        docker inspect -f '{{with .State.Health}}{{range .Log}}{{.ExitCode}} {{.Output}}{{println}}{{end}}{{end}}' "$ID" | tail -n 3
        docker logs "$ID" 2>&1 | tail -n 5
        FAULTS=$((FAULTS + 1))
    fi
    cleanup
}

IPV6="--sysctl net.ipv6.conf.all.disable_ipv6=0 --sysctl net.ipv6.conf.lo.disable_ipv6=0"
NO_IPV6="--sysctl net.ipv6.conf.all.disable_ipv6=1 --sysctl net.ipv6.conf.lo.disable_ipv6=1"

expect healthy "no variable" "$IMAGE"
expect healthy "an empty port and an empty host" -e DINIS_PORT= -e DINIS_HOST= "$IMAGE"
expect healthy "another port" -e DINIS_PORT=9090 "$IMAGE"
expect healthy "a port with a sign" -e DINIS_PORT=+9090 "$IMAGE"
expect healthy "all interfaces and another port" -e DINIS_HOST=0.0.0.0 -e DINIS_PORT=9090 "$IMAGE"
expect healthy "an address that is not loopback" --hostname dinis-test -e DINIS_HOST=dinis-test "$IMAGE"
# shellcheck disable=SC2086 # IPV6 and NO_IPV6 have more than one argument
{
    # DINIS listens on one address of a name, the IPv4 address if there is one
    expect healthy "localhost with IPv6" $IPV6 -e DINIS_HOST=localhost "$IMAGE"
    expect healthy "localhost without IPv6" $NO_IPV6 -e DINIS_HOST=localhost "$IMAGE"
    expect healthy "localhost in brackets with IPv6" $IPV6 -e DINIS_HOST='[localhost]' "$IMAGE"
    expect healthy "localhost in capital letters with IPv6" $IPV6 -e DINIS_HOST=LOCALHOST "$IMAGE"
    expect healthy "an IPv6 address" $IPV6 -e DINIS_HOST=::1 "$IMAGE"
    expect healthy "an IPv6 address in brackets" $IPV6 -e DINIS_HOST='[::1]' -e DINIS_PORT=9090 "$IMAGE"
    expect healthy "all IPv6 interfaces" $IPV6 -e DINIS_HOST=:: "$IMAGE"
    expect healthy "all IPv6 interfaces, a system without IPv6" $NO_IPV6 -e DINIS_HOST=:: "$IMAGE"
    expect healthy "all IPv6 interfaces in brackets, a system without IPv6" $NO_IPV6 -e DINIS_HOST='[::]' "$IMAGE"
    expect healthy "another text for all IPv6 interfaces, a system without IPv6" $NO_IPV6 -e DINIS_HOST=::0 "$IMAGE"
    expect healthy "the long text for all IPv6 interfaces, a system without IPv6" $NO_IPV6 -e DINIS_HOST=0:0:0:0:0:0:0:0 "$IMAGE"
    expect healthy "empty brackets" $NO_IPV6 -e DINIS_HOST='[]' "$IMAGE"
}
# Docker can set http_proxy in each container. The check must not send its request to the proxy.
expect healthy "a proxy that does not answer" -e http_proxy=http://127.0.0.1:9 "$IMAGE"
# The health check cannot see a flag. These cases also show that the check can fail.
expect unhealthy "another port only as a flag" "$IMAGE" -port 9090
expect unhealthy "another port only as a flag, with an address" -e DINIS_HOST=127.0.0.1 "$IMAGE" -port 9090

# The port of DINIS in the Compose stack, with another port in the environment
PORT=$(DINIS_PORT=9090 docker compose config --format json | jq -r '.services.dinis.environment.DINIS_PORT // "8080"')
if [ "$PORT" = 8080 ]; then
    echo "ok: the Compose stack with DINIS_PORT=9090: DINIS has the port 8080"
else
    echo "FAULT: the Compose stack with DINIS_PORT=9090: DINIS has the port $PORT, and Nginx uses 8080"
    FAULTS=$((FAULTS + 1))
fi

if [ "$FAULTS" != 0 ]; then
    echo "$FAULTS check(s) failed"
    exit 1
fi
echo "All checks passed"
