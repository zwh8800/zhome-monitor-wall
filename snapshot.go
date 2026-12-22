package main

import (
	"context"
	"fmt"
	"math"
	"net"
	"net/url"
	"sort"
	"strings"
	"time"
)

const gib = 1024 * 1024 * 1024

type Snapshot struct {
	GeneratedAt string     `json:"generated_at"`
	Source      string     `json:"source"`
	RefreshMS   int64      `json:"refresh_ms"`
	KPI         KPI        `json:"kpi"`
	Hosts       []Host     `json:"hosts"`
	Probes      Probes     `json:"probes"`
	Containers  Containers `json:"containers"`
	Storage     Storage    `json:"storage"`
	Collection  Collection `json:"collection"`
}

type KPI struct {
	HostsUp         int     `json:"hosts_up"`
	HostsTotal      int     `json:"hosts_total"`
	Containers      int     `json:"containers"`
	OOM             float64 `json:"oom"`
	ProbesOK        int     `json:"probes_ok"`
	ProbesTotal     int     `json:"probes_total"`
	CapacityAlerts  int     `json:"capacity_alerts"`
	SMARTAbnormal   int     `json:"smart_abnormal"`
	CollectionUp    int     `json:"collection_up"`
	CollectionTotal int     `json:"collection_total"`
}

type Host struct {
	IP         string   `json:"ip"`
	Name       string   `json:"name"`
	Role       string   `json:"role"`
	CPU        float64  `json:"cpu"`
	Mem        float64  `json:"mem"`
	Load       float64  `json:"load"`
	Cores      int      `json:"cores"`
	Disk       *float64 `json:"disk"`
	IO         float64  `json:"io"`
	RxMbps     float64  `json:"rx_mbps"`
	TxMbps     float64  `json:"tx_mbps"`
	UptimeDays float64  `json:"uptime_days"`
}

type ProbeCell struct {
	OK int     `json:"ok"`
	MS float64 `json:"ms"`
}

type ProbeDomain struct {
	URL    string               `json:"url"`
	Domain string               `json:"domain"`
	Short  string               `json:"short"`
	Cells  map[string]ProbeCell `json:"cells"`
}

type SlowProbe struct {
	Domain   string  `json:"domain"`
	Location string  `json:"location"`
	MS       float64 `json:"ms"`
	OK       int     `json:"ok"`
}

type Probes struct {
	Domains     []ProbeDomain      `json:"domains"`
	Locations   []string           `json:"locations"`
	LocationAvg map[string]float64 `json:"location_avg"`
	Slowest     []SlowProbe        `json:"slowest"`
}

type ContainerValue struct {
	Host  string  `json:"host"`
	Name  string  `json:"name"`
	Value float64 `json:"value"`
}

type ContainerNetwork struct {
	Host string  `json:"host"`
	Name string  `json:"name"`
	RX   float64 `json:"rx"`
	TX   float64 `json:"tx"`
}

type Containers struct {
	Hosts        []ContainerHost    `json:"hosts"`
	ByHost       map[string]int     `json:"by_host"`
	CPU          []ContainerValue   `json:"cpu"`
	Mem          []ContainerValue   `json:"mem"`
	MemTotalGiB  float64            `json:"mem_total_gib"`
	CPUTotal     float64            `json:"cpu_total"`
	MemByHost    map[string]float64 `json:"mem_by_host"`
	CPUByHost    map[string]float64 `json:"cpu_by_host"`
	SwapTotalGiB float64            `json:"swap_total_gib"`
	Swap         []ContainerValue   `json:"swap"`
	Network      []ContainerNetwork `json:"network"`
	DiskWrites   []ContainerValue   `json:"disk_writes"`
}

type DiskUsage struct {
	Instance   string  `json:"instance"`
	Device     string  `json:"device"`
	FSType     string  `json:"fstype"`
	Pct        float64 `json:"pct"`
	SizeBytes  *int64  `json:"size_bytes"`
	UsedBytes  *int64  `json:"used_bytes"`
	AvailBytes *int64  `json:"avail_bytes"`
}

