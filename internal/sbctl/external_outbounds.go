package sbctl

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const maxExternalOutboundsCount = 500

func (c *Control) ParseExternalOutbounds(rawText string) M {
	res := ParseMultiFormatOutbounds(rawText)
	return M{
		"source_type": res.SourceType,
		"items":       res.Items,
		"skipped":     res.Skipped,
	}
}

func externalOutboundRowView(row M) M {
	var latency any
	if row["last_probe_latency_ms"] != nil {
		latency = integer(row["last_probe_latency_ms"])
	}
	return M{
		"id":                    str(row["id"]),
		"name":                  str(row["name"]),
		"tag":                   str(row["tag"]),
		"protocol":              str(row["protocol"]),
		"server":                str(row["server"]),
		"port":                  integer(row["port"]),
		"remark":                str(row["remark"]),
		"last_probe_status":     str(row["last_probe_status"]),
		"last_probe_latency_ms": latency,
		"last_probe_error":      str(row["last_probe_error"]),
		"last_probe_at":         row["last_probe_at"],
		"created_at":            str(row["created_at"]),
		"updated_at":            str(row["updated_at"]),
	}
}

func (c *Control) ListExternalOutbounds() M {
	items := []M{}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		for _, r := range d.Rows("SELECT id,name,tag,protocol,server,port,remark,last_probe_status,last_probe_latency_ms,last_probe_error,last_probe_at,created_at,updated_at FROM external_outbounds ORDER BY created_at DESC, id DESC") {
			items = append(items, externalOutboundRowView(r))
		}
	})
	return M{"items": items, "total": len(items)}
}

func validateExternalOutboundObject(name, tag, remark string, ob M) (string, string, string, string, int, M) {
	name = strings.TrimSpace(name)
	tag = strings.TrimSpace(tag)
	remark = strings.TrimSpace(remark)
	if utf8.RuneCountInString(name) > 100 || utf8.RuneCountInString(remark) > 300 {
		fail("INVALID_REQUEST", "外部节点名称或备注超长", 422)
	}
	if len(ob) == 0 {
		fail("INVALID_REQUEST", "缺少有效的出站配置对象", 422)
	}
	typ := strings.ToLower(strings.TrimSpace(str(ob["type"])))
	if !contains(allowedOutboundTypes, typ) || typ == "direct" || typ == "block" {
		fail("INVALID_REQUEST", "不支持的外部落地出站类型: "+typ, 422)
	}
	server := strings.Trim(strings.TrimSpace(str(ob["server"])), "[]")
	port := int(integer(ob["server_port"]))
	if typ == "wireguard" && server == "" {
		if peers := array(ob["peers"]); len(peers) > 0 {
			p0 := mapping(peers[0])
			server = strings.Trim(strings.TrimSpace(firstNonEmptyStr(str(p0["server"]), str(p0["address"]))), "[]")
			port = int(integer(p0["server_port"]))
			if port == 0 {
				port = int(integer(p0["port"]))
			}
		}
	}
	if server == "" || port < 1 || port > 65535 {
		fail("INVALID_REQUEST", "外部节点缺少有效的 server 或 server_port", 422)
	}
	if name == "" {
		name = fmt.Sprintf("%s-%s-%d", typ, server, port)
	}
	if tag == "" {
		tag = sanitizeOutboundTag(name, typ, server, port)
	}
	if !validStatName(tag) || len(tag) > 80 || tag == "direct" || tag == "block" {
		fail("INVALID_REQUEST", "出站标签格式无效或与内置标签冲突", 422)
	}
	cloned := objectTrusted(canonical(ob))
	cloned["type"] = typ
	cloned["tag"] = tag
	if len(canonical(cloned)) > maxOutboundChange {
		fail("INVALID_REQUEST", "出站配置片段超过 64 KiB", 422)
	}
	return name, tag, typ, server, port, cloned
}

type externalOutboundCreateItem struct {
	Name     string `json:"name"`
	Tag      string `json:"tag"`
	Remark   string `json:"remark"`
	Outbound M      `json:"outbound"`
}

