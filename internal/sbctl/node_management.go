package sbctl

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type NodeDraft struct {
	ID                      string         `json:"id"`
	Name                    string         `json:"name"`
	Region                  string         `json:"region"`
	Location                string         `json:"location"`
	GroupID                 string         `json:"group_id"`
	GroupName               string         `json:"group_name"`
	Connection              NodeConnection `json:"connection"`
	Container               string         `json:"container"`
	ConfigDir               string         `json:"config_dir"`
	PublicHost              string         `json:"public_host"`
	PublicIPv4              string         `json:"public_ipv4,omitempty"`
	PublicIPv6              string         `json:"public_ipv6,omitempty"`
	SubscriptionAddressMode string         `json:"subscription_address_mode,omitempty"`
	ServerName              string         `json:"server_name,omitempty"`
}
type NodeJobInput struct {
	Kind                  string                    `json:"kind"`
	Draft                 NodeDraft                 `json:"draft"`
	InspectionID          string                    `json:"inspection_id"`
	ExpectedVersion       int64                     `json:"expected_version"`
	DesiredContainer      string                    `json:"desired_container,omitempty"`
	DesiredImage          string                    `json:"desired_image,omitempty"`
	Change                *ProtocolChange           `json:"protocol_change,omitempty"`
	ConfigChange          *ConfigChange             `json:"config_change,omitempty"`
	OutboundChange        *OutboundChange           `json:"outbound_change,omitempty"`
	Billing               *NodeBilling              `json:"billing,omitempty"`
	PendingRoutingApplied *storedRoutingNodeApplied `json:"pending_routing_applied,omitempty"`
	PendingAuditApplied   *storedAuditNodeApplied   `json:"pending_audit_applied,omitempty"`
}

func loadNodeDraftAndVersionTx(d *DB, nodeID string) (NodeDraft, int64, bool) {
	n := d.One("SELECT n.*,COALESCE(m.version,0) AS config_version,m.binding_json FROM nodes n LEFT JOIN node_management m ON n.id=m.node_id WHERE n.id=?", nodeID)
	if n == nil {
		return NodeDraft{}, 0, false
	}
	binding := M{}
	if n["binding_json"] != nil && str(n["binding_json"]) != "" {
		binding = object([]byte(str(n["binding_json"])))
	}
	gRow := d.One("SELECT g.id,g.name FROM groups g JOIN group_nodes gn ON gn.group_id=g.id WHERE gn.node_id=? ORDER BY g.id LIMIT 1", nodeID)
	gid, gname := "", ""
	if gRow != nil {
		gid, gname = str(gRow["id"]), str(gRow["name"])
	}
	subMode := str(n["subscription_address_mode"])
	if subMode == "" || subMode == "auto" {
		subMode = "dual_stack"
	}
	draft := NodeDraft{
		ID:                      nodeID,
		Name:                    str(n["name"]),
		Region:                  str(n["region"]),
		Location:                str(n["location"]),
		GroupID:                 gid,
		GroupName:               gname,
		Connection:              parseConnection(object([]byte(str(n["connection_json"])))),
		Container:               str(binding["container"]),
		ConfigDir:               str(binding["config_dir"]),
		PublicHost:              str(n["public_host"]),
		PublicIPv4:              str(n["public_ipv4"]),
		PublicIPv6:              str(n["public_ipv6"]),
		SubscriptionAddressMode: subMode,
	}
	if draft.ConfigDir == "" {
		draft.ConfigDir = "/etc/sing-box"
	}
	return draft, integer(n["config_version"]), true
}

func containerName(s string) bool { return match(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`, s) }

func normalizeSubscriptionAddressMode(mode string) string {
	m := strings.TrimSpace(mode)
	if m == "" || m == "auto" {
		return "dual_stack"
	}
	if !contains([]string{"dual_stack", "split_v4_v6", "ipv4_only", "ipv6_only"}, m) {
		fail("INVALID_REQUEST", "订阅地址模式无效，支持 dual_stack、split_v4_v6、ipv4_only 或 ipv6_only", 422)
	}
	return m
}

func stripIPv6Brackets(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		return strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

func isIPLiteral(raw string) bool {
	s := stripIPv6Brackets(raw)
	if s == "" {
		return false
	}
	_, err := netip.ParseAddr(s)
	return err == nil
}

func normalizeDomainCandidate(raw string) string {
	return strings.ToLower(strings.TrimSpace(strings.TrimSuffix(raw, ".")))
}

func isAutoAdoptDomainCandidate(raw string) bool {
	s := normalizeDomainCandidate(raw)
	if s == "" || len(s) > 253 || !strings.Contains(s, ".") || isIPLiteral(s) {
		return false
	}
	if !match(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{1,61}[a-z0-9]$`, s) {
		return false
	}
	for _, reserved := range []string{".local", ".localdomain", ".internal", ".lan", ".invalid", ".localhost", ".home.arpa"} {
		if strings.HasSuffix(s, reserved) {
			return false
		}
	}
	return true
}

func endpointHasOwnTLSDomain(ep Endpoint) bool {
	if ep.RealityPublicKey != "" || !isAutoAdoptDomainCandidate(ep.SNI) {
		return false
	}
	if ep.TLS != nil && !*ep.TLS {
		return false
	}
	return ep.Protocol == "anytls" || ep.Protocol == "tuic" || ep.Protocol == "hysteria2" || ep.Protocol == "trojan" || (ep.TLS != nil && *ep.TLS)
}

func inferPublicDomainFromEndpoints(eps []Endpoint) string {
	counts := map[string]int{}
	order := []string{}
	for _, ep := range eps {
		if !endpointHasOwnTLSDomain(ep) {
			continue
		}
		dom := normalizeDomainCandidate(ep.SNI)
		if counts[dom] == 0 {
			order = append(order, dom)
		}
		counts[dom]++
	}
	best, bestCount := "", 0
	for _, dom := range order {
		if counts[dom] > bestCount {
			best = dom
			bestCount = counts[dom]
		}
	}
	return best
}

func normalizeAndValidateNodeAddresses(d *NodeDraft) {
	d.PublicHost = stripIPv6Brackets(d.PublicHost)
	if d.PublicHost != "" {
		if a, err := netip.ParseAddr(d.PublicHost); err == nil {
			d.PublicHost = a.Unmap().String()
		} else if !match(`^[a-zA-Z0-9.:-]{1,253}$`, d.PublicHost) {
			fail("INVALID_REQUEST", "公网主域名或地址格式无效", 422)
		}
	}
	d.PublicIPv4 = strings.TrimSpace(d.PublicIPv4)
	if d.PublicIPv4 != "" {
		if a, err := netip.ParseAddr(d.PublicIPv4); err == nil {
			a = a.Unmap()
			if !a.Is4() {
				fail("INVALID_REQUEST", "节点 IPv4 地址栏不能填写 IPv6 地址", 422)
			}
			d.PublicIPv4 = a.String()
		} else if strings.Contains(d.PublicIPv4, ":") || !match(`^[a-zA-Z0-9.-]{1,253}$`, d.PublicIPv4) {
			fail("INVALID_REQUEST", "节点 IPv4 地址或 v4 域名格式无效", 422)
		}
	}
	d.PublicIPv6 = stripIPv6Brackets(d.PublicIPv6)
	if d.PublicIPv6 != "" {
		if a, err := netip.ParseAddr(d.PublicIPv6); err == nil {
			if a.Is4() || a.Is4In6() {
				fail("INVALID_REQUEST", "节点 IPv6 地址栏不能填写 IPv4 地址", 422)
			}
			d.PublicIPv6 = a.String()
		} else if strings.Contains(d.PublicIPv6, ":") || !match(`^[a-zA-Z0-9.-]{1,253}$`, d.PublicIPv6) {
			fail("INVALID_REQUEST", "节点 IPv6 地址或 v6 域名格式无效", 422)
		}
	}
	d.SubscriptionAddressMode = normalizeSubscriptionAddressMode(d.SubscriptionAddressMode)
	switch d.SubscriptionAddressMode {
	case "ipv4_only":
		if d.PublicIPv4 == "" {
			fail("INVALID_REQUEST", "仅 IPv4 订阅模式需要填写节点 IPv4 地址或 v4 域名", 422)
		}
	case "ipv6_only":
		if d.PublicIPv6 == "" {
			fail("INVALID_REQUEST", "仅 IPv6 订阅模式需要填写节点 IPv6 地址或 v6 域名", 422)
		}
	case "split_v4_v6":
		if d.PublicIPv4 == "" && d.PublicIPv6 == "" {
			fail("INVALID_REQUEST", "双栈拆分模式至少需要填写 IPv4 或 IPv6 地址之一", 422)
		}
	}
}

