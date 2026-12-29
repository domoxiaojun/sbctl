package sbctl

import (
	"path/filepath"
	"sort"
	"time"
)

// configView is what an administrator edits: the replaceable sections in full
// and the names they may refer to. Its hash changes only with those sections,
// so user authorization does not invalidate an open editor.
func configView(nodeID string, config M) M {
	sections := M{}
	for _, name := range configSections {
		sections[name] = mapping(config[name])
	}
	outbounds := []M{}
	for _, raw := range array(config["outbounds"]) {
		o := mapping(raw)
		outbounds = append(outbounds, M{"tag": str(o["tag"]), "type": str(o["type"]), "server": str(o["server"]), "server_port": integer(o["server_port"])})
	}
	inbounds := []string{}
	for _, raw := range array(config["inbounds"]) {
		if tag := str(mapping(raw)["tag"]); tag != "" {
			inbounds = append(inbounds, tag)
		}
	}
	return M{"node_id": nodeID, "hash": digest(sections), "checked_at": now(), "sections": sections, "outbounds": outbounds, "inbound_tags": inbounds}
}

// planConfig replaces one section in the running configuration and in the
// template it is rendered from. Callers keep the original bytes for rollback.
func planConfig(config, template M, c ConfigChange) (M, M) {
	c.Validate()
	config, template = object(canonical(config)), object(canonical(template))
	if configView("", config)["hash"] != c.BaseHash {
		fail("CONFIG_CHANGED", "配置已变化，请重新读取后操作", 409)
	}
	for _, document := range []M{config, template} {
		if len(c.Content) == 0 {
			delete(document, c.Section)
		} else {
			document[c.Section] = object(canonical(c.Content))
		}
	}
	return config, template
}

// ApplyConfig runs a section change through the same durable plan, restart,
// probe verification and rollback as a protocol change.
func (m NodeMaintenance) ApplyConfig(id string, c ConfigChange) M {
	c.Validate()
	return m.apply(id, nil, &c)
}

func protocolState(s NodeSettings) M {
	p := filepath.Join(s.StateDir, "disabled-protocols.json")
	if exists(p) {
		return object(read(p))
	}
	return M{"inbounds": []any{}}
}
func inboundIdentity(s NodeSettings, state, inbound M) string {
	tag := str(inbound["tag"])
	for _, endpoint := range s.Endpoints {
		if tag == endpoint.Tag {
			return endpoint.InboundID
		}
	}
	if id := str(mapping(state["inbound_ids"])[tag]); id != "" {
		return id
	}
	return legacyInboundID(Endpoint{Protocol: str(inbound["type"]), Tag: tag})
}
func catalogFor(s NodeSettings, config, disabled M) ProtocolCatalog {
	result := ProtocolCatalog{NodeID: s.NodeID, Hash: digest(M{"config": config, "disabled": disabled, "template_hash": s.TemplateHash, "endpoints": s.Endpoints}), CheckedAt: now(), Items: []ProtocolItem{}}
	managed := map[string]bool{}
	for _, e := range s.Endpoints {
		managed[e.Tag] = true
	}
	appendItems := func(values []any, enabled bool) {
		for _, raw := range values {
			i := mapping(raw)
			tag := str(i["tag"])
			if tag == "" {
				continue
			}
			inboundID := inboundIdentity(s, disabled, i)
			result.Items = append(result.Items, ProtocolItem{InboundID: inboundID, Referenced: referencedInbound(without(config, "inbounds"), tag), Tag: tag, Protocol: str(i["type"]), Listen: str(i["listen"]), Port: int(integer(i["listen_port"])), Enabled: enabled, Managed: managed[tag], UserCount: len(array(i["users"])), TLS: boolean(mapping(i["tls"])["enabled"]), Method: str(i["method"]), TargetHost: str(i["override_address"]), TargetPort: int(integer(i["override_port"]))})
		}
	}
	appendItems(array(config["inbounds"]), true)
	appendItems(array(disabled["inbounds"]), false)
	sort.Slice(result.Items, func(i, j int) bool { return result.Items[i].Tag < result.Items[j].Tag })
	return result
}
func readProtocolCatalog() ProtocolCatalog {
	s := LoadNodeSettings()
	unlock := fileLock(filepath.Join(s.StateDir, "management.lock"), 20*time.Second)
	defer unlock()
	return catalogFor(s, object(read(filepath.Join(s.ConfigDir, "config.json"))), protocolState(s))
}
func removeInbound(config M, tag string) {
	out := []any{}
	for _, i := range array(config["inbounds"]) {
		if mapping(i)["tag"] != tag {
			out = append(out, i)
		}
	}
	config["inbounds"] = out
}
func referencedInbound(value any, tag string) bool {
	switch v := value.(type) {
	case map[string]any:
		for k, x := range v {
			if k == "inbound" {
				switch selector := x.(type) {
				case string:
					if selector == tag {
						return true
					}
				case []any:
					for _, selected := range selector {
						if selected == tag {
							return true
						}
					}
				}
			}
			if referencedInbound(x, tag) {
				return true
			}
		}
	case []any:
		for _, x := range v {
			if referencedInbound(x, tag) {
				return true
			}
		}
	}
	return false
}
