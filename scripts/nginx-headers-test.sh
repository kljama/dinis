#!/bin/sh
# Tests the proxy headers that nginx sends to DINIS, the access log of nginx, and that nginx
# does not send its version.
#
# DINIS reads the host and the address of the client from these headers. It uses them for
# the client IP filter (DINIS_ALLOWED_CLIENT_IPS), for the host filter (DINIS_ALLOWED_HOSTS),
# and for the check of the Origin header. This test starts nginx with the configuration of
# the repository. An echo server takes the place of DINIS and returns the headers that it
# receives. For each location of the DINIS server, the test makes sure that:
#   - nginx sends the host of the client with its port.
#   - nginx sends the address that it sees, and not an X-Forwarded-For or X-Real-IP header
#     of the client.
# A URL can have a credential in its query string. The test makes sure that the access log
# has no query string, not of the request and not of the Referer header.
#
# The test needs Docker and jq. It uses the images of docker-compose.yml. Its containers and
# its temporary certificate are removed at the end.
#
# Usage: scripts/nginx-headers-test.sh [directory with nginx.conf and conf.d]
set -eu
# A relative directory is relative to the directory of the caller. With CDPATH, "cd" can
# print the directory: the script must not get that text.
CONF_DIR=$(CDPATH= cd -- "${1:-$(dirname -- "$0")/../docker/nginx}" && pwd)
CDPATH= cd -- "$(dirname -- "$0")/.."

NGINX_IMAGE=$(docker compose config --format json | jq -er '.services.nginx.image')
CERTS_IMAGE=$(docker compose config --format json | jq -er '.services["nginx-certs"].image')
echo "nginx image: $NGINX_IMAGE"

CERTS=$(mktemp -d)
trap 'rm -rf "$CERTS"' EXIT
# Not all shells call the EXIT trap after a signal. With these traps, they do.
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
if ! OUT=$(docker run --rm \
  -v "$(pwd)/docker/nginx/gen-self-signed.sh:/gen-self-signed.sh:ro" \
  -v "$CERTS:/certs" \
  --entrypoint /bin/sh "$CERTS_IMAGE" /gen-self-signed.sh 2>&1); then
  echo "$OUT"
  exit 1
fi

docker run --rm \
  -v "$CONF_DIR:/repo:ro" \
  -v "$CERTS:/etc/nginx/certs:ro" \
  --entrypoint /bin/sh "$NGINX_IMAGE" -c '
set -eu
cp /repo/nginx.conf /etc/nginx/nginx.conf
rm -f /etc/nginx/conf.d/*
cp /repo/conf.d/*.conf /etc/nginx/conf.d/
# The echo server takes the place of DINIS. An IP address needs no DNS resolver.
sed -i "s#http://dinis:8080#http://127.0.0.1:8080#" /etc/nginx/conf.d/default.conf
# In the image, the access log is the output of the container. The test reads it from a file.
sed -i "s#access_log  */var/log/nginx/access.log#access_log /tmp/access.log#" /etc/nginx/nginx.conf
cat > /etc/nginx/conf.d/zz-echo.conf <<"EOF"
server {
    listen 127.0.0.1:8080;
    access_log off;
    location / {
        default_type text/plain;
        return 200 "host=[$http_host] forwarded-host=[$http_x_forwarded_host] forwarded-for=[$http_x_forwarded_for] real-ip=[$http_x_real_ip]";
    }
}
EOF
nginx -t -q
nginx
i=0
until curl -sk -o /dev/null -m 2 https://127.0.0.1/ || [ "$i" -ge 20 ]; do i=$((i + 1)); sleep 0.25; done

fail=0
# check <description> <expected text> <curl arguments>
check() {
    desc=$1
    want=$2
    shift 2
    got=$(curl -sk -m 5 -w " http=%{http_version}" "$@" || true)
    case "$got" in
        *"$want"*) echo "ok    $desc" ;;
        *)
            echo "FAIL  $desc"
            echo "      expected: $want"
            echo "      received: $got"
            fail=1
            ;;
    esac
}