func (d *NodeDraft) Validate() {
	d.Connection = parseConnection(d.Connection)
	if d.ConfigDir == "" {
		d.ConfigDir = "/etc/sing-box"
	}
	validateConfigDir(d.ConfigDir)
	if d.Container != "" && !containerName(d.Container) {
		fail("INVALID_REQUEST", "容器名格式无效", 422)
	}
	normalizeAndValidateNodeAddresses(d)
	if d.ServerName != "" && !match(`^[a-zA-Z0-9.-]{1,253}$`, d.ServerName) {
		fail("INVALID_REQUEST", "TLS 证书域名格式无效", 422)
	}
}
func validateNodeLabels(d NodeDraft) {
	validIdentity(d.ID)
	validIdentity(d.GroupID)
	for _, s := range []string{d.Name, d.Region, d.Location, d.GroupName} {
		if strings.TrimSpace(s) == "" || utf8.RuneCountInString(s) > 80 {
			fail("INVALID_REQUEST", "节点名称、地区与分组名称必填，最多 80 字", 422)
		}
		for _, r := range s {
			if r < 32 || r == 127 {
				fail("INVALID_REQUEST", "名称包含控制字符", 422)
			}
		}
	}
}
func (c *Control) NodeJob(id string) M {
	var r M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		r = d.One("SELECT id,kind,node_id,state,result_json,error_code,message,created_at,updated_at FROM node_jobs WHERE id=?", id)
	})
	if r == nil {
		fail("NOT_FOUND", "节点任务不存在", 404)
	}
	var result any
	if r["result_json"] != nil {
		result = object([]byte(str(r["result_json"])))
	}
	delete(r, "result_json")
	r["result"] = result
	return r
}
func (c *Control) RetryNodeJob(actor, key, id string) M {
	validIdentity(id)
	path := "/node-jobs/" + id + "/retry"
	reqBody := M{"job_id": id}
	var out M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, reqBody); out != nil {
			return
		}
		row := d.One("SELECT state FROM node_jobs WHERE id=?", id)
		if row == nil {
			fail("NOT_FOUND", "节点任务不存在", 404)
		}
		if str(row["state"]) != "failed" {
			fail("JOB_NOT_FAILED", "仅可重试失败状态的节点任务", 409)
		}
		d.Exec("UPDATE node_jobs SET state='queued',lease_until=0,error_code=NULL,message=NULL,updated_at=? WHERE id=?", now(), id)
		out = M{"job_id": id}
		c.remember(d, actor, key, path, reqBody, out, 202, false)
		audit(d, actor, "retry_node_job", id, "重试原节点任务")
	})
	c.hub().NotifyWork()
	return out
}
func (c *Control) SubmitNodeJob(actor, key string, input NodeJobInput) M {
	input.Draft.Validate()

	if !contains([]string{"inspect", "configure", "check", "verify_inbounds", "protocols", "protocol_change", "config", "config_change", "outbound_change", "restart"}, input.Kind) {
		fail("INVALID_REQUEST", "未知节点操作", 422)
	}
	if input.Kind == "configure" {
		validateNodeLabels(input.Draft)
	} else if input.Kind != "inspect" {
		validIdentity(input.Draft.ID)
	}
	if input.Kind == "protocol_change" {
		if input.Change == nil {
			fail("INVALID_REQUEST", "缺少协议变更", 422)
		}
		input.Change.Validate()
		if input.Change.RetireID != "" || input.Change.RevokedAtRevision != 0 || input.Change.TemplateHash != "" {
			fail("INVALID_REQUEST", "退役回执参数由主控生成", 422)
		}
	} else if input.Change != nil {
		fail("INVALID_REQUEST", "该操作不接受协议变更", 422)
	}
	if input.Kind == "config_change" {
		if input.ConfigChange == nil {
			fail("INVALID_REQUEST", "缺少配置变更", 422)
		}
		input.ConfigChange.Validate()
	} else if input.ConfigChange != nil {
		fail("INVALID_REQUEST", "该操作不接受配置变更", 422)
	}
	if input.Kind == "outbound_change" {
		if input.OutboundChange == nil {
			fail("INVALID_REQUEST", "缺少出站变更", 422)
		}
		input.OutboundChange.Validate()
	} else if input.OutboundChange != nil {
		fail("INVALID_REQUEST", "该操作不接受出站变更", 422)
	}
	var out M
	affected := []string{}
	path := "/node-jobs"
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, input); out != nil {
			return
		}
		rejectComposeChange(input)
		if integer(d.Value("SELECT count(*) FROM node_jobs WHERE state IN ('queued','running')")) >= 20 {
			fail("QUEUE_BUSY", "节点检查队列繁忙，请稍后重试", 429)
		}
		// Allow config_change / outbound_change even while a failed retirement exists so operators can
		// remove route/dns references that blocked protocol_change(disable/delete).
		if mutatingNodeJob(input.Kind) && input.Kind != "config_change" && input.Kind != "outbound_change" &&
			d.One("SELECT 1 FROM inbound_retirements r JOIN node_jobs j ON j.id=r.job_id WHERE j.node_id=? AND j.state='failed' LIMIT 1", input.Draft.ID) != nil {
			fail("RETIREMENT_PENDING", "请先从节点管理任务重试未完成的入口退役", 409)
		}
		if input.Kind == "configure" {
			checkGroupChange(d, input.Draft.ID, input.Draft.GroupID)
			i := d.One("SELECT * FROM node_jobs WHERE id=? AND kind='inspect' AND state='completed'", input.InspectionID)
			if i == nil || time.Since(stamp(str(i["updated_at"]))) > 15*time.Minute {
				fail("INSPECTION_EXPIRED", "请重新检查节点后确认", 409)
			}
			old := decodeNodeInput(c, str(i["input_json"]))
			if digest(old.Draft.Connection) != digest(input.Draft.Connection) || old.Draft.Container != input.Draft.Container || old.Draft.ConfigDir != input.Draft.ConfigDir || old.Draft.PublicHost != input.Draft.PublicHost || old.Draft.ServerName != input.Draft.ServerName {
				fail("INSPECTION_CHANGED", "连接或容器参数已变化，请重新检查", 409)
			}
			n := d.One("SELECT n.id,COALESCE(m.version,0) AS version FROM nodes n LEFT JOIN node_management m ON n.id=m.node_id WHERE n.id=?", input.Draft.ID)
			if n != nil && integer(n["version"]) != input.ExpectedVersion {
				fail("STALE_REVISION", "节点配置已变化，请重新打开编辑", 409)
			}
			if n == nil && input.ExpectedVersion != 0 {
				fail("STALE_REVISION", "节点登记状态已变化", 409)
			}
			if other := d.One("SELECT id FROM nodes WHERE management_address=? AND id<>?", input.Draft.Connection.Address, input.Draft.ID); other != nil {
				fail("NODE_EXISTS", "该主机已经登记，请编辑现有节点", 409)
			}
			if integer(d.Value("SELECT count(*) FROM outbox WHERE node_id=? AND state<>'done'", input.Draft.ID)) > 0 {
				fail("NODE_BUSY", "节点仍有授权任务，请等待处理完成", 409)
			}
			if integer(d.Value("SELECT count(*) FROM node_jobs WHERE (node_id=? OR json_extract(input_json,'$.draft.connection.address')=?) AND kind IN ('configure','protocol_change','config_change','outbound_change','restart','auto_adopt') AND state IN ('queued','running')", input.Draft.ID, input.Draft.Connection.Address)) > 0 {
				fail("NODE_BUSY", "节点配置任务正在执行", 409)
			}
		}
		if contains([]string{"protocol_change", "config_change", "outbound_change", "restart"}, input.Kind) {
			node := d.One("SELECT COALESCE(m.version,0) AS version FROM nodes n LEFT JOIN node_management m ON n.id=m.node_id WHERE n.id=?", input.Draft.ID)
			if node == nil {
				fail("NOT_FOUND", "节点不存在", 404)
			}
			// Always rebase onto the current node management version; serial
			// safety is enforced by the single-node write lock and queue gate.
			input.ExpectedVersion = integer(node["version"])
			if integer(d.Value("SELECT count(*) FROM node_jobs WHERE node_id=? AND kind IN ('configure','protocol_change','config_change','outbound_change','restart','auto_adopt') AND state IN ('queued','running')", input.Draft.ID)) > 0 || integer(d.Value("SELECT count(*) FROM outbox WHERE node_id=? AND state<>'done'", input.Draft.ID)) > 0 {
				fail("NODE_BUSY", "节点仍有配置或授权任务，请完成后操作", 409)
			}
		}
		if contains([]string{"check", "verify_inbounds", "protocols", "protocol_change", "config", "config_change", "outbound_change", "restart"}, input.Kind) {
			node := d.One("SELECT connection_json FROM nodes WHERE id=?", input.Draft.ID)
			if node == nil {
				fail("NOT_FOUND", "节点不存在", 404)
			}
			// Refresh connection details from the database instead of rejecting
			// requests when background heartbeats update agent version or metadata.
			input.Draft.Connection = parseConnection(object([]byte(str(node["connection_json"]))))
		}
		id := identifier("njob")
		d.Exec("INSERT INTO node_jobs(id,kind,node_id,state,input_json,created_at,updated_at) VALUES (?,?,?,'queued',?,?,?)", id, input.Kind, input.Draft.ID, encodeNodeInput(c, input), now(), now())
		if input.Change != nil && contains([]string{"disable", "delete"}, input.Change.Action) {
			affected = beginInboundRetirement(d, c.Vault, id, input.Draft.ID, *input.Change)
		}
		out = M{"job_id": id}
		c.remember(d, actor, key, path, input, out, 202, false)
		audit(d, actor, "node_"+input.Kind, input.Draft.ID, "提交节点管理任务")
	})
	for _, user := range affected {
		c.RefreshSubscription(user)
	}
	c.hub().NotifyWork()
	return out
}
func (c *Control) NodeConfig(id string) M {
	var row M
	billingCfg := defaultNodeBilling()
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row = d.One("SELECT n.*,m.version AS config_version,m.binding_json,m.checked_at,m.check_json FROM nodes n LEFT JOIN node_management m ON n.id=m.node_id WHERE n.id=?", id)
		if row == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		g := d.One("SELECT g.id,g.name FROM groups g JOIN group_nodes gn ON gn.group_id=g.id WHERE gn.node_id=? ORDER BY g.id LIMIT 1", id)
		if g != nil {
			row["group_id"] = g["id"]
			row["group_name"] = g["name"]
		}
		if bm, ok := loadNodeBillingMap(d)[id]; ok {
			billingCfg = bm
		}
	})
	binding := M{}
	if row["binding_json"] != nil {
		binding = object([]byte(str(row["binding_json"])))
		if rawPresets := binding["bootstrap_presets"]; rawPresets != nil {
			redacted := make([]any, 0)
			for _, item := range array(rawPresets) {
				m := mapping(item)
				delete(m, "private_key")
				delete(m, "server_password")
				redacted = append(redacted, m)
			}
			binding["bootstrap_presets"] = redacted
		}
	}
	connection := parseConnection(object([]byte(str(row["connection_json"]))))
	subMode := str(row["subscription_address_mode"])
	if subMode == "" || subMode == "auto" {
		subMode = "dual_stack"
	}
	draft := NodeDraft{ID: str(row["id"]), Name: str(row["name"]), Region: str(row["region"]), Location: str(row["location"]), GroupID: str(row["group_id"]), GroupName: str(row["group_name"]), Connection: connection, Container: str(binding["container"]), ConfigDir: str(binding["config_dir"]), PublicHost: str(row["public_host"]), PublicIPv4: str(row["public_ipv4"]), PublicIPv6: str(row["public_ipv6"]), SubscriptionAddressMode: subMode, ServerName: str(binding["server_name"])}
	if draft.ConfigDir == "" {
		draft.ConfigDir = "/etc/sing-box"
	}
	var last any
	if row["check_json"] != nil {
		last = object([]byte(str(row["check_json"])))
	}
	var catalog any
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		raw := d.Value("SELECT catalog_json FROM node_catalog WHERE node_id=?", id)
		if raw != nil {
			localUsersByTag := map[string][]string{}
			if snapRaw := d.Value("SELECT config_ciphertext FROM node_config_snapshots WHERE node_id=?", id); snapRaw != nil {
				_ = Attempt(func() {
					cfg := mapping(c.Vault.Decrypt(str(snapRaw)))
					for _, rawIn := range array(cfg["inbounds"]) {
						in := mapping(rawIn)
						tag := str(in["tag"])
						if tag == "" {
							continue
						}
						if locals := extractInboundLocalUsers(in); len(locals) > 0 {
							localUsersByTag[tag] = locals
						}
					}
				})
			}
			managedByInbound := map[string][]M{}
			for _, u := range d.Rows("SELECT DISTINCT c.inbound_id,u.id,u.display_name,u.status FROM credentials c JOIN users u ON u.id=c.user_id WHERE c.node_id=? AND c.revoked=0 ORDER BY u.display_name,u.id", id) {
				inbID := str(u["inbound_id"])
				managedByInbound[inbID] = append(managedByInbound[inbID], M{
					"id":           str(u["id"]),
					"display_name": str(u["display_name"]),
					"status":       str(u["status"]),
				})
			}
			view := object([]byte(str(raw)))
			for _, value := range array(view["items"]) {
				item := mapping(value)
				tag := str(item["tag"])
				inbID := str(item["inbound_id"])
				locals := localUsersByTag[tag]
				if locals == nil {
					locals = []string{}
				}
				item["local_users"] = locals
				managed := managedByInbound[inbID]
				if managed == nil {
					managed = []M{}
				}
				item["managed_users"] = managed
				if boolean(item["managed"]) {
					item["probe_state"] = "not_run"
					if probeVerified(d, row) {
						item["probe_state"] = "passed"
					}
				}
				if retiring := d.One("SELECT j.created_at,t.state,t.message FROM inbound_retirements r JOIN node_jobs j ON j.id=r.job_id JOIN operation_targets t ON t.operation_id=r.operation_id WHERE j.node_id=? AND r.inbound_id=? AND j.state<>'completed' ORDER BY j.created_at DESC LIMIT 1", id, item["inbound_id"]); retiring != nil {
					item["retirement"] = retiring
				}
			}
			catalog = view
		}
	})
	return M{"protocol_catalog": catalog, "draft": draft, "billing": billingCfg, "version": integer(row["config_version"]), "binding": binding, "checked_at": row["checked_at"], "last_check": last}
}

