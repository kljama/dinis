#!/bin/sh
# Starts InfluxDB 3 Core for the Compose stack. The influxdb3 service of docker-compose.yml
# runs this file with the shell of its image. scripts/influxdb3-start-test.sh tests it.

# DINIS reads the same INFLUXDB3_RETENTION_DAYS. This script gets the same number from a value
# as DINIS (envInt in main.go): decimal digits, with one sign before them or not. An empty
# variable is 60 days.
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
  exec influxdb3 serve \
    --node-id="${INFLUXDB3_NODE_ID:-dinis-node}" \
    --object-store=file \
    --data-dir=/var/lib/influxdb3/data \
    --admin-token-file="$FILE" \
    $LIMITS \
    --disable-authz health,ping
else
  exec influxdb3 serve \
    --node-id="${INFLUXDB3_NODE_ID:-dinis-node}" \
    --object-store=file \
    --data-dir=/var/lib/influxdb3/data \
    $LIMITS \
    --without-auth
fi
