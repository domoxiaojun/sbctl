package sbctl

import (
	"encoding/json"
	"fmt"
	"math"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxHostMetricsHistory = 60
	maxNodeLogLines       = 500
	defaultNodeLogLines   = 200
)

type RouteSimulateInput struct {
	Domain   string `json:"domain,omitempty"`
	IP       string `json:"ip,omitempty"`
	Port     int    `json:"port,omitempty"`
	Network  string `json:"network,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	Inbound  string `json:"inbound,omitempty"`
	AuthUser string `json:"auth_user,omitempty"`
}

func stringListField(v any) []string {
	switch typed := v.(type) {
	case string:
		if s := strings.TrimSpace(typed); s != "" {
			return []string{s}
		}
	case []string:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s := strings.TrimSpace(item); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s := strings.TrimSpace(str(item)); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func intListField(v any) []int {
	switch typed := v.(type) {
	case int:
		return []int{typed}
	case int64:
		return []int{int(typed)}
	case float64:
		return []int{int(typed)}
	case []any:
		out := make([]int, 0, len(typed))
		for _, item := range typed {
			if n := int(integer(item)); n > 0 {
				out = append(out, n)
			}
		}
		return out
	}
	return nil
}

func matchPortRanges(ranges []string, port int) bool {
	if port <= 0 {
		return false
	}
	for _, r := range ranges {
		parts := strings.Split(strings.TrimSpace(r), ":")
		if len(parts) != 2 {
			continue
		}
		lo, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
		hi, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err1 == nil && err2 == nil && port >= lo && port <= hi {
			return true
		}
	}
	return false
}

func isPrivateOrLocalAddr(addr netip.Addr) bool {
	return isBlockedTLSProbeIP(addr)
}

func evaluateRouteRule(rule M, domain string, hasIP bool, addr netip.Addr, port int, network, proto, inbound, authUser string, geo *connectionGeo) (matched bool, reason string, skippedRuleSet bool) {
	if len(rule) == 0 {
		return false, "", false
	}
	var checks int
	var reasons []string

	if users := stringListField(rule["auth_user"]); len(users) > 0 {
		checks++
		ok := false
		for _, item := range users {
			if authUser != "" && item == authUser {
				ok = true
				break
			}
		}
		if !ok {
			return boolean(rule["invert"]), "auth_user 不匹配", false
		}
		reasons = append(reasons, "auth_user="+authUser)
	}

	if inbs := stringListField(rule["inbound"]); len(inbs) > 0 {
		checks++
		ok := false
		for _, item := range inbs {
			if inbound != "" && strings.EqualFold(item, inbound) {
				ok = true
				break
			}
		}
		if !ok {
			return boolean(rule["invert"]), "inbound 不匹配", false
		}
		reasons = append(reasons, "inbound="+inbound)
	}

	if nets := stringListField(rule["network"]); len(nets) > 0 {
		checks++
		ok := false
		for _, item := range nets {
			if network != "" && strings.EqualFold(item, network) {
				ok = true
				break
			}
		}
		if !ok {
			return boolean(rule["invert"]), "network 不匹配", false
		}
		reasons = append(reasons, "network="+network)
	}

	if protos := stringListField(rule["protocol"]); len(protos) > 0 {
		checks++
		ok := false
		for _, item := range protos {
			if proto != "" && strings.EqualFold(item, proto) {
				ok = true
				break
			}
		}
		if !ok {
			return boolean(rule["invert"]), "protocol 不匹配", false
		}
		reasons = append(reasons, "protocol="+proto)
	}

	if ports := intListField(rule["port"]); len(ports) > 0 {
		checks++
		ok := false
		for _, p := range ports {
			if port > 0 && p == port {
				ok = true
				break
			}
		}
		if !ok {
			return boolean(rule["invert"]), "port 不匹配", false
		}
		reasons = append(reasons, fmt.Sprintf("port=%d", port))
	}

	if prs := stringListField(rule["port_range"]); len(prs) > 0 {
		checks++
		if !matchPortRanges(prs, port) {
			return boolean(rule["invert"]), "port_range 不匹配", false
		}
		reasons = append(reasons, fmt.Sprintf("port_range 命中 %d", port))
	}

	if doms := stringListField(rule["domain"]); len(doms) > 0 {
		checks++
		ok := false
		for _, d := range doms {
			if domain != "" && strings.EqualFold(domain, d) {
				ok = true
				break
			}
		}
		if !ok {
			return boolean(rule["invert"]), "domain 不匹配", false
		}
		reasons = append(reasons, "domain="+domain)
	}

	if suffixes := stringListField(rule["domain_suffix"]); len(suffixes) > 0 {
		checks++
		ok := false
		matchedSuffix := ""
		for _, sfx := range suffixes {
			norm := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(sfx), "."))
			if norm != "" && domain != "" && (domain == norm || strings.HasSuffix(domain, "."+norm)) {
				ok = true
				matchedSuffix = sfx
				break
			}
		}
		if !ok {
			return boolean(rule["invert"]), "domain_suffix 不匹配", false
		}
		reasons = append(reasons, "domain_suffix="+matchedSuffix)
	}

	if keywords := stringListField(rule["domain_keyword"]); len(keywords) > 0 {
		checks++
		ok := false
		matchedKw := ""
		for _, kw := range keywords {
			if kw != "" && domain != "" && strings.Contains(domain, strings.ToLower(kw)) {
				ok = true
				matchedKw = kw
				break
			}
		}
		if !ok {
			return boolean(rule["invert"]), "domain_keyword 不匹配", false
		}
		reasons = append(reasons, "domain_keyword="+matchedKw)
	}

	if regexes := stringListField(rule["domain_regex"]); len(regexes) > 0 {
		checks++
		ok := false
		for _, expr := range regexes {
			if len(expr) > 256 {
				continue
			}
			if re, err := regexp.Compile(expr); err == nil && domain != "" && re.MatchString(domain) {
				ok = true
				break
			}
		}
		if !ok {
			return boolean(rule["invert"]), "domain_regex 不匹配", false
		}
		reasons = append(reasons, "domain_regex 命中")
	}

	if cidrs := stringListField(rule["ip_cidr"]); len(cidrs) > 0 {
		checks++
		ok := false
		matchedCIDR := ""
		if hasIP {
			for _, raw := range cidrs {
				if pfx, err := netip.ParsePrefix(raw); err == nil && pfx.Contains(addr) {
					ok = true
					matchedCIDR = raw
					break
				}
				if single, err := netip.ParseAddr(raw); err == nil && single.Unmap() == addr {
					ok = true
					matchedCIDR = raw
					break
				}
			}
		}
		if !ok {
			return boolean(rule["invert"]), "ip_cidr 不匹配", false
		}
		reasons = append(reasons, "ip_cidr="+matchedCIDR)
	}

	if rule["ip_is_private"] != nil && boolean(rule["ip_is_private"]) {
		checks++
		if !hasIP || !isPrivateOrLocalAddr(addr) {
			return boolean(rule["invert"]), "非私网 IP", false
		}
		reasons = append(reasons, "ip_is_private=true")
	}

	if rs := stringListField(rule["rule_set"]); len(rs) > 0 {
		checks++
		matchedSet, knownAny := matchOfflineBuiltinRuleSets(rs, domain, addr, hasIP, geo)
		if matchedSet != "" {
			reasons = append(reasons, "rule_set="+matchedSet+"（离线字典命中）")
		} else if knownAny {
			return boolean(rule["invert"]), "rule_set(" + strings.Join(rs, ",") + ") 离线字典未命中", false
		} else {
			return false, "含外部自定义 rule_set(" + strings.Join(rs, ",") + ")，离线模拟跳过", true
		}
	}

	if checks == 0 {
		// Detect unsupported match keys (e.g. source_ip_cidr, ip_version, clash_mode)
		// so we do not falsely treat them as an unconditional catch-all match.
		metaKeys := map[string]bool{
			"action": true, "outbound": true, "invert": true, "sniffer": true,
			"timeout": true, "override_address": true, "override_port": true,
			"strategy": true, "server": true, "disable_cache": true, "rewrite_ttl": true,
			"method": true, "no_drop": true, "type": true, "mode": true,
		}
		var unknownKeys []string
		for k := range rule {
			if !metaKeys[k] {
				unknownKeys = append(unknownKeys, k)
			}
		}
		if len(unknownKeys) > 0 {
			sort.Strings(unknownKeys)
			return false, "含离线模拟器暂不支持的匹配条件(" + strings.Join(unknownKeys, ",") + ")，已跳过", false
		}
		// Action-only rule such as {"action":"sniff"} matches every flow.
		if boolean(rule["invert"]) {
			return false, "invert 取反不匹配", false
		}
		return true, "无条件匹配", false
	}

	if boolean(rule["invert"]) {
		return false, "invert 取反不匹配", false
	}
	return true, strings.Join(reasons, " & "), false
}

// SimulateNodeRoute evaluates a target flow against a node's latest observed sing-box route configuration.
func (c *Control) SimulateNodeRoute(nodeID string, input RouteSimulateInput) M {
	validIdentity(nodeID)
	domain := strings.ToLower(strings.TrimSpace(input.Domain))
	ipRaw := strings.TrimSpace(input.IP)
	network := strings.ToLower(strings.TrimSpace(input.Network))
	if network == "" {
		network = "tcp"
	}
	if !contains([]string{"tcp", "udp"}, network) {
		fail("INVALID_REQUEST", "network 仅支持 tcp 或 udp", 422)
	}
	proto := strings.ToLower(strings.TrimSpace(input.Protocol))
	inbound := strings.TrimSpace(input.Inbound)
	authUser := strings.TrimSpace(input.AuthUser)
	if input.Port < 0 || input.Port > 65535 {
		fail("INVALID_REQUEST", "端口须在 0 到 65535 之间", 422)
	}
	if domain == "" && ipRaw == "" && input.Port == 0 && proto == "" && authUser == "" {
		fail("INVALID_REQUEST", "请至少输入域名、目标 IP、端口、应用协议或用户身份中的一项", 422)
	}
	if len(domain) > 253 || strings.ContainsAny(domain, " \t\r\n\x00/") {
		fail("INVALID_REQUEST", "目标域名格式无效", 422)
	}
	var addr netip.Addr
	hasIP := false
	if ipRaw != "" {
		parsed, err := netip.ParseAddr(stripIPv6Brackets(ipRaw))
		if err != nil {
			fail("INVALID_REQUEST", "目标 IP 格式无效", 422)
		}
		addr = parsed.Unmap()
		hasIP = true
	} else if parsed, err := netip.ParseAddr(stripIPv6Brackets(domain)); err == nil {
		addr = parsed.Unmap()
		hasIP = true
		ipRaw = addr.String()
		domain = ""
	}

	var (
		cfg             M
		hasSnapshot     bool
		auditRuleHashes map[string]bool
	)
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if d.One("SELECT 1 FROM nodes WHERE id=?", nodeID) == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		snap := d.One("SELECT config_ciphertext FROM node_config_snapshots WHERE node_id=?", nodeID)
		if snap != nil && str(snap["config_ciphertext"]) != "" {
			cfg = mapping(c.Vault.Decrypt(str(snap["config_ciphertext"])))
			hasSnapshot = len(cfg) > 0
		}
		auditRuleHashes = map[string]bool{}
		if raw := str(d.Value("SELECT value FROM meta WHERE key=?", "traffic-audit-applied:"+nodeID)); raw != "" {
			var applied storedAuditNodeApplied
			if err := Attempt(func() { decode([]byte(raw), &applied) }); err == nil && len(applied.RuleHashes) > 0 {
				for _, h := range applied.RuleHashes {
					auditRuleHashes[h] = true
				}
			} else {
				// Backward compatibility for legacy plain []string format.
				var hashes []string
				if err := Attempt(func() { decode([]byte(raw), &hashes) }); err == nil {
					for _, h := range hashes {
						auditRuleHashes[h] = true
					}
				}
			}
		}
	})

	outboundTypes := map[string]string{}
	firstOutbound := ""
	if hasSnapshot {
		for _, rawOb := range array(cfg["outbounds"]) {
			ob := mapping(rawOb)
			tag := str(ob["tag"])
			if tag != "" {
				outboundTypes[tag] = str(ob["type"])
				if firstOutbound == "" {
					firstOutbound = tag
				}
			}
		}
	}
	route := mapping(cfg["route"])
	rules := array(route["rules"])
	finalOutbound := str(route["final"])
	if finalOutbound == "" {
		finalOutbound = firstOutbound
	}
	if finalOutbound == "" {
		finalOutbound = "direct"
	}

	trace := make([]M, 0, min(len(rules), 64))
	warnings := []string{}
	if !hasSnapshot {
		warnings = append(warnings, "该节点尚未上报配置快照，仅按默认 direct 模拟。")
	}

	matched := false
	matchedIndex := -1
	matchedAction := "route"
	matchedOutbound := finalOutbound
	matchedReason := "未命中特定规则，走默认出口 final=" + finalOutbound
	var matchedRule M
	isAuditBlocked := false

	geo, releaseGeo := c.acquireGeo()
	defer releaseGeo()
	for idx, rawRule := range rules {
		rule := mapping(rawRule)
		action := strings.ToLower(strings.TrimSpace(str(rule["action"])))
		ob := str(rule["outbound"])
		if action == "" {
			if ob != "" {
				action = "route"
			} else {
				action = "route"
			}
		}
		ok, reason, skippedRS := evaluateRouteRule(rule, domain, hasIP, addr, input.Port, network, proto, inbound, authUser, geo)
		if skippedRS {
			warnings = append(warnings, fmt.Sprintf("规则 #%d 引用了外部 rule_set，离线模拟器无法展开其内容。", idx+1))
		}
		if len(trace) < 64 {
			trace = append(trace, M{
				"index":    idx + 1,
				"action":   action,
				"outbound": ob,
				"matched":  ok,
				"reason":   reason,
			})
		}
		if !ok {
			continue
		}
		// Non-terminal rules (e.g. sniff, resolve) continue evaluating subsequent routing rules.
		if action == "sniff" || action == "resolve" {
			continue
		}
		matched = true
		matchedIndex = idx + 1
		matchedAction = action
		matchedOutbound = ob
		matchedReason = reason
		matchedRule = sanitizeNodeConfig(rule)
		if action == "reject" && auditRuleHashes[digest(rule)] {
			isAuditBlocked = true
		}
		break
	}

	outType := outboundTypes[matchedOutbound]
	if matchedAction == "reject" {
		outType = "reject"
	} else if matchedAction == "hijack-dns" {
		outType = "dns"
	}

	res := M{
		"node_id":        nodeID,
		"has_snapshot":   hasSnapshot,
		"matched":        matched,
		"rule_index":     matchedIndex,
		"action":         matchedAction,
		"outbound":       matchedOutbound,
		"outbound_type":  outType,
		"audit_blocked":  isAuditBlocked,
		"reason":         matchedReason,
		"matched_rule":   matchedRule,
		"final_outbound": finalOutbound,
		"trace":          trace,
		"warnings":       warnings,
	}
	if hasIP {
		if loc := geo.LookupLocation(addr.String()); loc.CountryCode != "" {
			res["ip_geo"] = loc.Response()
		}
	}
	return res
}

// ---------- Node Live Logs ----------

var logSecretRE = regexp.MustCompile(`(?i)("?(?:password|passwd|token|secret|private_key|uuid|authorization)"?\s*[:=]\s*["']?)(?:Bearer\s+)?[^\s,"'}{]+(["']?)`)
var logBearerRE = regexp.MustCompile(`(?i)(Bearer\s+)[A-Za-z0-9._~+/=-]{8,}`)

func sanitizeLogLine(line string) string {
	s := logBearerRE.ReplaceAllString(line, "${1}••••••")
	return logSecretRE.ReplaceAllString(s, "${1}••••••${2}")
}

func (c *Control) NodeLogs(nodeID string, limit int, level, query string) M {
	validIdentity(nodeID)
	if limit <= 0 {
		limit = defaultNodeLogLines
	}
	if limit > maxNodeLogLines {
		limit = maxNodeLogLines
	}
	level = strings.ToLower(strings.TrimSpace(level))
	if level != "" && !contains([]string{"debug", "info", "warn", "warning", "error", "fatal"}, level) {
		fail("INVALID_REQUEST", "日志级别仅支持 debug、info、warn、error 或 fatal", 422)
	}
	query = strings.TrimSpace(query)
	if len(query) > 120 {
		fail("INVALID_REQUEST", "日志检索关键词不能超过 120 个字符", 422)
	}

	var conn NodeConnection
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row := d.One("SELECT connection_json FROM nodes WHERE id=?", nodeID)
		if row == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		conn = parseConnection(object([]byte(str(row["connection_json"]))))
	})

	var result M
	err := Attempt(func() {
		result = (AgentTransport{Control: c, Timeout: 12 * time.Second}).Call(conn, M{
			"action":  "logs",
			"node_id": nodeID,
			"limit":   limit,
			"level":   level,
			"q":       query,
		}, false)
	})
	if err != nil {
		pf := PublicFault(err)
		if pf.Code == "ACTION_REJECTED" || pf.Code == "NODE_UPGRADE_REQUIRED" {
			return M{
				"node_id":    nodeID,
				"supported":  false,
				"message":    "当前节点 sing-box 镜像尚不支持远程日志查看，请先升级至最新配套节点镜像。",
				"lines":      []M{},
				"total":      0,
				"fetched_at": now(),
			}
		}
		panic(err)
	}

	rawLines := array(result["lines"])
	lines := make([]M, 0, len(rawLines))
	for _, raw := range rawLines {
		item := mapping(raw)
		msg := sanitizeLogLine(str(item["message"]))
		if msg == "" {
			if s, ok := raw.(string); ok {
				msg = sanitizeLogLine(s)
				lines = append(lines, M{"timestamp": "", "level": "info", "message": msg})
				continue
			}
			continue
		}
		lvl := strings.ToLower(strings.TrimSpace(str(item["level"])))
		if lvl == "" {
			lvl = "info"
		}
		lines = append(lines, M{
			"timestamp": str(item["timestamp"]),
			"level":     lvl,
			"message":   msg,
		})
	}
	total := int(integer(result["total"]))
	if total < len(lines) {
		total = len(lines)
	}
	return M{
		"node_id":    nodeID,
		"supported":  true,
		"message":    "",
		"lines":      lines,
		"total":      total,
		"fetched_at": now(),
	}
}

// ---------- Node Host & Process Resource Metrics ----------

type HostMetricsSample struct {
	SampledAt       string  `json:"sampled_at"`
	CPUPercent      float64 `json:"cpu_percent"`
	LoadAvg1        float64 `json:"load_avg_1"`
	MemUsedBytes    int64   `json:"mem_used_bytes"`
	MemTotalBytes   int64   `json:"mem_total_bytes"`
	MemPercent      float64 `json:"mem_percent"`
	DiskUsedBytes   int64   `json:"disk_used_bytes"`
	DiskTotalBytes  int64   `json:"disk_total_bytes"`
	DiskPercent     float64 `json:"disk_percent"`
	ProcessRSSBytes int64   `json:"process_rss_bytes"`
	OpenFDs         int     `json:"open_fds"`
	FDLimit         int     `json:"fd_limit"`
	Goroutines      int     `json:"goroutines"`
	UptimeSec       int64   `json:"uptime_sec"`
}

type nodeHostMetricsState struct {
	Latest  HostMetricsSample
	History []HostMetricsSample
	Updated time.Time
}

func floatVal(v any) float64 {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return 0
		}
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case uint64:
		return float64(x)
	case json.Number:
		if f, err := x.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f
		}
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(x), 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f
		}
	}
	return 0
}

func clampPct(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return math.Round(v*10) / 10
}

func parseHostMetricsSample(raw M, fallbackTime time.Time) (HostMetricsSample, bool) {
	if len(raw) == 0 {
		return HostMetricsSample{}, false
	}
	ts := strings.TrimSpace(str(raw["sampled_at"]))
	if ts == "" || len(ts) > 40 {
		ts = fallbackTime.UTC().Format(time.RFC3339)
	} else if parsed, err := time.Parse(time.RFC3339Nano, ts); err != nil || parsed.After(fallbackTime.Add(5*time.Minute)) || parsed.Before(fallbackTime.Add(-24*time.Hour)) {
		ts = fallbackTime.UTC().Format(time.RFC3339)
	} else {
		ts = parsed.UTC().Format(time.RFC3339)
	}
	memUsed := max(int64(0), integer(raw["mem_used_bytes"]))
	memTotal := max(int64(0), integer(raw["mem_total_bytes"]))
	memPct := floatVal(raw["mem_percent"])
	if memPct == 0 && memTotal > 0 {
		memPct = float64(memUsed) * 100 / float64(memTotal)
	}
	diskUsed := max(int64(0), integer(raw["disk_used_bytes"]))
	diskTotal := max(int64(0), integer(raw["disk_total_bytes"]))
	diskPct := floatVal(raw["disk_percent"])
	if diskPct == 0 && diskTotal > 0 {
		diskPct = float64(diskUsed) * 100 / float64(diskTotal)
	}
	sample := HostMetricsSample{
		SampledAt:       ts,
		CPUPercent:      clampPct(floatVal(raw["cpu_percent"])),
		LoadAvg1:        math.Round(max(0.0, floatVal(raw["load_avg_1"]))*100) / 100,
		MemUsedBytes:    memUsed,
		MemTotalBytes:   memTotal,
		MemPercent:      clampPct(memPct),
		DiskUsedBytes:   diskUsed,
		DiskTotalBytes:  diskTotal,
		DiskPercent:     clampPct(diskPct),
		ProcessRSSBytes: max(int64(0), integer(raw["process_rss_bytes"])),
		OpenFDs:         int(max(int64(0), integer(raw["open_fds"]))),
		FDLimit:         int(max(int64(0), integer(raw["fd_limit"]))),
		Goroutines:      int(max(int64(0), integer(raw["goroutines"]))),
		UptimeSec:       max(int64(0), integer(raw["uptime_sec"])),
	}
	if sample.MemTotalBytes == 0 && sample.ProcessRSSBytes == 0 && sample.Goroutines == 0 && sample.CPUPercent == 0 && sample.UptimeSec == 0 {
		return HostMetricsSample{}, false
	}
	return sample, true
}

func (h *AgentHub) RecordHostMetrics(nodeID string, sample HostMetricsSample, receivedAt time.Time) {
	if h == nil || nodeID == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.hostMetrics == nil {
		h.hostMetrics = map[string]*nodeHostMetricsState{}
	}
	st := h.hostMetrics[nodeID]
	if st == nil {
		st = &nodeHostMetricsState{}
		h.hostMetrics[nodeID] = st
	}
	st.Latest = sample
	st.Updated = receivedAt
	st.History = append(st.History, sample)
	if len(st.History) > maxHostMetricsHistory {
		st.History = st.History[len(st.History)-maxHostMetricsHistory:]
	}
}

func (h *AgentHub) NodeHostMetricsSnapshot(nodeID string) (*HostMetricsSample, []HostMetricsSample, bool) {
	if h == nil || nodeID == "" {
		return nil, nil, false
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	st := h.hostMetrics[nodeID]
	if st == nil {
		return nil, nil, false
	}
	latest := st.Latest
	hist := append([]HostMetricsSample(nil), st.History...)
	return &latest, hist, true
}

func (h *AgentHub) AllLatestHostMetrics() map[string]HostMetricsSample {
	out := map[string]HostMetricsSample{}
	if h == nil {
		return out
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	cutoff := time.Now().Add(-5 * time.Minute)
	for nid, st := range h.hostMetrics {
		if st != nil && st.Updated.After(cutoff) {
			out[nid] = st.Latest
		}
	}
	return out
}

func (c *Control) NodeHostMetrics(nodeID string, refresh bool) M {
	validIdentity(nodeID)
	var conn NodeConnection
	var online bool
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row := d.One("SELECT n.connection_json,a.state,a.last_seen FROM nodes n LEFT JOIN agents a ON a.node_id=n.id WHERE n.id=?", nodeID)
		if row == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		conn = parseConnection(object([]byte(str(row["connection_json"]))))
		online = agentOnline(str(row["state"]), str(row["last_seen"]))
	})

	latest, history, ok := c.hub().NodeHostMetricsSnapshot(nodeID)
	supported := ok
	msg := ""
	acmeStatus := loadNodeACMEStatusCache(nodeID)
	if (!ok || refresh) && online {
		var rpcRes M
		err := Attempt(func() {
			rpcRes = (AgentTransport{Control: c, Timeout: 8 * time.Second}).Call(conn, M{
				"action":  "host_metrics",
				"node_id": nodeID,
			}, false)
		})
		if err == nil {
			if rawAcme := array(rpcRes["acme_status"]); len(rawAcme) > 0 {
				parsedAcme := make([]M, 0, len(rawAcme))
				for _, item := range rawAcme {
					if m := mapping(item); m != nil {
						parsedAcme = append(parsedAcme, m)
					}
				}
				saveNodeACMEStatusCache(nodeID, parsedAcme)
				acmeStatus = parsedAcme
			}
			if sample, valid := parseHostMetricsSample(rpcRes, time.Now().UTC()); valid {
				c.hub().RecordHostMetrics(nodeID, sample, time.Now().UTC())
				latest, history, ok = c.hub().NodeHostMetricsSnapshot(nodeID)
				supported = true
			}
		} else {
			pf := PublicFault(err)
			if pf.Code == "ACTION_REJECTED" || pf.Code == "NODE_UPGRADE_REQUIRED" {
				if !ok {
					supported = false
					msg = "当前节点 sing-box 镜像尚不支持主机资源监控，请先升级至最新配套节点镜像。"
				}
			} else if !ok {
				msg = pf.Message
			}
		}
	}
	if !ok && msg == "" {
		if !online {
			msg = "节点离线，暂无最新主机资源采样。"
		} else {
			msg = "尚未收到主机资源采样，请等待节点心跳上报或点击刷新。"
		}
	}
	if history == nil {
		history = []HostMetricsSample{}
	}
	return M{
		"node_id":     nodeID,
		"supported":   supported,
		"available":   ok,
		"message":     msg,
		"latest":      latest,
		"history":     history,
		"acme_status": acmeStatus,
	}
}

// matchOfflineBuiltinRuleSets provides best-effort offline evaluation for well-known
// SagerNet official rule_set tags so operators can verify common AI/CN/Ads/Streaming rules.
func matchOfflineBuiltinRuleSets(tags []string, domain string, addr netip.Addr, hasIP bool, geo *connectionGeo) (matchedTag string, knownAny bool) {
	domainSets := map[string][]string{
		"geosite-openai":           {"openai.com", "chatgpt.com", "oaistatic.com", "oaiusercontent.com", "sora.com"},
		"geosite-anthropic":        {"anthropic.com", "claude.ai", "claude.com"},
		"geosite-google":           {"google.com", "googleapis.com", "gstatic.com", "googleusercontent.com", "gmail.com"},
		"geosite-youtube":          {"youtube.com", "youtu.be", "googlevideo.com", "ytimg.com"},
		"geosite-netflix":          {"netflix.com", "nflxvideo.net", "nflximg.net", "nflxso.net", "fast.com"},
		"geosite-disney":           {"disneyplus.com", "disney-plus.net", "bamgrid.com"},
		"geosite-telegram":         {"telegram.org", "t.me", "tdesktop.com", "telegra.ph"},
		"geosite-cn":               {"cn", "baidu.com", "qq.com", "weixin.qq.com", "taobao.com", "tmall.com", "jd.com", "bilibili.com", "zhihu.com", "163.com", "weibo.com", "douyin.com", "alipay.com", "aliyun.com"},
		"geosite-category-ads-all": {"doubleclick.net", "googlesyndication.com", "googleadservices.com", "adservice.google.com", "adnxs.com", "cpro.baidu.com", "pos.baidu.com"},
		"geosite-private":          {"localhost", "local", "lan", "home.arpa", "internal"},
	}
	for _, rawTag := range tags {
		tag := strings.ToLower(strings.TrimSpace(rawTag))
		if tag == "geoip-private" {
			knownAny = true
			if hasIP && isPrivateOrLocalAddr(addr) {
				return rawTag, true
			}
			continue
		}
		if tag == "geoip-cn" {
			knownAny = true
			if hasIP && !isPrivateOrLocalAddr(addr) && geo != nil {
				if loc := geo.LookupLocation(addr.String()); strings.EqualFold(loc.CountryCode, "CN") {
					return rawTag, true
				}
			}
			continue
		}
		if suffixes, ok := domainSets[tag]; ok {
			knownAny = true
			if domain != "" {
				for _, suf := range suffixes {
					if domain == suf || strings.HasSuffix(domain, "."+suf) {
						return rawTag, true
					}
				}
			}
		}
	}
	return "", knownAny
}

var (
	nodeACMECacheMu sync.RWMutex
	nodeACMECache   = map[string][]M{}
)

func loadNodeACMEStatusCache(nodeID string) []M {
	nodeACMECacheMu.RLock()
	defer nodeACMECacheMu.RUnlock()
	list := nodeACMECache[nodeID]
	if list == nil {
		return []M{}
	}
	out := make([]M, len(list))
	copy(out, list)
	return out
}

func saveNodeACMEStatusCache(nodeID string, list []M) {
	nodeACMECacheMu.Lock()
	defer nodeACMECacheMu.Unlock()
	out := make([]M, len(list))
	copy(out, list)
	nodeACMECache[nodeID] = out
}

func deleteNodeACMEStatusCache(nodeID string) {
	nodeACMECacheMu.Lock()
	defer nodeACMECacheMu.Unlock()
	delete(nodeACMECache, nodeID)
}

func resolveAlert(d *DB, dedupeKey string) {
	d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=? AND state<>'resolved'", dedupeKey)
}

func evaluateNodeResourceAlertsTx(d *DB, hub *AgentHub) {
	if hub == nil {
		return
	}
	latest := hub.AllLatestHostMetrics()
	for _, n := range d.Rows("SELECT id,name,enabled FROM nodes") {
		nid := str(n["id"])
		key := "node-resource:" + nid
		if integer(n["enabled"]) == 0 {
			resolveAlert(d, key)
			continue
		}
		m, ok := latest[nid]
		if !ok {
			continue
		}
		var problems []string
		severity := "medium"
		if m.MemTotalBytes > 0 && m.MemPercent >= 92 {
			problems = append(problems, fmt.Sprintf("内存占用 %.1f%%（%s / %s）", m.MemPercent, formatHumanBytes(m.MemUsedBytes), formatHumanBytes(m.MemTotalBytes)))
			if m.MemPercent >= 96 {
				severity = "high"
			}
		}
		if m.DiskTotalBytes > 0 && m.DiskPercent >= 92 {
			problems = append(problems, fmt.Sprintf("磁盘占用 %.1f%%（%s / %s）", m.DiskPercent, formatHumanBytes(m.DiskUsedBytes), formatHumanBytes(m.DiskTotalBytes)))
			if m.DiskPercent >= 96 {
				severity = "high"
			}
		}
		if m.FDLimit > 0 && m.OpenFDs > 0 {
			fdPct := float64(m.OpenFDs) * 100 / float64(m.FDLimit)
			if fdPct >= 85 {
				problems = append(problems, fmt.Sprintf("文件描述符 %d / %d (%.1f%%)", m.OpenFDs, m.FDLimit, fdPct))
				if fdPct >= 95 {
					severity = "high"
				}
			}
		}
		if len(problems) > 0 {
			name := str(n["name"])
			if name == "" {
				name = nid
			}
			alert(d, key, fmt.Sprintf("节点 %s 资源负载偏高", name), strings.Join(problems, "；"), severity, nid)
		} else {
			resolveAlert(d, key)
		}
	}
}