func renderSingleContainerCompose(controlURL, nodeID, code string, draft NodeDraft, options NodeBootstrapOptions, image string) string {
	iface := ""
	if options.TrafficInterface != "" {
		iface = "      SBCTL_TRAFFIC_INTERFACE: " + strconv.Quote(options.TrafficInterface) + "\n"
	}
	container := draft.Container
	if container == "" {
		container = "sing-box"
	}
	return fmt.Sprintf(`services:
  sing-box:
    image: %s
    container_name: %s
    network_mode: host
    restart: unless-stopped
    security_opt:
      - no-new-privileges:true
    cap_drop:
      - ALL
    cap_add:
      - NET_BIND_SERVICE
    mem_limit: 512m
    pids_limit: 256
    ulimits:
      nofile:
        soft: 65536
        hard: 65536
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
    environment:
      SBCTL_CONTROL_URL: %s
      SBCTL_NODE_ID: %s
      SBCTL_REGISTRATION_CODE: %s
%s    volumes:
      - type: bind
        source: %s
        target: /etc/sing-box
      - /var/lib/sing-box/sbctl:/var/lib/sing-box/sbctl
%s    command: ["-c", "/etc/sing-box/config.json", "run"]
`, pinnedDigestImage(image), strconv.Quote(container), strconv.Quote(controlURL), strconv.Quote(nodeID), strconv.Quote(code), iface, strconv.Quote(strings.ReplaceAll(draft.ConfigDir, "$", "$$")), options.AnyTLS.mounts())
}

