#!/bin/sh
# Tests the proxy headers that nginx sends to DINIS.
#
# DINIS reads the host and the address of the client from these headers. It uses them for
# the client IP filter (DINIS_ALLOWED_CLIENT_IPS), for the host filter (DINIS_ALLOWED_HOSTS),
# and for the check of the Origin header. This test starts nginx with the configuration of
# the repository. An echo server takes the place of DINIS and returns the headers that it
# receives. For each location of the DINIS server, the test makes sure that:
#   - nginx sends the host of the client with its port.
#   - nginx sends the address that it sees, and not an X-Forwarded-For or X-Real-IP header
#     of the client.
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
sed -i "s#access_log .*;#access_log off;#" /etc/nginx/nginx.conf
cat > /etc/nginx/conf.d/zz-echo.conf <<"EOF"
server {
    listen 127.0.0.1:8080;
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

if [ "$fail" -ne 0 ]; then
    echo "nginx does not send the correct proxy headers to DINIS"
    exit 1
fi
echo "nginx sends the correct proxy headers to DINIS"
'
