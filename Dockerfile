# Stage 1: Build
FROM golang:1.27-alpine AS builder

WORKDIR /src
COPY go.mod ./
RUN go mod download
# .dockerignore: the build context has only go.mod, the Go files of this directory, and pkg/
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /dinis .

# Stage 2: Runtime
FROM alpine:3.25

# DINIS does not run as root. docker-compose.yml has the same user ID and group ID.
RUN apk add --no-cache ca-certificates iputils tzdata \
    && adduser -D -H -u 10001 dinis \
    && mkdir -p /data \
    && chown dinis:dinis /data

COPY --from=builder /dinis /usr/local/bin/dinis

USER 10001:10001

EXPOSE 8080

# The health check asks 127.0.0.1 first. DINIS answers there if it listens on all interfaces
# (the default) or on localhost, in each form of these values. If that request fails, the
# check asks the address of DINIS_HOST. An IPv6 address in a URL needs brackets. DINIS accepts
# a port with a plus sign, and wget does not. -Y off: wget must not use the proxy of the
# variable http_proxy, which Docker can set in each container.
# The check cannot see the flags -host and -port: use the variables in a container.
HEALTHCHECK --interval=10s --timeout=3s --retries=3 \
  CMD port="${DINIS_PORT:-8080}"; port="${port#+}"; host="$DINIS_HOST"; \
    wget -Y off -q -O - "http://127.0.0.1:$port/health" && exit 0; \
    [ -n "$host" ] || exit 1; \
    case "$host" in "["*) ;; *:*) host="[$host]" ;; esac; \
    wget -Y off -q -O - "http://$host:$port/health" || exit 1

ENTRYPOINT ["dinis"]
