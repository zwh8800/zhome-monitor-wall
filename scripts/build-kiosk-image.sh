#!/usr/bin/env bash
# Build the linux/amd64 kiosk image.
#
# On an amd64 Linux host this is a plain `docker build` (Go compiles natively).
# On Apple Silicon (or any non-amd64 host) running the Go toolchain inside QEMU
# through the legacy builder can crash with a Go compiler segfault. Instead we
# cross-compile the static Go binary natively, then build only the runtime stage
# (Debian packages) under emulation. No buildx plugin is required.
set -Eeuo pipefail
cd "$(dirname "$0")/.."

IMAGE="${1:-zhome-monitor-wall-kiosk:latest}"
HOST="$(uname -s)-$(uname -m)"

if [[ "$HOST" == "Linux-x86_64" ]]; then
    echo "==> native amd64 build: $IMAGE"
    docker build --platform linux/amd64 -t "$IMAGE" .
    exit 0
fi

if ! command -v go >/dev/null 2>&1; then
    echo "error: Go is required to cross-compile on $HOST" >&2
    exit 1
fi

mkdir -p .build
echo "==> cross-compiling linux/amd64 monitor binary"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w" -o .build/zhome-monitor-wall .

echo "==> preparing emulated runtime build (Dockerfile runtime stage)"
awk '/^FROM debian:bookworm-slim/{found=1} found' Dockerfile \
  | sed 's#^COPY --from=build /out/zhome-monitor-wall /usr/local/bin/zhome-monitor-wall$#COPY .build/zhome-monitor-wall /usr/local/bin/zhome-monitor-wall#' \
  > .build/kiosk.Dockerfile
grep -q '^COPY \.build/zhome-monitor-wall /usr/local/bin/zhome-monitor-wall$' .build/kiosk.Dockerfile \
    || { echo "error: could not derive runtime Dockerfile from Dockerfile" >&2; exit 1; }

echo "==> building runtime image: $IMAGE"
# buildx is not installed in this environment; the legacy builder still works
# with the generated single-stage Dockerfile.
DOCKER_BUILDKIT=0 docker build --platform linux/amd64 \
    -f .build/kiosk.Dockerfile -t "$IMAGE" .
