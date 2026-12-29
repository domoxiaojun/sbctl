package sbctl

import (
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

var hubRegistry = struct {
	sync.RWMutex
	byDB map[string]*AgentHub
}{byDB: map[string]*AgentHub{}}

func registerHub(controlDB string, hub *AgentHub) {
	if controlDB == "" || hub == nil {
		return
	}
	hubRegistry.Lock()
	hubRegistry.byDB[controlDB] = hub
	hubRegistry.Unlock()
}

func hubFor(controlDB string) *AgentHub {
	hubRegistry.RLock()
	defer hubRegistry.RUnlock()
	return hubRegistry.byDB[controlDB]
}

func (c *Control) hub() *AgentHub {
	if c.Hub == nil {
		c.Hub = NewAgentHub()
		registerHub(c.Settings.ControlDB, c.Hub)
	}
	return c.Hub
}

func (c *Control) CreateAgentRegistration(actor, key, nodeID string) M {
	validIdentity(nodeID)
	code := token(32)
	nowUnix := timestamp()
	path := "/nodes/" + nodeID + "/agent-registration"
	reqBody := M{"node_id": nodeID}
	var out M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, reqBody); out != nil {
			return
		}
		if d.One("SELECT id FROM nodes WHERE id=?", nodeID) == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		d.Exec("DELETE FROM agent_registrations WHERE node_id=? OR expires_at<?", nodeID, nowUnix)
		d.Exec("INSERT INTO agent_registrations(id,node_id,code_hash,expires_at,created_at) VALUES (?,?,?,?,?)", identifier("areg"), nodeID, hashToken(code), nowUnix+agentRegistrationLifetime.Seconds(), now())
		out = M{"node_id": nodeID, "registration_code": code, "expires_at": time.Now().UTC().Add(agentRegistrationLifetime).Format(time.RFC3339Nano)}
		if deploy := bootstrapDeploymentFor(d, nodeID, c.Vault); deploy.Draft.ID == nodeID && deploy.ControlURL != "" {
			out["install_command"] = nodeInstallCommand(deploy.ControlURL, code, deploy.Draft, NodeBootstrapOptions{AnyTLS: deploy.AnyTLS, TrafficInterface: deploy.TrafficInterface, Presets: deploy.Presets}, deploy.Image)
		}
		c.remember(d, actor, key, path, reqBody, out, 201, true)
		audit(d, actor, "create_agent_registration", nodeID, "生成节点单容器注册码")
	})
	return out
}

type agentRegisterInput struct {
	NodeID           string `json:"node_id"`
	RegistrationCode string `json:"registration_code"`
	PublicKey        string `json:"public_key"`
	Version          string `json:"version,omitempty"`
	Capabilities     M      `json:"capabilities,omitempty"`
}

func verifyAgentPeerAddress(peer, expectedAddr string) {
	if peer == "" {
		return
	}
	host := peer
	if h, _, err := net.SplitHostPort(peer); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil {
		fail("AGENT_ORIGIN_REJECTED", "Agent 来源地址无效", 403)
	}
	unmapped := addr.Unmap()
	if !unmapped.IsLoopback() && expectedAddr != "" && unmapped.String() != expectedAddr {
		fail("AGENT_ORIGIN_REJECTED", "Agent 来源地址与节点登记管理地址不符", 403)
	}
}

func expireStaleAgentCommands(d *DB, ts float64) {
	d.Exec("UPDATE agent_commands SET state='failed',error_code='NODE_UNREACHABLE',updated_at=?,lease_until=0 WHERE (state='queued' AND expires_at>0 AND expires_at<?) OR (state='running' AND expires_at>0 AND expires_at<? AND lease_until<?)", now(), ts, ts, ts)
}

