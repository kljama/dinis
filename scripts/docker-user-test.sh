#!/bin/sh
# Tests the DINIS service of docker-compose.yml: it must run without root and without
# capabilities, and an update from an earlier version, which ran as root, must keep the data.
#
# Usage: scripts/docker-user-test.sh
#
# The script starts DINIS and InfluxDB of the Compose stack in a project of its own, with other
# container names, another network and no published port. It removes them, their volumes and the
# image that it builds at the end. It needs docker, docker compose and jq.
set -eu

cd "$(dirname "$0")/.."

TMP=$(mktemp -d)
FAULTS=0

# The changes for the test. A stack that runs on this system must not be in the way. The
# variables have fixed values: the .env of the user and the variables of the shell have no
# effect. If not, a DINIS_API_TOKEN there makes the checks fail, and with the INFLUXDB3_URL of
# a real InfluxDB, this DINIS writes its probe results into that database.
cat > "$TMP/test.yml" << 'EOF'
services:
  influxdb3:
    container_name: !reset null
    ports: !reset []
    environment: !override
      INFLUXDB3_NODE_ID: dinis-node
      INFLUXDB3_RETENTION_DAYS: "60"
  dinis:
    container_name: !reset null
    environment: !override
      DINIS_DATA: /data/dinis.json
      DINIS_PORT: "8080"
      INFLUXDB3_URL: http://influxdb3:8181
      INFLUXDB3_BUCKET: dinis
  dinis-data:
    container_name: !reset null
networks:
  default:
    ipam: !reset null
EOF

# DINIS as in the earlier versions: root, the default capabilities, no start job. It is the new
# image with these settings, not an image of an earlier version.
cat > "$TMP/earlier.yml" << 'EOF'
services:
  dinis:
    user: "0:0"
    cap_drop: !reset []
    security_opt: !reset []
    read_only: false
    depends_on: !override
      influxdb3:
        condition: service_healthy
EOF

new() { docker compose -p dinis-user-test -f docker-compose.yml -f "$TMP/test.yml" "$@"; }
earlier() { docker compose -p dinis-user-test -f docker-compose.yml -f "$TMP/test.yml" -f "$TMP/earlier.yml" "$@"; }

cleanup() {
    new down -v --rmi local > /dev/null 2>&1 || true
    rm -r "$TMP"
}
trap cleanup EXIT
trap 'exit 1' INT TERM

# check <text> <expected> <result>
check() {
    if [ "$2" = "$3" ]; then
        echo "ok: $1: $3"
    else
        echo "FAULT: $1: expected \"$2\", got \"$3\""
        FAULTS=$((FAULTS + 1))
    fi
}

# start <function> <text>: starts DINIS and waits until it is healthy
start() {
    if ! "$1" up -d --wait dinis > "$TMP/up.log" 2>&1; then
        echo "FAULT: $2: DINIS does not start. The end of the output, and the log of DINIS:"
        tail -n 5 "$TMP/up.log"
        new logs --tail 5 dinis dinis-data
        exit 1
    fi
    echo "ok: $2: DINIS is healthy"
}

in_dinis() { new exec -T dinis "$@"; }
# The status of the first process, one field
status() { in_dinis cat /proc/1/status | awk -v field="$1:" '$1 == field {print $2}'; }
# add <CIDR>: a change of an operator. DINIS must save it.
add() {
    in_dinis wget -Y off -q -O /dev/null --header 'Content-Type: application/json' \
        --post-data "{\"cidr\": \"$1\", \"description\": \"test\", \"enabled\": false}" \
        http://127.0.0.1:8080/api/cidrs && echo saved || echo "not saved"
}
# has <CIDR>: is the CIDR in the data file?
has() { in_dinis cat /data/dinis.json | jq --arg cidr "$1" '[.cidrs[] | select(.cidr == $cidr)] | length'; }
owners() { in_dinis find /data -exec stat -c %u:%g {} + | sort -u | tr '\n' ' '; }

new build -q dinis

# An installation of an earlier version. DINIS writes its data as root, also when it stops.
# The image of that version had a /data of root, and Docker gives this owner to a new volume.
start earlier "an earlier version"
in_dinis chown -R 0:0 /data
check "an earlier version: the user of DINIS" 0 "$(status Uid)"
check "an earlier version: a new CIDR" saved "$(add 192.0.2.0/28)"
check "an earlier version: the owner of the data" "0:0 " "$(owners)"

start new "the update"
check "the update: the user of DINIS" 10001 "$(status Uid)"
check "the update: the group of DINIS" 10001 "$(status Gid)"
check "the update: the effective capabilities" 0000000000000000 "$(status CapEff)"
check "the update: the capabilities that DINIS can get" 0000000000000000 "$(status CapBnd)"
check "the update: no new privileges" 1 "$(status NoNewPrivs)"
check "the update: the owner of the data" "10001:10001 " "$(owners)"
check "the update: the CIDR of the earlier version" 1 "$(has 192.0.2.0/28)"
check "the update: a new CIDR" saved "$(add 192.0.2.16/28)"
check "the update: the new CIDR in the data file" 1 "$(has 192.0.2.16/28)"
check "the update: a file that is not in /data" "read-only" \
    "$(in_dinis sh -c 'touch /tmp/test 2>&1 || true' | grep -q 'Read-only file system' && echo read-only || echo writable)"
check "the update: ICMP" 1 "$(new logs dinis | grep -c 'ICMP probes use an unprivileged ping socket')"

# Back to the earlier version, and the update again
start earlier "back to the earlier version"
check "back to the earlier version: a new CIDR" saved "$(add 192.0.2.32/28)"
start new "the second update"
check "the second update: the owner of the data" "10001:10001 " "$(owners)"
check "the second update: the CIDR of the earlier version" 1 "$(has 192.0.2.32/28)"

# A new installation: Docker makes an empty volume
new down -v > /dev/null 2>&1
start new "a new installation"
check "a new installation: the owner of the data" "10001:10001 " "$(owners)"
check "a new installation: a new CIDR" saved "$(add 192.0.2.0/28)"

if [ "$FAULTS" != 0 ]; then
    echo "$FAULTS check(s) failed"
    exit 1
fi
echo "All checks passed"
