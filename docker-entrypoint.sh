#!/usr/bin/env bash
# Supervisor for the kiosk container. Starts the Go service as root, then a
# private root seatd (non-VT-bound) and cage + Chromium as the unprivileged
# "kiosk" user on the DRM output (cage refuses to run as root).
set -Eeuo pipefail

log() { printf '[kiosk] %s\n' "$*" >&2; }

export TZ="${TZ:-Asia/Shanghai}"
export MONITOR_WALL_ADDR="${MONITOR_WALL_ADDR:-127.0.0.1:8787}"
export MONITOR_WALL_REFRESH="${MONITOR_WALL_REFRESH:-15s}"
KIOSK_URL="${KIOSK_URL:-http://127.0.0.1:8787/}"
KIOSK_BACKEND="${KIOSK_BACKEND:-drm}"
KIOSK_DRM_CARD="${KIOSK_DRM_CARD:-}"
KIOSK_RENDER_DEVICE="${KIOSK_RENDER_DEVICE:-/dev/dri/renderD128}"
KIOSK_OUTPUT_MODE="${KIOSK_OUTPUT_MODE-1920x1080@60}"
KIOSK_GPU="${KIOSK_GPU:-1}"
SEATD_SOCK="${SEATD_SOCK:-/run/seatd.sock}"

APP_PID=""
SEATD_PID=""
CAGE_PID=""

cleanup() {
    trap - EXIT INT TERM
    local pid
    for pid in "$CAGE_PID" "$APP_PID" "$SEATD_PID"; do
        if [[ -n "$pid" ]]; then
            kill -TERM "$pid" 2>/dev/null || true
        fi
    done
    wait 2>/dev/null || true
}
trap cleanup EXIT
trap 'exit 0' INT TERM

if ! id kiosk >/dev/null 2>&1; then
    log "image is missing the kiosk user (rebuild the image from this repo)"
    exit 1
fi

# DRM 卡号会随内核枚举变化（例如 i915 可能注册为 card1 而不是 card0）。
# 未显式指定 KIOSK_DRM_CARD 时，优先选有 connected 连接器的卡，其次任取第一张卡。
find_drm_card() {
    local status name dev
    for status in /sys/class/drm/card[0-9]*-*/status; do
        [[ -r "$status" ]] || continue
        [[ "$(cat "$status" 2>/dev/null)" == "connected" ]] || continue
        name="${status#/sys/class/drm/}"
        name="${name%%-*}"
        dev="/dev/dri/${name}"
        if [[ -e "$dev" ]]; then
            printf '%s\n' "$dev"
            return 0
        fi
    done
    for dev in /dev/dri/card[0-9]*; do
        [[ -e "$dev" ]] || continue
        printf '%s\n' "$dev"
        return 0
    done
    return 1
}

if [[ -z "$KIOSK_DRM_CARD" ]]; then
    if KIOSK_DRM_CARD="$(find_drm_card)"; then
        log "detected DRM device ${KIOSK_DRM_CARD}"
    else
        KIOSK_DRM_CARD=""
    fi
fi

# The host DRM GIDs differ between machines. Docker's --group-add is not
# reliable here because runuser rebuilds the supplementary group list from
# /etc/group. Add the kiosk user to the actual GIDs inside the container so
# cage (via seatd) and Chromium's GPU process can open the devices.
grant_dri_access() {
    local device="$1" gid group
    [[ -e "$device" ]] || return 0
    gid="$(stat -c '%g' "$device")"
    [[ "$gid" == "0" ]] && return 0
    group="$(getent group "$gid" | cut -d: -f1 || true)"
    if [[ -z "$group" ]]; then
        group="kiosk-dri-${gid}"
        groupadd --gid "$gid" "$group"
    fi
    if ! id -nG kiosk | tr ' ' '\n' | grep -Fxq "$group"; then
        usermod -aG "$group" kiosk
        log "granted kiosk access to ${device} (group=${group}, gid=${gid})"
    fi
}
grant_dri_access "$KIOSK_DRM_CARD"
grant_dri_access "$KIOSK_RENDER_DEVICE"

