# 监控指标与大盘设计

> 范围：只做展示看板，不做告警规则和告警投递。本文描述通用设计、指标口径与阈值，不包含具体部署的主机、网络地址、域名或实测基线；真实部署基线保存在仓库忽略的 `private/` 中。
>
> 当前实现是 `zhome-monitor-wall` 的四页电视墙；文末的 Grafana 主盘改造是尚未实施的后续方案。

## 1. 数据源

| 数据源 | 提供的数据 | 可直接支撑 |
|---|---|---|
| node_exporter | 主机 CPU、内存、负载、磁盘、网络、运行时间、文件系统、RAID、Btrfs 等 | 主机资源、文件系统、RAID/Btrfs、运行时间 |
| cAdvisor | 容器 CPU、内存、Swap、OOM、网络、文件系统写入 | 容器负载与排行 |
| blackbox_exporter | 探测成功率与 5m 延迟 | 可用性矩阵、延迟排行 |
| smartctl_exporter | 磁盘 SMART 健康位、温度、通电时间/次数、关键属性与容量 | 磁盘健康、温度与详情 |
| smartmontools 文本采集（可选） | 旧版 `smartmon_*` 指标 | 另一套 SMART 来源，与 `smartctl_*` 不混算 |
| Caddy metrics（可选） | reload 成功状态、upstream 健康状态 | 采集健康中的 Caddy 卡片 |
| Prometheus 自监控（可选后续） | `prometheus_*` 自抓取指标 | 当前未纳入 |

**数量口径**：node 的预期目标数由配置中的 `hosts` 数量决定；其他 job 的预期目标数取 Prometheus 当前 `up` series 总数；`blackbox*` 汇总匹配前缀的 job。历史保留的 down 目标只作为采集健康里的提示显示，不计入活跃主机 KPI 的预期值。实际主机数、磁盘数和探测点数量由部署环境决定，不写死在代码或文档中。

## 2. 设计原则

1. **先回答“坏没坏”**：顶部 KPI 给结论，下面是排行、矩阵和表格这类诊断信息，原始时序和深挖留给 Grafana 或专题页。
2. **同一份数据不重复画**：结论用统计数字和阈值色，明细用表格/排行/矩阵，不堆同义折线图。
3. **先看数据可信度**：采集健康单独展示，避免把缺数据误读为正常。
4. **阈值只是显示**：红黄绿用于看板提示，不产生告警动作；告警体系留给后续方案。

## 3. 当前四页电视墙

布局按 `--u` 响应式单位铺满窗口：1080p 时 1u=1px，4K 时 1u=2px，其他比例用 flex/fr 自适应。每 12 秒自动切页，4 页循环。

| 页 | 定位 | 主要内容 |
|---|---|---|
| 1 全局总览 | 一眼看整体健康度 | 顶部 KPI；所有监控主机的资源表（CPU、内存、负载/核、磁盘、IO、网络 Mbps、运行时间）；最慢探测 Top3；容量 Top3；采集健康（主机、探测、Caddy、容器、SMART） |
| 2 服务探测 | 域名从各观测点是否可达、哪里慢 | 成功数、平均延迟、最快/最慢观测点、最慢链路、失败链路等统计；域名 × 观测点矩阵（5m 探测数据）；各观测点均值/最快/最慢；最慢链路排行 |
| 3 容器负载 | 哪台主机上的哪个容器吃资源 | 活跃容器、总内存、总 CPU、Swap、OOM、各主机容器分布；内存 Top8；CPU Top8；网络 Top5（收/发 KB/s）；磁盘写 Top5 |
| 4 存储安全 | 容量、磁盘和文件系统是否异常 | 总容量与已用、容量告警、SMART 健康、最高盘温、RAID 活跃状态、Btrfs 错误；全部文件系统使用率；SMART 磁盘卡片 |

## 4. 指标口径

### 4.1 顶部 KPI

| 格 | 当前显示 / 口径 | 何时异常 |
|---|---|---|
| 在线主机 | `up{job="node"}==1` 的数量 / 配置中的主机总数 | 少于预期主机数标红 |
| 运行容器 | 最近 2 分钟活跃容器数；5 分钟内新增 OOM 事件数 | 有非零 OOM 标红 |
| 探测成功率 | `probe_success=1` 的链路数 / 全部 `probe_success` 链路数 | 存在失败链路时标红 |
| 容量告警 | 设备级使用率 ≥85% 的条目数 | 非零标黄，≥90% 红 |
| SMART 异常 | `smartctl_device_smart_status != 1` 的磁盘数 | 非零标红 |
| 采集健康 | 各 job 预期 target 中 `up=1` 的数量 / 预期总数 | 少于预期总数标红；另列历史 down 目标 |

### 4.2 关键取值

