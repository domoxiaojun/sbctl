package sbctl

import (
	"strings"
)

// This document travels only over the authenticated Agent control channel.
// Only the safe synchronization status is exposed through HTTP; the full
// document is encrypted at rest.
type NodeConfigSnapshot struct {
	NodeID       string `json:"node_id"`
	EventSeq     int64  `json:"event_seq"`
	SemanticHash string `json:"semantic_hash"`
	ConfigHash   string `json:"config_hash"`
	RuntimeEpoch string `json:"runtime_epoch"`
	NodeRevision int64  `json:"node_revision"`
	TemplateHash string `json:"template_hash"`
	Applied      bool   `json:"applied"`
	External     bool   `json:"external"`
	Config       M      `json:"config"`
	Projection   M      `json:"projection"`
}

type ConfigAdoption struct {
	EventSeq     int64       `json:"event_seq"`
	SemanticHash string      `json:"semantic_hash"`
	RuntimeEpoch string      `json:"runtime_epoch"`
	Request      NodeRequest `json:"request"`
}

type configSyncPlan struct {
	Adoption  ConfigAdoption `json:"adoption"`
	Endpoints []Endpoint     `json:"endpoints"`
	BaseHash  string         `json:"base_hash"`
	Removed   []string       `json:"removed"`
}

func findInbound(config M, tag string) M {
	for _, i := range array(config["inbounds"]) {
		if mapping(i)["tag"] == tag {
			return mapping(i)
		}
	}
	return nil
}

// Resolve a renamed primary tag only if there is exactly one candidate. An
// unchanged primary tag is preferred when other local entrances share its type.
func projectedEndpoints(endpoints []Endpoint, config M) ([]Endpoint, M, []Credential) {
	template := object(canonical(config))
	byTag := map[string]M{}
	for _, raw := range array(template["inbounds"]) {
		in := mapping(raw)
		tag := str(in["tag"])
		if tag == "" {
			continue
		}
		if byTag[tag] != nil {
			fail("BINDING_CONFLICT", "入口标签重复，暂停此节点授权", 409)
		}
		byTag[tag] = in
	}
	endpoints = normalizeEndpoints(endpoints)
	claimed := map[string]bool{}
	for n := range endpoints {
		e := &endpoints[n]
		in := byTag[e.Tag]
		if in == nil || in["type"] != e.Protocol {
			candidates := []M{}
			for _, candidate := range byTag {
				if candidate["type"] == e.Protocol {
					candidates = append(candidates, candidate)
				}
			}
			if len(candidates) != 1 {
				fail("BINDING_CONFLICT", "受管入口缺失或无法唯一匹配，暂停此节点授权", 409)
			}
			in = candidates[0]
			e.Tag = str(in["tag"])
		}
		if claimed[e.Tag] {
			fail("BINDING_CONFLICT", "多个入口绑定到同一标签", 409)
		}
		claimed[e.Tag] = true
		populateEndpointFromInbound(e, in, false)
		e.Validate()
		kept := []any{}
		for _, rawUser := range array(in["users"]) {
			u := mapping(rawUser)
			name := str(u["name"])
			if !strings.HasPrefix(name, "usr_") && name != "sys_probe" {
				kept = append(kept, rawUser)
			}
		}
		in["users"] = kept
	}
	return endpoints, template, nil
}

func parseNodeSnapshot(v M) NodeConfigSnapshot {
	var s NodeConfigSnapshot
	decode(canonical(v), &s)
	validIdentity(s.NodeID)
	if s.EventSeq < 1 || !hashRE.MatchString(s.SemanticHash) || !hashRE.MatchString(s.ConfigHash) || !hashRE.MatchString(s.TemplateHash) || s.Config == nil || s.SemanticHash != digest(s.Config) || s.RuntimeEpoch == "" {
		fail("NODE_RESPONSE", "配置快照无效", 409)
	}
	return s
}
