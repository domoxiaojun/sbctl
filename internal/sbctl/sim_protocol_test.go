package sbctl

import (
	"path/filepath"
	"strings"
)

func planProtocol(s NodeSettings, config, template, disabled M, p ProtocolChange) (NodeSettings, M, M, M) {
	p.Validate()
	// Detached copies: callers retain the complete original bytes for rollback.
	config = object(canonical(config))
	template = object(canonical(template))
	disabled = object(canonical(disabled))
	if p.RetireID == "" && catalogFor(s, config, disabled).Hash != p.BaseHash {
		fail("PROTOCOL_CHANGED", "协议配置已变化，请重新读取后操作", 409)
	}
	s.Endpoints = append([]Endpoint{}, s.Endpoints...)
	ids, savedEndpoints := mapping(disabled["inbound_ids"]), mapping(disabled["subscription_endpoints"])
	disabled["inbound_ids"], disabled["subscription_endpoints"] = ids, savedEndpoints
	currentEndpoint := Endpoint{}
	for _, e := range s.Endpoints {
		if e.Tag == p.Tag {
			currentEndpoint = e
		}
	}
	managed := currentEndpoint.InboundID != ""
	active := findInbound(config, p.Tag)
	inactive := findInbound(disabled, p.Tag)
	if p.RetireID != "" && (!managed || p.RetireID != currentEndpoint.InboundID || p.TemplateHash != s.TemplateHash || !contains([]string{"disable", "delete"}, p.Action)) {
		fail("PROTOCOL_CHANGED", "退役入口或模板已变化，请重新读取配置", 409)
	}
	if managed && contains([]string{"disable", "delete"}, p.Action) {
		if p.RetireID == "" {
			fail("RETIREMENT_REQUIRED", "先由主控撤销入口授权，再退役入口", 409)
		}
		for _, user := range array(active["users"]) {
			if strings.HasPrefix(str(mapping(user)["name"]), "usr_") {
				fail("REVOCATION_PENDING", "入口仍有未撤销的用户凭据", 409)
			}
		}
	}
	if p.Action == "create" {
		if active != nil || inactive != nil {
			fail("PROTOCOL_EXISTS", "入口标签已使用", 409)
		}
		source := findInbound(template, p.SourceTag)
		if source == nil {
			source = findInbound(disabled, p.SourceTag)
		}
		if source == nil || !contains([]string{"anytls", "tuic", "vmess", "vless", "trojan", "hysteria2", "shadowsocks", "direct"}, str(source["type"])) {
			fail("PROTOCOL_TEMPLATE", "请选择受支持的现有协议作为配置模板", 422)
		}
		entry := object(canonical(source))
		entry["tag"] = p.Tag
		protocol := str(entry["type"])
		if contains([]string{"anytls", "tuic", "trojan", "hysteria2", "shadowsocks"}, protocol) && len(p.Password) < 16 {
			fail("INVALID_REQUEST", "新入口密码至少 16 个字符", 422)
		}
		if contains([]string{"vmess", "vless", "tuic"}, protocol) && p.UUID == "" {
			fail("INVALID_REQUEST", "新入口需要独立 UUID", 422)
		}
		if protocol == "shadowsocks" {
			method := str(entry["method"])
			if strings.HasPrefix(method, "2022-") || boolean(entry["managed"]) || len(array(source["users"])) > 0 {
				entry["users"] = []M{{"name": p.Username, "password": p.Password}}
			} else {
				entry["password"] = p.Password
				delete(entry, "users")
			}
		}
		if contains([]string{"anytls", "tuic", "vmess", "vless", "trojan", "hysteria2"}, protocol) {
			u := M{"name": p.Username}
			if contains([]string{"anytls", "tuic", "trojan", "hysteria2"}, protocol) {
				u["password"] = p.Password
			}
			if contains([]string{"tuic", "vmess", "vless"}, protocol) {
				u["uuid"] = p.UUID
			}
			if protocol == "vmess" {
				u["alterId"] = 0
			}
			if protocol == "vless" {
				if sourceUsers := array(source["users"]); len(sourceUsers) > 0 {
					if flow := str(mapping(sourceUsers[0])["flow"]); flow != "" {
						u["flow"] = flow
					}
				}
			}
			entry["users"] = []M{u}
		}
		config["inbounds"] = append(array(config["inbounds"]), entry)
		template["inbounds"] = append(array(template["inbounds"]), object(canonical(entry)))
		active = entry
		ids[p.Tag] = identifier("inb")
	} else if active == nil && inactive == nil {
		fail("NOT_FOUND", "协议入口不存在", 404)
	}
	entry := active
	if entry == nil {
		entry = inactive
	}
	entryID := inboundIdentity(s, disabled, entry)
	currentTag := p.Tag
	switch p.Action {
	case "create", "edit":
		entry := active
		if entry == nil {
			entry = inactive
		}
		if !contains([]string{"anytls", "tuic", "vmess", "vless", "trojan", "hysteria2", "shadowsocks", "direct"}, str(entry["type"])) {
			fail("PROTOCOL_UNSUPPORTED", "当前表单不支持该入口类型", 422)
		}
		set := func(i M) {
			i["listen"] = p.Listen
			i["listen_port"] = p.Port
			if i["type"] == "direct" {
				if p.TargetHost == "" || p.TargetPort < 1 {
					fail("INVALID_REQUEST", "转发入口需要目标地址和端口", 422)
				}
				i["override_address"] = p.TargetHost
				i["override_port"] = p.TargetPort
			}
			if p.ServerName != "" && i["tls"] != nil {
				mapping(i["tls"])["server_name"] = p.ServerName
			}
		}
		set(entry)
		if active != nil {
			set(findInbound(template, p.Tag))
		}
		if p.PublicHost != "" && !managed && active != nil && isGrantableInbound(entry) {
			currentEndpoint = Endpoint{InboundID: entryID, Protocol: str(entry["type"]), Tag: p.Tag, Server: p.PublicHost, Port: p.Port, SNI: p.ServerName}
			populateEndpointFromInbound(&currentEndpoint, entry, p.ServerName != "")
			s.Endpoints = append(s.Endpoints, currentEndpoint)
			managed = true
		}
		if managed {
			for i := range s.Endpoints {
				ep := &s.Endpoints[i]
				if ep.Tag != p.Tag {
					continue
				}
				ep.Port = p.Port
				if p.PublicHost != "" {
					ep.Server = p.PublicHost
				}
				if p.ServerName != "" {
					ep.SNI = p.ServerName
				}
				populateEndpointFromInbound(ep, entry, p.ServerName != "")
				ep.Validate()
			}
		}
		if p.NewTag != "" && p.NewTag != p.Tag {
			if findInbound(config, p.NewTag) != nil || findInbound(disabled, p.NewTag) != nil || referencedInbound(without(config, "inbounds"), p.Tag) {
				fail("PROTOCOL_REFERENCED", "新入口标签已使用或旧标签仍被配置引用", 409)
			}
			if active != nil {
				findInbound(template, p.Tag)["tag"] = p.NewTag
			}
			entry["tag"], currentTag = p.NewTag, p.NewTag
			delete(ids, p.Tag)
			if saved := savedEndpoints[p.Tag]; saved != nil {
				mapping(saved)["tag"] = p.NewTag
				savedEndpoints[p.NewTag] = saved
				delete(savedEndpoints, p.Tag)
			}
			for i := range s.Endpoints {
				if s.Endpoints[i].Tag == p.Tag {
					s.Endpoints[i].Tag = p.NewTag
				}
			}
		}
		ids[currentTag] = entryID
	case "disable":
		if active == nil {
			fail("PROTOCOL_DISABLED", "入口已经停用", 409)
		}
		if referencedInbound(without(config, "inbounds"), p.Tag) {
			fail("PROTOCOL_REFERENCED", "路由或其他配置引用此入口，请先处理关联规则", 409)
		}
		// The saved entry can be enabled later. Its revoked credentials and
		// system probe must never return with that configuration.
		saved := object(canonical(active))
		if managed {
			savedEndpoints[p.Tag] = currentEndpoint
			users := []any{}
			for _, user := range array(saved["users"]) {
				if mapping(user)["name"] != "sys_probe" {
					users = append(users, user)
				}
			}
			saved["users"] = users
		}
		ids[p.Tag] = entryID
		disabled["inbounds"] = append(array(disabled["inbounds"]), saved)
		removeInbound(config, p.Tag)
		removeInbound(template, p.Tag)
		if managed {
			kept := []Endpoint{}
			for _, ep := range s.Endpoints {
				if ep.Tag != p.Tag {
					kept = append(kept, ep)
				}
			}
			s.Endpoints = kept
		}
	case "enable":
		if inactive == nil {
			fail("PROTOCOL_ENABLED", "入口已经启用", 409)
		}
		config["inbounds"] = append(array(config["inbounds"]), object(canonical(inactive)))
		template["inbounds"] = append(array(template["inbounds"]), object(canonical(inactive)))
		removeInbound(disabled, p.Tag)
		if saved := savedEndpoints[p.Tag]; saved != nil {
			var endpoint Endpoint
			decode(canonical(saved), &endpoint)
			endpoint.Port = int(integer(inactive["listen_port"]))
			endpoint.Validate()
			s.Endpoints = append(s.Endpoints, endpoint)
			delete(savedEndpoints, p.Tag)
		}
	case "delete":
		if referencedInbound(without(config, "inbounds"), p.Tag) {
			fail("PROTOCOL_REFERENCED", "路由或其他配置引用此入口，请先处理关联规则", 409)
		}
		removeInbound(config, p.Tag)
		removeInbound(template, p.Tag)
		removeInbound(disabled, p.Tag)
		delete(ids, p.Tag)
		delete(savedEndpoints, p.Tag)
		if managed {
			kept := []Endpoint{}
			for _, ep := range s.Endpoints {
				if ep.Tag != p.Tag {
					kept = append(kept, ep)
				}
			}
			s.Endpoints = kept
		}
	}
	// Be conservative about binding collisions, including UDP/TCP cross-protocol ports.
	if p.Action == "create" || p.Action == "edit" || p.Action == "enable" {
		changed := findInbound(config, currentTag)
		if changed != nil {
			for _, raw := range array(config["inbounds"]) {
				i := mapping(raw)
				if i["tag"] != currentTag && integer(i["listen_port"]) == integer(changed["listen_port"]) {
					fail("PORT_CONFLICT", "该端口已被其他入口使用，请选择独立端口", 409)
				}
			}
		}
	}
	managedUsers := []string{}
	if exists(filepath.Join(s.SafetyDir, "runtime.json")) {
		managedUsers = stringsOf(object(read(filepath.Join(s.SafetyDir, "runtime.json")))["users"])
	}
	configureStatistics(config, managedUsers)
	configureStatistics(template, managedUsers)
	return s, config, template, disabled
}