func (c *Control) CreateExternalOutbounds(actor, key string, input M) M {
	var out M
	path := "/external-outbounds"
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, input); out != nil {
			return
		}
		var toCreate []externalOutboundCreateItem
		var skipped []M
		if rawText := strings.TrimSpace(str(input["raw"])); rawText != "" {
			parsed := ParseMultiFormatOutbounds(rawText)
			skipped = parsed.Skipped
			remark := strings.TrimSpace(str(input["remark"]))
			for _, it := range parsed.Items {
				toCreate = append(toCreate, externalOutboundCreateItem{
					Name: it.Name, Tag: it.Tag, Remark: remark, Outbound: it.Outbound,
				})
			}
		} else if rawItems := array(input["items"]); len(rawItems) > 0 {
			for _, r := range rawItems {
				m := mapping(r)
				toCreate = append(toCreate, externalOutboundCreateItem{
					Name:     str(m["name"]),
					Tag:      str(m["tag"]),
					Remark:   str(m["remark"]),
					Outbound: mapping(m["outbound"]),
				})
			}
		} else if ob := mapping(input["outbound"]); len(ob) > 0 {
			toCreate = append(toCreate, externalOutboundCreateItem{
				Name:     str(input["name"]),
				Tag:      str(input["tag"]),
				Remark:   str(input["remark"]),
				Outbound: ob,
			})
		}
		if len(toCreate) == 0 {
			fail("INVALID_REQUEST", "未解析出任何有效的外部节点", 422)
		}
		existingCount := int(integer(d.Value("SELECT COUNT(*) FROM external_outbounds")))
		if existingCount+len(toCreate) > maxExternalOutboundsCount {
			fail("LIMIT_EXCEEDED", fmt.Sprintf("外部节点池数量上限为 %d 个", maxExternalOutboundsCount), 409)
		}
		usedTags := map[string]bool{"direct": true, "block": true}
		for _, r := range d.Rows("SELECT tag FROM external_outbounds") {
			usedTags[str(r["tag"])] = true
		}
		created := []M{}
		ts := now()
		for _, item := range toCreate {
			name, tag, proto, server, port, cloned := validateExternalOutboundObject(item.Name, item.Tag, item.Remark, item.Outbound)
			baseTag := tag
			for n := 2; usedTags[tag]; n++ {
				suffix := "-" + strconv.Itoa(n)
				prefix := baseTag
				if len(prefix)+len(suffix) > 78 {
					prefix = prefix[:78-len(suffix)]
				}
				tag = prefix + suffix
			}
			usedTags[tag] = true
			cloned["tag"] = tag
			id := identifier("ext")
			ct := c.Vault.Encrypt(cloned)
			d.Exec(`INSERT INTO external_outbounds(id,name,tag,protocol,server,port,outbound_ciphertext,remark,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?)`,
				id, name, tag, proto, server, port, ct, strings.TrimSpace(item.Remark), ts, ts)
			created = append(created, externalOutboundRowView(M{
				"id": id, "name": name, "tag": tag, "protocol": proto,
				"server": server, "port": port, "remark": strings.TrimSpace(item.Remark),
				"created_at": ts, "updated_at": ts,
			}))
		}
		audit(d, actor, "external_outbound.create", "external_outbounds", fmt.Sprintf("新增 %d 个外部落地节点", len(created)))
		if skipped == nil {
			skipped = []M{}
		}
		out = M{"created": created, "skipped": skipped, "count": len(created)}
		c.remember(d, actor, key, path, input, out, 200, true)
	})
	return out
}

func (c *Control) UpdateExternalOutbound(actor, key, id string, input M) M {
	validIdentity(id)
	var out M
	path := "/external-outbounds/" + id
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, input); out != nil {
			return
		}
		row := d.One("SELECT * FROM external_outbounds WHERE id=?", id)
		if row == nil {
			fail("NOT_FOUND", "外部节点不存在", 404)
		}
		curOb := mapping(c.Vault.Decrypt(str(row["outbound_ciphertext"])))
		name := str(row["name"])
		if _, ok := input["name"]; ok {
			name = str(input["name"])
		}
		tag := str(row["tag"])
		if _, ok := input["tag"]; ok {
			tag = str(input["tag"])
		}
		remark := str(row["remark"])
		if _, ok := input["remark"]; ok {
			remark = str(input["remark"])
		}
		if ob := mapping(input["outbound"]); len(ob) > 0 {
			curOb = ob
		}
		name, tag, proto, server, port, cloned := validateExternalOutboundObject(name, tag, remark, curOb)
		if conflict := d.One("SELECT id FROM external_outbounds WHERE tag=? AND id<>?", tag, id); conflict != nil {
			fail("CONFLICT", "外部节点标签已存在: "+tag, 409)
		}
		ts := now()
		ct := c.Vault.Encrypt(cloned)
		d.Exec(`UPDATE external_outbounds SET name=?,tag=?,protocol=?,server=?,port=?,outbound_ciphertext=?,remark=?,updated_at=? WHERE id=?`,
			name, tag, proto, server, port, ct, remark, ts, id)
		audit(d, actor, "external_outbound.update", id, fmt.Sprintf("更新外部落地节点 %s (%s)", tag, proto))
		updated := d.One("SELECT id,name,tag,protocol,server,port,remark,last_probe_status,last_probe_latency_ms,last_probe_error,last_probe_at,created_at,updated_at FROM external_outbounds WHERE id=?", id)
		out = externalOutboundRowView(updated)
		c.remember(d, actor, key, path, input, out, 200, true)
	})
	return out
}

