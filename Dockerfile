# syntax=docker/dockerfile:1
# zhome-monitor-wall kiosk: Go monitor server + cage (wlroots) + Chromium.
#
# The image is intentionally appliance-like. The entrypoint, Go server and
# seatd run as root (seatd needs device access and there is no host logind
# session); cage + Chromium run as the unprivileged kiosk user because cage
# refuses root. Do not expose its HTTP port by default; keep it on the private LAN.

FROM golang:1.22-bookworm AS build
ARG TARGETOS=linux
ARG TARGETARCH=amd64
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY web ./web
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/zhome-monitor-wall .

FROM debian:bookworm-slim AS cage-build
ARG DEBIAN_FRONTEND=noninteractive
ARG CAGE_VERSION=0.1.4
ARG CAGE_SHA256=dfe27fb0c7d43db72d6c82f01e2736580a0791a23ba69d7b56285d08af98ad90
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
    build-essential ca-certificates curl meson ninja-build patch pkg-config \
    libwayland-dev libwlroots-dev libxkbcommon-dev wayland-protocols \
 && rm -rf /var/lib/apt/lists/*

# Debian's cage 0.1.4 has no way to request an output mode and some older
# kernels only advertise fallback modes for the attached monitor. Build the
# same release with Debian 0.1.4-4's patch series (vendored in patches/; see
# each header for origin), plus one small patch that reads
# CAGE_OUTPUT_MODE=WIDTHxHEIGHT@HZ and uses wlroots 0.15's custom mode support.
# Without the variable the compositor keeps upstream's preferred-mode behavior.
WORKDIR /tmp/cage
RUN curl -fsSL -o cage.tar.gz \
    "https://github.com/cage-kiosk/cage/releases/download/v${CAGE_VERSION}/cage-${CAGE_VERSION}.tar.gz" \
 && echo "${CAGE_SHA256}  cage.tar.gz" | sha256sum -c - \
 && tar --strip-components=1 -xzf cage.tar.gz
COPY patches/cage-0.1.4-subproject-wlroots.patch /tmp/cage/
COPY patches/cage-0.1.4-wlroots-0.15.patch /tmp/cage/
COPY patches/cage-0.1.4-output-mode.patch /tmp/cage/
RUN patch -p1 < cage-0.1.4-subproject-wlroots.patch \
 && patch -p1 < cage-0.1.4-wlroots-0.15.patch \
 && patch -p1 < cage-0.1.4-output-mode.patch \
 && meson setup build --buildtype=release -Dman-pages=disabled --prefix=/usr \
 && meson compile -C build \
 && DESTDIR=/tmp/cage-install meson install -C build

FROM debian:bookworm-slim
ARG DEBIAN_FRONTEND=noninteractive

# cage pulls in wlroots/libwayland. The patched binary is built with XWayland
# disabled; the runtime xwayland package is a harmless legacy extra (Chromium
# uses native Wayland, and no X server is launched).
# Mesa's i915/iris DRI driver is required by cage's GLES2 DRM renderer and by
# Chromium's GPU process. The runtime cage package supplies its shared library
# dependencies; the patched binary is installed separately below.
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
    ca-certificates curl tini \
    cage seatd chromium xwayland \
    libgl1-mesa-dri libegl1 libegl-mesa0 libgles2 libgbm1 \
    fonts-noto-cjk fonts-dejavu-core \
    tzdata \
 && rm -rf /var/lib/apt/lists/*

# cage refuses to run as root. The entrypoint keeps the server and seatd as
# root but runs cage + Chromium under this unprivileged system user; seatd
# creates /run/seatd.sock owned by kiosk so the compositor can connect.
RUN useradd --system --user-group --home-dir /var/lib/kiosk \
    --shell /usr/sbin/nologin --create-home kiosk

COPY --from=build /out/zhome-monitor-wall /usr/local/bin/zhome-monitor-wall
COPY --from=cage-build /tmp/cage-install/usr/bin/cage /usr/local/bin/cage
COPY docker-entrypoint.sh /usr/local/bin/kiosk-entrypoint
RUN chmod 0755 /usr/local/bin/zhome-monitor-wall /usr/local/bin/cage \
    /usr/local/bin/kiosk-entrypoint

# HTTP is bound to loopback inside the container by default: the only consumer
# is the kiosk browser. The Prometheus URL is reachable over the Docker bridge.
ENV TZ=Asia/Shanghai \
    MONITOR_WALL_CONFIG=/etc/zhome-monitor-wall/config.yaml \
    MONITOR_WALL_ADDR=127.0.0.1:8787 \
    MONITOR_WALL_REFRESH=15s \
    KIOSK_URL=http://127.0.0.1:8787/ \
    KIOSK_OUTPUT_MODE=1920x1080@60 \
    KIOSK_GPU=1

ENTRYPOINT ["/usr/bin/tini", "-g", "--", "/usr/local/bin/kiosk-entrypoint"]
