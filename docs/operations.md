# 采集与运维说明

本文是采集链路、指标契约与通用运维注意事项。具体部署的主机名、地址、端口、实测数据与操作记录不放在公开文档中；需要保留的原始版本在仓库忽略的 `private/` 下。

## 1. 数据链路

```text
node_exporter ─────────┐
cAdvisor ──────────────┤
blackbox_exporter ─────┼──► Prometheus ── GET /api/snapshot ── zhome-monitor-wall
smartctl_exporter ─────┤        ▲
Caddy metrics ─────────┘        └── 只读查询，不写回任何配置
```

- Prometheus 按自己的 scrape/recording rule 配置采集指标；服务只向它发起只读查询。
- 服务启动时先拉取一次快照，之后按 `-refresh` 间隔在后台刷新内存缓存；`/api/snapshot` 只读缓存，不经过 Alertmanager，也不读取 Grafana。
- 服务不会触发热加载、重启采集器或修改宿主机配置。

## 2. 采集契约与配置对齐

采集指标和 YAML 配置需要一起对齐。当前 `snapshot.go` 依赖的主要 job/标签约定如下：

| 数据源 | job / 指标约定 | 配置对应 |
|---|---|---|
| node_exporter | job 为 `node`；使用 `up`、`node_*`、`node_uname_info` 等指标 | `hosts[].ip` 必须匹配 node target 的 instance 主机部分（去除端口），`role` 仅用于显示 |
| blackbox_exporter | job 名以 `blackbox` 开头；读取 `probe_success`、`probe_duration_seconds`，标签含 `instance` 与 `probe_location` | `probe_locations` 列出观测点名称；探测 URL 的短名称按 `domain_suffixes` 处理，并按 `domain_order` 排序 |
| cAdvisor | job 为 `cadvisor`；使用 `container_*` 指标，按 `name`、`host` 聚合 | `container_hosts[].host` 对应 cAdvisor 的 `host` 标签，`label` 是显示名 |
| smartctl_exporter | 使用 `smartctl_device*` 指标；健康位、温度、通电时间、容量和属性原始值均来自该指标族 | 无需额外 YAML 字段，磁盘数量由采集结果决定 |
| Caddy metrics | 使用 `caddy_config_last_reload_successful`、`caddy_reverse_proxy_upstreams_healthy`；按 series 统计 | 可选的附加采集；没有指标时对应计数为 0 |

采集健康的计算规则：

- node 的预期目标数是 `len(hosts)`，由配置决定。
- 其余 job 的预期目标数取 Prometheus 当前 `up` series 的数量；`blackbox*` 会汇总所有匹配前缀的 job。
- blackbox 探测矩阵展示实际返回的域名与观测点；要让矩阵和配置一致，Prometheus 里的探测目标与标签必须与配置同步。

## 3. 运维注意事项

1. **固定并验证采集器版本**：部分 `smartctl_exporter` 版本在特定磁盘上可能因为 `smartctl_verify_*` 等属性缺少 descriptor 导致 `/metrics` 抓取报错并返回 500。升级前先在目标主机验证 `/metrics` 能完整返回且日志没有 describe error，再替换生产版本。
2. **cAdvisor 参数位置**：`--docker_only`、`--store_container_labels=false` 等参数必须写在镜像名之后，否则 Docker 会把它们当成未知选项。权限和挂载按 exporter 文档最小化配置；只读场景不要增加不必要的写权限。
3. **不要用 `docker kill -s HUP` 触发热加载**：对带 `unless-stopped` 等重启策略的容器发送该信号，可能被 Docker 记录成手动停止，主机重启后不会自动拉起。优先使用容器内 `kill -s HUP 1` 或 Prometheus 的 `/-/reload`（若已启用生命周期接口）；修改前先校验配置/规则并备份。
4. **配置与 job 同步修改**：新增或修改 node、blackbox、cAdvisor、smartctl、Caddy 的 job、label 或探测目标后，同步检查 YAML 配置；验证 `/api/snapshot` 的 `hosts`、`probes.domains`、`containers.hosts` 与采集结果一致。本服务不负责重载 Prometheus。
5. **文件系统去重**：快照按 `host + device + fstype` 聚合同一文件系统的多个挂载点，并在查询中排除容器内部挂载点。不要未经设计调整就删除这些过滤条件，否则同一设备会在存储页重复计数；Btrfs 的 inode 指标经常没有可用值，不用于面板。
6. **只监听内部网络**：Prometheus、cAdvisor、blackbox_exporter、smartctl_exporter 与 Caddy admin 不要暴露到公网；采集端口只绑定内网或专有网络，Caddy admin 保持回环或受控访问。
7. **只读边界**：本仓库只消费监控数据。修改监控对象、采集器配置或 Prometheus 配置应在运维环境中先记录/备份再执行，不要把实际拓扑和运维记录带进公开文档。

真实部署的版本基线、拓扑和排障记录保存在 `private/docs/operations.md`，不随公开仓库或镜像发布。
