package sbctl

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"sbctl/contracts"
)

// Follow the contract rather than maintaining a second list of endpoints.
// All requests go through local handlers with a disposable control database.
func TestContractListenerAndSessionBoundaries(t *testing.T) {
	c := testControl(t)
	strictC := testControl(t)
	strictC.Settings.AgentAllowedCIDRs = []string{"127.0.0.1/32"}
	CreateAdmin(c.Settings, "admin", "管理员", "local-regression-only")
	admin, combined, agent, public := AdminOnlyAPI(c), API(c), AgentAPI(c), PublicAPIWithOptions(c.Public, nil)
	strictAgent, strictCombined := AgentAPI(strictC), API(strictC)
	ck, token, login := loginSessionHTTP(t, admin, "admin", "local-regression-only", "")
	if login.Code != 200 || ck == nil || token == "" {
		t.Fatal("could not establish test session")
	}
	placeholder := regexp.MustCompile(`\{[^}]+\}`)
	for template, operations := range mapping(object(contracts.OpenAPI)["paths"]) {
		path := placeholder.ReplaceAllString(template, "item_test")
		for method := range mapping(operations) {
			method = strings.ToUpper(method)
			if method == "PARAMETERS" {
				continue
			}
			t.Run(method+" "+template, func(t *testing.T) {
				checkGate := func(listener string, handler http.Handler, cookie *http.Cookie, origin, csrf string, status int, code string) {
					t.Helper()
					var body any
					if method == "POST" && path == "/api/v1/session" {
						body = M{"login_name": "admin", "password": "local-regression-only"}
					} else if method == "POST" && strings.HasPrefix(path, "/api/v1/agent/") {
						body = M{}
					}
					resp := httpCall(handler, method, path, body, "192.0.2.1:1234", "", origin, csrf, "", cookie)
					if resp.Code != status || (code != "" && object(resp.Body.Bytes())["code"] != code) {
						t.Fatalf("%s: expected %d %s; got %d", listener, status, code, resp.Code)
					}
				}
				checkGate("public", public, nil, "", "", 404, "")
				if strings.HasPrefix(path, "/api/v1/agent/") {
					checkGate("admin", admin, nil, "", "", 404, "")
					// Default mode relies on strong token / registration code authentication.
					if path == "/api/v1/agent/register" || path == "/api/v1/agent/join" {
						checkGate("agent", agent, nil, "", "", 422, "INVALID_REQUEST")
						checkGate("combined", combined, nil, "", "", 422, "INVALID_REQUEST")
					} else {
						checkGate("agent", agent, nil, "", "", 401, "AGENT_UNAUTHORIZED")
						checkGate("combined", combined, nil, "", "", 401, "AGENT_UNAUTHORIZED")
					}
					// Strict IP allowlist mode still blocks unlisted origins at the network gate.
					checkGate("strict-agent", strictAgent, nil, "", "", 403, "AGENT_ORIGIN_REJECTED")
					checkGate("strict-combined", strictCombined, nil, "", "", 403, "AGENT_ORIGIN_REJECTED")
					return
				}
				checkGate("agent", agent, nil, "", "", 404, "")
				for name, handler := range map[string]http.Handler{"admin": admin, "combined": combined} {
					if method == "POST" && path == "/api/v1/session" {
						checkGate(name, handler, nil, "", "", 403, "ORIGIN_REJECTED")
						continue
					}
					checkGate(name, handler, nil, "", "", 401, "UNAUTHENTICATED")
					if method != "GET" {
						checkGate(name, handler, ck, "", token, 403, "ORIGIN_REJECTED")
						checkGate(name, handler, ck, "https://admin.test", "", 403, "CSRF_REJECTED")
					}
				}
			})
		}
	}
}

func TestEnrollmentUsesActualListenerMode(t *testing.T) {
	c := testControl(t)
	CreateAdmin(c.Settings, "admin", "管理员", "local-regression-only")
	ck, token, login := loginSessionHTTP(t, AdminOnlyAPI(c), "admin", "local-regression-only", "")
	if login.Code != 200 {
		t.Fatal("could not establish test session")
	}
	for i, tc := range []struct {
		name, configured, requested, want string
		combined                          bool
	}{
		{"missing", "", "", "", false},
		{"browser_default", "", "https://admin.test", "", false},
		{"configured_admin", "https://ADMIN.test:443/", "", "", false},
		{"configured_private", "http://100.70.0.1:18100", "", "http://100.70.0.1:18100", false},
		{"distinct_port", "", "https://admin.test:18100", "https://admin.test:18100", false},
		{"combined", "", "", "https://admin.test", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c.Settings.AgentControlURL = tc.configured
			handler := AdminOnlyAPI(c)
			if tc.combined {
				handler = API(c)
			}
			draft := draftFor(c)
			draft.ID = "node_" + tc.name
			draft.Connection.Address = fmt.Sprintf("100.70.0.%d", 80+i)
			resp := httpCall(handler, "POST", "/api/v1/nodes/enroll", M{"draft": draft, "control_url": tc.requested}, "", "", "https://admin.test", token, "test-enrollment-"+tc.name, ck)
			if tc.want != "" {
				if resp.Code != 201 || !strings.Contains(str(object(resp.Body.Bytes())["compose_yaml"]), tc.want) {
					t.Fatalf("expected enrollment with Agent endpoint %q; got status %d", tc.want, resp.Code)
				}
				return
			}
			if resp.Code != 422 || object(resp.Body.Bytes())["code"] != "INVALID_REQUEST" {
				t.Fatalf("expected actionable validation error, got status %d", resp.Code)
			}
			transaction(c.Settings.ControlDB, false, func(d *DB) {
				if d.One("SELECT id FROM nodes WHERE id=?", draft.ID) != nil {
					t.Error("invalid enrollment created a node")
				}
			})
		})
	}
}

func TestPasswordLoginFollowsAdminTOTPPolicy(t *testing.T) {
	c := testControl(t)
	pass := "local-regression-only"
	id := CreateAdmin(c.Settings, "admin", "管理员", pass)
	var admin M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		admin = d.One("SELECT id, password_hash FROM admins WHERE id=?", id)
	})
	setup := c.SetupAdminTOTP(id, "totp-login-setup-test", pass, "local")
	code := totpCodeAt(str(setup["secret"]), time.Now().Unix()/totpPeriod)
	c.EnableAdminTOTP(id, "totp-login-enable-test", code, "local")
	expectFault(t, "TOTP_REQUIRED", func() { Login(c.Settings, "admin", pass, "local") })
	// A password check that started before TOTP activation must start over.
	expectFault(t, "LOGIN_FAILED", func() {
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			currentLoginCredentials(d, admin, nil)
		})
	})
	ResetAdminTOTP(c.Settings, "admin")
	ResetAdminPassword(c.Settings, "admin", "changed-test-password")
	// Same for a password check that completed after a reset.
	expectFault(t, "LOGIN_FAILED", func() {
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			currentLoginCredentials(d, admin, nil)
		})
	})
}