func (c *Control) EnrollNode(actor, key string, draft NodeDraft, billing *NodeBilling, controlURL string, options NodeBootstrapOptions) M {
	if strings.TrimSpace(draft.ID) == "" {
		draft.ID = identifier("node")
	}
	if strings.TrimSpace(draft.Name) == "" {
		draft.Name = draft.ID
	}
	if strings.TrimSpace(draft.Region) == "" {
		draft.Region = "unassigned"
	}
	if strings.TrimSpace(draft.Location) == "" {
		draft.Location = "待识别"
	}
	if strings.TrimSpace(draft.GroupID) == "" {
		draft.GroupID = "grp_unassigned"
	}
	if strings.TrimSpace(draft.GroupName) == "" {
		draft.GroupName = "待分配"
	}
	if strings.TrimSpace(draft.Connection.Address) == "" {
		if draft.ConfigDir == "" {
			draft.ConfigDir = "/etc/sing-box"
		}
		validateConfigDir(draft.ConfigDir)
		if draft.Container != "" && !containerName(draft.Container) {
			fail("INVALID_REQUEST", "容器名格式无效", 422)
		}
		normalizeAndValidateNodeAddresses(&draft)
		if draft.ServerName != "" && !match(`^[a-zA-Z0-9.-]{1,253}$`, draft.ServerName) {
			fail("INVALID_REQUEST", "TLS 证书域名格式无效", 422)
		}
	} else {
		draft.Validate()
	}
	validateNodeLabels(draft)
	resolved := prepareBootstrapOptions(draft, options)
	tls := resolved.AnyTLS
	if billing != nil {
		billing.NormalizeAndValidate()
	}
	code := token(32)
	nowUnix := timestamp()
	path := "/nodes/enroll"
	baseURL := strings.TrimRight(controlURL, "/")
	if baseURL == "" {
		baseURL = c.Settings.AgentControlURL
	}
	if baseURL == "" && len(c.Settings.AllowedOrigins) > 0 {
		baseURL = strings.TrimRight(c.Settings.AllowedOrigins[0], "/")
	}
	validateAgentControlURL(baseURL)
	reqBody := M{"draft": draft, "billing": billing, "control_url": baseURL}
	if options.TrafficInterface != "" {
		reqBody["traffic_interface"] = options.TrafficInterface
	}
	if options.AnyTLS != nil {
		reqBody["anytls"] = options.AnyTLS
	}
	if len(options.Presets) > 0 {
		reqBody["presets"] = options.Presets
	}
	var out M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, reqBody); out != nil {
			if out["install_command"] == nil {
				out["install_command"] = nodeInstallCommand(baseURL, str(out["registration_code"]), draft, resolved, bootstrapImage)
			}
			return
		}
		if draft.Connection.Address != "" {
			if other := d.One("SELECT id FROM nodes WHERE management_address=? AND id<>?", draft.Connection.Address, draft.ID); other != nil {
				fail("NODE_EXISTS", "该管理地址已绑定其他节点", 409)
			}
		}
		existing := d.One("SELECT id FROM nodes WHERE id=?", draft.ID)
		if existing != nil {
			fail("NODE_EXISTS", "该节点 ID 已登记，请在节点详情生成新注册码", 409)
		}
		zeros := strings.Repeat("0", 64)
		d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,public_ipv4,public_ipv6,subscription_address_mode,connection_json,endpoints_json,template_hash,image_digest,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			draft.ID, draft.Name, draft.Region, draft.Location, draft.Connection.Address, draft.PublicHost, draft.PublicIPv4, draft.PublicIPv6, draft.SubscriptionAddressMode, string(canonical(draft.Connection)), "[]", zeros, "sha256:"+zeros, now())
		d.Exec("INSERT OR IGNORE INTO groups VALUES (?,?)", draft.GroupID, draft.GroupName)
		d.Exec("INSERT INTO group_nodes VALUES (?,?)", draft.GroupID, draft.ID)
		image := pinnedNodeImageWithPrefixes(c.Settings.AgentImage, c.Settings.AllowedAgentImagePrefixes)
		storedPresets := encryptBindingPresets(c.Vault, resolved.Presets)
		binding := M{"bootstrap_image": image, "bootstrap_interface": resolved.TrafficInterface, "bootstrap_draft": draft, "bootstrap_control_url": baseURL, "bootstrap_anytls": tls, "bootstrap_presets": storedPresets, "config_dir": draft.ConfigDir}
		d.Exec("INSERT INTO node_management(node_id,version,binding_json) VALUES (?,0,?)", draft.ID, string(canonical(binding)))
		if billing != nil {
			saveNodeBilling(d, draft.ID, billing)
		}
		d.Exec("DELETE FROM agent_registrations WHERE node_id=? OR expires_at<?", draft.ID, nowUnix)
		d.Exec("INSERT INTO agent_registrations(id,node_id,code_hash,expires_at,created_at) VALUES (?,?,?,?,?)",
			identifier("areg"), draft.ID, hashToken(code), nowUnix+agentRegistrationLifetime.Seconds(), now())
		out = M{
			"node_id":           draft.ID,
			"registration_code": code,
			"expires_at":        time.Now().UTC().Add(agentRegistrationLifetime).Format(time.RFC3339Nano),
			"compose_yaml":      renderSingleContainerCompose(baseURL, draft.ID, code, draft, resolved, image),
			"install_command":   nodeInstallCommand(baseURL, code, draft, resolved, image),
		}
		c.remember(d, actor, key, path, reqBody, out, 201, true)
		audit(d, actor, "enroll_node", draft.ID, "登记单容器节点并签发注册码")
	})
	c.invalidateAgentAllowlist()
	NewWorker(c, nil).ExportInventory()
	return out
}

