package sbctl

import (
	"github.com/pelletier/go-toml/v2"

	"bytes"
	_ "embed"
	"fmt"
	"strings"
)

//go:embed schema/node.sql
var nodeSchemaBytes []byte

//go:embed schema/ledger.sql
var ledgerSchemaBytes []byte

func init() {
	extraSchemas["node"] = nodeSchemaBytes
	extraSchemas["ledger"] = ledgerSchemaBytes
}

type NodeSettings struct {
	NodeID        string     `toml:"node_id" json:"node_id"`
	StateDir      string     `toml:"state_dir" json:"state_dir"`
	SafetyDir     string     `toml:"safety_dir" json:"safety_dir"`
	ConfigDir     string     `toml:"config_dir" json:"config_dir"`
	TemplateFile  string     `toml:"template_file" json:"template_file"`
	ProbeFile     string     `toml:"probe_file" json:"probe_file"`
	TemplateHash  string     `toml:"template_hash" json:"template_hash"`
	Image         string     `toml:"image" json:"image"`
	EngineBuildID string     `toml:"engine_build_id" json:"engine_build_id"`
	Container     string     `toml:"container" json:"container"`
	UID           int        `toml:"uid" json:"uid"`
	GID           int        `toml:"gid" json:"gid"`
	RevokeFailure string     `toml:"revoke_failure" json:"revoke_failure"`
	Endpoints     []Endpoint `toml:"endpoints" json:"endpoints"`
	ProbePort     int        `toml:"probe_port" json:"probe_port"`
	ProbeUDPPort  int        `toml:"probe_udp_port" json:"probe_udp_port"`
}

func imageReference(s string) bool {
	return match(`^[a-zA-Z0-9][a-zA-Z0-9._:/@-]{0,254}$`, s) && !strings.Contains(s, "..")
}

func verifyManagedEndpoints(s NodeSettings, engine Engine, expectedHash string) M {
	before := engine.Runtime()
	if !before.Running || before.ConfigHash != expectedHash {
		fail("RUNTIME_BINDING", "运行配置与待验证配置不符", 503)
	}
	active, raw := currentConfig(s)
	if hash(raw) != expectedHash {
		fail("RUNTIME_BINDING", "运行配置与待验证配置不符", 503)
	}
	endpoints := normalizeEndpoints(s.Endpoints)
	checks := make([]M, 0, len(endpoints))
	for _, ep := range endpoints {
		in := findInbound(active, ep.Tag)
		if in == nil || str(in["type"]) != ep.Protocol || int(integer(in["listen_port"])) != ep.Port {
			fail("PROBE_FAILED", fmt.Sprintf("活动配置缺少入口 %s 或端口不一致", ep.Tag), 503)
		}
		checks = append(checks, M{"inbound_id": ep.InboundID, "tag": ep.Tag, "protocol": ep.Protocol, "port": ep.Port, "ok": true})
	}
	if !before.Stable(engine.Runtime()) {
		fail("RUNTIME_CHANGED", "协议验证期间运行配置变化", 503)
	}
	return M{"status": "passed", "template_hash": s.TemplateHash, "endpoints_hash": digest(endpoints), "runtime_epoch": before.Epoch(), "config_hash": before.ConfigHash, "checked_at": now(), "endpoints": checks}
}

func LoadNodeSettings() NodeSettings {
	s := NodeSettings{StateDir: "/opt/sbctl/data/node", SafetyDir: "/opt/sbctl/data/safety", ConfigDir: "/etc/sing-box", TemplateFile: "/opt/sbctl/config/template.json", ProbeFile: "/opt/sbctl/config/probe-credentials.json", ProbePort: 31840, ProbeUDPPort: 53190}
	check(toml.NewDecoder(bytes.NewReader(read(env("SBCTL_NODE_CONFIG", "/opt/sbctl/config/node.toml")))).DisallowUnknownFields().Decode(&s))
	s.Validate()
	return s
}

func (s *NodeSettings) Validate() {
	validIdentity(s.NodeID)
	if !hashRE.MatchString(s.TemplateHash) || !hashRE.MatchString(s.EngineBuildID) || !imageReference(s.Image) || !containerName(s.Container) || s.UID < 1 || s.GID < 1 || !contains([]string{"stop", "preserve"}, s.RevokeFailure) || s.ProbePort < 1024 || s.ProbePort > 65000 || s.ProbeUDPPort < 1024 || s.ProbeUDPPort > 65000 || len(s.Endpoints) > 4096 {
		fail("CONFIG_INVALID", "节点配置无效")
	}
	s.Endpoints = normalizeEndpoints(s.Endpoints)
}

func verifyConfigCredentials(settings NodeSettings, req NodeRequest, previous *NodeRequest) {
	active, _ := currentConfig(settings)
	endpoints := normalizeEndpoints(settings.Endpoints)
	current := map[string]Credential{}
	expectedAuth := map[string]string{}
	for _, c := range req.Users {
		current[c.CredentialID] = c
		ep, ok := credentialEndpoint(endpoints, c)
		if !ok {
			fail("CREDENTIAL_BINDING", "凭据未绑定到有效入口", 409)
		}
		inbound := findInbound(active, ep.Tag)
		if inbound == nil || str(inbound["type"]) != ep.Protocol {
			fail("VERIFY_FAILED", "活动配置缺少受管入口", 503)
		}
		matched := false
		for _, entry := range array(inbound["users"]) {
			user := mapping(entry)
			if str(user["name"]) != c.UserID {
				continue
			}
			if (c.Protocol == "anytls" || c.Protocol == "tuic" || c.Protocol == "trojan" || c.Protocol == "hysteria2" || c.Protocol == "shadowsocks") && str(user["password"]) != c.Password {
				continue
			}
			if (c.Protocol == "tuic" || c.Protocol == "vless" || c.Protocol == "vmess") && (c.UUID == nil || !strings.EqualFold(str(user["uuid"]), *c.UUID)) {
				continue
			}
			matched = true
			break
		}
		if !matched {
			fail("VERIFY_FAILED", "活动配置缺少已授权的用户凭据", 503)
		}
		expectedAuth[ep.Tag+"\x00"+c.authenticationFingerprint()] = c.UserID
	}
	removedAuth := map[string]bool{}
	if previous != nil {
		for _, c := range previous.Users {
			if _, ok := current[c.CredentialID]; !ok {
				removedAuth[c.authenticationFingerprint()] = true
			}
		}
	}
	revokedPrints := map[string]bool{}
	for _, fp := range req.Revoked {
		revokedPrints[fp] = true
	}
	for _, raw := range array(active["inbounds"]) {
		inbound := mapping(raw)
		proto := str(inbound["type"])
		if !isManagedProtocol(proto) {
			continue
		}
		tag := str(inbound["tag"])
		for _, entry := range array(inbound["users"]) {
			user := mapping(entry)
			candidate := Credential{Protocol: proto, Password: str(user["password"]), UUID: nullable(str(user["uuid"]))}
			fp := candidate.authenticationFingerprint()
			if name := str(user["name"]); name != "" && expectedAuth[tag+"\x00"+fp] == name {
				continue
			}
			if removedAuth[fp] || revokedPrints[fp] {
				fail("REVOKE_FAILED", "活动配置仍包含已撤销的认证材料")
			}
		}
	}
}
