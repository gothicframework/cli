# Go build stage
FROM golang:1.26-bookworm AS builder

# glibc base (bookworm): GOTOOLCHAIN=auto lets `go` download the exact toolchain
# the project's go.mod asks for, so ANY user go.mod version builds. The official
# golang image pins GOTOOLCHAIN=local, which refuses a newer go.mod.
ENV GOTOOLCHAIN=auto
# Defense-in-depth: a stray go.work in the build context references host paths
# that don't exist in the container.
ENV GOWORK=off

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .

# Build the Go application
RUN CGO_ENABLED=0 GOOS=linux go build -o /app .

# Final stage
FROM debian:bookworm-slim

RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    && rm -rf /var/lib/apt/lists/*

# The builder emits the binary AT /app (a plain file). COPY it into place
# BEFORE any WORKDIR can create a directory at the same path: WORKDIR /app plus
# COPY /app /app would nest the binary at /app/app and CMD would exec a
# directory ("failed to load /app: permission denied").
COPY --from=builder /app /app

# The basic serving profile (GCPCloudRunBasic) serves /public/* from the
# container disk: the generated assets ride in the image next to the process
# CWD. On EMBEDDED they are already inside the binary and this copy is simply
# unused; the CDN profile streams from the bucket instead.
COPY --from=builder /src/public /public

# The server binds HTTP_LISTEN_ADDR (":80" when unset), a port a non-root Cloud
# Run process cannot bind and not the port Cloud Run probes. Pin the listener
# to :8080, the port the service forwards traffic to (the image ENV is a
# default: an HTTP_LISTEN_ADDR in the stage ENV still wins).
EXPOSE 8080
ENV PORT=8080
ENV HTTP_LISTEN_ADDR=:8080

CMD ["/app"]