func (c *Control) UpdateNodeLabels(actor, key, id string, version int64, draft NodeDraft, billing ...*NodeBilling) M {
	draft.ID = id
	validateNodeLabels(draft)
	normalizeAndValidateNodeAddresses(&draft)
	var updatedConn *NodeConnection
	if strings.TrimSpace(draft.Connection.Address) != "" {
		parsed := parseConnection(draft.Connection)
		updatedConn = &parsed
		draft.Connection = parsed
	}
	var bill *NodeBilling
	if len(billing) > 0 && billing[0] != nil {
		bCopy := *billing[0]
		bCopy.NormalizeAndValidate()
		bill = &bCopy
	}
	path := "/nodes/" + id + "/metadata"
	body := M{"draft": draft, "version": version}
	if bill != nil {
		body["billing"] = bill
	}
	var out M
	addressChanged := false
	subAddressChanged := false
	var affected []string
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, body); out != nil {
			return
		}
		n := d.One("SELECT n.id,n.management_address,n.public_host,n.public_ipv4,n.public_ipv6,n.subscription_address_mode,n.endpoints_json,n.connection_json,COALESCE(m.version,0) AS version FROM nodes n LEFT JOIN node_management m ON n.id=m.node_id WHERE n.id=?", id)
		if n == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		if integer(n["version"]) != version {
			fail("STALE_REVISION", "节点信息已变化，请重新打开编辑", 409)
		}
		if hasMutatingNodeJob(d, id) {
			fail("NODE_BUSY", "节点接管任务进行中，请稍后编辑", 409)
		}
		preserveGroups := checkGroupChange(d, id, draft.GroupID)
		oldPublicHost := str(n["public_host"])
		oldIPv4 := str(n["public_ipv4"])
		oldIPv6 := str(n["public_ipv6"])
		oldMode := str(n["subscription_address_mode"])
		if oldMode == "" {
			oldMode = "dual_stack"
		}
		endpointsJSON := str(n["endpoints_json"])
		oldMgmt := str(n["management_address"])
		if draft.PublicHost != oldPublicHost && draft.PublicHost != "" {
			eps := decodeEndpoints(endpointsJSON)
			epChanged := false
			for i := range eps {
				if eps[i].Server == "" || eps[i].Server == oldPublicHost || (oldPublicHost == "" && oldMgmt != "" && eps[i].Server == oldMgmt) {
					if eps[i].SNI == "" && oldPublicHost != "" {
						if _, err := netip.ParseAddr(oldPublicHost); err != nil {
							eps[i].SNI = oldPublicHost
						}
					}
					eps[i].Server = draft.PublicHost
					epChanged = true
				}
			}
			if epChanged {
				endpointsJSON = string(canonical(eps))
			}
		}
		if draft.PublicHost != oldPublicHost || draft.PublicIPv4 != oldIPv4 || draft.PublicIPv6 != oldIPv6 || draft.SubscriptionAddressMode != oldMode {
			subAddressChanged = true
		}
		if updatedConn != nil && updatedConn.Address != str(n["management_address"]) {
			if other := d.One("SELECT id FROM nodes WHERE management_address=? AND id<>?", updatedConn.Address, id); other != nil {
				fail("NODE_EXISTS", "该管理地址已绑定其他节点", 409)
			}
			var existingConn NodeConnection
			_ = Attempt(func() { decode([]byte(str(n["connection_json"])), &existingConn) })
			if existingConn.Version != "" && updatedConn.Version == "1.14.4-sbctl.6" {
				updatedConn.Version = existingConn.Version
			}
			d.Exec("UPDATE nodes SET name=?,region=?,location=?,management_address=?,public_host=?,public_ipv4=?,public_ipv6=?,subscription_address_mode=?,endpoints_json=?,connection_json=? WHERE id=?",
				draft.Name, draft.Region, draft.Location, updatedConn.Address, draft.PublicHost, draft.PublicIPv4, draft.PublicIPv6, draft.SubscriptionAddressMode, endpointsJSON, string(canonical(updatedConn)), id)
			addressChanged = true
		} else {
			d.Exec("UPDATE nodes SET name=?,region=?,location=?,public_host=?,public_ipv4=?,public_ipv6=?,subscription_address_mode=?,endpoints_json=? WHERE id=?",
				draft.Name, draft.Region, draft.Location, draft.PublicHost, draft.PublicIPv4, draft.PublicIPv6, draft.SubscriptionAddressMode, endpointsJSON, id)
		}
		if subAddressChanged {
			for _, row := range d.Rows("SELECT DISTINCT c.user_id FROM credentials c JOIN users u ON u.id=c.user_id WHERE c.node_id=? AND c.revoked=0 AND u.status<>'disabled' ORDER BY c.user_id", id) {
				affected = append(affected, str(row["user_id"]))
			}
		}
		if !preserveGroups {
			d.Exec("INSERT OR IGNORE INTO groups VALUES (?,?)", draft.GroupID, draft.GroupName)
			d.Exec("DELETE FROM group_nodes WHERE node_id=?", id)
			d.Exec("INSERT INTO group_nodes VALUES (?,?)", draft.GroupID, id)
		}
		if bill != nil {
			saveNodeBilling(d, id, bill)
		}
		d.Exec("INSERT INTO node_management(node_id,version,binding_json) VALUES (?,?, '{}') ON CONFLICT(node_id) DO UPDATE SET version=excluded.version,binding_json=CASE WHEN json_valid(binding_json) THEN json_remove(binding_json,'$.public_host_auto_inferred') ELSE binding_json END", id, version+1)
		out = M{"saved": true, "version": version + 1}
		c.remember(d, actor, key, path, body, out, 200, false)
		summary := "修改节点资料与计费规则"
		if addressChanged {
			summary = "修改节点资料、管理 IP 与计费规则"
		} else if subAddressChanged {
			summary = "修改节点资料、连接地址与订阅模式"
		}
		audit(d, actor, "edit_node", id, summary)
	})
	c.hub().invalidateAgentAuth(id)
	if addressChanged {
		c.invalidateAgentAllowlist()
		NewWorker(c, nil).ExportInventory()
	}
	if subAddressChanged {
		c.refreshAffectedUsers(affected)
		c.hub().QueueNodeHealthCheck(id)
	}
	return out
}
func (w *Worker) ClaimNodeJob() M {
	var job M
	ts := timestamp()
	const claimJobSQL = "SELECT j.* FROM node_jobs j WHERE j.state IN ('queued','running') AND j.lease_until<? AND NOT EXISTS(SELECT 1 FROM node_jobs other WHERE other.id<>j.id AND other.node_id=j.node_id AND j.node_id<>'' AND other.state='running' AND other.lease_until>=?) AND (j.kind NOT IN ('configure','protocol_change','config_change','outbound_change','restart','verify_inbounds','auto_adopt') OR NOT EXISTS(SELECT 1 FROM outbox o WHERE o.node_id=j.node_id AND o.state<>'done' AND o.lease_until>=?)) ORDER BY j.created_at,j.id LIMIT 1"
	hasCandidate := false
	transaction(w.Control.Settings.ControlDB, false, func(d *DB) {
		hasCandidate = d.One(claimJobSQL, ts, ts, ts) != nil
	})
	if !hasCandidate {
		return nil
	}
	transaction(w.Control.Settings.ControlDB, true, func(d *DB) {
		cand := d.One(claimJobSQL, ts, ts, ts)
		if cand == nil {
			return
		}
		jid := str(cand["id"])
		// Guard against same-process lease re-entry when a long job outlives its initial 360s lease.
		w.inFlightMu.Lock()
		if w.inFlightNodeJobs == nil {
			w.inFlightNodeJobs = map[string]bool{}
		}
		if w.inFlightNodeJobs[jid] {
			w.inFlightMu.Unlock()
			return
		}
		w.inFlightNodeJobs[jid] = true
		w.inFlightMu.Unlock()
		d.Exec("UPDATE node_jobs SET state='running',lease_owner=?,lease_until=?,updated_at=? WHERE id=?", w.Owner, ts+360, now(), jid)
		job = cand
	})
	return job
}

