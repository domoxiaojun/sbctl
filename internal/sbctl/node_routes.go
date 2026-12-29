package sbctl

import (
	"sort"
	"strings"
	"unicode/utf8"
)

type NodeRouteItem struct {
	InboundID      string `json:"inbound_id"`
	RouteLabel     string `json:"route_label"`
	ServerOverride string `json:"server_override"`
	PortOverride   int    `json:"port_override"`
}

type SaveNodeRoutesInput struct {
	Routes []NodeRouteItem `json:"routes"`
}

func (c *Control) NodeRoutes(nodeID string) M {
	validIdentity(nodeID)
	var rows []M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if d.One("SELECT 1 FROM nodes WHERE id=?", nodeID) == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		rows = d.Rows("SELECT CASE WHEN inbound_id='' THEN '*' ELSE inbound_id END AS inbound_id,route_label,server_override,port_override FROM node_subscription_routes WHERE node_id=? ORDER BY inbound_id", nodeID)
	})
	if rows == nil {
		rows = []M{}
	}
	return M{"node_id": nodeID, "routes": rows}
}

func (c *Control) SaveNodeRoutes(actor, key, nodeID string, req SaveNodeRoutesInput) M {
	validIdentity(nodeID)
	if len(req.Routes) > 100 {
		fail("INVALID_REQUEST", "单节点最多配置 100 条订阅路由覆盖规则", 422)
	}
	seenInbounds := map[string]bool{}
	cleanRoutes := make([]NodeRouteItem, 0, len(req.Routes))
	for _, item := range req.Routes {
		item.InboundID = strings.TrimSpace(item.InboundID)
		if item.InboundID == "" {
			item.InboundID = "*"
		}
		if item.InboundID != "*" {
			validIdentity(item.InboundID)
		}
		if seenInbounds[item.InboundID] {
			fail("INVALID_REQUEST", "同一入口标识不能重复配置路由规则: "+item.InboundID, 422)
		}
		seenInbounds[item.InboundID] = true
		item.RouteLabel = strings.TrimSpace(item.RouteLabel)
		item.ServerOverride = strings.TrimSpace(item.ServerOverride)
		if utf8.RuneCountInString(item.RouteLabel) > 60 || strings.ContainsAny(item.RouteLabel, ",;[]=\r\n\x00") {
			fail("INVALID_REQUEST", "自定义节点名称最多 60 字且不能包含 , ; [ ] = 或控制字符", 422)
		}
		for _, r := range item.RouteLabel {
			if r < 32 || r == 127 {
				fail("INVALID_REQUEST", "自定义节点名称包含控制字符", 422)
			}
		}
		if item.ServerOverride != "" && !match(`^[a-zA-Z0-9.:-]{1,253}$`, item.ServerOverride) {
			fail("INVALID_REQUEST", "中转覆盖地址格式无效", 422)
		}
		if item.PortOverride != 0 && (item.PortOverride < 1 || item.PortOverride > 65535) {
			fail("INVALID_REQUEST", "中转覆盖端口必须为 0 或 1 到 65535 之间", 422)
		}
		if item.RouteLabel == "" && item.ServerOverride == "" && item.PortOverride == 0 {
			continue
		}
		cleanRoutes = append(cleanRoutes, item)
	}
	sort.Slice(cleanRoutes, func(i, j int) bool { return cleanRoutes[i].InboundID < cleanRoutes[j].InboundID })
	req.Routes = cleanRoutes

	path := "/nodes/" + nodeID + "/routes"
	var out M
	var affected []string
	replayed := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, req); out != nil {
			replayed = true
			return
		}
		node := d.One("SELECT * FROM nodes WHERE id=?", nodeID)
		if node == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		validInbounds := map[string]bool{"*": true}
		for _, ep := range decodeEndpoints(node["endpoints_json"]) {
			validInbounds[ep.InboundID] = true
		}
		for _, item := range cleanRoutes {
			if !validInbounds[item.InboundID] {
				fail("NOT_FOUND", "目标入口不存在于当前节点: "+item.InboundID, 404)
			}
		}
		d.Exec("DELETE FROM node_subscription_routes WHERE node_id=?", nodeID)
		routesOut := make([]M, 0, len(cleanRoutes))
		for _, item := range cleanRoutes {
			d.Exec("INSERT INTO node_subscription_routes(node_id,inbound_id,route_label,server_override,port_override,updated_at) VALUES (?,?,?,?,?,?)",
				nodeID, item.InboundID, item.RouteLabel, item.ServerOverride, item.PortOverride, now())
			routesOut = append(routesOut, M{
				"inbound_id":      item.InboundID,
				"route_label":     item.RouteLabel,
				"server_override": item.ServerOverride,
				"port_override":   item.PortOverride,
			})
		}
		for _, r := range d.Rows("SELECT DISTINCT c.user_id FROM credentials c JOIN users u ON u.id=c.user_id WHERE c.node_id=? AND c.revoked=0 AND u.status<>'disabled'", nodeID) {
			affected = append(affected, str(r["user_id"]))
		}
		out = M{"node_id": nodeID, "routes": routesOut}
		c.remember(d, actor, key, path, req, out, 200, false)
		audit(d, actor, "save_node_routes", nodeID, "更新节点订阅中转路由与显示标签")
	})
	if !replayed {
		c.refreshAffectedUsers(affected)
	}
	return out
}

func (c *Control) SubscriptionAccess(userID string) M {
	validIdentity(userID)
	var tokenHash string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		userManagement(d, userID)
		tokenHash = str(d.Value("SELECT token_hash FROM subscriptions WHERE user_id=?", userID))
	})
	report := enrichSubscriptionAccess(c.connectionGeo, c.Public.ReadAccess(tokenHash))
	report["user_id"] = userID
	return report
}
