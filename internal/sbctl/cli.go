package sbctl

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sbctl/contracts"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

func stdin(limit int) []byte {
	b, e := io.ReadAll(io.LimitReader(os.Stdin, int64(limit+1)))
	check(e)
	if len(b) > limit {
		fail("INPUT_TOO_LARGE", "输入超过大小限制")
	}
	return b
}

// Persist the private output before committing a password change. If the
// process dies in between, an unused file may remain, but an already committed
// password is never lost. Retry with a new path after checking the account.
func applyAdminPassword(path string, apply func(string)) {
	if path == "" {
		apply(strings.TrimRight(string(stdin(8192)), "\r\n"))
		return
	}
	parent := filepath.Dir(path)
	check(os.MkdirAll(parent, 0700))
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if os.IsExist(err) {
		fail("PASSWORD_FILE_EXISTS", "密码文件已存在，请指定新的路径")
	}
	check(err)
	defer f.Close()
	created, err := f.Stat()
	check(err)
	applied := false
	defer func() {
		if !applied {
			if current, err := os.Lstat(path); err == nil && os.SameFile(created, current) {
				_ = os.Remove(path)
			}
		}
	}()
	password := token(24)
	_, err = f.WriteString(password + "\n")
	check(err)
	check(f.Sync())
	check(f.Close())
	syncBackupDir(parent)
	apply(password)
	applied = true
}

func emit(v any) { _, e := os.Stdout.Write(append(canonical(v), '\n')); check(e) }
func argsFor(name string, args []string) *flag.FlagSet {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	return f
}
func parsed(f *flag.FlagSet, args []string, n int) {
	if err := f.Parse(args); err != nil || f.NArg() != n {
		fail("CLI_USAGE", "命令参数无效，请运行 help")
	}
}
func stopped(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return true
	case <-timer.C:
		return false
	}
}
func serving(ctx context.Context, address string, handler http.Handler) {
	servingWithRetry(ctx, address, handler, 1, 0)
}

func listenWithRetry(ctx context.Context, address string, attempts int, delay time.Duration) net.Listener {
	if attempts < 1 {
		attempts = 1
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		ln, err := net.Listen("tcp", address)
		if err == nil {
			return ln
		}
		lastErr = err
		if i+1 < attempts && stopped(ctx, delay) {
			break
		}
	}
	check(lastErr)
	return nil
}