// NodeStep claims and runs a single node job.
func (w *Worker) NodeStep() bool {
	job := w.ClaimNodeJob()
	if job == nil {
		return false
	}
	w.RunNodeJob(job)
	return true
}
func (w *Worker) RunNodeJob(job M) {
	defer func() {
		w.inFlightMu.Lock()
		delete(w.inFlightNodeJobs, str(job["id"]))
		w.inFlightMu.Unlock()
	}()
	c := w.Control
	var input NodeJobInput
	var result M
	err := Attempt(func() {
		input = decodeNodeInput(c, str(job["input_json"]))
		draft := input.Draft
		if mutatingNodeJob(input.Kind) {
			unlock := w.nodeLock(draft.ID)
			defer unlock()
		}
		switch input.Kind {
		case "protocols", "protocol_change", "config_change", "outbound_change", "restart":
			result = w.executeNodeAction(job, input)
		case "config":
			conn := draft.Connection
			transaction(c.Settings.ControlDB, false, func(d *DB) {
				if rawConn := str(d.Value("SELECT connection_json FROM nodes WHERE id=?", draft.ID)); rawConn != "" {
					conn = parseConnection(object([]byte(rawConn)))
				}
			})
			result = callNewerAction(w.Transport, conn, M{"action": "config"})
			if str(result["node_id"]) != draft.ID || !hashRE.MatchString(str(result["hash"])) {
				fail("NODE_RESPONSE", "配置读取回执无效", 409)
			}
		case "verify_inbounds":
			unlock := w.nodeLock(draft.ID)
			defer unlock()
			conn := draft.Connection
			transaction(c.Settings.ControlDB, false, func(d *DB) {
				if rawConn := str(d.Value("SELECT connection_json FROM nodes WHERE id=?", draft.ID)); rawConn != "" {
					conn = parseConnection(object([]byte(rawConn)))
				}
			})
			result = callNewerAction(w.Transport, conn, M{"action": "verify_inbounds"})
			if str(result["node_id"]) != draft.ID {
				fail("NODE_IDENTITY", "节点拨测回执身份不匹配", 409)
			}
			transaction(c.Settings.ControlDB, true, func(d *DB) {
				if d.Value("SELECT lease_owner FROM node_jobs WHERE id=?", job["id"]) != w.Owner {
					fail("LEASE_LOST", "任务已交给另一执行器恢复", 409)
				}
				if str(result["protocol_status"]) == "not_applicable" {
					saveProbeVerification(d, draft.ID, result)
					return
				}
				if !saveProbeVerification(d, draft.ID, result) {
					reason := str(mapping(result["probe_verification"])["message"])
					if reason == "" {
						reason = str(result["message"])
					}
					if reason == "" {
						reason = "节点侧入口连通性检测未通过或未执行"
					}
					fail("PROBE_FAILED", reason, 409)
				}
			})
		case "inspect":
			result = w.Transport.Call(draft.Connection, M{"action": "inspect", "container": draft.Container, "config_dir": draft.ConfigDir, "public_host": draft.PublicHost, "server_name": draft.ServerName}, false)
			stats := w.Transport.Call(draft.Connection, M{"action": "inspect"}, true)
			if !boolean(stats["ready"]) {
				fail("STATS_SETUP", "节点 Agent 统计接口未就绪，请核对配套镜像和配置", 409)
			}
		case "check":
			var node M
			transaction(c.Settings.ControlDB, false, func(d *DB) {
				node = d.One("SELECT endpoints_json,template_hash FROM nodes WHERE id=?", draft.ID)
			})
			connectError := Attempt(func() {
				result = w.Transport.Call(draft.Connection, M{"action": "diagnose"}, false)
				if result["node_id"] != draft.ID {
					fail("NODE_IDENTITY", "节点检查回执身份不匹配", 409)
				}
			})
			if connectError != nil {
				result = M{"node_id": draft.ID, "ready": false, "checked_at": now(), "checks": []M{
					{"name": "管理通道", "status": "failed", "ok": false, "message": PublicFault(connectError).Message},
					{"name": "运行绑定", "status": "not_run", "message": "等待管理通道恢复"},
				}}
			}
			statsError := Attempt(func() {
				snapshot := w.Transport.Call(draft.Connection, nil, true)
				if snapshot["node_id"] != draft.ID || snapshot["sampled_at"] == nil || time.Since(stamp(str(snapshot["sampled_at"]))) > 30*time.Second {
					fail("STATS_STALE", "统计快照未更新，请检查采集服务", 409)
				}
			})
			checks := array(result["checks"])
			if statsError != nil {
				result["ready"] = false
				checks = append(checks, M{"name": "统计通道", "status": "failed", "ok": false, "message": PublicFault(statsError).Message})
			} else {
				checks = append(checks, M{"name": "统计通道", "status": "passed", "ok": true, "message": "节点 Agent 已返回 30 秒内的采样"})
			}
			protocolStatus := "not_run"
			if len(decodeEndpoints(node["endpoints_json"])) == 0 {
				protocolStatus = "not_applicable"
			}
			checks = append(checks,
				M{"name": "节点协议拨测", "status": protocolStatus, "message": "节点检查仅读取管理和运行状态"},
				M{"name": "订阅下载", "status": "not_run", "message": "需针对具体用户订阅验证"},
				M{"name": "客户端互通", "status": "not_run", "message": "需在目标客户端和网络验证"},
			)
			result["template_hash"] = node["template_hash"]
			result["checks"] = checks
		case "auto_adopt":
			var observation M
			var lastInspectErr error
			for attempt := 0; attempt < 3; attempt++ {
				lastInspectErr = Attempt(func() {
					observation = w.Transport.Call(draft.Connection, M{"action": "inspect", "container": draft.Container, "config_dir": draft.ConfigDir, "public_host": draft.PublicHost, "server_name": draft.ServerName}, false)
				})
				if lastInspectErr == nil {
					break
				}
				if PublicFault(lastInspectErr).Code != "NODE_UNREACHABLE" || attempt == 2 {
					panic(lastInspectErr)
				}
				time.Sleep(2 * time.Second)
			}
			if !boolean(observation["can_adopt"]) {
				transaction(c.Settings.ControlDB, true, func(d *DB) {
					d.Exec("INSERT INTO node_management(node_id,version,binding_json,checked_at,check_json) VALUES (?,0,'{}',?,?) ON CONFLICT(node_id) DO UPDATE SET checked_at=excluded.checked_at,check_json=excluded.check_json", draft.ID, now(), string(canonical(observation)))
				})
				fail("NODE_NOT_READY", "自动接入检查未通过，请在节点详情查看配置检查结果", 409)
			}
			result = w.Transport.Call(draft.Connection, M{"action": "configure", "node_id": draft.ID, "inspection": observation, "request_id": str(job["id"])}, false)
			if str(result["node_id"]) != draft.ID {
				fail("NODE_IDENTITY", "节点响应身份不匹配")
			}
			eps, skippedEps := sanitizeAdoptedEndpoints(result["endpoints"])
			result["endpoints"] = eps
			if !hashRE.MatchString(str(result["template_hash"])) || !hashRE.MatchString(str(result["engine_build_id"])) || !boolean(result["ready"]) {
				fail("NODE_RESPONSE", "节点接管回执无效")
			}
			result["management_job_id"] = job["id"]
			if version := strings.TrimPrefix(str(result["version"]), "sing-box version "); version != "" {
				draft.Connection.Version = version
			}
			transaction(c.Settings.ControlDB, true, func(d *DB) {
				if d.Value("SELECT lease_owner FROM node_jobs WHERE id=?", job["id"]) != w.Owner {
					fail("LEASE_LOST", "节点任务由另一个执行器恢复", 409)
				}
				n := d.One("SELECT n.id,n.name,n.region,n.location,n.management_address,n.public_host,n.public_ipv4,n.public_ipv6,n.subscription_address_mode,COALESCE(m.binding_json,'{}') AS binding_json FROM nodes n LEFT JOIN node_management m ON m.node_id=n.id WHERE n.id=?", draft.ID)
				if n == nil {
					fail("NOT_FOUND", "节点不存在", 404)
				}
				prevBinding := object([]byte(str(n["binding_json"])))
				autoInferred := boolean(prevBinding["public_host_auto_inferred"])
				publicHost := str(n["public_host"])
				publicIPv4 := str(n["public_ipv4"])
				publicIPv6 := str(n["public_ipv6"])
				archivePublicIP := func(raw string) {
					if a, err := netip.ParseAddr(stripIPv6Brackets(raw)); err == nil {
						a = a.Unmap()
						if !a.IsLoopback() && !a.IsPrivate() && !a.IsLinkLocalUnicast() && !a.IsUnspecified() {
							if a.Is4() && publicIPv4 == "" {
								publicIPv4 = a.String()
							} else if a.Is6() && publicIPv6 == "" {
								publicIPv6 = a.String()
							}
						}
					}
				}
				inferredDomain := inferPublicDomainFromEndpoints(eps)
				upgradedFromIP := ""
				if publicHost == "" {
					if inferredDomain != "" {
						publicHost = inferredDomain
					} else {
						for _, ep := range eps {
							if ep.Server != "" {
								publicHost = ep.Server
								break
							}
							if ep.SNI != "" && ep.RealityPublicKey == "" {
								publicHost = ep.SNI
								break
							}
						}
					}
					if publicHost != "" {
						for i := range eps {
							if eps[i].Server == "" {
								if endpointHasOwnTLSDomain(eps[i]) {
									eps[i].Server = normalizeDomainCandidate(eps[i].SNI)
								} else {
									eps[i].Server = publicHost
								}
							}
						}
					}
					autoInferred = false
				} else if autoInferred && isIPLiteral(publicHost) && inferredDomain != "" {
					oldHost := publicHost
					archivePublicIP(oldHost)
					publicHost = inferredDomain
					upgradedFromIP = oldHost
					autoInferred = false
					for i := range eps {
						if eps[i].Server == "" || eps[i].Server == oldHost {
							if endpointHasOwnTLSDomain(eps[i]) {
								eps[i].Server = normalizeDomainCandidate(eps[i].SNI)
							} else {
								eps[i].Server = publicHost
							}
						}
					}
				}
				if autoInferred {
					archivePublicIP(publicHost)
					result["public_host_auto_inferred"] = true
				} else {
					delete(result, "public_host_auto_inferred")
				}
				result["endpoints"] = eps
				d.Exec("UPDATE nodes SET public_host=?,public_ipv4=?,public_ipv6=?,connection_json=?,endpoints_json=?,template_hash=?,image_digest=? WHERE id=?",
					publicHost, publicIPv4, publicIPv6, string(canonical(draft.Connection)), string(canonical(eps)), result["template_hash"], "sha256:"+str(result["engine_build_id"]), draft.ID)
				d.Exec("INSERT INTO node_management(node_id,version,binding_json,checked_at,check_json) VALUES (?,1,?,?,?) ON CONFLICT(node_id) DO UPDATE SET version=version+1,binding_json=excluded.binding_json,checked_at=excluded.checked_at,check_json=excluded.check_json",
					draft.ID, string(canonical(result)), now(), string(canonical(result)))
				saveProbeVerification(d, draft.ID, result)
				summary := fmt.Sprintf("集群快速接入自动纳管完成（发现 %d 个受管入口）", len(eps))
				if skippedEps > 0 {
					summary = fmt.Sprintf("集群快速接入自动纳管完成（发现 %d 个受管入口，已忽略 %d 个非受管/无效入口）", len(eps), skippedEps)
				}
				if upgradedFromIP != "" {
					summary += fmt.Sprintf("，已将接入来源 IP %s 自动升级为 TLS 域名 %s", upgradedFromIP, publicHost)
				}
				audit(d, "worker", "auto_adopt_node", draft.ID, summary)
			})
			c.hub().invalidateAgentAuth(draft.ID)
			w.ExportInventory()
			w.refreshNodeCatalog(draft.ID, draft.Connection)
		case "configure":
			var observation M
			recovered := false
			transaction(c.Settings.ControlDB, false, func(d *DB) {
				n := d.One("SELECT version,binding_json FROM node_management WHERE node_id=?", draft.ID)
				if n != nil && object([]byte(str(n["binding_json"])))["management_job_id"] == job["id"] {
					result = object([]byte(str(n["binding_json"])))
					recovered = true
					return
				}
				if n != nil && integer(n["version"]) > input.ExpectedVersion {
					fail("STALE_REVISION", "节点配置已由其他操作更新，请重新检查", 409)
				}
				if integer(d.Value("SELECT count(*) FROM outbox WHERE node_id=? AND state<>'done'", draft.ID)) > 0 {
					fail("AUTHORIZATION_PENDING", "节点正在处理授权任务，维护任务排队等待", 409)
				}
				r := d.One("SELECT result_json FROM node_jobs WHERE id=?", input.InspectionID)
				observation = object([]byte(str(r["result_json"])))
			})
			if recovered {
				w.ExportInventory()
				break
			}
			rejectComposeChange(input) // Also check queued jobs persisted by previous releases.
			if !boolean(observation["can_adopt"]) {
				fail("NODE_NOT_READY", "检查结果尚不满足接管条件", 409)
			}
			result = w.Transport.Call(draft.Connection, M{"action": "configure", "node_id": draft.ID, "inspection": observation, "request_id": str(job["id"])}, false)
			if str(result["node_id"]) != draft.ID {
				fail("NODE_IDENTITY", "节点响应身份不匹配")
			}
			eps, _ := sanitizeAdoptedEndpoints(result["endpoints"])
			result["endpoints"] = eps
			if !hashRE.MatchString(str(result["template_hash"])) || !hashRE.MatchString(str(result["engine_build_id"])) || !boolean(result["ready"]) {
				fail("NODE_RESPONSE", "节点接管回执无效")
			}
			result["management_job_id"] = job["id"]
			if version := strings.TrimPrefix(str(result["version"]), "sing-box version "); version != "" {
				draft.Connection.Version = version
			}
			transaction(c.Settings.ControlDB, true, func(d *DB) {
				if d.Value("SELECT lease_owner FROM node_jobs WHERE id=?", job["id"]) != w.Owner {
					fail("LEASE_LOST", "节点任务由另一个执行器恢复", 409)
				}
				n := d.One("SELECT id FROM nodes WHERE id=?", draft.ID)
				normalizeAndValidateNodeAddresses(&draft)
				publicHost := str(draft.PublicHost)
				if publicHost == "" && len(eps) > 0 {
					publicHost = eps[0].Server
				}
				preserveGroups := false
				if n != nil {
					preserveGroups = checkGroupChange(d, draft.ID, draft.GroupID)
				}
				if n == nil {
					d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,public_ipv4,public_ipv6,subscription_address_mode,connection_json,endpoints_json,template_hash,image_digest,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)", draft.ID, draft.Name, draft.Region, draft.Location, draft.Connection.Address, publicHost, draft.PublicIPv4, draft.PublicIPv6, draft.SubscriptionAddressMode, string(canonical(draft.Connection)), string(canonical(eps)), result["template_hash"], "sha256:"+str(result["engine_build_id"]), now())
				} else {
					d.Exec("UPDATE nodes SET name=?,region=?,location=?,management_address=?,public_host=?,public_ipv4=?,public_ipv6=?,subscription_address_mode=?,connection_json=?,endpoints_json=?,template_hash=?,image_digest=? WHERE id=?", draft.Name, draft.Region, draft.Location, draft.Connection.Address, publicHost, draft.PublicIPv4, draft.PublicIPv6, draft.SubscriptionAddressMode, string(canonical(draft.Connection)), string(canonical(eps)), result["template_hash"], "sha256:"+str(result["engine_build_id"]), draft.ID)
				}
				if !preserveGroups {
					d.Exec("INSERT OR IGNORE INTO groups VALUES (?,?)", draft.GroupID, draft.GroupName)
					d.Exec("DELETE FROM group_nodes WHERE node_id=?", draft.ID)
					d.Exec("INSERT INTO group_nodes VALUES (?,?)", draft.GroupID, draft.ID)
				}
				d.Exec("INSERT INTO node_management(node_id,version,binding_json,checked_at,check_json) VALUES (?,?,?,?,?) ON CONFLICT(node_id) DO UPDATE SET version=excluded.version,binding_json=excluded.binding_json,checked_at=excluded.checked_at,check_json=excluded.check_json", draft.ID, input.ExpectedVersion+1, string(canonical(result)), now(), string(canonical(result)))
				if input.Billing != nil {
					saveNodeBilling(d, draft.ID, input.Billing)
				}
				saveProbeVerification(d, draft.ID, result)
				audit(d, "worker", "configure_node", draft.ID, "节点绑定已确认并保存")
			})
			c.hub().invalidateAgentAuth(draft.ID)
			w.ExportInventory()
			w.refreshNodeCatalog(draft.ID, draft.Connection)
		}
		if result["error"] != nil {
			e := mapping(result["error"])
			fail(str(e["code"]), str(e["message"]), 409)
		}
		if input.Kind == "check" {
			transaction(c.Settings.ControlDB, true, func(d *DB) {
				d.Exec("INSERT INTO node_management(node_id,version,binding_json,checked_at,check_json) VALUES (?,0,'{}',?,?) ON CONFLICT(node_id) DO UPDATE SET checked_at=excluded.checked_at,check_json=excluded.check_json", draft.ID, now(), string(canonical(result)))
			})
		}
	})
	state, message, code := "completed", "操作已完成", ""
	if input.Kind == "verify_inbounds" {
		message = "当前配置的节点侧入口检查通过"
		if result["protocol_status"] == "not_applicable" {
			message = "没有订阅入口，入口检查不适用"
		}
	}
	nextAttempt := float64(0)
	var output any
	if err != nil {
		state = "failed"
		f := PublicFault(err)
		code, message = f.Code, f.Message
		if code == "AUTHORIZATION_PENDING" || code == "LOCK_BUSY" || code == "CONFIG_SYNC_PENDING" {
			state, code, nextAttempt = "queued", "", timestamp()+2
		} else if input.Change != nil && contains([]string{"disable", "delete"}, input.Change.Action) && code == "NODE_UNREACHABLE" {
			state, code, nextAttempt = "queued", "", timestamp()+10
		}
	} else {
		output = string(canonical(result))
	}
	if dbErr := Attempt(func() {
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			d.Exec("UPDATE node_jobs SET state=?,result_json=?,error_code=?,message=?,updated_at=?,lease_owner=NULL,lease_until=? WHERE id=? AND lease_owner=?", state, output, code, message, now(), nextAttempt, job["id"], w.Owner)
		})
	}); dbErr != nil {
		logInternalError("node_job_finish", dbErr, "job_id", str(job["id"]))
	}
}

