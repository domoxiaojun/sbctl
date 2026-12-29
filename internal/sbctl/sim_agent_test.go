package sbctl

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Engine interface {
	Check(string)
	Restart()
	Stop()
	Runtime() Runtime
	Verify(NodeRequest, *NodeRequest)
}

type Agent struct {
	Settings NodeSettings
	Engine   Engine
	DBPath   string
}

func NewAgent(s NodeSettings, e Engine) *Agent {
	s.Endpoints = normalizeEndpoints(s.Endpoints)
	return &Agent{s, e, filepath.Join(s.StateDir, "node.db")}
}
func (a *Agent) Initialize() {
	if !exists(a.DBPath) && exists(filepath.Join(a.Settings.SafetyDir, "manifest")) {
		fail("NODE_STATE_LOST", "安全状态库缺失但存在旧启动清单，拒绝重建")
	}
	check(os.MkdirAll(a.Settings.StateDir, 0700))
	a.migrateGuardManifest()
	initialize(a.DBPath, "node")
	transaction(a.DBPath, true, func(d *DB) {
		d.Exec("UPDATE requests SET state='superseded' WHERE revision<(SELECT max(revision) FROM requests) AND state NOT IN ('verified','superseded')")
	})
}

func (a *Agent) migrateGuardManifest() {
	if !exists(filepath.Join(a.Settings.SafetyDir, "manifest")) {
		return
	}
	unlock := a.Lock()
	defer unlock()
	path := filepath.Join(a.Settings.SafetyDir, "manifest")
	if !exists(path) {
		return
	}
	lines := strings.Split(string(read(path)), "\n")
	if len(lines) < 4 || (lines[1] != "2" && !hashRE.MatchString(lines[1])) {
		return
	}
	if lines[0] != "allowed" && lines[0] != "blocked" {
		return
	}
	if rev, err := strconv.ParseInt(lines[2], 10, 64); err != nil || rev < 0 {
		return
	}
	writeSafety(a.Settings, path, []byte(fmt.Sprintf("%s\n2\n%s\n", lines[0], lines[2])))
}
func (a *Agent) Lock() func() {
	return fileLock(filepath.Join(a.Settings.StateDir, "security.lock"), 60*time.Second)
}
func (a *Agent) Guard(allow bool, _ string, revision int64) {
	state := "blocked"
	if allow {
		state = "allowed"
	}
	path := filepath.Join(a.Settings.SafetyDir, "manifest")
	writeSafety(a.Settings, path, []byte(fmt.Sprintf("%s\n2\n%d\n", state, revision)))
}
func (a *Agent) Probes() []Credential {
	return []Credential{}
}

func (a *Agent) Render(r NodeRequest) []byte {
	data := read(a.Settings.TemplateFile)
	if hash(data) != a.Settings.TemplateHash {
		fail("TEMPLATE_MISMATCH", "本机模板摘要不匹配")
	}
	t := object(data)
	tags := map[string]Endpoint{}
	for _, e := range a.Settings.Endpoints {
		tags[e.Tag] = e
	}
	usersByTag := map[string][]Credential{}
	for _, c := range r.Users {
		ep, ok := credentialEndpoint(a.Settings.Endpoints, c)
		if !ok {
			fail("CREDENTIAL_BINDING", "凭据未绑定到有效入口", 409)
		}
		usersByTag[ep.Tag] = append(usersByTag[ep.Tag], c)
	}
	found := map[string]bool{}
	for _, value := range array(t["inbounds"]) {
		i := mapping(value)
		tag := str(i["tag"])
		ep, ok := tags[tag]
		if !ok {
			continue
		}
		if i["type"] != ep.Protocol || found[tag] {
			fail("TEMPLATE_INVALID", "受管入口类型或标签不匹配")
		}
		found[tag] = true
		users := []M{}
		for _, fixed := range array(i["users"]) {
			m := mapping(fixed)
			if str(m["name"]) == "sys_probe" {
				continue
			}
			users = append(users, m)
		}
		for _, c := range usersByTag[tag] {
			for _, fixed := range users {
				uuidConflict := (c.Protocol == "tuic" || c.Protocol == "vless" || c.Protocol == "vmess") && c.UUID != nil && strings.EqualFold(str(fixed["uuid"]), *c.UUID)
				pwConflict := (c.Protocol == "anytls" || c.Protocol == "tuic" || c.Protocol == "trojan" || c.Protocol == "hysteria2" || c.Protocol == "shadowsocks") && c.Password != "" && str(fixed["password"]) == c.Password
				if uuidConflict || pwConflict {
					fail("CREDENTIAL_CONFLICT", "凭据与节点保留用户冲突")
				}
			}
			u := M{"name": c.UserID}
			switch c.Protocol {
			case "tuic":
				u["password"] = c.Password
				if c.UUID != nil {
					u["uuid"] = c.UUID
				}
			case "vless":
				if c.UUID != nil {
					u["uuid"] = c.UUID
				}
				if ep.Flow != "" {
					u["flow"] = ep.Flow
				}
			case "vmess":
				if c.UUID != nil {
					u["uuid"] = c.UUID
				}
				u["alterId"] = 0
			default:
				u["password"] = c.Password
			}
			users = append(users, u)
		}
		if len(users) == 0 && ep.Protocol == "shadowsocks" && !strings.HasPrefix(str(i["method"]), "2022-") && str(i["password"]) == "" {
			i["managed"] = true
		}
		i["users"] = users
	}
	if len(found) != len(tags) {
		fail("TEMPLATE_INVALID", "模板缺少已登记入口")
	}
	excludedUsers := []string{}
	for _, c := range r.Users {
		excludedUsers = append(excludedUsers, c.UserID)
	}
	configureStatistics(t, unique(excludedUsers))
	return append(canonical(t), '\n')
}
