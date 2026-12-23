# 外接屏 Docker 投屏（cage kiosk）

> 面向只读展示外接显示器的通用方案。容器读取 Prometheus，使用 `/dev/dri` 输出画面，并可按需使用宿主机 `/dev/input` 的键盘鼠标；不修改宿主机配置、Docker 守护进程或系统服务。具体部署的地址、设备号和实测记录不放在公开文档中。

## 1. 方案

一个容器里打包三件事：

```text
Chromium（kiosk，Wayland 客户端；默认 ANGLE/EGL GPU 渲染）
        │  wl_surface（GPU；KIOSK_GPU=0 时走 wl_shm 软件渲染）
        ▼
cage（上游 0.1.4 + 本仓库输出模式补丁；wlroots 0.15；以非 root 用户 kiosk 运行）
        │  DRM master + modeset（默认尝试 custom 1920×1080@60）
        ▼
/dev/dri/cardN ──► 外接 HDMI 显示器（实际分辨率须实机确认）
        ▲
        │  libseat 客户端（socket 属主 kiosk）──► seatd（容器内 root，SEATD_VTBOUND=0）
        │
/dev/input/eventN ──► libinput（cage 内）──► Chromium（如运行时映射了键鼠）
        ▲
        │
zhome-monitor-wall ──► Prometheus（地址由挂载的 config.yaml 中的 prometheus_url 指定）
        ▲
        │  http://127.0.0.1:8787/ （容器内 loopback）
Chromium
```

