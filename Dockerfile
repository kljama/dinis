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

# The health check asks the address on which DINIS listens: DINIS_HOST and DINIS_PORT.
# - All interfaces and localhost: 127.0.0.1. DINIS listens there, and wget can take ::1 for
#   these values, where DINIS possibly does not listen.
# - An IPv6 address in a URL needs brackets.
# - DINIS accepts a port with a plus sign, and wget does not.
# The check cannot see the flags -host and -port: use the variables in a container.
HEALTHCHECK --interval=10s --timeout=3s --retries=3 \
  CMD host="$DINIS_HOST"; port="${DINIS_PORT:-8080}"; \
    case "$host" in \
      ""|0.0.0.0|::|"[::]"|"[]"|localhost) host=127.0.0.1 ;; \
      "["*) ;; \
      *:*) host="[$host]" ;; \
    esac; \
    wget -q -O - "http://$host:${port#+}/health" || exit 1

ENTRYPOINT ["dinis"]
