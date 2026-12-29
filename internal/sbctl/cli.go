package sbctl

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sbctl/contracts"
	"strings"
	"time"
)

func ControllerMain(args []string) int {
	return mainBoundary(func(ctx context.Context) {
		if len(args) == 0 {
			args = []string{"serve"}
		}
		cmd, rest := args[0], args[1:]
		switch cmd {
		case "discovery-export":
			f := argsFor(cmd, rest)
			path := f.String("output", "/opt/sbctl/data/discovery/tailscale.json", "")
			parsed(f, rest, 0)
			DiscoveryExport(*path)
			return
		case "version":
			emit(M{"version": Version, "go": runtime.Version()})
			return
		case "help", "--help", "-h":
			fmt.Println("sbctl serve [--listen :8080] [--agent-listen ADDR] [--parallel 4] | subscriptions [--listen :8080] | healthcheck URL | initialize --password-stdin | initialize --password-file PATH | reset-password --password-stdin | reset-password --password-file PATH | reset-totp [--login-name admin] | rotate-key (--new-key PATH | --generate | --recover) | register | import-user NAME GROUP REQUEST_KEY | create-user NAME GROUP | disable-user ID REVISION REASON | enable-user ID REVISION REASON REQUEST_KEY | preview-grants ID REVISION GROUPS | update-grants ID REVISION GROUPS REASON PREVIEW_HASH REQUEST_KEY | worker [--parallel N] | sync [--parallel N] | doctor | compact [--db all|control|traffic] | backup --directory PARENT [--keep N] | restore --from BACKUP --to NEW_DIR --key-file KEY | export-openapi PATH | acceptance --base-url URL --password-file PATH --group GROUP")
			return
		case "healthcheck":
			parsed(argsFor(cmd, rest), rest, 1)
			targetURL := strings.TrimSpace(rest[0])
			if !strings.HasPrefix(targetURL, "http://") && !strings.HasPrefix(targetURL, "https://") {
				fail("CLI_USAGE", "healthcheck 需要 HTTP/HTTPS 地址")
			}
			hcClient := &http.Client{Timeout: 4 * time.Second}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
			check(err)
			resp, err := hcClient.Do(req)
			check(err)
			defer resp.Body.Close()
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			if resp.StatusCode != http.StatusOK {
				fail("HEALTHCHECK_FAILED", fmt.Sprintf("HTTP %d", resp.StatusCode), 503)
			}
			return
		case "restore", "verify-backup":
			f := argsFor(cmd, rest)
			from := f.String("from", "", "")
			dest := f.String("to", "", "")
			key := f.String("key-file", "", "")
			parsed(f, rest, 0)
			if *from == "" || *dest == "" || *key == "" {
				fail("CLI_USAGE", "需要 --from、--to 和 --key-file")
			}
			if cmd == "verify-backup" {
				_, err := fmt.Fprintln(os.Stdout, verifyControllerBackup(*from, *dest, *key))
				check(err)
				return
			}
			restored := restoreController(*from, *dest, *key)
			emit(M{"restored": true, "control_db": restored.ControlDB})
			return
		case "export-openapi":
			if len(rest) != 1 {
				fail("CLI_USAGE", "需要输出文件路径")
			}
			atomicWrite(rest[0], contracts.OpenAPI, 0644)
			return
		case "subscriptions":
			f := argsFor(cmd, rest)
			listen := f.String("listen", ":8080", "")
			parsed(f, rest, 0)
			store := PublicStore{Root: env("SBCTL_PUBLIC_DIR", "/data/subscriptions"), AccessDir: env("SBCTL_ACCESS_DIR", "")}
			defer publicAccessWriter.flushOnce()
			go exportSubscriptionMetrics(ctx, store)
			serving(ctx, *listen, PublicAPIWithOptions(store, parseCommaList(env("SBCTL_TRUSTED_PROXIES", ""))))
			return
		case "acceptance":
			Acceptance(rest)
			return
		}
		s := LoadSettings()
		switch cmd {
		case "backup":
			f := argsFor(cmd, rest)
			parent := f.String("directory", "", "")
			keep := f.Int("keep", 0, "")
			parsed(f, rest, 0)
			if *parent == "" {
				fail("CLI_USAGE", "需要 --directory 备份目录")
			}
			emit(M{"directory": controllerBackup(s, *parent, *keep)})
		case "compact":
			f := argsFor(cmd, rest)
			target := f.String("db", "all", "")
			parsed(f, rest, 0)
			var results []M
			switch *target {
			case "all":
				results = append(results, compactDB(s.ControlDB, "control"), compactDB(s.TrafficDB, "traffic"))
			case "control":
				results = append(results, compactDB(s.ControlDB, "control"))
			case "traffic":
				results = append(results, compactDB(s.TrafficDB, "traffic"))
			default:
				fail("CLI_USAGE", "--db 必须为 all、control 或 traffic")
			}
			emit(M{"compacted": results})
		case "record-backup-verification":
			f := argsFor(cmd, rest)
			parent := f.String("directory", "", "")
			snapshot := f.String("snapshot", "", "")
			keep := f.Int("keep", 0, "")
			parsed(f, rest, 0)
			if *parent == "" || !match(backupSnapshotName, *snapshot) {
				fail("CLI_USAGE", "需要 --directory 和 --snapshot，并从标准输入读取恢复验证凭据")
			}
			recorded := recordBackupVerification(*parent, *snapshot, strings.TrimSpace(string(stdin(4096))), *keep, NewVault(s.KeyFile))
			emit(M{"recorded": recorded})
		case "initialize":
			f := argsFor(cmd, rest)
			name := f.String("login-name", "admin", "")
			fromStdin := f.Bool("password-stdin", false, "")
			file := f.String("password-file", "", "")
			parsed(f, rest, 0)
			if *fromStdin == (*file != "") {
				fail("CLI_USAGE", "选择 --password-stdin 或 --password-file")
			}
			if filepath.Clean(s.ControlDB) == filepath.Clean(s.TrafficDB) {
				fail("CONFIG_INVALID", "控制库与流量库需要不同的文件")
			}
			// Allow an interrupted admin setup to resume, but never synthesize
			// one half of an existing deployment or replace a lost key.
			fresh := !exists(s.ControlDB) && !exists(s.TrafficDB)
			if !fresh {
				preflightControllerDB(s.TrafficDB, "traffic")
				preflightControllerDB(s.ControlDB, "control")
			}
			if fresh && !exists(s.KeyFile) {
				CreateKey(s.KeyFile)
			}
			c := NewControl(s)
			c.initialize(fresh)
			Traffic{s.TrafficDB, s.TrafficSnapshot}.initialize(fresh)
			applyAdminPassword(*file, func(password string) {
				CreateAdmin(s, *name, "管理员", password)
			})
			fmt.Println("管理员与控制库已初始化")
		case "reset-password":
			f := argsFor(cmd, rest)
			name := f.String("login-name", "admin", "")
			fromStdin := f.Bool("password-stdin", false, "")
			file := f.String("password-file", "", "")
			parsed(f, rest, 0)
			if *fromStdin == (*file != "") {
				fail("CLI_USAGE", "选择 --password-stdin 或 --password-file")
			}
			applyAdminPassword(*file, func(password string) {
				ResetAdminPassword(s, *name, password)
			})
			fmt.Println("管理员密码已重置，该账号的全部会话已失效")
		case "reset-totp":
			f := argsFor(cmd, rest)
			name := f.String("login-name", "admin", "")
			parsed(f, rest, 0)
			removed := ResetAdminTOTP(s, *name)
			if removed {
				fmt.Println("已清除管理员两步验证配置")
			} else {
				fmt.Println("该管理员未启用两步验证")
			}
		case "rotate-key":
			f := argsFor(cmd, rest)
			newKey := f.String("new-key", "", "")
			generate := f.Bool("generate", false, "")
			recoverKey := f.Bool("recover", false, "")
			parsed(f, rest, 0)
			if *recoverKey {
				if *generate || *newKey != "" {
					fail("CLI_USAGE", "--recover 不能与其他轮换选项同时使用")
				}
				emit(recoverMasterKey(s))
				return
			}
			emit(RotateMasterKey(s, *newKey, *generate))
		case "ledger-history", "register-replacement-ledger":
			if cmd == "register-replacement-ledger" {
				preflightControllerDB(s.ControlDB, "control")
			}
			t := Traffic{s.TrafficDB, s.TrafficSnapshot}
			t.initialize(false)
			if cmd == "ledger-history" {
				parsed(argsFor(cmd, rest), rest, 1)
				emit(t.LedgerHistory(rest[0]))
				return
			}
			parsed(argsFor(cmd, rest), rest, 3)
			nodeID, previousID, expectedID := rest[0], rest[1], rest[2]
			validIdentity(nodeID)
			validIdentity(previousID)
			validIdentity(expectedID)
			c := NewControl(s)
			c.initialize(false)
			var connection NodeConnection
			transaction(s.ControlDB, false, func(d *DB) {
				node := d.One("SELECT connection_json FROM nodes WHERE id=?", nodeID)
				if node == nil {
					fail("NOT_FOUND", "节点不存在", 404)
				}
				connection = parseConnection(object([]byte(str(node["connection_json"]))))
			})
			var snapshot Snapshot
			decode(canonical((AgentTransport{Control: c}).Call(connection, nil, true)), &snapshot)
			if snapshot.LedgerID != expectedID {
				fail("LEDGER_CHANGED", "节点控制通道返回的账本身份与指定的新身份不一致")
			}
			t.RegisterReplacement(nodeID, previousID, snapshot)
			emit(M{"node_id": nodeID, "previous_ledger_id": previousID, "ledger_id": expectedID})
		default:
			runControlCommand(ctx, s, cmd, rest)
		}
	})
}
