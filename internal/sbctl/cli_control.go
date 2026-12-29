package sbctl

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

func runControlCommand(ctx context.Context, s Settings, cmd string, rest []string) {
	if cmd == "serve" || cmd == "worker" || cmd == "sync" {
		preflightControllerDB(s.TrafficDB, "traffic")
	}
	c := NewControl(s)
	c.initialize(false)
	switch cmd {
	case "serve":
		f := argsFor(cmd, rest)
		listen := f.String("listen", ":8080", "")
		agentListen := f.String("agent-listen", "", "")
		parallel := f.Int("parallel", 4, "")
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
		t.setConnectionRetention(s.connectionRetentionDays())
		_ = c.Doctor()
		c.Settings.AgentListen = agentAddr
		c.connectionGeo = loadConnectionGeo(s)
		defer c.connectionGeo.close()
		serveCtx, serveCancel := context.WithCancel(ctx)
		var workerWG sync.WaitGroup
		defer workerWG.Wait()
		defer serveCancel()
		stopTelemetryExport := c.hub().startTelemetryExport(serveCtx, t, 2*time.Second)
		defer func() { _ = Attempt(stopTelemetryExport) }()
		workerWG.Add(1)
		go func() {
			defer workerWG.Done()
			defer recoverRuntimePanic("connection_retention")
			t.maintainConnectionRetention(serveCtx, s.connectionRetentionDays(), s.maxConnectionRows())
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
				defer recoverRuntimePanic("admin_http")
				errCh <- Attempt(func() { serving(serveCtx, *listen, AdminOnlyAPI(c)) })
				serveCancel()
			}()
			go func() {
				defer httpWG.Done()
				defer recoverRuntimePanic("agent_http")
				errCh <- Attempt(func() { servingWithRetry(serveCtx, agentAddr, AgentAPI(c), 30, time.Second) })
				serveCancel()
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
		parallel := f.Int("parallel", 4, "")
		parsed(f, rest, 0)
		if *parallel < 1 || *parallel > 32 {
			fail("CLI_USAGE", "并行数必须在 1 到 32 之间")
		}
		t := Traffic{s.TrafficDB, s.TrafficSnapshot}
		t.initialize(false)
		t.setConnectionRetention(s.connectionRetentionDays())
		var syncWG sync.WaitGroup
		syncWG.Add(1)
		go func() {
			defer syncWG.Done()
			defer recoverRuntimePanic("sync_retention")
			t.maintainConnectionRetention(ctx, s.connectionRetentionDays(), s.maxConnectionRows())
		}()
		defer syncWG.Wait()
		tr := AgentTransport{Control: c}
		for {
			var nodes []any
			_ = Attempt(func() { nodes = array(object(read(s.InventoryFile))["nodes"]) })
			SyncNodes(ctx, t, tr, nodes, *parallel)
			if stopped(ctx, time.Duration(s.SyncSeconds)*time.Second) {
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
		rev := integer(rest[1])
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
		parallel := f.Int("parallel", 4, "")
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