func (c *Control) DeleteExternalOutbound(actor, key, id string) M {
	validIdentity(id)
	var out M
	path := "/external-outbounds/" + id + ":delete"
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, M{"id": id}); out != nil {
			return
		}
		row := d.One("SELECT id,tag FROM external_outbounds WHERE id=?", id)
		if row == nil {
			fail("NOT_FOUND", "外部节点不存在", 404)
		}
		d.Exec("DELETE FROM external_outbounds WHERE id=?", id)
		audit(d, actor, "external_outbound.delete", id, fmt.Sprintf("删除外部落地节点 %s", str(row["tag"])))
		out = M{"deleted": true, "id": id}
		c.remember(d, actor, key, path, M{"id": id}, out, 200, false)
	})
	return out
}

func (c *Control) probeSingleExternalOutbound(ctx context.Context, proto, server string, port int, ob M) (status string, latencyMs any, errMsg string) {
	isUDP := proto == "tuic" || proto == "hysteria2" || proto == "hysteria" || proto == "wireguard"
	if proto == "wireguard" {
		return "udp_skipped", nil, "WireGuard UDP 落地不响应无握手探测包"
	}
	if isUDP && len(mapping(ob["obfs"])) > 0 && str(mapping(ob["obfs"])["type"]) != "" {
		return "udp_skipped", nil, "已启用混淆的 QUIC 落地不响应无握手探测包"
	}
	dialer := &net.Dialer{Timeout: 4 * time.Second}
	if !c.allowPrivateTLSDial {
		if isDisallowedPublicHost(server) {
			return "error", nil, "禁止对本机或内网保留地址发起探测"
		}
		dialer = newPublicOnlyDialer(4*time.Second, "禁止对本机或内网保留地址发起探测")
	}
	addr := net.JoinHostPort(server, strconv.Itoa(port))
	probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if isUDP {
		ms, err := probeQUICAddress(probeCtx, dialer, addr)
		if err != nil {
			return "error", nil, err.Error()
		}
		return "ok", ms, ""
	}
	tlsObj := mapping(ob["tls"])
	useTLS := boolean(tlsObj["enabled"]) && len(mapping(tlsObj["reality"])) == 0
	sni := str(tlsObj["server_name"])
	if sni == "" {
		sni = server
	}
	start := time.Now()
	var conn net.Conn
	var err error
	if useTLS {
		td := &tls.Dialer{NetDialer: dialer, Config: &tls.Config{ServerName: sni, InsecureSkipVerify: true}}
		conn, err = td.DialContext(probeCtx, "tcp", addr)
	} else {
		conn, err = dialer.DialContext(probeCtx, "tcp", addr)
	}
	if err != nil {
		return "error", nil, err.Error()
	}
	_ = conn.Close()
	return "ok", max(int64(1), time.Since(start).Milliseconds()), ""
}

func (c *Control) ProbeExternalOutbound(actor, id string) M {
	validIdentity(id)
	var row M
	var ob M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row = d.One("SELECT * FROM external_outbounds WHERE id=?", id)
		if row == nil {
			fail("NOT_FOUND", "外部节点不存在", 404)
		}
		ob = mapping(c.Vault.Decrypt(str(row["outbound_ciphertext"])))
	})
	st, lat, errMsg := c.probeSingleExternalOutbound(context.Background(), str(row["protocol"]), str(row["server"]), int(integer(row["port"])), ob)
	checkedAt := now()
	var updated M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE external_outbounds SET last_probe_status=?,last_probe_latency_ms=?,last_probe_error=?,last_probe_at=? WHERE id=?",
			st, lat, errMsg, checkedAt, id)
		updated = d.One("SELECT id,name,tag,protocol,server,port,remark,last_probe_status,last_probe_latency_ms,last_probe_error,last_probe_at,created_at,updated_at FROM external_outbounds WHERE id=?", id)
	})
	if updated == nil {
		fail("NOT_FOUND", "外部节点不存在", 404)
	}
	return externalOutboundRowView(updated)
}

var probeAllExternalMu sync.Mutex