- 主机 CPU：`1 - avg(rate(node_cpu_seconds_total{mode="idle"}[5m]))`；内存：`1 - MemAvailable/MemTotal`；负载/核：`node_load5 / 核数`；磁盘：设备级最大使用率；IO util：`max(rate(node_disk_io_time_seconds_total[5m]) * 100)`；网络：排除 `lo/veth*/docker*/br-*/cni*/tap*/virbr*` 后按物理口汇总，字节/秒 ×8 转 bit/s。
- 文件系统：使用率 `(size - free) / (avail + size - free) * 100`，限定 `fstype=~"ext.*|xfs|nfs|btrfs"`；按 **host + device + fstype** 聚合、排除容器挂载点后再取设备级，避免同一设备的多个 bind mount 重复计数。Btrfs 的 inode 指标常为 0/0，不放进 inode 面板。
- 探测：矩阵格取 `avg_over_time(probe_success[5m])` 与 5m 延迟；单条链路延迟 ≥500ms 标黄。不同观测点的网络路径差异很大，只做排行，不强行共用绝对延迟阈值。
- 容器：CPU 取 5m `rate(container_cpu_usage_seconds_total)` 之和（单位核）；内存取 `container_memory_working_set_bytes` 最大值（GiB）；网络、磁盘写取对应计数器 5m rate；只统计 `name!=""`；Swap、总内存/总 CPU 按主机聚合。主机标签映射由 `container_hosts` 配置决定。
- SMART：健康位只认 `smartctl_device_smart_status`；温度取 `temperature_type="current"`；另外展示通电小时/次数、重映射扇区、待映射扇区、离线不可纠、错误日志、exit status、容量。`smartctl_device_smartctl_exit_status != 0` 只是读属性曾报错，不等于磁盘健康位失败；只要健康位不为 1，或地址属性/错误日志存在非零值、exit status 非零，就标记为需要关注。没有限制的容器不计算“内存百分比”。
- 采集健康：各 job 的 up 数；Caddy `caddy_config_last_reload_successful` 与 `caddy_reverse_proxy_upstreams_healthy` 按实例统计为 1 的数量。node 的预期数为配置主机数，blackbox 为所有 `blackbox*` job 的总和。

### 4.3 显示阈值

| 项目 | 黄 | 红 |
|---|---|---|
| 容量使用率 | ≥85% | ≥90% |
| 磁盘温度 | ≥50°C | ≥60°C |
| 探测单链路延迟 | ≥500ms（慢） | 成功位为 0（失败） |
| 主机/资源 | 按对应面板语义着色 | CPU/内存等极高时标红 |

SMART 有盘需要关注（健康位未失败，但存在待映射、重映射、错误日志或退出码非零等）时用黄色提示；健康位不为 1 才用红色。`exit_status` 只说明读取属性时遇到过错误，不能单独表述成磁盘已坏。

## 5. 后续方案：Grafana 主盘演进（未实施）

之前讨论的 Grafana 方案保留为设计基线，不是当前运行依赖：

- 保持 `StarsL-JOB-node` 作为唯一主看板，不另起第二套总览；`Node Exporter Full` 负责单机深挖，`Caddy exporter` 继续看细节。
- 采用 L0/L1/L2 分层：L0 结论（顶部 KPI）→ L1 诊断（主机资源表、探测矩阵、最慢 TopN、容器 TopN、存储安全、采集健康）→ L2 原始面板/时序/日志。第一屏只放结论 + 诊断区块，旧单机面板折叠保留。
- 给 node scrape target 增加 `expected_online="true"`，让“在线率/采集健康”分母排除历史离线节点；先加标签前只显示活跃监控主机数，不把历史 down 节点算进总数。
- P0：按已有数据先改主盘 KPI、主机表、探测矩阵/最慢 TopN、容器 TopN、存储安全、采集健康；P1：`expected_online`、Prometheus 自抓取、SMART 两套指标归一、容器/探测专题页；P2：业务 exporter、Grafana 自身指标、长期 SLO。依赖未采集数据的项不要先放进第一版。
- Caddy 指标：如果实例带 `host` 标签，请求量用 `rate(caddy_http_requests_total{handler!="metrics"}[5m])` 排除抓取自身；只有实例级旧指标的实例按实例展示，不强行拆 host 排行。

### 设计边界

- 没有告警规则、Alertmanager、通知渠道；需要时另立方案实施。
- 当前实现优先使用 `smartctl_*` 指标；`smartmon_*` 与 `smartctl_*` 并存时不混算。
- Prometheus 自身指标抓取仍未纳入；后续抓取后可在采集健康中增加对应项。

真实部署的采样基线、主机分布和验收记录见 `private/docs/monitoring-design.md`，不随公开仓库发布。
