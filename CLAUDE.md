# CLAUDE.md

This file provides guidance to AI coding assistants (Claude Code, Codex, Antigravity, etc.) working in this repository.

## 项目定位

`sbctl` 是自托管的 sing-box 多节点集群控制端：Go 单二进制主控（`cmd/sbctl`）+ React 19 控制台（`web/`）+ 受管 VPS 上的零 SSH 单容器自研 `sing-box`（内嵌 `sbctlagent`）。源码仓库与 GHCR 镜像均公开，镜像支持匿名拉取。

> **不要在此文件或公开文档中写入个人生产主机名、真实站点域名、IP、密码或令牌。** 当前版本号以 `internal/sbctl/common.go` 为唯一事实源，配套默认节点镜像以 `internal/sbctl/node_bootstrap.go` 为唯一事实源，变更历史见 `CHANGELOG.md`，当前排期见 `docs/ROADMAP.md`。

## 常用命令

仓库根目录（Go 版本见 `go.mod`）：

```sh
make map                  # 文件或模块归属变化后更新结构树
make map-check            # 全库 300 行上限、结构树、文档链接与模块同步
make test                 # go test ./...
make check                # go vet ./... + go test -race ./...（CI 必过项）
make script-check         # shellcheck + preflight + release-gate + version-check
make web-check            # 前端 api:check + test + lint + typecheck + build
make check-all            # Go + Web + 脚本 + 版本号一致性全量本地门禁
make version-check        # 校验多处版本号是否同步
make bump VERSION=vX.Y.Z  # 同步更新全仓版本号
make build-linux          # 生成 dist/linux-{amd64,arm64}/sbctl（CGO_ENABLED=0）
go test ./internal/sbctl -run '^TestName$' -count=1 -v
go run ./cmd/sbctl help
go run ./cmd/sbctl export-openapi /tmp/openapi.json
```

前端目录 `web/`（Node 版本见 `.node-version`，pnpm 版本见 `web/package.json` 的 `packageManager`）。若本机 PATH 缺少对应 pnpm，使用 `npm exec --yes --package=pnpm@12.29.0 -- pnpm <命令>`：

```sh
pnpm install --frozen-lockfile
pnpm dev                  # http://127.0.0.1:5186（演示数据，无需后端）
pnpm api:check            # 检查生成类型与 contracts/openapi.json 是否一致
pnpm api:generate         # 契约变更后重新生成 src/api/generated/ 中的类型入口和分片
pnpm test                 # vitest（tests/**/*.test.ts，node 环境）
pnpm lint && pnpm typecheck
pnpm build                # theme:check + typecheck + vite build + 生产包演示隔离检查
pnpm e2e                  # Playwright（先 build 且安装 chromium；自启 15186/14186 端口，截图写入 test-results/）
```

测试全部使用临时目录中的内嵌 SQLite 与内存模拟器（`fakeTransport`、`fakeEngine`、`sim_*_test.go`），**不需要也不应在本机运行 Docker、安装数据库或连接真实 VPS**；容器镜像仅在 CI 或 Linux 服务器构建。

## 架构摘要

详细拓扑与数据流见 `docs/ARCHITECTURE.md`。

- **主控双容器（`ops/controller/compose.yaml`）**：
  - `api`（`sbctl serve`）：管理 API、前端静态资源、内嵌后台 `Worker`、`AgentHub` 内存唤醒与 SSE 实时流（`/readyz`、`/api/v1/system/{health,backup}`、`/metrics`）。
  - `subscriptions`（`sbctl subscriptions`）：只读公开订阅分发，不接触控制库与主密钥（`/healthz`）。
  - 不内置 Nginx/Caddy，由外部 1Panel/OpenResty 等提供 HTTPS 反代。
- **零 SSH 主动 Agent 通道**：受管 `sing-box` 容器通过公网 HTTPS（按 `agent_allowed_cidrs` 白名单与节点登记 IP 双重校验，亦兼容可选私网/Tailscale）主动长连接 `/api/v1/agent/{register,poll,receipt,telemetry}`。无 SSH 回退通道。
- **热重载与七协议矩阵**：纯用户凭据变更优先内存增量更新；端口/协议/配置片段变更先持久化流量再热替换 `Box` 并在失败时回滚。授权、订阅、路由覆盖与探针按稳定 `inbound_id` 绑定，新增协议需同步更新 `protocol_endpoint.go`、`grant_selection.go` 与 `contracts/openapi.json`。

## 关键代码约定