func (c *Control) ProbeAllExternalOutbounds(actor string) M {
	if !probeAllExternalMu.TryLock() {
		fail("LOCK_BUSY", "外部出站批量测速正在进行中，请稍候", 429)
	}
	defer probeAllExternalMu.Unlock()
	type target struct {
		id, proto, server string
		port              int
		ob                M
	}
	var targets []target
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		for _, r := range d.Rows("SELECT id,protocol,server,port,outbound_ciphertext FROM external_outbounds ORDER BY id") {
			targets = append(targets, target{
				id: str(r["id"]), proto: str(r["protocol"]), server: str(r["server"]),
				port: int(integer(r["port"])), ob: mapping(c.Vault.Decrypt(str(r["outbound_ciphertext"]))),
			})
		}
	})
	type outcome struct {
		id, status, errMsg string
		latencyMs          any
	}
	outcomes := make([]outcome, len(targets))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for i, t := range targets {
		sem <- struct{}{}
		wg.Add(1)
		go func(idx int, tgt target) {
			defer wg.Done()
			defer func() { <-sem }()
			defer recoverRuntimePanic("external_outbound_probe")
			if err := Attempt(func() {
				st, lat, errMsg := c.probeSingleExternalOutbound(ctx, tgt.proto, tgt.server, tgt.port, tgt.ob)
				outcomes[idx] = outcome{id: tgt.id, status: st, latencyMs: lat, errMsg: errMsg}
			}); err != nil {
				outcomes[idx] = outcome{id: tgt.id, status: "error", errMsg: PublicFault(err).Message}
			}
		}(i, t)
	}
	wg.Wait()

	checkedAt := now()
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		for _, o := range outcomes {
			d.Exec("UPDATE external_outbounds SET last_probe_status=?,last_probe_latency_ms=?,last_probe_error=?,last_probe_at=? WHERE id=?",
				o.status, o.latencyMs, o.errMsg, checkedAt, o.id)
		}
	})
	return c.ListExternalOutbounds()
}

func (c *Control) PushExternalOutboundToNodes(actor, key, id string, nodeIDs []string, overrideTag string) M {
	validIdentity(id)
	if len(nodeIDs) == 0 || len(nodeIDs) > 50 {
		fail("INVALID_REQUEST", "请选择 1 到 50 个目标节点", 422)
	}
	var extRow M
	var ob M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		extRow = d.One("SELECT id,name,tag,outbound_ciphertext FROM external_outbounds WHERE id=?", id)
		if extRow == nil {
			fail("NOT_FOUND", "外部节点不存在", 404)
		}
		ob = mapping(c.Vault.Decrypt(str(extRow["outbound_ciphertext"])))
	})
	tag := strings.TrimSpace(overrideTag)
	if tag == "" {
		tag = str(extRow["tag"])
	}
	if !validStatName(tag) || len(tag) > 80 || tag == "direct" || tag == "block" {
		fail("INVALID_REQUEST", "目标出站标签无效", 422)
	}
	ob["tag"] = tag

	submitted := []M{}
	skipped := []M{}
	seen := map[string]bool{}
	for _, nid := range nodeIDs {
		nid = strings.TrimSpace(nid)
		if nid == "" || seen[nid] {
			continue
		}
		seen[nid] = true
		var (
			cfgResp  M
			baseHash string
			errMsg   string
		)
		err := Attempt(func() {
			validIdentity(nid)
			cfgResp = c.NodeConfig(nid)
			transaction(c.Settings.ControlDB, false, func(d *DB) {
				snap := d.One("SELECT config_ciphertext FROM node_config_snapshots WHERE node_id=?", nid)
				if snap == nil || str(snap["config_ciphertext"]) == "" {
					fail("SNAPSHOT_MISSING", "节点尚未上报配置快照，请先等待节点在线同步", 409)
				}
				cfg := mapping(c.Vault.Decrypt(str(snap["config_ciphertext"])))
				baseHash = configSectionsHash(cfg)
			})
			var draft NodeDraft
			decode(canonical(cfgResp["draft"]), &draft)
			clonedOb := objectTrusted(canonical(ob))
			jobKey := key + "-" + nid
			if len(jobKey) < 16 || len(jobKey) > 128 {
				jobKey = hash([]byte(key + ":" + nid))
			}
			res := c.SubmitNodeJob(actor, jobKey, NodeJobInput{
				Kind:            "outbound_change",
				Draft:           draft,
				ExpectedVersion: integer(cfgResp["version"]),
				OutboundChange: &OutboundChange{
					Action:   "upsert",
					BaseHash: baseHash,
					Tag:      tag,
					Outbound: clonedOb,
				},
			})
			submitted = append(submitted, M{
				"node_id": nid,
				"job_id":  str(res["job_id"]),
				"tag":     tag,
			})
		})
		if err != nil {
			errMsg = PublicFault(err).Message
			skipped = append(skipped, M{"node_id": nid, "error": errMsg})
		}
	}
	return M{
		"external_outbound_id": id,
		"tag":                  tag,
		"submitted":            submitted,
		"skipped":              skipped,
	}
}
