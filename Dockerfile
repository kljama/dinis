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

RUN apk add --no-cache ca-certificates iputils tzdata \
    && mkdir -p /data

COPY --from=builder /dinis /usr/local/bin/dinis

EXPOSE 8080

# The health check asks the address on which DINIS listens: DINIS_HOST and DINIS_PORT. An IPv6
# address in a URL needs brackets. The check cannot see the flags -host and -port: use the
# variables in a container.
HEALTHCHECK --interval=10s --timeout=3s --retries=3 \
  CMD host="${DINIS_HOST:-127.0.0.1}"; \
    case "$host" in "["*) ;; *:*) host="[$host]" ;; esac; \
    wget -q -O - "http://$host:${DINIS_PORT:-8080}/health" || exit 1

ENTRYPOINT ["dinis"]
