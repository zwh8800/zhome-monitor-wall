# AGENTS.md — zhome-monitor-wall

## 项目定位

这是一个小型的只读监控大屏服务：Go 后端查询 Prometheus，前端是嵌入二进制的单页响应式电视墙。保持代码和依赖简单，不要引入数据库、前端构建链或 Node 运行时。

## 开发约定

- Go 代码以标准库为主。新增第三方依赖前先确认确有必要；当前唯一的第三方依赖是 YAML 解析库 `gopkg.in/yaml.v3`。
- Go 代码改动后执行 `gofmt -w *.go`、`go vet ./...`、`go test ./...`、`go build .`。
- 前端只有 `web/index.html`，通过 `//go:embed web` 打包；不要引入 CDN、外部字体或需要单独部署的脚本。改完必须重新 `go build` 才会进入二进制。
- `/api/snapshot` 的字段定义在 `snapshot.go`，字段名保持向后兼容；数组始终输出 `[]`，不要输出 `null`。改结构时同步改 README 和 `docs/monitoring-design.md`。
- 所有部署相关信息从 YAML 配置读取，包括 Prometheus 地址、主机 IP/角色、探测点、域名顺序与后缀、容器主机显示名；不要把具体 IP、主机名或域名写死在代码、测试、示例或 Dockerfile 中。真实 `config.yaml` 不提交；无法放入配置的原始运维资料放 `private/`（已忽略）。
- Prometheus 查询集中在 `snapshot.go`。每个面板对应固定的指标口径与 5m/即时窗口，调整指标或阈值时说明原因并更新设计文档。
- 前端用 `setTimeout` 串行刷新：上一次 `/api/snapshot` 结束后才安排下一次。首次数据到达后启动自动翻页，刷新数据时保留当前页，且不重置 12s 翻页计时。改刷新/翻页逻辑时保持这两个约束。
- 页面是响应式布局，基准单位 `--u = min(0.052083333vw, 0.092592593vh)`（1080p 为 1px，4K 为 2px）。不要再加固定分辨率的 stage、整页 `transform: scale` 或 `zoom` 来适配屏幕；应使用 flex/grid/fr 填满可用空间，确保 1366×768 到 3840×2160 无滚动条、无裁切。
- 指标颜色只是显示提示，不发送告警：容量 ≥85% 黄、≥90% 红；SMART 温度 ≥50°C 黄、≥60°C 红；探测单链路 ≥500ms 黄。SMART 健康位不为 1 或 `exit_status` 不为 0 时只能提示“需关注”，不要表述成磁盘已坏（`exit_status` 是 smartctl 的能力/读取位）。
- 只读监控：服务不主动重启、修复或配置任何监控对象；不要在 `/api/snapshot` 中加入写操作。

## 文档分工

- `README.md`：运行方式、配置项、HTTP 接口、部署边界。
- `docs/monitoring-design.md`：数据源、指标口径、四页信息架构、阈值、未实施的 Grafana 主盘方案。
- `docs/operations.md`：采集器契约、Prometheus job、配置对齐、端口与已知坑。
- `docs/kiosk-display.md`：外接屏 Docker 投屏（cage + Chromium + 非 VT 绑定 seatd）的原理、构建、运行、排障与验证边界。
- 本文件：给后续开发/代理的项目约定。不要逐次迭代记录或真实环境的拓扑、地址、主机名、实测数据写进公开文档；这类原始资料放在 `private/`，该目录不随仓库发布。

## 验证

1. `gofmt -l *.go` 无输出，`go vet ./... && go test ./... && go build .` 通过；改动 YAML 结构时同步 `config_test.go` 和 `config.example.yaml`。
2. 本地启动（测试建议用 8788 避免和线上 8787 冲突）：准备本地 `config.yaml`（可由 `config.example.yaml` 复制并填入可达的 Prometheus），执行 `go run . -addr 127.0.0.1:8788 -config config.yaml -refresh 5s`。
3. `curl -fsS http://127.0.0.1:8788/healthz` 与 `/api/snapshot` 正常；检查 `kpi`、`hosts`、`storage.usage`、`storage.smart_disks`、`probes.domains`、`containers.hosts` 与当前本地配置一致。
4. 用浏览器检查：首次加载出现 4 页；等一次数据刷新后仍停在用户选中的页；约 12s 后自动切页；1920×1080、1366×768、3840×2160 无页面滚动、无卡片溢出、无 console/page error。
5. 不要将测试快照静态写回前端代替接口；历史预览图和测试快照不要提交到公开仓库。
6. Docker kiosk 改动后：`bash -n docker-entrypoint.sh`；在 amd64 主机执行 `docker build`（从固定校验和的上游 cage 0.1.4 打补丁编译，产出 `xwayland: false`），再对最终镜像做一次 headless 启动验证。镜像不预置 `config.yaml`，验证时只读挂载本地配置。cage/Chromium 必须经 `runuser -u kiosk` 运行（cage 拒绝 root），入口需让 `seatd` 以 `-u kiosk -g kiosk` 创建可连接的 socket，并按容器内实际 GID 把 kiosk 加入 DRM 设备组；不需要 XWayland。默认 `KIOSK_OUTPUT_MODE=1920x1080@60`、`KIOSK_GPU=1`；无 DRM 时可用 `KIOSK_BACKEND=headless`（入口用 GLES2，`pixman` 会报 Basic output test failed）验证 Chromium 与页面加载；QEMU 模拟 CPU 若缺 SSE3 则 Chromium 无法启动，应如实记录为环境限制或未验证。CDP 只绑定容器回环，用 `docker exec ... curl` 查看，不通过 Docker `-p` 访问。真实 DRM 输出与固定模式是否被内核/显示器接受必须在目标外接屏实机确认，不能把 headless 结果当成出图验证。

## 数据与安全

- 后端启动时拉取一次快照，之后按 `-refresh` 间隔在后台刷新内存缓存；`/api/snapshot` 只读缓存，不能在请求处理里调用 Prometheus。首次采集尚未成功时返回 `503 {"error":"snapshot not ready"}`；已有缓存后后台刷新失败要保留上次成功的快照并记录日志，不能拿全 0 数据覆盖缓存。前端刷新失败不清空已有页面，只标记快照状态。
- 本服务不做鉴权，只应通过内网或带鉴权的反向代理访问，避免直接暴露公网。真实 `config.yaml`、内网 IP、主机名、域名、实测运维数据不得提交到公开仓库；原始资料放入 `private/` 并保持被 `.gitignore` 和 `.dockerignore` 排除。
- 监控对象、Prometheus 配置与采集器的改动先在个人运维环境中记录或备份再执行；本仓库只读消费它们。