for path in /api/summary /api/stream /app.js; do
    check "$path: the host of the client with its port" \
        "host=[dinis.example:8443] forwarded-host=[dinis.example:8443]" \
        --http1.1 -H "Host: dinis.example:8443" "https://127.0.0.1$path"
    check "$path: the address that nginx sees" \
        "forwarded-for=[127.0.0.1] real-ip=[127.0.0.1]" \
        --http1.1 -H "Host: dinis.example" "https://127.0.0.1$path"
    check "$path: nginx replaces the address headers of the client" \
        "forwarded-for=[127.0.0.1] real-ip=[127.0.0.1]" \
        --http1.1 -H "Host: dinis.example" -H "X-Forwarded-For: 10.9.9.9" -H "X-Real-IP: 10.9.9.9" "https://127.0.0.1$path"
done
check "HTTP/2: the host of the client with its port" \
    "host=[dinis.example:8443] forwarded-host=[dinis.example:8443]" \
    --http2 -H "Host: dinis.example:8443" https://127.0.0.1/api/summary
check "HTTP/2: the request used HTTP/2" "http=2" \
    --http2 -H "Host: dinis.example:8443" https://127.0.0.1/api/summary
check "HTTP/1.0 without a Host header: nginx sends its server name" \
    "host=[_] forwarded-host=[_]" \
    --http1.0 -H "Host:" https://127.0.0.1/api/summary

# check_log <description> <Referer header> <Referer in the log>: the request has a query
# string. nginx writes the line after it sent the answer, so the test waits for the line with
# the user agent "test". The line of an earlier request can still come into the empty file.
check_log() {
    : > /tmp/access.log
    curl -sk -m 5 -o /dev/null --http1.1 -A test -H "Referer: $2" "https://127.0.0.1/api/summary?ticket=SECRET" || true
    i=0
    until grep -q -F "\"test\"" /tmp/access.log || [ "$i" -ge 20 ]; do i=$((i + 1)); sleep 0.1; done
    got=$(cat /tmp/access.log)
    want="\"GET /api/summary HTTP/1.1\" 200 [0-9]* \"$3\" \"test\" "
    if printf "%s\n" "$got" | grep -q -e "$want" && ! printf "%s\n" "$got" | grep -q SECRET; then
        echo "ok    access log: $1"
    else
        echo "FAIL  access log: $1"
        echo "      expected: $want"
        echo "      received: $got"
        fail=1
    fi
}
# With no text after the colon, curl sends no Referer header
check_log "no Referer header" "" "-"
check_log "a Referer header with no query string" "https://dinis.example:8443/a/b" "https://dinis.example:8443/a/b"
check_log "a Referer header with a query string" "https://dinis.example/a?token=SECRET" "https://dinis.example/a"
check_log "a Referer header with two question marks" "https://dinis.example/?a=1?token=SECRET" "https://dinis.example/"
check_log "a Referer header with a fragment" "https://dinis.example/#token=SECRET" "https://dinis.example/"
check_log "a Referer header with only a query string" "?token=SECRET" ""

# check_version <description> <status> <curl arguments>: nginx sends its name with no version,
# in the Server header and in the pages that it makes (a redirect, an error).
check_version() {
    desc=$1
    status=$2
    shift 2
    got=$(curl -ski -m 5 --http1.1 "$@" || true)
    if printf "%s\n" "$got" | grep -q "^HTTP/1.1 $status " &&
        printf "%s\n" "$got" | tr -d "\r" | grep -q -x "Server: nginx" &&
        ! printf "%s\n" "$got" | grep -q "nginx/[0-9]"; then
        echo "ok    no version: $desc"
    else
        echo "FAIL  no version: $desc"
        echo "      expected: status $status, \"Server: nginx\", and no version"
        echo "      received: $got"
        fail=1
    fi
}
check_version "an answer of DINIS" 200 https://127.0.0.1/api/summary
check_version "the redirect to HTTPS" 301 http://127.0.0.1/
check_version "an error page" 400 http://127.0.0.1:443/ # HTTP to the port for HTTPS

if [ "$fail" -ne 0 ]; then
    echo "the proxy headers, the access log or the Server header of nginx are not correct"
    exit 1
fi
echo "the proxy headers, the access log and the Server header of nginx are correct"
'