- **cage** 是单应用 Wayland 合成器，Chromium 以全屏 kiosk 运行，不显示标签栏、地址栏或桌面。**cage 0.1.4 拒绝以 root 运行**（会报 `Unable to drop root ... refusing to start`），所以镜像创建了系统用户 `kiosk`：入口脚本和 Go 服务、seatd 仍是 root，cage 和 Chromium 通过 `runuser -u kiosk` 切到该用户。
- **不使用 XWayland**：镜像从上游 0.1.4 源码加 Debian 兼容补丁编译，meson 检出 `xwayland: false`，启动不创建 XWayland 服务，也不依赖 `/usr/bin/XWayland`。运行时 apt 仍带 `xwayland` 包只是沿用旧配置的冗余兼容项，不会被启动。
- **默认 Chromium GPU 渲染**：入口默认传入 `--use-gl=angle --use-angle=gl --ignore-gpu-blocklist --enable-gpu-rasterization`，由 Chromium 的 GPU 进程经 ANGLE/EGL 使用 Mesa（例如 Intel i915）；cage 负责 Wayland 合成。若目标 GPU/驱动不兼容，可用 `KIOSK_GPU=0` 改传 `--disable-gpu` 退回软件渲染。两种情况下页面数据刷新都走 `/api/snapshot`。
- **关闭翻译气泡**：Chromium 156 已移除 `Translate` 特性开关，`--disable-translate` 与 `--disable-features=Translate` 不再隐藏英文界面浏览器对中文页面弹出的翻译提示。入口每次重建 `/tmp/chromium` 时写入 `Default/Preferences` 的 `translate.enabled=false` 来关闭翻译；页面本身的 `lang="zh-CN"` 保留不变，也不改浏览器界面语言。
- **固定输出模式**：Debian 的 cage 0.1.4 没有命令行或环境变量可指定分辨率，只会选显示器首选模式；某些内核只暴露 fallback modes，而显示器 EDID 声明了 1920×1080@60。本仓库在镜像构建阶段从上游 0.1.4 源码打 [`patches/cage-0.1.4-output-mode.patch`](../patches/cage-0.1.4-output-mode.patch) 后编译：读取 `CAGE_OUTPUT_MODE=宽x高@刷新率` 并调用 wlroots 的 `wlr_output_set_custom_mode`。入口默认传 `1920x1080@60`，不修改宿主机 cmdline、EDID 或 i915 配置；如果内核/显示器拒绝该模式，日志会报错并回退首选模式。设 `KIOSK_OUTPUT_MODE=`（空）则不传该变量，完全保持 cage 上游行为。
- **为什么容器里还要 seatd**：wlroots 0.15 的 DRM 后端只能通过 libseat 取得 DRM master。目标主机不一定有可用的 seatd，也未必给容器提供可用的 logind/VT 会话。
- **关键做法 `SEATD_VTBOUND=0`**：上游 seatd 支持非 VT 绑定 seat（`seatd/server.c` 中读取 `SEATD_VTBOUND`）。普通模式会要求 `/dev/tty0`、当前 VT 和 `CAP_SYS_TTY_CONFIG`，这正是 Linux 容器里 cage 常见的失败原因；非 VT 绑定模式只负责打开设备并把 DRM fd 设为 master，不需要 tty。容器内运行独立 `seatd`（root），不会影响宿主机上的 seatd/logind。seatd 用 `-u kiosk -g kiosk` 把 `/run/seatd.sock` 交给非 root 的 cage 用户，否则默认 `root:root 755` 的 socket 对 kiosk 不可连接。
- **DRM 设备权限**：宿主机的 DRM 组 GID 不一定与容器内一致。入口脚本在容器内对 `KIOSK_DRM_CARD` 和 `KIOSK_RENDER_DEVICE` 读取实际 GID，必要时创建同名 GID 组并把 `kiosk` 加进去；`runuser` 随后会从 `/etc/group` 重建补充组，所以不能只依赖 Docker 的 `--group-add`。仍不需要 `--privileged`，也不要修改宿主机设备权限。
- **自动选择 DRM 卡与 pageflip 兼容**：卡号会随内核枚举变化，未设置 `KIOSK_DRM_CARD` 时入口在容器内从 `/sys/class/drm/card*-*/status` 选择包含 `connected` 连接器的 `/dev/dri/cardN`，没有时再取第一张存在的卡；也可显式指定。DRM 模式下默认 `WLR_DRM_NO_ATOMIC=1` 使用 legacy pageflip，避免部分 i915 上 atomic pageflip 报 `EBUSY`；需要 atomic 时显式传 `WLR_DRM_NO_ATOMIC=0`。
- **宿主机键鼠**：DRM 模式下入口给 cage 设置 `WLR_BACKENDS=drm,libinput`。只设成 `drm` 时 wlroots 不会加载 libinput 后端，键鼠事件不会被读取。要用宿主机键鼠，运行时加 `--device /dev/input:/dev/input`（或只映射需要的 `eventN`）并只读挂载 `-v /run/udev:/run/udev:ro`：libinput 依赖 udev 数据识别输入设备。设备由 seatd 以 root 经 libseat 打开，kiosk 用户不需要加入宿主机 input 组。Chromium 仍是无地址栏和标签页的 `--kiosk`，键鼠只操作当前页面：点击下方分页点、`←`/`→` 翻页、选中文字。`/dev/input` 整个目录映射时，Docker 每次启动容器都会重新扫描该目录；运行期间新出现的 `eventN` 不会自动进入容器的 `/dev`，但执行 `docker restart <容器名>` 后会带上新节点，无需重建容器。Docker 不会把宿主机的 udev 热插拔事件转发给容器，cage/libinput 也不会在运行中自动接上新设备，所以键鼠接收器重新插拔后仍需 `docker restart <容器名>`。
- Go 服务监听 **容器内** `127.0.0.1:8787`，浏览器和它同处一个容器；基础镜像中不额外映射 8787 端口，所以不会把无鉴权页面暴露出去。

## 2. 构建

镜像为 `linux/amd64`。

在 amd64 宿主上（原生，需要能使用 Docker 的账号或 `sudo`）：

```bash
cd /path/to/zhome-monitor-wall
sudo docker build -t zhome-monitor-wall-kiosk:latest .
```

在 Apple Silicon Mac 上交叉构建：

```bash
./scripts/build-kiosk-image.sh
# 可传镜像名：./scripts/build-kiosk-image.sh zhome-monitor-wall-kiosk:latest
```

> 如果本机 Docker 没有 buildx，或 QEMU 下 Go 编译不稳定，不要直接使用 `docker build --platform linux/amd64 .`：脚本先用本机 Go 原生交叉编译出静态 `linux/amd64` 二进制，再从 Dockerfile 的 `debian:bookworm-slim` 运行阶段生成临时 `.build/kiosk.Dockerfile`（只把产物来源替换成本机预编译文件），只让 apt 安装等步骤在 QEMU 下跑。`.build/` 被 `.gitignore` 排除，构建上下文通过 `.dockerignore` 只保留生成所需文件和产物。