func servingWithRetry(ctx context.Context, address string, handler http.Handler, attempts int, delay time.Duration) {
	ln := listenWithRetry(ctx, address, attempts, delay)
	server := &http.Server{Addr: address, Handler: handler, BaseContext: func(net.Listener) context.Context { return ctx }, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
	done := make(chan struct{})
	stoppedServing := make(chan struct{})
	go func() {
		defer close(stoppedServing)
		select {
		case <-ctx.Done():
			shutdown, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			_ = server.Shutdown(shutdown)
		case <-done:
		}
	}()
	err := server.Serve(ln)
	close(done)
	<-stoppedServing
	if err != nil && err != http.ErrServerClosed {
		check(err)
	}
}

func ControllerMain(args []string) int {
	return mainBoundary(func(ctx context.Context) {
		if len(args) == 0 {
			args = []string{"serve"}
		}
		cmd, rest := args[0], args[1:]
		switch cmd {
		case "version":
			emit(M{"version": Version, "go": runtime.Version()})
			return
		case "help", "--help", "-h":
			fmt.Println("sbctl serve [--listen :8080] [--agent-listen ADDR] [--parallel 4] | subscriptions [--listen :8080] | updater [--listen 127.0.0.1:18109] --compose-file PATH --env-file PATH --ready-url URL | healthcheck URL | initialize --password-stdin | initialize --password-file PATH | reset-password --password-stdin | reset-password --password-file PATH | reset-totp [--login-name admin] | rotate-key (--new-key PATH | --generate | --recover) | register | import-user NAME GROUP REQUEST_KEY | create-user NAME GROUP | disable-user ID REVISION REASON | enable-user ID REVISION REASON REQUEST_KEY | preview-grants ID REVISION GROUPS | update-grants ID REVISION GROUPS REASON PREVIEW_HASH REQUEST_KEY | worker [--parallel N] | sync [--parallel N] | doctor | compact [--db all|control|traffic] | backup --directory PARENT [--keep N] | restore --from BACKUP --to NEW_DIR --key-file KEY | export-openapi PATH | acceptance --base-url URL --password-file PATH --group GROUP")
			return
		case "updater":
			f := argsFor(cmd, rest)
			listen := f.String("listen", "127.0.0.1:18109", "")
			composeFile := f.String("compose-file", "/opt/sbctl/compose.yaml", "")
			envFile := f.String("env-file", "/opt/sbctl/.env", "")
			readyURL := f.String("ready-url", "http://127.0.0.1:18100/readyz", "")
			projectDir := f.String("project-dir", "", "")
			parsed(f, rest, 0)
			host, _, err := net.SplitHostPort(strings.TrimSpace(*listen))
			if err != nil {
				fail("CLI_USAGE", "--listen 必须为有效的 host:port 回环地址")
			}
			if !strings.EqualFold(host, "localhost") {
				addr, parseErr := netip.ParseAddr(host)
				if parseErr != nil || !addr.Unmap().IsLoopback() {
					fail("CONFIG_INVALID", "安全策略要求 sbctl updater 仅监听回环地址 (127.0.0.1 / ::1)")
				}
			}
			secret := strings.TrimSpace(os.Getenv("SBCTL_UPDATER_SECRET"))
			if len(secret) < 24 {
				fail("CONFIG_INVALID", "请设置至少 24 字符的 SBCTL_UPDATER_SECRET 环境变量")
			}
			var composeFiles []string
			for _, part := range strings.Split(*composeFile, ",") {
				if p := strings.TrimSpace(part); p != "" {
					composeFiles = append(composeFiles, p)
				}
			}
			primaryCompose := ""
			if len(composeFiles) > 0 {
				primaryCompose = composeFiles[0]
			}
			cfg := UpdaterDaemonConfig{
				ListenAddr:   strings.TrimSpace(*listen),
				Secret:       secret,
				ComposeFile:  primaryCompose,
				ComposeFiles: composeFiles,
				EnvFile:      strings.TrimSpace(*envFile),
				ReadyURL:     strings.TrimSpace(*readyURL),
				ProjectDir:   strings.TrimSpace(*projectDir),
			}
			serving(ctx, cfg.ListenAddr, NewUpdaterHandler(cfg, nil))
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
			releaseRunLock, ok := tryExclusiveFileLock(s.ControlDB + ".controller.run.lock")
			if !ok {
				fail("CONTROLLER_RUNNING", "检测到主控服务正在运行，请先停止 sbctl serve/worker 后再执行离线数据库压缩", 409)
			}
			defer releaseRunLock()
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
			if cmd == "serve" || cmd == "worker" || cmd == "sync" {
				preflightControllerDB(s.TrafficDB, "traffic")
			}
			c := NewControl(s)
			c.initialize(false)
			switch cmd {
			case "serve":
				releaseRunLock := sharedFileLock(s.ControlDB + ".controller.run.lock")
				defer releaseRunLock()
				f := argsFor(cmd, rest)
				listen := f.String("listen", ":8080", "")
				agentListen := f.String("agent-listen", "", "")
				parallel := f.Int("parallel", 12, "")
				embeddedWorker := f.Bool("embedded-worker", true, "")
				parsed(f, rest, 0)
				if *parallel < 1 || *parallel > 32 {
					fail("CLI_USAGE", "并行数必须在 1 到 32 之间")
				}
				agentAddr := strings.TrimSpace(*agentListen)
				if agentAddr == "" {
					agentAddr = strings.TrimSpace(env("SBCTL_AGENT_LISTEN", s.AgentListen))
				}
				if agentAddr != "" {
					if _, _, err := net.SplitHostPort(agentAddr); err != nil {
						fail("CLI_USAGE", "agent-listen 必须为有效的 host:port 地址")
					}
				}
				t := Traffic{s.TrafficDB, s.TrafficSnapshot}
				t.initialize(false)
				effectiveRetention := c.effectiveConnectionRetentionDays()
				t.setConnectionRetention(effectiveRetention)
				_ = c.Doctor()
				c.swapGeo(loadConnectionGeo(s))
				defer c.closeGeo()
				serveCtx, serveCancel := context.WithCancel(ctx)
				var workerWG sync.WaitGroup
				defer workerWG.Wait()
				defer serveCancel()
				stopTelemetryExport := c.hub().startTelemetryExport(serveCtx, t, 30*time.Second)
				defer func() { _ = Attempt(stopTelemetryExport) }()
				workerWG.Add(1)
				go func() {
					defer workerWG.Done()
					defer recoverRuntimePanic("connection_retention")
					t.maintainConnectionRetention(serveCtx, effectiveRetention, s.maxConnectionRows())
				}()
				if *embeddedWorker {
					w := NewWorker(c, nil)
					w.ExportInventory()
					workerWG.Add(1)
					go func() {
						defer workerWG.Done()
						defer recoverRuntimePanic("worker")
						w.Run(serveCtx, *parallel)
					}()
				}
				if agentAddr == "" {
					serving(serveCtx, *listen, API(c))
				} else {
					errCh := make(chan error, 2)
					var httpWG sync.WaitGroup
					httpWG.Add(2)
					go func() {
						defer httpWG.Done()
						defer serveCancel()
						defer func() {
							if r := recover(); r != nil {
								recordRuntimePanic("admin_http", r)
								errCh <- fmt.Errorf("admin_http panic: %v", r)
							}
						}()
						errCh <- Attempt(func() { serving(serveCtx, *listen, AdminOnlyAPI(c)) })
					}()
					go func() {
						defer httpWG.Done()
						defer serveCancel()
						defer func() {
							if r := recover(); r != nil {
								recordRuntimePanic("agent_http", r)
								errCh <- fmt.Errorf("agent_http panic: %v", r)
							}
						}()
						errCh <- Attempt(func() { servingWithRetry(serveCtx, agentAddr, AgentAPI(c), 30, time.Second) })
					}()
					httpWG.Wait()
					close(errCh)
					for err := range errCh {
						if err != nil {
							check(err)
						}
					}
				}
				serveCancel()
				workerWG.Wait()
			case "sync":
				f := argsFor(cmd, rest)
				parallel := f.Int("parallel", 12, "")
				parsed(f, rest, 0)
				if *parallel < 1 || *parallel > 32 {
					fail("CLI_USAGE", "并行数必须在 1 到 32 之间")
				}
				t := Traffic{s.TrafficDB, s.TrafficSnapshot}
				t.initialize(false)
				effectiveRetention := c.effectiveConnectionRetentionDays()
				t.setConnectionRetention(effectiveRetention)
				syncCtx, syncCancel := context.WithCancel(ctx)
				var syncWG sync.WaitGroup
				defer syncWG.Wait()
				defer syncCancel()
				syncWG.Add(1)
				go func() {
					defer syncWG.Done()
					defer recoverRuntimePanic("sync_retention")
					t.maintainConnectionRetention(syncCtx, effectiveRetention, s.maxConnectionRows())
				}()
				tr := AgentTransport{Control: c, Ctx: syncCtx}
				for {
					var nodes []any
					_ = Attempt(func() { nodes = array(object(read(s.InventoryFile))["nodes"]) })
					SyncNodes(syncCtx, t, tr, nodes, *parallel)
					if stopped(syncCtx, time.Duration(s.SyncSeconds)*time.Second) {
						return
					}
				}
			case "doctor":
				emit(c.Doctor())
			case "register":
				c.Register(object(stdin(65536)))
				fmt.Println("节点已登记")
			case "create-user":
				if len(rest) != 2 {
					fail("CLI_USAGE", "需要名称和节点组")
				}
				emit(c.CreateUser("maintenance", token(24), CreateUser{DisplayName: rest[0], GroupIDs: []string{rest[1]}}, nil))
			case "import-user":
				if len(rest) != 3 {
					fail("CLI_USAGE", "需要名称、节点组和请求标识")
				}
				emit(c.CreateUser("maintenance", rest[2], CreateUser{DisplayName: rest[0], GroupIDs: []string{rest[1]}, Note: "保留现有代理凭据接管"}, object(stdin(65536))))
			case "disable-user":
				if len(rest) != 3 {
					fail("CLI_USAGE", "需要用户标识、版本及原因")
				}
				rev, err := strconv.ParseInt(rest[1], 10, 64)
				if err != nil || rev < 0 {
					fail("CLI_USAGE", "用户版本必须为非负整数")
				}
				emit(c.DisableUser("maintenance", token(24), rest[0], DisableUser{&rev, rest[2]}))
			case "enable-user":
				if len(rest) != 4 {
					fail("CLI_USAGE", "需要用户标识、版本、原因和请求标识；重试沿用原请求标识")
				}
				rev, err := strconv.ParseInt(rest[1], 10, 64)
				if err != nil || rev < 0 {
					fail("CLI_USAGE", "用户版本必须为非负整数")
				}
				emit(c.EnableUser("maintenance", rest[3], rest[0], EnableUser{&rev, rest[2]}))
			case "preview-grants", "update-grants":
				expected := 3
				if cmd == "update-grants" {
					expected = 6
				}
				if len(rest) != expected {
					fail("CLI_USAGE", "预览需要用户标识、版本和逗号分隔节点组；提交另需原因、预览摘要和固定请求标识")
				}
				rev, err := strconv.ParseInt(rest[1], 10, 64)
				if err != nil || rev < 0 {
					fail("CLI_USAGE", "用户版本必须为非负整数")
				}
				selection := GrantSelection{Revision: &rev, GroupIDs: parseGrantGroups(rest[2])}
				if cmd == "preview-grants" {
					emit(c.PreviewGrants(rest[0], selection))
				} else {
					emit(c.UpdateGrants("maintenance", rest[5], rest[0], UpdateGrants{selection, rest[3], rest[4]}))
				}
			case "worker":
				f := argsFor(cmd, rest)
				parallel := f.Int("parallel", 12, "")
				parsed(f, rest, 0)
				if *parallel < 1 || *parallel > 32 {
					fail("CLI_USAGE", "并行数必须在 1 到 32 之间")
				}
				w := NewWorker(c, nil)
				w.ExportInventory()
				w.Run(ctx, *parallel)
			default:
				fail("CLI_USAGE", "未知命令，请运行 help")
			}
		}
	})
}

func mainBoundary(fn func(context.Context)) int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := Attempt(func() { fn(ctx) }); err != nil {
		f := PublicFault(err)
		fmt.Fprintln(os.Stderr, f.Code+": "+f.Message)
		return 1
	}
	return 0
}
