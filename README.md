# zhome-monitor-wall

[![Docker Build & Publish](https://github.com/zwh8800/zhome-monitor-wall/actions/workflows/docker-publish.yml/badge.svg)](https://github.com/zwh8800/zhome-monitor-wall/actions/workflows/docker-publish.yml)

服务端监控电视墙：Go 服务向 Prometheus 取数，把响应式前端（HTML/CSS/JS）和静态资源内嵌进同一个二进制。运行时不需要 Node、Python 或额外的 `data.js`。

页面采样口径与四页信息架构见 [docs/monitoring-design.md](docs/monitoring-design.md)；采集器契约与排障注意事项见 [docs/operations.md](docs/operations.md)；外接屏 Docker 镜像见 [docs/kiosk-display.md](docs/kiosk-display.md)。

## 运行

要求 Go 1.22+，并且服务所在机器能访问 Prometheus。部署相关的地址、主机和域名都放在外部 YAML 配置中，不写进代码或镜像。

### 配置

复制示例并填入自己的环境：

```bash
cp config.example.yaml config.yaml
```

`config.yaml` 已被 `.gitignore` 和 `.dockerignore` 忽略，不要提交真实配置。字段说明：

| 字段 | 说明 |
|---|---|
| `prometheus_url` | 必填。Prometheus 基础地址，不带 `/api/v1/query`，例如 `http://prometheus:9090` |
| `hosts[].ip` | 被监控主机的 IP，必须与 node_exporter target 的主机部分一致；`role` 是页面显示的角色标签 |
| `probe_locations` | blackbox 探测点名称列表，与 `probe_location` 标签一致 |
| `domain_order` | 探测域名缩写的优先显示顺序 |
| `domain_suffixes` | 从探测域名中去除的后缀，用于得到面板上的短名称 |
| `container_hosts[].host` | cAdvisor 的 `host` 标签；`label` 是显示名称，省略时使用 `host` |

`prometheus_url` 和每个 `hosts[].ip` 不能为空；未知 YAML 字段会被拒绝，其余列表可以为空。完整示例见 [config.example.yaml](config.example.yaml)。

### 启动参数

| flag | 环境变量 | 默认值 | 说明 |
|---|---|---|---|
| `-config` | `MONITOR_WALL_CONFIG` | `/etc/zhome-monitor-wall/config.yaml` | YAML 配置文件路径 |
| `-addr` | `MONITOR_WALL_ADDR` | `:8787` | HTTP 监听地址 |
| `-refresh` | `MONITOR_WALL_REFRESH` | `15s` | 后台缓存刷新与前端轮询间隔；必须 ≥ 1s，使用 Go duration 格式 |

```bash
# 本地直接运行
go run . -config config.yaml -addr 127.0.0.1:8787 -refresh 15s

# 或者构建后部署（前端已 embed 进二进制）
go build -o zhome-monitor-wall .
./zhome-monitor-wall -config config.yaml

# 交叉编译 Linux amd64
GOOS=linux GOARCH=amd64 go build -o zhome-monitor-wall .
```

## Docker 外接屏（cage kiosk）

仓库根目录的 [`Dockerfile`](Dockerfile) 构建一个 `linux/amd64` kiosk 镜像：Go 服务、带输出模式补丁的 cage 合成器、Chromium 和字体都在同一个镜像中；[`docker-entrypoint.sh`](docker-entrypoint.sh) 负责启动服务，并在容器内拉起非 VT 绑定的 seatd、cage 和全屏 Chromium。

容器默认尝试 `1920x1080@60` 输出并启用 Chromium GPU 渲染；目标内核或显示器不接受该模式时会记录错误并回退到 cage 的首选模式。可用 `-e KIOSK_OUTPUT_MODE=1024x768@60` 覆盖，设为空则使用首选模式；`-e KIOSK_GPU=0` 退回软件渲染。容器内 HTTP 默认只监听回环。

先准备 `config.yaml`，再构建并运行（`config.yaml` 以只读文件挂载进容器，不烘焙进镜像）：

```bash
docker build -t zhome-monitor-wall-kiosk:latest .

docker run -d \
  --name zhome-monitor-wall-kiosk \
  --restart unless-stopped \
  --device /dev/dri:/dev/dri \
  --device /dev/input:/dev/input \
  -v /run/udev:/run/udev:ro \
  -v "$(pwd)/config.yaml:/etc/zhome-monitor-wall/config.yaml:ro" \
  -e TZ=Asia/Shanghai \
  zhome-monitor-wall-kiosk:latest
```

如果使用 `compose.yaml`，先构建（或导入）镜像，再执行 `docker compose up -d`。原理、构建/离线导入、配置项、日志排查和验证边界见 [docs/kiosk-display.md](docs/kiosk-display.md)。

### GitHub Actions 自动构建

推送 `v*` 格式的 tag（如 `v1.0.0`）时，[`.github/workflows/docker-publish.yml`](.github/workflows/docker-publish.yml) 会构建 `linux/amd64` 镜像并推送到 Docker Hub 的 `zwh8800/zhome-monitor-wall`。镜像构建不包含 `config.yaml`，运行时仍需只读挂载真实配置。

在仓库的 Settings → Secrets and variables → Actions 中配置：

| Secret | 说明 |
|---|---|
| `DOCKER_USERNAME` | Docker Hub 用户名 |
| `DOCKER_PASSWORD` | Docker Hub 密码或 Access Token（推荐使用 Access Token） |

Tag 策略：

| Git tag | 生成的镜像 tag |
|---|---|
| `v1.2.3` | `1.2.3`、`1.2`、`1`、`latest` |
| `v1.2.3-beta.1` | `1.2.3-beta.1`（预发布版本不更新 `latest`） |

```bash
git tag v1.0.0
git push origin v1.0.0
```

## HTTP 接口

| 路由 | 说明 |
|---|---|
| `GET /` | 内嵌的监控大屏（单 HTML，无外部依赖） |
| `GET /api/snapshot` | 只读内存缓存，返回最近一次快照 JSON，`Cache-Control: no-store` |
| `GET /healthz`（也支持 `HEAD`） | `{"ok":true}`，只表示进程存活，不代表 Prometheus 可用 |

服务启动时先尝试从 Prometheus 拉取一次快照，之后按 `-refresh` 间隔在后台刷新内存缓存；`/api/snapshot` 只读取缓存，不在请求处理中访问 Prometheus。

`generated_at` 是最近一次成功采集时间，`source` 是 Prometheus 地址，`refresh_ms` 是建议的前端刷新间隔；其余字段为 `kpi`、`hosts`、`probes`、`containers`、`storage`、`collection`，类型定义在 `snapshot.go`。`containers.hosts` 返回配置中的容器主机标签列表；所有数组字段输出 `[]` 而不是 `null`。首次采集尚未成功时返回 `503 {"error":"snapshot not ready"}`；已有缓存后后台刷新失败会继续返回上一次成功的快照，并记录服务日志。

大屏每 12 秒切一页，共 4 页循环；前端刷新由上一次请求结束后用 `setTimeout` 安排下一次（不重叠）。刷新只更新数据和当前页内容，不会把正在看的页重置回第一页，也不重置翻页计时。后台缓存刷新独立于前端请求。

## 目录

```text
zhome-monitor-wall/
├── main.go              启动、flag/env、优雅退出
├── config.go            YAML 配置加载与校验
├── config_test.go       配置加载测试
├── config.example.yaml  不含真实环境信息的配置模板
├── server.go            HTTP 路由、静态资源、内存快照缓存
├── prometheus.go        Prometheus HTTP 客户端
├── snapshot.go          取数口径、结果结构与 JSON 字段
├── web/index.html       内嵌的 4 页响应式电视墙
├── Dockerfile           Linux 外接屏 kiosk 镜像
├── docker-entrypoint.sh 容器入口：服务、seatd、cage、Chromium 守护
├── compose.yaml         Docker Compose 示例
├── .github/workflows/   GitHub Actions：推送 tag 时构建并推送镜像
├── scripts/             镜像构建辅助脚本
├── patches/             cage 0.1.4 的输出模式与构建补丁
├── docs/                指标设计、采集运维与外接屏文档
├── AGENTS.md            后续开发约定与验证方式
└── go.mod / go.sum
```

## 部署与安全

- 服务没有登录鉴权；只应部署在内网或带鉴权的反向代理之后，不要直接暴露公网。
- 服务只需访问 Prometheus；除 Prometheus 查询外不访问其他外部服务。
- 后台刷新会顺序执行多次 PromQL，不建议把 `-refresh` 设得过短；接口请求只读缓存，不随观看人数增加 Prometheus 负载。
- 真实 `config.yaml`、`private/` 下的原始运维记录已被忽略，不随仓库或 Docker 构建发布。准备公开仓库前请检查暂存文件，不要把真实地址、主机名、域名或运维日志复制进示例和公开文档。
- kiosk 容器中入口脚本、Go 服务和 seatd 以 root 运行，cage/Chromium 降低到 `kiosk` 用户；只应映射 `/dev/dri`、需要宿主键鼠时映射 `/dev/input` 和只读 `/run/udev`，以及只读配置文件，不要额外映射宿主机根目录、Docker socket 或传入 `--privileged`（`--privileged` 仅可作为临时排障手段）。服务只读取 Prometheus，不修改监控对象或宿主机配置。
