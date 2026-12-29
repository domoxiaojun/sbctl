package sbctl

import (
	"crypto/rand"
	"encoding/base64"
	"strings"

	"github.com/google/uuid"
)

func groupNodes(d *DB, groups []string) []M {
	groups = unique(groups)
	if len(groups) == 0 {
		fail("GRANT_EMPTY", "至少选择一个节点组")
	}
	args := []any{}
	p := []string{}
	for _, s := range groups {
		args = append(args, s)
		p = append(p, "?")
	}
	q := strings.Join(p, ",")
	if len(d.Rows("SELECT id FROM groups WHERE id IN ("+q+")", args...)) != len(groups) {
		fail("GROUP_UNKNOWN", "节点组不存在")
	}
	return d.Rows("SELECT DISTINCT n.* FROM nodes n JOIN group_nodes g ON g.node_id=n.id WHERE g.group_id IN ("+q+") AND n.enabled=1 ORDER BY n.id", args...)
}
func shadowsocksUserKey(method string) string {
	if strings.HasPrefix(method, "2022-") {
		size := 32
		if strings.Contains(method, "128") {
			size = 16
		}
		buf := make([]byte, size)
		_, e := rand.Read(buf)
		check(e)
		return base64.StdEncoding.EncodeToString(buf)
	}
	return token(32)
}

func (c *Control) credential(d *DB, user string, node M, endpoint Endpoint, existing M) {
	if integer(d.Value("SELECT count(*) FROM credentials WHERE node_id=? AND revoked=0", node["id"])) >= maxNodeCredentials {
		fail("NODE_CREDENTIAL_LIMIT", "目标节点已达到有效凭据容量上限", 409)
	}
	var password string
	var u *string
	switch endpoint.Protocol {
	case "tuic":
		password = token(32)
		s := uuid.NewString()
		u = &s
	case "vless", "vmess":
		s := uuid.NewString()
		u = &s
	case "shadowsocks":
		password = shadowsocksUserKey(endpoint.Method)
	default:
		password = token(32)
	}
	if existing != nil {
		password = str(existing["password"])
		u = nullable(str(existing["uuid"]))
	}
	generation := integer(d.Value("SELECT COALESCE(MAX(generation),0)+1 FROM credentials WHERE user_id=? AND node_id=? AND inbound_id=?", user, node["id"], endpoint.InboundID))
	cred := Credential{UserID: user, Protocol: endpoint.Protocol, CredentialID: identifier("cred"), Generation: generation, Password: password, UUID: u, InboundID: endpoint.InboundID}
	cred.Validate()
	d.Exec("INSERT INTO credentials(id,user_id,node_id,inbound_id,protocol,generation,secret_ciphertext,fingerprint) VALUES (?,?,?,?,?,?,?,?)", cred.CredentialID, user, node["id"], endpoint.InboundID, endpoint.Protocol, generation, c.Vault.Encrypt(M{"password": cred.Password, "uuid": cred.UUID}), cred.Fingerprint())
}
func operation(d *DB, kind, user, subject string, nodes []string, priority int) string {
	id := identifier("op")
	d.Exec("INSERT INTO operations VALUES (?,?,?,?,?,?,?)", id, kind, user, subject, "queued", priority, now())
	revision := integer(d.Value("SELECT revision FROM users WHERE id=?", user))
	putMeta(d, "operation-revision:"+id, str(revision))
	// Pre-snapshot unfinished operations also predate this mutation. They must
	// not be mistaken for the new intent when an upgraded worker resumes them.
	d.Exec("INSERT OR IGNORE INTO meta(key,value) SELECT 'operation-revision:'||id,? FROM operations WHERE user_id=? AND id<>? AND state NOT IN ('completed','superseded')", str(revision-1), user, id)
	for _, n := range unique(nodes) {
		d.Exec("INSERT INTO operation_targets VALUES (?,?,?,?,NULL)", id, n, "queued", "等待执行")
		d.Exec("INSERT INTO outbox(id,operation_id,node_id,priority,state,next_attempt_at) VALUES (?,?,?,?,?,?)", identifier("task"), id, n, priority, "queued", timestamp())
	}
	return id
}
func operationCurrent(d *DB, op M) bool {
	revision := d.Value("SELECT value FROM meta WHERE key=?", "operation-revision:"+str(op["id"]))
	// Older operations predate revision snapshots; retain their existing goal checks.
	return revision == nil || integer(revision) == integer(d.Value("SELECT revision FROM users WHERE id=?", op["user_id"]))
}
func audit(d *DB, actor, action, target, summary string) {
	d.Exec("INSERT INTO audit(actor,action,target_id,summary,created_at) VALUES (?,?,?,?,?)", actor, action, target, summary, now())
}