离线导入（任选其一）：

```bash
# 构建机
docker save zhome-monitor-wall-kiosk:latest | gzip > zhome-monitor-wall-kiosk-amd64.tar.gz
# 目标主机
gunzip -c zhome-monitor-wall-kiosk-amd64.tar.gz | sudo docker load
```

镜像不包含真实 `config.yaml`；运行时通过只读卷挂载到容器，避免把 Prometheus 地址、主机名、探测域名等部署信息打进镜像。

## 3. 运行

### 方式 A：单条 `docker run`

```bash
sudo docker run -d \
  --name zhome-monitor-wall-kiosk \
  --restart unless-stopped \
  --device /dev/dri:/dev/dri \
  --device /dev/input:/dev/input \
  -v /run/udev:/run/udev:ro \
  -v "$(pwd)/config.yaml:/etc/zhome-monitor-wall/config.yaml:ro" \
  -e TZ=Asia/Shanghai \
  zhome-monitor-wall-kiosk:latest
```

（不需要 `--privileged`。`config.yaml` 必须先按 `config.example.yaml` 准备好，主机的 Prometheus 地址从容器内应可访问；真实配置文件不要提交到 Git。）

### 方式 B：Docker Compose / Container Manager

仓库根目录的 [`compose.yaml`](../compose.yaml) 已写好同样的配置：只读挂载 `./config.yaml` 到 `/etc/zhome-monitor-wall/config.yaml`，映射 `/dev/dri`、`/dev/input` 并只读挂载 `/run/udev`。不需要宿主键鼠的主机可删掉 `/dev/input` 设备和 `/run/udev` 挂载。先构建好镜像，再执行：

```bash
sudo docker compose up -d
```

若 UI 不提供构建，请先按第 2 节把镜像导入/构建好；Compose 会直接使用已有镜像。

`--device /dev/dri:/dev/dri` 同时传入宿主机的 DRM 卡节点（合成器做 modeset）和 `renderD128`（Mesa EGL/GBM 渲染），容器默认 cgroup 即可访问这些设备，无需 privileged。入口自动选择实际存在的 `cardN`；如果目标主机上没有 `renderD128`，改为分别传实际的 `/dev/dri/cardN`（或设置 `KIOSK_DRM_CARD`）和实际存在的 render 节点。

### 启动成功的日志

```bash
sudo docker logs -f zhome-monitor-wall-kiosk
```

应看到类似（配置路径为容器内路径，不含真实地址时）：

```text
[kiosk] starting monitor server on 127.0.0.1:8787 (config=/etc/zhome-monitor-wall/config.yaml)
[kiosk] monitor server ready
[kiosk] starting seatd (non-VT-bound) on /run/seatd.sock
[kiosk] detected DRM device /dev/dri/cardN
[kiosk] granted kiosk access to /dev/dri/cardN
[kiosk] granted kiosk access to /dev/dri/renderD128
[kiosk] starting cage + chromium for http://127.0.0.1:8787/ (backend=drm, mode=1920x1080@60, gpu=1, user=kiosk)
[kiosk] kiosk running (app=... seatd=... cage=...)
...
[libseat] Seat opened with backend 'seatd'
[backend/session/session.c] Successfully loaded libseat session
[wlroots] Using custom output mode 1920x1080@60Hz on HDMI-A-1
```

预期容器取得 DRM master 后会从控制台切到投屏页面；默认请求 1920×1080@60，实际是否生效要看 `Using custom output mode` 和显示器 OSD。若内核/显示器拒绝自定义模式，日志会报错并回退首选模式。页面行为与浏览器访问一致：四页自动轮播、按刷新间隔更新，不会因刷新跳回第一页。刷新间隔由配置的 `-refresh` 或 `MONITOR_WALL_REFRESH` 控制，默认 15 秒。

停止容器即释放 DRM，画面回到内核控制台；**不需要也不应该**在宿主机上额外启动 seatd、getty 或修改 systemd。

## 4. 可调环境变量