type SmartDisk struct {
	Device               string `json:"device"`
	Model                string `json:"model"`
	Protocol             string `json:"protocol"`
	CapacityBytes        *int64 `json:"capacity_bytes"`
	Health               int    `json:"health"`
	Temp                 *int   `json:"temp"`
	PowerOnHours         *int   `json:"power_on_hours"`
	PowerCycles          *int   `json:"power_cycles"`
	Reallocated          *int   `json:"reallocated"`
	Pending              *int   `json:"pending"`
	OfflineUncorrectable *int   `json:"offline_uncorrectable"`
	ErrorLog             *int   `json:"error_log"`
	ExitStatus           *int   `json:"exit_status"`
	Attention            bool   `json:"attention"`
}

type SmartTemp struct {
	Device string `json:"device"`
	Temp   int    `json:"temp"`
}

type Storage struct {
	Usage          []DiskUsage `json:"usage"`
	Top3           []DiskUsage `json:"top3"`
	SmartDisks     []SmartDisk `json:"smart_disks"`
	SmartTemps     []SmartTemp `json:"smart_temps"`
	SmartTotal     int         `json:"smart_total"`
	SmartOK        int         `json:"smart_ok"`
	SmartAttention int         `json:"smart_attention"`
	MdActive       []string    `json:"md_active"`
	BtrfsErrors    float64     `json:"btrfs_errors"`
}

type CollectionJob struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Up    int    `json:"up"`
	Total int    `json:"total"`
}

type Collection struct {
	Jobs               []CollectionJob `json:"jobs"`
	CaddyReloadOK      int             `json:"caddy_reload_ok"`
	CaddyReloadTotal   int             `json:"caddy_reload_total"`
	CaddyUpstreamOK    int             `json:"caddy_upstream_ok"`
	CaddyUpstreamTotal int             `json:"caddy_upstream_total"`
	DownNodes          []string        `json:"down_nodes"`
}

type querier struct {
	ctx  context.Context
	prom *Prometheus
	err  error
}

func (q *querier) series(expr string) []Sample {
	if q.err != nil {
		return nil
	}
	rows, err := q.prom.Query(q.ctx, expr)
	if err != nil {
		q.err = err
		return nil
	}
	return rows
}

func (q *querier) scalar(expr string) float64 {
	rows := q.series(expr)
	if len(rows) == 0 {
		return 0
	}
	return rows[0].Value
}

func round(v float64, places int) float64 {
	p := math.Pow10(places)
	return math.Round(v*p) / p
}

func ipOf(instance string) string {
	if host, _, err := net.SplitHostPort(instance); err == nil {
		return host
	}
	if i := strings.Index(instance, ":"); i >= 0 {
		return instance[:i]
	}
	return instance
}

func intPtr(v int) *int           { return &v }
func int64Ptr(v int64) *int64     { return &v }
func floatPtr(v float64) *float64 { return &v }

func intOrZero(v *int) int {
	if v == nil {
		return 0
	}
	return *v
}

func hostName(raw string) string {
	u, err := url.Parse(raw)
	if err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	if i := strings.Index(raw, "://"); i >= 0 {
		rest := raw[i+3:]
		if j := strings.IndexAny(rest, "/:?#"); j >= 0 {
			return rest[:j]
		}
		return rest
	}
	return raw
}

