package sbctl

import (
	"net/netip"
	"sort"
	"time"
)

func DiscoveryExport(path string) {
	raw := object(runCommand([]string{"/usr/bin/tailscale", "status", "--json"}, nil, 10*time.Second))
	hosts := []M{}
	for _, value := range mapping(raw["Peer"]) {
		p := mapping(value)
		addresses := stringsOf(p["TailscaleIPs"])
		selected := ""
		for _, addr := range addresses {
			ip, e := netip.ParseAddr(addr)
			if e == nil && ip.Is4() {
				selected = addr
				break
			}
		}
		if selected == "" && len(addresses) > 0 {
			selected = addresses[0]
		}
		if selected == "" {
			continue
		}
		hosts = append(hosts, M{"name": str(p["HostName"]), "address": selected, "online": boolean(p["Online"]), "os": str(p["OS"])})
	}
	sort.Slice(hosts, func(i, j int) bool { return str(hosts[i]["name"]) < str(hosts[j]["name"]) })
	atomicWrite(path, canonical(M{"sampled_at": now(), "state": str(raw["BackendState"]), "hosts": hosts}), 0644)
}
func (c *Control) Discovery() M {
	var snapshot M
	err := Attempt(func() { snapshot = object(read(c.Settings.DiscoveryFile)) })
	if err != nil {
		return M{"available": false, "sampled_at": nil, "hosts": []M{}, "message": "发现服务尚未配置，可直接手动输入节点公网或内网管理 IP"}
	}
	sample := str(snapshot["sampled_at"])
	fresh := false
	_ = Attempt(func() { fresh = time.Since(stamp(sample)) < 2*time.Minute })
	known := map[string]string{}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		for _, n := range d.Rows("SELECT id,management_address FROM nodes") {
			known[str(n["management_address"])] = str(n["id"])
		}
	})
	hosts := []M{}
	for _, value := range array(snapshot["hosts"]) {
		h := mapping(value)
		h["node_id"] = known[str(h["address"])]
		hosts = append(hosts, h)
	}
	message := "已读取发现主机"
	if !fresh {
		message = "发现快照已过期，请检查主控发现服务"
	}
	return M{"available": fresh && snapshot["state"] == "Running", "sampled_at": sample, "hosts": hosts, "message": message}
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