| 变量 | 默认 | 说明 |
|---|---|---|
| `MONITOR_WALL_CONFIG` | `/etc/zhome-monitor-wall/config.yaml` | 容器内 YAML 配置路径；配合只读卷挂载真实配置 |
| `MONITOR_WALL_REFRESH` | `15s` | 后端缓存刷新与前端轮询间隔，≥1s；刷新间隔过短会增加 Prometheus 负载 |
| `TZ` | `Asia/Shanghai` | 影响 Go 服务的 `generated_at` 和浏览器时间显示 |
| `MONITOR_WALL_ADDR` | `127.0.0.1:8787` | 容器内监听地址。要让局域网也直接看，可设 `:8787` 并显式 `-p 127.0.0.1:8787:8787`（仅本机转发）或自担风险做网卡绑定；本服务无鉴权 |
| `KIOSK_URL` | `http://127.0.0.1:8787/` | 浏览器打开的 URL |
| `KIOSK_DRM_CARD` | 未设置时自动探测 | DRM 主设备路径；优先选择有 `connected` 连接器的 `/dev/dri/cardN`，也可显式指定 |
| `KIOSK_RENDER_DEVICE` | `/dev/dri/renderD128` | Chromium GPU/EGL 使用的 render 节点；不存在的路径会被跳过 |
| `WLR_DRM_NO_ATOMIC` | `1`（仅 DRM 模式） | 默认使用 legacy pageflip，避免部分 i915 上 atomic pageflip 报 `EBUSY`；设为 `0` 或空可恢复 atomic |
| `KIOSK_OUTPUT_MODE` | `1920x1080@60` | 传给 cage 的 `CAGE_OUTPUT_MODE`，格式 `宽x高@刷新率`；设为空则不传，使用显示器首选模式 |
| `KIOSK_GPU` | `1` | `1` 启用 Chromium ANGLE/EGL GPU 渲染；`0` 追加 `--disable-gpu` 退回软件渲染 |
| `KIOSK_CHROMIUM_FLAGS` | 空 | 追加给 Chromium 的空格分隔 flags，仅在默认参数不够时排障用 |
| `KIOSK_CDP_PORT` | 空 | 诊断用：传 `9222` 后在容器内执行 `docker exec zhome-monitor-wall-kiosk curl -fsS http://127.0.0.1:9222/json/list` 查看页面。Chromium 只把 DevTools 绑在本机回环，Docker 的 `-p` 发布到宿主通常无法访问；不要为远程调试改监听地址或暴露到局域网 |
| `WLR_DRM_NO_MODIFIERS` 等 | 空 | 直接从 `docker run -e` 透传，排障用（见下文） |

镜像还内置了两个仅用于验证的开关，**目标生产设备上不要设置**：`KIOSK_BACKEND=headless`（用 wlroots headless 后端 + GLES2，不接 DRM、不产生显示器输出；传入 `/dev/dri` 时仍会实际走 Chromium GPU）、`WLR_HEADLESS_OUTPUTS`。

`KIOSK_URL` 默认的 `127.0.0.1:8787` 只在容器回环；不要把它改成本机的局域网 IP 又没有另起监听。

## 5. 排障

先看 `docker logs zhome-monitor-wall-kiosk`，Docker 会按重启策略重启容器；下面按日志关键字处理。