func collectSnapshot(ctx context.Context, prom *Prometheus, cfg *Config, refresh time.Duration) (*Snapshot, error) {
	q := &querier{ctx: ctx, prom: prom}

	// --- KPI -----------------------------------------------------------------
	hostsUp := len(q.series(`up{job="node"}==1`))
	containersCount := int(q.scalar(`count(container_last_seen{name!=""} > time()-120)`))
	oom := round(q.scalar(`sum(increase(container_oom_events_total{name!=""}[5m])) or vector(0)`), 2)
	probesTotal := int(q.scalar(`count(probe_success)`))
	probesOK := int(q.scalar(`sum(probe_success)`))

	// --- filesystems ---------------------------------------------------------
	fsSelector := `job="node",fstype=~"ext.*|xfs|nfs|btrfs",mountpoint!~".*pod.*"`
	usageExpr := `max by(instance,device,fstype)(` +
		`(node_filesystem_size_bytes{job="node",fstype=~"ext.*|xfs|nfs|btrfs",mountpoint!~".*pod.*"} ` +
		`- node_filesystem_free_bytes{job="node",fstype=~"ext.*|xfs|nfs|btrfs",mountpoint!~".*pod.*"}) * 100 / ` +
		`(node_filesystem_avail_bytes{job="node",fstype=~"ext.*|xfs|nfs|btrfs",mountpoint!~".*pod.*"} + ` +
		`(node_filesystem_size_bytes{job="node",fstype=~"ext.*|xfs|nfs|btrfs",mountpoint!~".*pod.*"} ` +
		`- node_filesystem_free_bytes{job="node",fstype=~"ext.*|xfs|nfs|btrfs",mountpoint!~".*pod.*"})))`

	type fsKey struct {
		instance, device, fstype string
	}
	fsBytes := func(metric string) map[fsKey]float64 {
		out := make(map[fsKey]float64)
		expr := fmt.Sprintf(`max by(instance,device,fstype)(%s{%s})`, metric, fsSelector)
		for _, row := range q.series(expr) {
			out[fsKey{ipOf(row.Metric["instance"]), row.Metric["device"], row.Metric["fstype"]}] = row.Value
		}
		return out
	}
	fsSize := fsBytes("node_filesystem_size_bytes")
	fsFree := fsBytes("node_filesystem_free_bytes")
	fsAvail := fsBytes("node_filesystem_avail_bytes")

	usage := make([]DiskUsage, 0)
	for _, row := range q.series(usageExpr) {
		key := fsKey{ipOf(row.Metric["instance"]), row.Metric["device"], row.Metric["fstype"]}
		item := DiskUsage{
			Instance: key.instance,
			Device:   key.device,
			FSType:   key.fstype,
			Pct:      round(row.Value, 2),
		}
		size, hasSize := fsSize[key]
		free, hasFree := fsFree[key]
		avail, hasAvail := fsAvail[key]
		if hasSize {
			item.SizeBytes = int64Ptr(int64(size))
			if hasFree {
				item.UsedBytes = int64Ptr(int64(size - free))
			}
		}
		if hasAvail {
			item.AvailBytes = int64Ptr(int64(avail))
		}
		usage = append(usage, item)
	}
	sort.SliceStable(usage, func(i, j int) bool {
		return usage[i].Pct > usage[j].Pct
	})
	capacityAlerts := 0
	for _, u := range usage {
		if u.Pct >= 85 {
			capacityAlerts++
		}
	}
	top3 := make([]DiskUsage, 0, 3)
	for i := 0; i < len(usage) && i < 3; i++ {
		top3 = append(top3, usage[i])
	}

	// --- SMART ---------------------------------------------------------------
	type smartMetaInfo struct {
		model, protocol string
	}
	smartMeta := make(map[string]smartMetaInfo)
	for _, row := range q.series("smartctl_device") {
		if d := row.Metric["device"]; d != "" {
			smartMeta[d] = smartMetaInfo{model: row.Metric["model_name"], protocol: row.Metric["protocol"]}
		}
	}
	smartHealth := make(map[string]int)
	for _, row := range q.series("smartctl_device_smart_status") {
		if d := row.Metric["device"]; d != "" {
			smartHealth[d] = int(row.Value)
		}
	}
	smartTemperature := make(map[string]int)
	for _, row := range q.series(`smartctl_device_temperature{temperature_type="current"}`) {
		if d := row.Metric["device"]; d != "" {
			smartTemperature[d] = int(row.Value)
		}
	}
	smartExit := make(map[string]int)
	for _, row := range q.series("smartctl_device_smartctl_exit_status") {
		if d := row.Metric["device"]; d != "" {
			smartExit[d] = int(row.Value)
		}
	}
	smartError := make(map[string]int)
	for _, row := range q.series(`smartctl_device_error_log_count{error_log_type="summary"}`) {
		if d := row.Metric["device"]; d != "" {
			smartError[d] = int(row.Value)
		}
	}
	smartPowerOn := make(map[string]float64)
	for _, row := range q.series("smartctl_device_power_on_seconds") {
		if d := row.Metric["device"]; d != "" {
			smartPowerOn[d] = row.Value
		}
	}
	smartCycles := make(map[string]int)
	for _, row := range q.series("smartctl_device_power_cycle_count") {
		if d := row.Metric["device"]; d != "" {
			smartCycles[d] = int(row.Value)
		}
	}
	smartCapacity := make(map[string]float64)
	for _, row := range q.series("smartctl_device_capacity_bytes") {
		if d := row.Metric["device"]; d != "" {
			smartCapacity[d] = row.Value
		}
	}
	smartAttrNames := []string{
		"Reallocated_Sector_Ct",
		"Current_Pending_Sector",
		"Offline_Uncorrectable",
		"Power_On_Hours",
		"Power_Cycle_Count",
	}
	smartAttrs := make(map[string]map[string]float64, len(smartAttrNames))
	for _, name := range smartAttrNames {
		attrs := make(map[string]float64)
		expr := fmt.Sprintf(`smartctl_device_attribute{attribute_name="%s",attribute_value_type="raw"}`, name)
		for _, row := range q.series(expr) {
			if d := row.Metric["device"]; d != "" {
				attrs[d] = row.Value
			}
		}
		smartAttrs[name] = attrs
	}

	devices := make([]string, 0, len(smartMeta))
	for d := range smartMeta {
		devices = append(devices, d)
	}
	sort.Strings(devices)

	smartDisks := make([]SmartDisk, 0, len(devices))
	smartTemps := make([]SmartTemp, 0, len(devices))
	smartOK, smartAttention, smartAbnormal := 0, 0, 0
	for _, device := range devices {
		attr := func(name string) *int {
			if v, ok := smartAttrs[name][device]; ok {
				n := int(math.Round(v))
				return intPtr(n)
			}
			return nil
		}
		health := smartHealth[device]
		reallocated := attr("Reallocated_Sector_Ct")
		pending := attr("Current_Pending_Sector")
		offline := attr("Offline_Uncorrectable")

		var errorLog *int
		if v, ok := smartError[device]; ok {
			errorLog = intPtr(v)
		}
		var exitStatus *int
		if v, ok := smartExit[device]; ok {
			exitStatus = intPtr(v)
		}
		var powerOnHours *int
		if sec, ok := smartPowerOn[device]; ok {
			powerOnHours = intPtr(int(math.Round(sec / 3600)))
		} else {
			powerOnHours = attr("Power_On_Hours")
		}
		var powerCycles *int
		if v, ok := smartCycles[device]; ok {
			powerCycles = intPtr(v)
		} else {
			powerCycles = attr("Power_Cycle_Count")
		}
		var capacity *int64
		if v, ok := smartCapacity[device]; ok {
			capacity = int64Ptr(int64(v))
		}
		var temp *int
		if v, ok := smartTemperature[device]; ok {
			temp = intPtr(v)
		}
		attention := health != 1 ||
			intOrZero(reallocated) > 0 ||
			intOrZero(pending) > 0 ||
			intOrZero(offline) > 0 ||
			intOrZero(errorLog) > 0 ||
			intOrZero(exitStatus) != 0

		disk := SmartDisk{
			Device:               device,
			Model:                smartMeta[device].model,
			Protocol:             smartMeta[device].protocol,
			CapacityBytes:        capacity,
			Health:               health,
			Temp:                 temp,
			PowerOnHours:         powerOnHours,
			PowerCycles:          powerCycles,
			Reallocated:          reallocated,
			Pending:              pending,
			OfflineUncorrectable: offline,
			ErrorLog:             errorLog,
			ExitStatus:           exitStatus,
			Attention:            attention,
		}
		smartDisks = append(smartDisks, disk)
		if temp != nil {
			smartTemps = append(smartTemps, SmartTemp{Device: device, Temp: *temp})
		}
		if health == 1 {
			smartOK++
		} else {
			smartAbnormal++
		}
		if attention {
			smartAttention++
		}
	}

	// --- MD / Btrfs ----------------------------------------------------------
	mdSet := make(map[string]struct{})
	for _, row := range q.series(`node_md_state{state="active"}==1`) {
		if d := row.Metric["device"]; d != "" {
			mdSet[d] = struct{}{}
		}
	}
	mdActive := make([]string, 0, len(mdSet))
	for d := range mdSet {
		mdActive = append(mdActive, d)
	}
	sort.Strings(mdActive)

	btrfsErrors := 0.0
	for _, row := range q.series("node_btrfs_device_errors_total") {
		btrfsErrors += row.Value
	}
	btrfsErrors = round(btrfsErrors, 2)

	// --- Caddy ---------------------------------------------------------------
	caddyReloadRows := q.series("caddy_config_last_reload_successful")
	caddyReloadOK := 0
	for _, row := range caddyReloadRows {
		if row.Value == 1 {
			caddyReloadOK++
		}
	}
	caddyUpstreamRows := q.series("caddy_reverse_proxy_upstreams_healthy")
	caddyUpstreamOK := 0
	for _, row := range caddyUpstreamRows {
		if row.Value == 1 {
			caddyUpstreamOK++
		}
	}

	// --- Collection jobs -----------------------------------------------------
	expectedHosts := len(cfg.Hosts)
	type jobDef struct {
		key, label string
	}
	jobDefs := []jobDef{
		{"node", "主机"},
		{"blackbox", "探测"},
		{"caddy", "Caddy"},
		{"cadvisor", "容器"},
		{"smartctl", "SMART"},
	}
	upByJob := make(map[string]float64)
	for _, row := range q.series("count by(job)(up==1)") {
		upByJob[row.Metric["job"]] = row.Value
	}
	totalByJob := make(map[string]float64)
	for _, row := range q.series("count by(job)(up)") {
		totalByJob[row.Metric["job"]] = row.Value
	}
	jobs := make([]CollectionJob, 0, len(jobDefs))
	expectedUp, expectedTotal := 0, 0
	for _, def := range jobDefs {
		good, total := 0, 0
		if def.key == "blackbox" {
			for job, count := range upByJob {
				if strings.HasPrefix(job, "blackbox") {
					good += int(count)
				}
			}
			for job, count := range totalByJob {
				if strings.HasPrefix(job, "blackbox") {
					total += int(count)
				}
			}
		} else {
			good = int(upByJob[def.key])
			if def.key == "node" {
				total = expectedHosts
			} else {
				total = int(totalByJob[def.key])
			}
		}
		jobs = append(jobs, CollectionJob{Key: def.key, Label: def.label, Up: good, Total: total})
		expectedUp += good
		expectedTotal += total
	}

	downNodes := make([]string, 0)
	for _, row := range q.series(`up{job="node"}==0`) {
		downNodes = append(downNodes, row.Metric["instance"])
	}
	sort.Strings(downNodes)

	// --- Hosts ---------------------------------------------------------------
	names := make(map[string]string)
	for _, row := range q.series("node_uname_info") {
		names[ipOf(row.Metric["instance"])] = row.Metric["nodename"]
	}
	cpu := make(map[string]float64)
	for _, row := range q.series(`100 * (1 - avg by(instance)(rate(node_cpu_seconds_total{job="node",mode="idle"}[5m])))`) {
		cpu[ipOf(row.Metric["instance"])] = row.Value
	}
	mem := make(map[string]float64)
	for _, row := range q.series(`100 * (1 - node_memory_MemAvailable_bytes{job="node"} / node_memory_MemTotal_bytes{job="node"})`) {
		mem[ipOf(row.Metric["instance"])] = row.Value
	}
	load5 := make(map[string]float64)
	for _, row := range q.series(`node_load5{job="node"}`) {
		load5[ipOf(row.Metric["instance"])] = row.Value
	}
	cores := make(map[string]int)
	for _, row := range q.series(`count by(instance)(node_cpu_seconds_total{job="node",mode="idle"})`) {
		cores[ipOf(row.Metric["instance"])] = int(row.Value)
	}
	ioUtil := make(map[string]float64)
	for _, row := range q.series(`max by(instance)(rate(node_disk_io_time_seconds_total{job="node"}[5m]) * 100)`) {
		ioUtil[ipOf(row.Metric["instance"])] = row.Value
	}
	rx := make(map[string]float64)
	for _, row := range q.series(`sum by(instance)(rate(node_network_receive_bytes_total{job="node",device!~"lo|veth.*|docker.*|br-.*|cni.*|tap.*|virbr.*"}[5m]) * 8)`) {
		rx[ipOf(row.Metric["instance"])] = row.Value
	}
	tx := make(map[string]float64)
	for _, row := range q.series(`sum by(instance)(rate(node_network_transmit_bytes_total{job="node",device!~"lo|veth.*|docker.*|br-.*|cni.*|tap.*|virbr.*"}[5m]) * 8)`) {
		tx[ipOf(row.Metric["instance"])] = row.Value
	}
	uptime := make(map[string]float64)
	for _, row := range q.series(`time() - node_boot_time_seconds{job="node"}`) {
		uptime[ipOf(row.Metric["instance"])] = row.Value
	}
	diskMax := make(map[string]float64)
	for _, u := range usage {
		if u.Pct > diskMax[u.Instance] {
			diskMax[u.Instance] = u.Pct
		}
	}

	hosts := make([]Host, 0, len(cfg.Hosts))
	for _, hostCfg := range cfg.Hosts {
		addr := hostCfg.IP
		name := names[addr]
		if name == "" {
			name = addr
		}
		host := Host{
			IP:         addr,
			Name:       name,
			Role:       hostCfg.Role,
			CPU:        round(cpu[addr], 1),
			Mem:        round(mem[addr], 1),
			Load:       round(load5[addr], 2),
			Cores:      cores[addr],
			IO:         round(ioUtil[addr], 1),
			RxMbps:     round(rx[addr]/1e6, 1),
			TxMbps:     round(tx[addr]/1e6, 1),
			UptimeDays: round(uptime[addr]/86400, 1),
		}
		if v, ok := diskMax[addr]; ok {
			host.Disk = floatPtr(round(v, 1))
		}
		hosts = append(hosts, host)
	}

	// --- Probes --------------------------------------------------------------
	type probeKey struct {
		url, loc string
	}
	probeOK := make(map[probeKey]int)
	for _, row := range q.series("probe_success") {
		probeOK[probeKey{row.Metric["instance"], row.Metric["probe_location"]}] = int(row.Value)
	}
	probeMS := make(map[probeKey]float64)
	for _, row := range q.series(`avg_over_time(probe_duration_seconds[5m])`) {
		key := probeKey{row.Metric["instance"], row.Metric["probe_location"]}
		probeMS[key] = round(row.Value*1000, 1)
	}
	locations := append([]string{}, cfg.ProbeLocations...)
	domainRank := make(map[string]int, len(cfg.DomainOrder))
	for i, name := range cfg.DomainOrder {
		domainRank[name] = i
	}
	keys := make([]probeKey, 0, len(probeOK))
	for key := range probeOK {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].url != keys[j].url {
			return keys[i].url < keys[j].url
		}
		return keys[i].loc < keys[j].loc
	})
	domains := make([]ProbeDomain, 0)
	domainIndex := make(map[string]int)
	for _, key := range keys {
		cell := ProbeCell{OK: probeOK[key], MS: probeMS[key]}
		if idx, ok := domainIndex[key.url]; ok {
			domains[idx].Cells[key.loc] = cell
			continue
		}
		host := hostName(key.url)
		short := host
		for _, suffix := range cfg.DomainSuffixes {
			if suffix != "" {
				short = strings.ReplaceAll(short, suffix, "")
			}
		}
		domainIndex[key.url] = len(domains)
		domains = append(domains, ProbeDomain{
			URL: key.url, Domain: host, Short: short,
			Cells: map[string]ProbeCell{key.loc: cell},
		})
	}
	sort.SliceStable(domains, func(i, j int) bool {
		ri, iok := domainRank[domains[i].Short]
		if !iok {
			ri = 99
		}
		rj, jok := domainRank[domains[j].Short]
		if !jok {
			rj = 99
		}
		return ri < rj
	})
	locationAvg := make(map[string]float64, len(locations))
	for _, loc := range locations {
		sum, count := 0.0, 0
		for _, domain := range domains {
			if cell, ok := domain.Cells[loc]; ok {
				sum += cell.MS
				count++
			}
		}
		avg := 0.0
		if count > 0 {
			avg = math.Round(sum / float64(count))
		}
		locationAvg[loc] = avg
	}
	slowest := make([]SlowProbe, 0)
	for _, domain := range domains {
		for _, loc := range locations {
			if cell, ok := domain.Cells[loc]; ok {
				slowest = append(slowest, SlowProbe{
					Domain: domain.Short, Location: loc, MS: cell.MS, OK: cell.OK,
				})
			}
		}
	}
	sort.SliceStable(slowest, func(i, j int) bool {
		return slowest[i].MS > slowest[j].MS
	})
	if len(slowest) > 5 {
		slowest = slowest[:5]
	}

	// --- Containers ----------------------------------------------------------
	cpuTop := make([]ContainerValue, 0)
	for _, row := range q.series(`topk(8, sum by(host,name)(rate(container_cpu_usage_seconds_total{name!="",job="cadvisor"}[5m])))`) {
		cpuTop = append(cpuTop, ContainerValue{
			Host: row.Metric["host"], Name: row.Metric["name"], Value: round(row.Value, 2),
		})
	}
	memTop := make([]ContainerValue, 0)
	for _, row := range q.series(`topk(8, max by(host,name)(container_memory_working_set_bytes{name!="",job="cadvisor"}))`) {
		memTop = append(memTop, ContainerValue{
			Host: row.Metric["host"], Name: row.Metric["name"], Value: round(row.Value/gib, 2),
		})
	}
	containerHosts := make(map[string]int)
	for _, row := range q.series(`count by(host)(container_last_seen{name!=""} > time()-120)`) {
		containerHosts[row.Metric["host"]] = int(row.Value)
	}
	containerMemByHost := make(map[string]float64)
	for _, row := range q.series(`sum by(host)(container_memory_working_set_bytes{name!="",job="cadvisor"})`) {
		containerMemByHost[row.Metric["host"]] = round(row.Value/gib, 2)
	}
	containerCPUByHost := make(map[string]float64)
	for _, row := range q.series(`sum by(host)(rate(container_cpu_usage_seconds_total{name!="",job="cadvisor"}[5m]))`) {
		containerCPUByHost[row.Metric["host"]] = round(row.Value, 2)
	}
	containerMemTotal, containerCPUTotal := 0.0, 0.0
	for _, v := range containerMemByHost {
		containerMemTotal += v
	}
	for _, v := range containerCPUByHost {
		containerCPUTotal += v
	}
	containerMemTotal = round(containerMemTotal, 2)
	containerCPUTotal = round(containerCPUTotal, 2)

	type swapRaw struct {
		host, name string
		raw        float64
	}
	swapRows := make([]swapRaw, 0)
	containerSwapTotalRaw := 0.0
	for _, row := range q.series(`sum by(host,name)(container_memory_swap{name!="",job="cadvisor"})`) {
		swapRows = append(swapRows, swapRaw{row.Metric["host"], row.Metric["name"], row.Value})
		containerSwapTotalRaw += row.Value
	}
	sort.SliceStable(swapRows, func(i, j int) bool {
		return swapRows[i].raw > swapRows[j].raw
	})
	if len(swapRows) > 5 {
		swapRows = swapRows[:5]
	}
	swap := make([]ContainerValue, 0, len(swapRows))
	for _, row := range swapRows {
		swap = append(swap, ContainerValue{Host: row.host, Name: row.name, Value: round(row.raw/gib, 2)})
	}
	containerSwapTotal := round(containerSwapTotalRaw/gib, 2)

	containerRx := make(map[string]float64)
	for _, row := range q.series(`sum by(host,name)(rate(container_network_receive_bytes_total{name!="",job="cadvisor"}[5m]))`) {
		containerRx[row.Metric["host"]+"\x00"+row.Metric["name"]] = row.Value
	}
	containerTx := make(map[string]float64)
	for _, row := range q.series(`sum by(host,name)(rate(container_network_transmit_bytes_total{name!="",job="cadvisor"}[5m]))`) {
		containerTx[row.Metric["host"]+"\x00"+row.Metric["name"]] = row.Value
	}
	networkKeys := make(map[string]struct{})
	for key := range containerRx {
		networkKeys[key] = struct{}{}
	}
	for key := range containerTx {
		networkKeys[key] = struct{}{}
	}
	network := make([]ContainerNetwork, 0, len(networkKeys))
	for key := range networkKeys {
		host, name, _ := strings.Cut(key, "\x00")
		network = append(network, ContainerNetwork{
			Host: host,
			Name: name,
			RX:   round(containerRx[key]/1024, 1),
			TX:   round(containerTx[key]/1024, 1),
		})
	}
	sort.SliceStable(network, func(i, j int) bool {
		return network[i].RX+network[i].TX > network[j].RX+network[j].TX
	})
	if len(network) > 5 {
		network = network[:5]
	}

	diskWrites := make([]ContainerValue, 0)
	for _, row := range q.series(`topk(5, sum by(host,name)(rate(container_fs_writes_bytes_total{name!="",job="cadvisor"}[5m])))`) {
		diskWrites = append(diskWrites, ContainerValue{
			Host: row.Metric["host"], Name: row.Metric["name"], Value: round(row.Value/1024, 1),
		})
	}
	sort.SliceStable(diskWrites, func(i, j int) bool {
		return diskWrites[i].Value > diskWrites[j].Value
	})

	if q.err != nil {
		return nil, q.err
	}

	return &Snapshot{
		GeneratedAt: time.Now().In(time.Local).Format(time.RFC3339),
		Source:      prom.source,
		RefreshMS:   refresh.Milliseconds(),
		KPI: KPI{
			HostsUp:         hostsUp,
			HostsTotal:      expectedHosts,
			Containers:      containersCount,
			OOM:             oom,
			ProbesOK:        probesOK,
			ProbesTotal:     probesTotal,
			CapacityAlerts:  capacityAlerts,
			SMARTAbnormal:   smartAbnormal,
			CollectionUp:    expectedUp,
			CollectionTotal: expectedTotal,
		},
		Hosts: hosts,
		Probes: Probes{
			Domains: domains, Locations: locations, LocationAvg: locationAvg, Slowest: slowest,
		},
		Containers: Containers{
			Hosts:        append([]ContainerHost{}, cfg.ContainerHosts...),
			ByHost:       containerHosts,
			CPU:          cpuTop,
			Mem:          memTop,
			MemTotalGiB:  containerMemTotal,
			CPUTotal:     containerCPUTotal,
			MemByHost:    containerMemByHost,
			CPUByHost:    containerCPUByHost,
			SwapTotalGiB: containerSwapTotal,
			Swap:         swap,
			Network:      network,
			DiskWrites:   diskWrites,
		},
		Storage: Storage{
			Usage:          usage,
			Top3:           top3,
			SmartDisks:     smartDisks,
			SmartTemps:     smartTemps,
			SmartTotal:     len(smartDisks),
			SmartOK:        smartOK,
			SmartAttention: smartAttention,
			MdActive:       mdActive,
			BtrfsErrors:    btrfsErrors,
		},
		Collection: Collection{
			Jobs:               jobs,
			CaddyReloadOK:      caddyReloadOK,
			CaddyReloadTotal:   len(caddyReloadRows),
			CaddyUpstreamOK:    caddyUpstreamOK,
			CaddyUpstreamTotal: len(caddyUpstreamRows),
			DownNodes:          downNodes,
		},
	}, nil
}
