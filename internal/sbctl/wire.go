package sbctl

import (
	"github.com/google/uuid"
	"unicode/utf8"
)

type Credential struct {
	UserID       string  `json:"user_id"`
	Protocol     string  `json:"protocol"`
	CredentialID string  `json:"credential_id"`
	Generation   int64   `json:"generation"`
	Password     string  `json:"password"`
	UUID         *string `json:"uuid"`
	ExternalSeq  int64   `json:"external_sync_seq,omitempty"`
	InboundID    string  `json:"inbound_id,omitempty"`
}

func (c Credential) authenticationFingerprint() string {
	s := c.Password
	if (c.Protocol == "tuic" || c.Protocol == "vless" || c.Protocol == "vmess") && c.UUID != nil {
		s = *c.UUID
	}
	return hash([]byte(c.Protocol + ":" + s))
}
func (c Credential) Fingerprint() string {
	fp := c.authenticationFingerprint()
	if c.ExternalSeq > 0 {
		return digest(M{"authentication": fp, "credential_id": c.CredentialID, "generation": c.Generation, "external_sync_seq": c.ExternalSeq})
	}
	return fp
}
func (c *Credential) Validate() {
	validIdentity(c.UserID)
	validIdentity(c.CredentialID)
	if c.InboundID != "" {
		validIdentity(c.InboundID)
	}
	if c.Generation < 1 || c.Generation > 1000000 || c.ExternalSeq < 0 || utf8.RuneCountInString(c.Password) > 1024 {
		fail("CREDENTIAL_INVALID", "凭据字段无效")
	}
	switch c.Protocol {
	case "tuic":
		if utf8.RuneCountInString(c.Password) < 1 {
			fail("CREDENTIAL_INVALID", "TUIC 需要密码")
		}
		if c.UUID == nil {
			fail("CREDENTIAL_INVALID", "TUIC 需要 UUID")
		}
		u, e := uuid.Parse(*c.UUID)
		if e != nil {
			fail("CREDENTIAL_INVALID", "UUID 无效")
		}
		s := u.String()
		c.UUID = &s
	case "vless", "vmess":
		if c.UUID == nil {
			fail("CREDENTIAL_INVALID", "需要 UUID")
		}
		u, e := uuid.Parse(*c.UUID)
		if e != nil {
			fail("CREDENTIAL_INVALID", "UUID 无效")
		}
		s := u.String()
		c.UUID = &s
		if c.Password != "" {
			fail("CREDENTIAL_INVALID", "VLESS/VMess 不接受密码字段")
		}
	case "anytls", "trojan", "hysteria2", "shadowsocks":
		if utf8.RuneCountInString(c.Password) < 1 {
			fail("CREDENTIAL_INVALID", "凭据需要密码")
		}
		if c.UUID != nil {
			fail("CREDENTIAL_INVALID", "该协议不接受 UUID")
		}
	default:
		fail("CREDENTIAL_INVALID", "不支持的凭据协议")
	}
}

type NodeRequest struct {
	SchemaVersion int          `json:"schema_version"`
	NodeID        string       `json:"node_id"`
	RequestID     string       `json:"request_id"`
	NodeRevision  int64        `json:"node_revision"`
	TemplateHash  string       `json:"template_hash"`
	EngineBuildID string       `json:"engine_build_id"`
	Users         []Credential `json:"users"`
	Revoked       []string     `json:"revoked_credentials"`
	PayloadHash   string       `json:"payload_hash"`
	Retirement    string       `json:"retiring_inbound_id,omitempty"`
	RetirementJob string       `json:"retirement_job_id,omitempty"`
}

const maxNodeCredentials = 4000

func (r *NodeRequest) Validate() {
	validIdentity(r.NodeID)
	validIdentity(r.RequestID)
	if r.Retirement != "" {
		validIdentity(r.Retirement)
		validIdentity(r.RetirementJob)
	} else if r.RetirementJob != "" {
		fail("REQUEST_INVALID", "退役请求缺少入口")
	}
	if r.SchemaVersion != 1 || r.NodeRevision < 1 || !hashRE.MatchString(r.TemplateHash) || !hashRE.MatchString(r.EngineBuildID) || len(r.Users) > maxNodeCredentials || len(r.Revoked) > 50000 || r.Users == nil || r.Revoked == nil {
		fail("REQUEST_INVALID", "节点请求字段无效")
	}
	revoked := map[string]bool{}
	for _, f := range r.Revoked {
		if revoked[f] || !hashRE.MatchString(f) {
			fail("REQUEST_INVALID", "撤销指纹无效或重复")
		}
		revoked[f] = true
	}
	ids, prints, authentication := map[string]bool{}, map[string]bool{}, map[string]bool{}
	comb := map[string]int{}
	for i := range r.Users {
		c := &r.Users[i]
		c.Validate()
		if r.Retirement != "" && r.Retirement == c.InboundID {
			fail("REQUEST_INVALID", "退役入口仍包含用户凭据")
		}
		fp := c.Fingerprint()
		if ids[c.CredentialID] || prints[fp] || authentication[c.authenticationFingerprint()] || revoked[fp] {
			fail("REQUEST_INVALID", "重复或已撤销凭据")
		}
		ids[c.CredentialID] = true
		prints[fp] = true
		authentication[c.authenticationFingerprint()] = true
		k := c.UserID + ":" + c.Protocol
		if c.InboundID != "" {
			k = c.UserID + ":" + c.InboundID
		}
		comb[k]++
		if comb[k] > 2 {
			fail("REQUEST_INVALID", "同用户同入口凭据代数过多")
		}
	}
}
func (r NodeRequest) ComputedHash() string {
	m := objectTrusted(canonical(r))
	delete(m, "payload_hash")
	return digest(m)
}
func (r *NodeRequest) Seal() { r.Validate(); r.PayloadHash = r.ComputedHash() }
func (r *NodeRequest) Verify() {
	r.Validate()
	if r.PayloadHash != r.ComputedHash() {
		fail("HASH_MISMATCH", "请求摘要不匹配")
	}
}
func parseRequest(v any) NodeRequest {
	var r NodeRequest
	decodeTrusted(canonical(v), &r)
	r.Verify()
	return r
}
