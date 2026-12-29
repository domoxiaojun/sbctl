package sbctl

import (
	"net/netip"
	"strings"
)

// Argon2id uses substantial memory. Limit concurrent hashes independently of
// the database-backed attempt budget, which is shared by API processes.
var loginSlots = make(chan struct{}, 2)

// Attempts are counted in a 15 minute window against three budgets. One source
// can spend only its own allowance on an account, so guessing from one address
// cannot lock the administrator out of every other address. The account-wide
// ceiling still bounds guessing that is spread over many sources.
const (
	loginWindow       = 900
	loginPairLimit    = 10
	loginSourceLimit  = 30
	loginAccountLimit = 100
)

// loginSource groups an IPv6 client with its /64, which a single subscriber controls.
func loginSource(client string) string {
	a, err := netip.ParseAddr(client)
	if err != nil {
		return client
	}
	if a = a.Unmap(); a.Is6() {
		if p, err := a.WithZone("").Prefix(64); err == nil {
			return p.String()
		}
	}
	return a.String()
}

type rateBudget struct {
	subject string
	limit   int64
}

func reserveRateBudgets(s Settings, budgets []rateBudget, errCode, errMsg string) []any {
	subjects := make([]any, 0, len(budgets))
	ts := timestamp()
	transaction(s.ControlDB, true, func(d *DB) {
		d.Exec("DELETE FROM login_failures WHERE attempted_at<?", ts-loginWindow)
		for _, b := range budgets {
			if integer(d.Value("SELECT count(*) FROM login_failures WHERE subject=?", b.subject)) >= b.limit {
				fail(errCode, errMsg, 429)
			}
		}
		// Reserve before hashing so parallel requests cannot all pass the same limit.
		for _, b := range budgets {
			d.Exec("INSERT INTO login_failures VALUES (?,?)", b.subject, ts)
		}
	})
	for _, b := range budgets {
		subjects = append(subjects, b.subject)
	}
	return subjects
}

func reserveLoginAttempt(s Settings, name, client string) []any {
	source := loginSource(client)
	return reserveRateBudgets(s, []rateBudget{
		{hash([]byte("login-pair:" + name + "\x00" + source)), loginPairLimit},
		{hash([]byte("login-source:" + source)), loginSourceLimit},
		{hash([]byte("login-account:" + name)), loginAccountLimit},
	}, "LOGIN_RATE_LIMIT", "登录尝试过多，请稍后再试")
}

func reserveAgentRegisterAttempt(s Settings, nodeID, client string) []any {
	source := loginSource(client)
	return reserveRateBudgets(s, []rateBudget{
		{hash([]byte("agent-reg-source:" + source)), 20},
		{hash([]byte("agent-reg-node:" + nodeID)), 20},
	}, "AGENT_RATE_LIMIT", "Agent 注册尝试过多，请稍后再试")
}

// reserveSensitiveAuthAttempt bounds authenticated password / TOTP checks per
// source IP and account-wide so a stolen session rotating IPs cannot brute-force
// 6-digit TOTP codes or the current administrator password.
func reserveSensitiveAuthAttempt(s Settings, adminID, action, client string) []any {
	source := loginSource(client)
	return reserveRateBudgets(s, []rateBudget{
		{hash([]byte("auth-pair:" + action + "\x00" + adminID + "\x00" + source)), 10},
		{hash([]byte("auth-account:" + action + "\x00" + adminID)), 20},
	}, "AUTH_RATE_LIMIT", "安全校验尝试过多，请稍后再试")
}

func checkAccountTOTPLimit(s Settings, adminID string) string {
	subj := hash([]byte("totp-account:" + adminID))
	ts := timestamp()
	transaction(s.ControlDB, false, func(d *DB) {
		if integer(d.Value("SELECT count(*) FROM login_failures WHERE subject=? AND attempted_at>=?", subj, ts-loginWindow)) >= 15 {
			fail("LOGIN_RATE_LIMIT", "两步验证尝试过多，请稍后再试", 429)
		}
	})
	return subj
}

func recordAccountTOTPFailure(s Settings, subj string) {
	ts := timestamp()
	transaction(s.ControlDB, true, func(d *DB) {
		d.Exec("DELETE FROM login_failures WHERE attempted_at<?", ts-loginWindow)
		d.Exec("INSERT INTO login_failures VALUES (?,?)", subj, ts)
	})
}

func clearFailureSubjects(d *DB, subjects ...any) {
	if len(subjects) == 0 {
		return
	}
	ph := make([]string, len(subjects))
	for i := range subjects {
		ph[i] = "?"
	}
	d.Exec("DELETE FROM login_failures WHERE subject IN ("+strings.Join(ph, ",")+")", subjects...)
}