mkdir -p /run/kiosk /tmp
chown kiosk:kiosk /run/kiosk
chmod 0700 /run/kiosk
export XDG_RUNTIME_DIR=/run/kiosk
export CAGE_OUTPUT_MODE="$KIOSK_OUTPUT_MODE"

# The server blocks on its first Prometheus snapshot (30s timeout) before it
# starts listening, so allow a generous readiness window.
log "starting monitor server on ${MONITOR_WALL_ADDR} (config=${MONITOR_WALL_CONFIG:-/etc/zhome-monitor-wall/config.yaml})"
/usr/local/bin/zhome-monitor-wall &
APP_PID=$!

# If MONITOR_WALL_ADDR is :8787, 0.0.0.0:8787 or [::]:8787, curl needs a
# connectable loopback host instead.
addr_host="${MONITOR_WALL_ADDR%:*}"
addr_port="${MONITOR_WALL_ADDR##*:}"
case "$addr_host" in
    ""|0.0.0.0|"[::]") health_url="http://127.0.0.1:${addr_port}/healthz" ;;
    *) health_url="http://${MONITOR_WALL_ADDR}/healthz" ;;
esac
for _ in $(seq 1 90); do
    if curl -fsS --max-time 2 "$health_url" >/dev/null 2>&1; then
        break
    fi
    if ! kill -0 "$APP_PID" 2>/dev/null; then
        log "monitor server exited before becoming ready"
        wait "$APP_PID" || true
        exit 1
    fi
    sleep 0.5
done
if ! curl -fsS --max-time 2 "$health_url" >/dev/null 2>&1; then
    log "monitor server did not become ready at ${health_url}"
    exit 1
fi
log "monitor server ready"

if [[ "$KIOSK_BACKEND" == "headless" ]]; then
    # Test-only mode: verifies the compositor + browser stack without a DRM
    # connector. GLES2 is required here; the pixman headless output fails
    # wlroots' output test in this cage/wlroots version. It still exercises
    # /dev/dri for Chromium's GPU process when the device is passed in.
    log "starting headless test cage (no display output)"
    export WLR_BACKENDS=headless
    export WLR_RENDERER=gles2
    export WLR_HEADLESS_OUTPUTS="${WLR_HEADLESS_OUTPUTS:-1}"
else
    if [[ -z "$KIOSK_DRM_CARD" ]]; then
        log "no DRM card found under /dev/dri; pass --device /dev/dri:/dev/dri to docker run"
        exit 1
    fi
    if [[ ! -e "$KIOSK_DRM_CARD" ]]; then
        log "DRM device ${KIOSK_DRM_CARD} not found; pass --device /dev/dri:/dev/dri to docker run"
        exit 1
    fi
    log "starting seatd (non-VT-bound) on ${SEATD_SOCK}"
    rm -f "$SEATD_SOCK"
    SEATD_VTBOUND=0 seatd -u kiosk -g kiosk -l info &
    SEATD_PID=$!
    for _ in $(seq 1 50); do
        [[ -S "$SEATD_SOCK" ]] && break
        if ! kill -0 "$SEATD_PID" 2>/dev/null; then
            log "seatd exited before creating ${SEATD_SOCK}"
            exit 1
        fi
        sleep 0.1
    done
    if [[ ! -S "$SEATD_SOCK" ]]; then
        log "seatd socket ${SEATD_SOCK} did not appear"
        exit 1
    fi

    export SEATD_SOCK
    export LIBSEAT_BACKEND=seatd
    # 只加载 drm 时 wlroots 不会创建 libinput 后端，传入的键鼠不会被读取；
    # 同时加载 libinput 才能把 /dev/input 的事件交给 cage/Chromium。
    export WLR_BACKENDS=drm,libinput
    export WLR_RENDERER=gles2
    export WLR_DRM_DEVICES="$KIOSK_DRM_CARD"
    # 部分 Intel i915 上 atomic pageflip 会报 EBUSY；默认走 legacy pageflip。
    # 显式传 WLR_DRM_NO_ATOMIC=0（或空）时恢复 wlroots 的 atomic 路径。
    export WLR_DRM_NO_ATOMIC="${WLR_DRM_NO_ATOMIC-1}"
    # 没有映射 /dev/input 的部署仍可启动；有设备时 libinput 照常使用。
    export WLR_LIBINPUT_NO_DEVICES=1