- **错误处理（panic / Attempt 模式）**：`fail(code, message, status)` 抛出 `*Fault`，`check(err)` 抛出原始错误；`Attempt(fn)` 是操作边界，将它们还原为 `error`（不吞运行时 panic）。HTTP 层 `protect` 将 `Fault` 转为 `{code, message}`，其余错误统一返回 503 `SERVICE_ERROR`。新代码沿用此约定，不要混用局部返回 `error` 风格。
- **数据库**：`transaction(path, write, fn)` 使用带活跃引用计数安全驱逐的连接池（`pooledDB`）并校验 `schema_version`；`DB.Rows/One/Value` 返回 `M`（`map[string]any`），用 `str`/`integer`/`boolean`/`mapping`/`array` 取值。生产二进制仅嵌入 `schema/control.sql` 与 `schema/traffic.sql`（测试模拟夹具 `schema/node.sql`、`schema/ledger.sql` 隔离在 `sim_*_test.go`），增量表变更通过 `database_migrations.go` 的 `schemaMigrations` 管理。
- **时区与静态运行**：`common.go` 嵌入 `_ "time/tzdata"`，保障无宿主机 zoneinfo 时仍可解析非 UTC 账期时区。
- **变更安全边界**：变更型管理 API 均要求会话 Cookie + `Origin` 白名单 + `X-CSRF-Token` + `Idempotency-Key`（16–128 位）；`Control.replay`/`remember` 在同事务实现幂等；并发保护靠 `revision`/`version`，冲突返回 409 `STALE_REVISION`；TOTP（RFC 6238）与恢复码保存在 `admin_totp` 表，宿主机可通过 `sbctl reset-totp` 应急重置。
- **机密与编码**：代理凭据、订阅 token、节点请求体经 `Vault`（AES-GCM）加密入库，Agent token 只存哈希，订阅 token 同时保留可轮换密文和匹配哈希；响应中字节计数为十进制字符串。JSON 输入统一走 `decode`（拒重复键、未知字段、超 2 MiB），输出走 `canonical`；落盘一律 `atomicWrite`，跨进程互斥用 `fileLock`。
- **源码排版**：Go 与 TS 均偏向紧凑风格，保持现状，不要顺手大规模格式化或重排无关代码。

## API 契约与前端规则

- 模块索引与 `jq` 局部查询技巧见 [AGENTS.md](AGENTS.md)（避免整文件读取 300KB 的 `contracts/openapi.json`）。
- `contracts/openapi.json` 是唯一接口契约并嵌入二进制。修改接口或 Agent 命令必须同步五处：
  1. `contracts/openapi.json`
  2. Go handler（`internal/sbctl/api.go`、对应 `api_*.go` 及领域实现）
  3. 前端生成类型（`pnpm --dir web api:generate`，并确保 `pnpm --dir web api:check` 通过）
  4. 演示后端（`web/src/demo/transport.ts`、对应 `*-routes.ts` 及相关 demo/tests）
  5. 若新增后台 Agent 命令，同步更新 `scripts/synthetic-agent.mjs` 并执行 HTTP 生命周期冒烟
- 前端统一通过 `web/src/api/client.ts` 请求接口；演示代码只能经 `import.meta.env.DEV` 分支加载，`web/scripts/check-production.mjs` 会在 `pnpm build` 时拦截任何泄漏到 `web/dist` 的演示标记。
- Playwright E2E 同时启动 `:15186`（演示开发服）与 `:14186`（生产预览服）；截图调用须加 `if (process.env.SBCTL_CAPTURE_CONSOLE === '1')` 门控。
- 列表与流量筛选状态保存在 URL search 参数（`web/src/router.tsx` 的 `validateSearch`）。

## 版本发布与操作边界

- 版本号必须同步修改，统一使用 `make bump VERSION=vX.Y.Z` 并运行 `make version-check` 校验（CI 会校验 `sbctl version` 与 tag 一致）。
- 完整开发、发版、金丝雀验收与稳定版提升流程见 `docs/WORKFLOW.md` 和 `ops/controller/release.md`。
- 已发布 tag 不可移动；发布失败必须使用新的补丁版本。
- **高风险操作确认**：真实服务器部署、节点配置下发、容器重启、推送 git tag 与触发生产稳定版提升均需用户明确确认，不随代码修改自动执行。

## 文档与提交约定

- 每个代码文件最多 300 个物理行，包含注释、空行、测试和生成声明。按职责拆分，禁止压缩排版规避。每次修改模块、层级、功能或修复都更新 `docs/ARCHITECTURE.md`、`AGENTS.md` 和 [结构树](docs/STRUCTURE.md) 对应的模块开发文档。文件或归属变更运行 `make map`，提交前运行 `make map-check`。

- `docs/ROADMAP.md`：维护当前进行中、下个版本与待排期事项（任务完成后移出并记入 `CHANGELOG.md`）。
- `CHANGELOG.md`：按 Keep a Changelog 记录每个版本的变更，功能/修复合入时更新 `[Unreleased]`。
- `README.md`、`docs/management.md`、`docs/ARCHITECTURE.md`、`ops/controller/README.md`：仅描述当前现行行为，不堆叠旧架构历史过程记录。
- 提交信息使用英文 Conventional Commits（`feat:`、`fix:`、`docs:`、`refactor:`、`test:`、`chore:`、`ci:`、`release:`）。
