#!/bin/sh
# Starts InfluxDB 3 Core for the Compose stack. The influxdb3 service of docker-compose.yml
# runs this file with the shell of its image. scripts/influxdb3-start-test.sh tests it.

# DINIS reads the same INFLUXDB3_RETENTION_DAYS. This script gets the same number from a value
# as DINIS (envInt in main.go): decimal digits, with one sign before them or not.
#
# An empty variable gives the limits for 60 days, although a new database then gets 7 days.
# An existing database keeps its period then, and previous versions set 60 days on it. With
# limits for 7 days, queries cannot read its older data.
VALUE=${INFLUXDB3_RETENTION_DAYS:-60}
DAYS=${VALUE#[+-]}
case "$DAYS" in
  ''|*[!0-9]*)
    # DINIS does not start with such a value
    echo "influxdb3: INFLUXDB3_RETENTION_DAYS is \"$VALUE\", which is not a whole number of days (use only digits)." >&2
    exit 1
    ;;
esac
# A shell calculates with 060 as an octal number (48): remove the zeros before the number
while [ "${DAYS#0}" != "$DAYS" ]; do DAYS=${DAYS#0}; done
# The result of the calculation below must fit the numbers of the shell (64 bits). The limit
# is lower than the limit of DINIS, and it also applies to a negative number.
if [ "${#DAYS}" -gt 15 ]; then
  echo "influxdb3: INFLUXDB3_RETENTION_DAYS is \"$VALUE\", which has more than 15 digits." >&2
  exit 1
fi

# With a retention period of N days, all N days stay queryable: the index of Parquet files
# loaded at startup covers N days (default 1 month), and a query may read N days of files
# (2 files per 10-minute block; default limit 432 files, about 72 hours). With 0 or a negative
# number, DINIS sets no retention period, and InfluxDB keeps its default limits.
LIMITS=""
case "$VALUE" in -*) DAYS="" ;; esac
if [ -n "$DAYS" ]; then
  FILES=$((DAYS * 288))
  [ "$FILES" -ge 432 ] || FILES=432
  LIMITS="--gen1-lookback-duration=${DAYS}d --query-file-limit=$FILES"
fi

# InfluxDB gives an admin token with the name "_admin" to the first client that asks for it, and
# it does not check the client. The token of the file has the name "admin" and does not stop
# this: each system that can connect to InfluxDB could get full access. So this script makes
# "_admin" itself and does not keep it. After that, InfluxDB refuses such a request.
#
# For this, InfluxDB starts one time on an address that only this container can use. It cannot
# get the name "_admin" for the token of the file: with data from an earlier version of this
# script, InfluxDB then does not start, because two names have the same token.
#
# The tokens belong to the node, so the file that says "done" is in the directory of the node.
DONE=/var/lib/influxdb3/data/${INFLUXDB3_NODE_ID:-dinis-node}/.dinis-admin-token-made

# stop_server: SIGTERM, and SIGKILL if InfluxDB does not stop in 20 seconds. A signal can
# start it a second time while it waits: the time then continues.
WAITED=0
stop_server() {
  kill -TERM "$SERVER" 2>/dev/null
  while kill -0 "$SERVER" 2>/dev/null && [ "$WAITED" -lt 40 ]; do
    sleep 0.5
    WAITED=$((WAITED + 1))
  done
  kill -KILL "$SERVER" 2>/dev/null
  wait "$SERVER" 2>/dev/null
}

# uptime_seconds: not the time of day, which can jump, for example at the start of a computer
# without a clock battery
uptime_seconds() {
  read -r UPTIME _ < /proc/uptime
  echo "${UPTIME%%.*}"
}

make_admin_token() {
  ADDRESS=127.0.0.1:8182
  influxdb3 serve \
    --node-id="${INFLUXDB3_NODE_ID:-dinis-node}" \
    --object-store=file \
    --data-dir=/var/lib/influxdb3/data \
    --admin-token-file="$FILE" \
    $LIMITS \
    --http-bind="$ADDRESS" &
  SERVER=$!
  trap 'stop_server; exit 143' TERM INT
  STATUS=000
  END=$(($(uptime_seconds) + 120))
  # 000: InfluxDB does not listen yet, or it does not answer
  while [ "$STATUS" = 000 ] && [ "$(uptime_seconds)" -lt "$END" ] && kill -0 "$SERVER" 2>/dev/null; do
    STATUS=$(curl --noproxy '*' -s -m 5 -o /dev/null -w '%{http_code}' -X POST "http://$ADDRESS/api/v3/configure/token/admin") || true
    [ "$STATUS" != 000 ] || sleep 0.5
  done
  # Before the stop, which can take some time: a signal can end this script there. The
  # parentheses: a shell can stop if it cannot write the file of ":".
  if [ "$STATUS" = 201 ] && ! (: > "$DONE"); then
    echo "influxdb3: WARNING: cannot write $DONE. The next start will have a warning about \"_admin\"." >&2
  fi
  stop_server
  trap - TERM INT
  case "$STATUS" in
    201)
      echo "influxdb3: made the admin token \"_admin\" and did not keep it. No client can make it now."
      ;;
    409)
      echo "influxdb3: WARNING: InfluxDB has an admin token \"_admin\", and it is not sure that this script made it. An unknown client can have it. (It can also come from a first start that was interrupted.) Refer to \"Unknown admin tokens in InfluxDB\" in the README." >&2
      ;;
    *)
      echo "influxdb3: WARNING: cannot make the admin token \"_admin\" (status $STATUS). Each client that can connect to InfluxDB can possibly make it and get full access. The next start tries again." >&2
      ;;
  esac
}

# $LIMITS has no quotes below: it is two arguments, or none
if [ -n "${INFLUXDB3_TOKEN:-}" ]; then
  mkdir -p /var/lib/influxdb3
  FILE=/var/lib/influxdb3/admin-token.json
  # In JSON, a backslash comes before each quote and each backslash of the token. Only the
  # owner can read the file, from the start: umask sets the mode of a new file only.
  (umask 077 && rm -f "$FILE" &&
    TOKEN=$(printf '%s' "$INFLUXDB3_TOKEN" | sed 's/["\\]/\\&/g') &&
    printf '{"token": "%s", "name": "admin"}\n' "$TOKEN" > "$FILE") || {
    echo "influxdb3: cannot write the token file $FILE." >&2
    exit 1
  }
  [ -e "$DONE" ] || make_admin_token
  exec influxdb3 serve \
    --node-id="${INFLUXDB3_NODE_ID:-dinis-node}" \
    --object-store=file \
    --data-dir=/var/lib/influxdb3/data \
    --admin-token-file="$FILE" \
    $LIMITS \
    --disable-authz health,ping
else
  # The file $DONE stays: without authentication, InfluxDB refuses each request to make or
  # change a token (status 405).
  exec influxdb3 serve \
    --node-id="${INFLUXDB3_NODE_ID:-dinis-node}" \
    --object-store=file \
    --data-dir=/var/lib/influxdb3/data \
    $LIMITS \
    --without-auth
fi