| 现象 / 日志 | 处理 |
|---|---|
| `no DRM card found under /dev/dri` / `DRM device /dev/dri/cardN not found` | 启动参数漏了 `--device /dev/dri:/dev/dri`，或显式设置的 `KIOSK_DRM_CARD` 不存在。先在宿主机上只读确认 `/dev/dri/card*` 和 `/sys/class/drm/*/status` |
| `Could not open seat` / `No backend was able to open a seat` / `Could not connect to socket /run/seatd.sock` | 容器内 seatd 未启动或 socket 超时；确认日志里 “starting seatd (non-VT-bound)” 之后没有被权限错误打断。检查 `SEATD_VTBOUND=0` 对应的 `seatd` 版本和 `LIBSEAT_BACKEND=seatd`；可运行 `docker exec ... /bin/sh -c 'ls -l /run/seatd.sock'` 只读排查 |
| `Could not open DRM file /dev/dri/cardN: Permission denied` 或 `renderD128: Permission denied` | 先确认日志中有 `granted kiosk access` 且 GID 与 `ls -ln /dev/dri` 一致；设备未传入容器或 cgroup 拒绝时，在 `docker inspect` 中确认 `Devices`。若入口脚本过旧则重新构建镜像。仍被拒时可临时用 `--privileged` 做排障，之后必须回到最小设备映射，不要把 privileged 当成默认配置 |
| `Failed to add backend 'drm'` / EGL / GBM / GLES2 初始化错误 | 检查 Mesa DRI 是否存在（`docker exec ... ls /usr/lib/x86_64-linux-gnu/dri/iris_dri.so` 等只读命令）。可先试 `-e WLR_DRM_NO_MODIFIERS=1`（老 i915 上 EGL modifier 导入的常见兼容项），再把完整日志发出排障；不要改宿主机内核参数或 i915 配置 |
| `Invalid CAGE_OUTPUT_MODE` | 入口传入格式不对，应为 `1920x1080@60` 这类 `宽x高@刷新率`；入口默认值本身是合法的，一般由手动覆盖造成。修正后重开容器 |
| `Using custom output mode ...` 后 DRM/modeset 报错或仍显示低分辨率 | 内核或显示器不接受请求的模式，cage 会回退首选模式。先用 `-e KIOSK_OUTPUT_MODE=` 确认首选模式能亮；要试其他固定模式可改为显示器 EDID 中的模式，不要把容器内的失败改成宿主机 i915/GRUB 修改 |
| 显示器仍是黑屏但日志显示 kiosk running | 容器可能没拿到 DRM master 或 Connector 无 mode。先只读查看 `/sys/class/drm/cardN-DP-1/status`（或实际连接器名）；`KIOSK_CDP_PORT=9222` 时在容器内 `curl http://127.0.0.1:9222/json/list` 确认 Chromium 已加载页面（DevTools 端口只绑定容器回环，不能靠 Docker 端口发布访问）。仍无画面时把 cage 启动日志发出来，再考虑是否宿主机启动序列占用 DRM |
| 日志有 GPU/EGL 初始化失败或 Chromium 频繁崩溃 | 旧 i915 上强制 GPU 可能不稳定。先加 `-e KIOSK_GPU=0` 验证页面是否正常，再保留完整日志定位；该变量只影响 Chromium，cage 自身的 GLES2 合成仍走 Mesa |
| 页面中文变成方框 | 镜像已带 `fonts-noto-cjk`；确认没有被自定义 flags 关掉字体配置，重开容器日志查 Chromium 报错 |
| 键鼠没有反应 | 确认运行参数有 `--device /dev/input:/dev/input` 和 `-v /run/udev:/run/udev:ro`；`docker inspect` 的 `Devices`/`Mounts` 中能看到它们，容器内 `ls /dev/input` 有当前 `eventN`。再确认镜像入口设置了 `WLR_BACKENDS=drm,libinput`（只写 `drm` 的旧镜像不会读取键鼠）。宿主键鼠重新插拔或新增输入设备后执行 `docker restart <容器名>`；仍不行时确认宿主机 `/dev/input` 和 `/run/udev/data` 有对应节点与 udev 数据 |
| `Unable to drop root ... refusing to start` | cage 被以 root 启动了；本镜像应由内置入口脚本通过 `runuser -u kiosk` 启动 cage。不要覆盖 `ENTRYPOINT` 后直接执行 cage |
| `Cannot create XWayland server` / `Cannot find XWayland binary` | 当前镜像的 cage 编译结果为 `xwayland: false`，不应走这条路径；出现说明执行的不是本镜像的 `/usr/local/bin/cage`。无需安装 XWayland 或加 `--privileged` |
| `/run/seatd.sock: Permission denied` | seatd 没有用 `-u kiosk -g kiosk`，或 `/run/kiosk` 不属于 kiosk。确认入口脚本为当前版本、`ls -ln /run/kiosk /run/seatd.sock` 的所有者是 kiosk 用户；不要用 chmod 777 或宿主机改权限 |
| Chromium 崩溃循环（重启策略反复重启） | 查看日志中的最后一段；保留 `--no-sandbox`，先确认不是模拟 CPU 缺少 SSE3（见第 7 节）。可试 `-e KIOSK_CHROMIUM_FLAGS="--disable-features=... ..."`；不要用 `--privileged` 掩盖浏览器崩溃 |
| 启动日志报配置错误 / 容器立即退出 | 确认 `config.yaml` 已只读挂载到 `MONITOR_WALL_CONFIG` 或默认路径，YAML 字段名无拼写错误、必填的 `prometheus_url` 与 `hosts[].ip` 非空，且容器网络可访问 `prometheus_url`。不要把真实配置写进镜像或提交到公开仓库 |