func (c *Control) AgentRegister(input M, source string) M {
	var req agentRegisterInput
	decode(canonical(input), &req)
	validIdentity(req.NodeID)
	if len(req.RegistrationCode) < 32 || len(req.RegistrationCode) > 128 || len(req.PublicKey) < 32 || len(req.PublicKey) > 512 || strings.ContainsAny(req.PublicKey, "\r\n\x00") {
		fail("INVALID_REQUEST", "Agent 注册材料无效", 422)
	}
	if req.Version == "" {
		req.Version = "unknown"
	}
	if len(req.Version) > 80 || strings.ContainsAny(req.Version, "\r\n\x00") {
		fail("INVALID_REQUEST", "Agent 版本信息无效", 422)
	}
	if req.Capabilities == nil {
		req.Capabilities = M{}
	}
	subjects := reserveAgentRegisterAttempt(c.Settings, req.NodeID, source)
	agentToken := token(48)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		node := d.One("SELECT id,management_address FROM nodes WHERE id=?", req.NodeID)
		if node == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		verifyAgentPeerAddress(source, str(node["management_address"]))
		row := d.One("SELECT id,expires_at,used_at FROM agent_registrations WHERE node_id=? AND code_hash=?", req.NodeID, hashToken(req.RegistrationCode))
		expires := 0.0
		var err error
		if row != nil {
			expires, err = strconv.ParseFloat(str(row["expires_at"]), 64)
		}
		if row == nil || err != nil || expires < timestamp() || row["used_at"] != nil {
			fail("AGENT_REGISTRATION_INVALID", "Agent 注册码无效或已过期", 409)
		}
		d.Exec("DELETE FROM login_failures WHERE subject IN (?,?)", subjects...)
		d.Exec("UPDATE agent_registrations SET used_at=? WHERE id=?", now(), row["id"])
		d.Exec("INSERT INTO agents(node_id,token_hash,public_key,version,capabilities_json,last_seen,state) VALUES (?,?,?,?,?,?,?) ON CONFLICT(node_id) DO UPDATE SET token_hash=excluded.token_hash,public_key=excluded.public_key,version=excluded.version,capabilities_json=excluded.capabilities_json,last_seen=excluded.last_seen,state='online'", req.NodeID, hashToken(agentToken), req.PublicKey, req.Version, string(canonical(req.Capabilities)), now(), "online")
		if deploy := bootstrapDeploymentFor(d, req.NodeID, c.Vault); deploy.Draft.ID == req.NodeID && deploy.InspectionID == "" {
			id := identifier("njob")
			input := NodeJobInput{Kind: "inspect", Draft: deploy.Draft}
			d.Exec("INSERT INTO node_jobs(id,kind,node_id,state,input_json,created_at,updated_at) VALUES (?,'inspect',?,'queued',?,?,?)", id, req.NodeID, encodeNodeInput(c, input), now(), now())
			d.Exec("UPDATE node_management SET binding_json=json_set(binding_json,'$.bootstrap_inspection_id',?) WHERE node_id=?", id, req.NodeID)
		}
		audit(d, "agent", "agent_register", req.NodeID, "节点内置 sing-box 控制通道注册成功")
	})
	c.hub().resetNode(req.NodeID, true)
	c.hub().NotifyWork()
	return M{"node_id": req.NodeID, "agent_token": agentToken, "control_path": "/api/v1/agent/poll"}
}

func (c *Control) authenticateAgentPeer(tok, peer string) cachedAgentAuth {
	if tok == "" || len(tok) > 256 {
		fail("AGENT_UNAUTHORIZED", "Agent 凭据缺失", 401)
	}
	tokHash := hashToken(tok)
	nowTime := time.Now()
	if cached, ok := c.hub().lookupAgentAuth(tokHash, nowTime); ok {
		verifyAgentPeerAddress(peer, cached.managementAddress)
		return cached
	}
	gen := c.hub().currentAuthGen()
	var row M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row = d.One("SELECT a.node_id,a.last_seen,a.version,n.management_address FROM agents a JOIN nodes n ON n.id=a.node_id WHERE a.token_hash=?", tokHash)
	})
	if row == nil || str(row["node_id"]) == "" {
		fail("AGENT_UNAUTHORIZED", "Agent 凭据无效", 401)
	}
	entry := cachedAgentAuth{
		nodeID:            str(row["node_id"]),
		managementAddress: str(row["management_address"]),
		lastSeen:          str(row["last_seen"]),
		version:           str(row["version"]),
		expires:           nowTime.Add(10 * time.Second),
	}
	c.hub().storeAgentAuth(tokHash, entry, gen)
	verifyAgentPeerAddress(peer, entry.managementAddress)
	return entry
}

func requireCurrentAgent(d *DB, nodeID, tokenHash string) {
	if d.Value("SELECT node_id FROM agents WHERE node_id=? AND token_hash=?", nodeID, tokenHash) == nil {
		fail("AGENT_UNAUTHORIZED", "Agent 凭据已变更", 401)
	}
}