// extractInboundLocalUsers returns safe display names for non-panel static user entries
// present in a node's sing-box inbound configuration without ever exposing credentials.
func extractInboundLocalUsers(in M) []string {
	names := []string{}
	unnamed := 0
	for _, rawUser := range array(in["users"]) {
		u := mapping(rawUser)
		name := strings.TrimSpace(str(u["name"]))
		if name == "" {
			name = strings.TrimSpace(str(u["username"]))
		}
		if strings.HasPrefix(name, "usr_") || name == "sys_probe" {
			continue
		}
		if name == "" {
			unnamed++
			name = fmt.Sprintf("未命名 #%d", unnamed)
		}
		names = append(names, name)
	}
	if len(array(in["users"])) == 0 && strings.TrimSpace(str(in["password"])) != "" {
		names = append(names, "单密码入口")
	}
	return names
}

func (c *Control) Onboarding() M {
	return M{
		"keys": M{"publish": "", "stats": ""},
		"instructions": []string{
			"在控制台填写节点信息并生成一次性注册码与单容器 compose.yaml 配置",
			"在受管 VPS 准备 /etc/sing-box/config.json，设置 SING_BOX_IMAGE 为带内嵌 sbctl Agent 的镜像后启动单容器（无需安装 sbctl-node 二进制、SSH 账号或启动守卫）",
			"将节点出口 IP 加入主控 agent_allowed_cidrs 白名单，容器启动后经 HTTPS 向主控完成 Token 注册、进程内热重载接管与实时流量上报",
		},
		"release":     Version,
		"control_url": c.Settings.AgentControlURL,
	}
}

func checkGroupChange(d *DB, node, group string) bool {
	rows := d.Rows("SELECT group_id FROM group_nodes WHERE node_id=? ORDER BY group_id", node)
	current := make([]string, 0, len(rows))
	for _, row := range rows {
		current = append(current, str(row["group_id"]))
	}
	if len(current) > 1 {
		if contains(current, group) {
			return true
		}
		fail("GROUP_IN_USE", "该节点已归属多个分组，请通过「分组编排」调整组成员关系", 409)
	}
	if len(current) == 1 && current[0] == group {
		return true
	}
	if integer(d.Value("SELECT count(*) FROM credentials WHERE node_id=? AND revoked=0", node)) > 0 || integer(d.Value("SELECT count(*) FROM grants g JOIN users u ON u.id=g.user_id WHERE g.group_id=? AND u.status<>'disabled'", group)) > 0 {
		fail("GROUP_IN_USE", "节点或目标分组仍有启用的用户；请先处理授权，再调整分组", 409)
	}
	return false
}