fi

# Chromium 156 已移除 Translate 特性开关，--disable-translate 不再隐藏翻译气泡；
# 每次启动重建用户目录时直接写入关闭翻译的用户配置。
rm -rf /tmp/chromium
install -d -o kiosk -g kiosk -m 0700 /tmp/chromium /tmp/chromium/Default
printf '%s\n' '{"translate":{"enabled":false}}' > /tmp/chromium/Default/Preferences
chown kiosk:kiosk /tmp/chromium/Default/Preferences
chmod 0600 /tmp/chromium/Default/Preferences
CHROMIUM_FLAGS=(
    --kiosk
    --ozone-platform=wayland
    --no-sandbox
    --disable-setuid-sandbox
    --test-type
    --disable-dev-shm-usage
    --noerrdialogs
    --disable-infobars
    --disable-session-crashed-bubble
    --disable-features=MediaRouter,OptimizationHints
    --disable-background-networking
    --disable-component-update
    --disable-sync
    --metrics-recording-only
    --no-first-run
    --no-default-browser-check
    --password-store=basic
    --disable-search-engine-choice-screen
    --hide-scrollbars
    --force-device-scale-factor=1
    --user-data-dir=/tmp/chromium
)
if [[ "$KIOSK_GPU" == "0" ]]; then
    CHROMIUM_FLAGS+=(--disable-gpu)
else
    # Wayland + Mesa EGL/GLES. --ignore-gpu-blocklist keeps Chromium from
    # falling back to software on older Intel GPUs; KIOSK_GPU=0 is the
    # software-render rollback switch.
    CHROMIUM_FLAGS+=(
        --use-gl=angle
        --use-angle=gl
        --ignore-gpu-blocklist
        --enable-gpu-rasterization
    )
fi
if [[ -n "${KIOSK_CDP_PORT:-}" ]]; then
    CHROMIUM_FLAGS+=(--remote-debugging-port="${KIOSK_CDP_PORT}" --remote-allow-origins='*')
fi
if [[ -n "${KIOSK_CHROMIUM_FLAGS:-}" ]]; then
    # Extra flags are whitespace-separated; quote-free flags only.
    read -r -a EXTRA_FLAGS <<<"${KIOSK_CHROMIUM_FLAGS}"
    CHROMIUM_FLAGS+=("${EXTRA_FLAGS[@]}")
fi

log "starting cage + chromium for ${KIOSK_URL} (backend=${KIOSK_BACKEND}, mode=${KIOSK_OUTPUT_MODE:-preferred}, gpu=${KIOSK_GPU}, user=kiosk)"
# runuser switches to kiosk (HOME from passwd) while preserving the exported
# XDG_RUNTIME_DIR / LIBSEAT_* / SEATD_SOCK / WLR_* environment. Do not run
# cage as root: cage 0.1.4 aborts with "Unable to drop root".
runuser -u kiosk -- /usr/local/bin/cage -d -- /usr/bin/chromium "${CHROMIUM_FLAGS[@]}" "$KIOSK_URL" &
CAGE_PID=$!
log "kiosk running (app=${APP_PID} seatd=${SEATD_PID:-none} cage=${CAGE_PID})"

# If any supervised component exits, tear the whole appliance down so Docker's
# restart policy brings it back cleanly.
set +e
if [[ -n "$SEATD_PID" ]]; then
    wait -n "$CAGE_PID" "$APP_PID" "$SEATD_PID"
else
    wait -n "$CAGE_PID" "$APP_PID"
fi
status=$?
log "a supervised process exited (status=${status}); stopping kiosk"
exit "${status:-1}"