**不要**在宿主机上执行 `seatd`、`chmod`/改 udev 规则、改 `cmdline`、修改 `i915` 模块参数或在 GRUB 中调整显示配置，这些都不在本方案内。

## 6. 安全与生命周期

- 容器入口、Go 服务和 seatd 以 root 运行，但 cage/Chromium 已降权到 `kiosk` 用户，只映射 `/dev/dri`、可选的 `/dev/input` 和只读 `/run/udev`，不映射宿主机 `/`、`/var/lib/docker`、Docker socket 或网络配置；服务也只监听容器回环。不要额外传 `-v /:/host`。为排障临时使用 `privileged` 后要关掉。
- Chromium 以 `kiosk` 用户运行并保留 `--no-sandbox`（容器内没有可用的用户命名空间沙箱；改动前先验证渲染与崩溃行为）；页面只访问容器内回环服务，不加载外部 CDN、字体或脚本。不要把无鉴权的 8787 暴露到公网。
- 真实 `config.yaml` 只在宿主机维护并通过只读卷提供，不入库、不打进镜像；内网地址、主机名、探测域名等属于私有部署数据，项目公开文件只保留占位的 `config.example.yaml` 和占位说明。
- 容器异常退出（服务、seatd、cage 任意一个）时入口脚本会终止其余进程，Docker 的 `--restart unless-stopped` / Compose `restart` 会拉起；宿主机重启后由 Docker/Container Manager 启动容器，BIOS/GRUB 阶段仍走原显示，进入系统并启动容器后接管外接屏。
- 现有 Go 服务的只读约束不变：本容器只向 Prometheus 发查询，不写任何监控对象或宿主机配置。

## 7. 本地验证边界

- 可在 Apple Silicon 的 Docker（QEMU 模拟 amd64）上完成最终镜像构建、容器内 Go 服务的 `/healthz`、`/api/snapshot` 和内嵌页面标题检查；该方式可验证镜像结构、依赖与启动链路，但不等同于真机性能。
- 最终镜像可用假 `/dev/dri/card0` 验证权限链路：入口以 kiosk 用户启动 cage，seatd socket 归 `kiosk:kiosk` 且权限为 770，日志显示 cage 连接 seat 客户端；随后因假设备不是 DRM 而退出，入口回收其余进程并以非零状态结束。这只证明启动/权限/失败回收，不等于 DRM 出图验证。
- QEMU amd64 模拟下可能有环境限制：Go 程序在默认异步抢占下崩溃于 `encoding/json` 时，验证容器内 Go 服务可临时加 `-e GODEBUG=asyncpreemptoff=1`（原生 amd64 不需要）；部分 QEMU 模拟 CPU 缺少 SSE3，会导致 Chromium 启动即报 `The hardware on this system lacks support for the sse3 instruction set`，此时无法在该环境完成 Chromium 的实际渲染验证。
- 原生 amd64 主机上用最终镜像的 `KIOSK_BACKEND=headless`（`WLR_RENDERER=gles2`，不接 DRM、不产生显示器输出）传入 `/dev/dri` 时，可验证 Chromium 打开内嵌页面、GPU 进程持有 render 节点（例如映射 Mesa/i915 库）；但该模式不能验证显示器出图或自定义分辨率。headless 早期用 `pixman` 会报 `Basic output test failed`，因此入口已改用 GLES2。
- **真实 DRM 输出与 `1920x1080@60` 自定义模式必须在带外接显示器的原生 amd64 主机实机确认**：无 `/dev/dri` 的虚拟机、仅 headless 或未连接显示器的环境不能作为出图证据。首次运行若失败，把 `docker logs` 全文和只读采集的 `ls -l /dev/dri`、`/sys/class/drm/*/status` 发回即可继续定位。不要在宿主机上修改内核参数、增加 privileged 或把容器改为 root 运行来绕过。
