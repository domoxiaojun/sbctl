# AGENTS.md — `sbctl` Codebase Index & AI Agent Rules

Compact structural map for AI coding agents. Detailed conventions live in [CLAUDE.md](CLAUDE.md).

## 1. Go Modular Monolith Map (`internal/` — Strict Acyclic DAG)

Enforced at compile time and by `internal/sbctl/arch_fitness_test.go`:
- **Layer 0 (Shared Kernel)**: `internal/kernel` (`Fault`/`Fail`/`Check`/`Attempt`, strict `Decode`/`DecodeStrict[T]`/`DecimalBytes`/`Canonical`/`Digest`, cross-platform `FileLock`/`AtomicWrite`/`AvailableDiskBytes`/`FileInode`). Zero internal imports.
- **Layer 1 (Storage & Crypto Primitives)**:
  - `internal/sqlitepool`: Ref-counted SQLite WAL `Pool`, `DB`, `ScanRows[T]`/`ScanOne[T]`, `Observer`, `InvalidatePrefix`.
  - `internal/vault`: AES-256-GCM `Vault` (encapsulated master key) and `Argon2Params`.
  - `internal/qr`: Zero-dependency SVG QR encoder (`EncodeSVG`).
- **Layer 2 (Protocol Anti-Corruption Layers & Zero-Privilege Public Plane)**:
  - `internal/singbox`: Proxy link parser (`vmess`/`vless`/`trojan`/`ss`/`hysteria2`/`tuic`/`wireguard`/`anytls`), config sanitization, Reality/WG/SS2022 keygen.
  - `internal/subrender`: Multi-client subscription renderer (Surge, Mihomo, Clash, sing-box, Shadowrocket, Quantumult X, Loon, URI bundle).
  - `internal/geoip`: Offline dual-stack MaxMind/DB-IP/IPinfo MMDB, IPIP IPDB, GeoCN, ip2region XDB & GB/T 2260 administrative division resolver.
  - `internal/publicstore`: Read-only public subscription store, self-service portal, and HTTP handler (`sbctl subscriptions`). **Compile-time invariant: 0 dependency on `vault`, `sqlitepool`, or `control.db`**.
- **Layer 3 (Non-Horizontally-Importing Domain & CQRS Packages)**:
  - `internal/query`: CQRS read-model pagination, fast 64-bit/`*big.Int` byte-counter comparators, `TelemetryFileCache`, relay IP metadata.
  - `internal/traffic`: `StatisticsManifest`, host interface monotonic delta engine, `LiveMinuteBuffer`, finished-minute reconciliation.
  - `internal/node`: SSRF-safe public-only dialer, safe outbound HTTP client, ambiguous-host blocker, RFC 9000 QUIC Version Negotiation probe.
  - `internal/routing`: Rule-set catalog, `RoutingTemplate` validation, slot compiler, sing-box route merger, `meta` persistence.
  - `internal/billing`: `NodeBilling` policy validation, timezone cycle calendar math, renewal countdown, `InboundCycleCache`.
  - `internal/user`: `UserPlan`, `QuotaView` calculation, subscription `userinfo` sync thresholds, `ManagedUserTotalsCache`.
  - `internal/agent`: Agent CIDR allowlist & peer verification, cluster join persistence, GeoIP/hostname region inference.
  - `internal/ops`: Secret-redacting structured logger, SQLite transaction latency quantile ring buffer, Prometheus escaping, HMAC Docker Compose updater daemon.
- **Layer 4 (Coordinator, Multi-Table Transactions & HTTP/CLI Transport — `internal/sbctl/` & `cmd/sbctl/main.go`)**:
  - `cli.go`, `api.go`, `api_routes_{system,traffic,nodes,users}.go`, `control.go`, `control_agent.go`, `control_agent_hub.go`, `database.go` (`schema/{control,traffic}.sql`), `worker.go`, `worker_reconcile.go`, `views.go`, `connection_{report,audit,sync,retention,targets}.go`, `node_{management,lifecycle,actions,ops,diagnostics,bootstrap,failover}.go`, `user_{management,grants,quota,plans,ip_limit}.go`, `subscriptions.go`, `backup*.go`, `telegram_*.go`, `alert_webhook.go`, `observability.go`.
  - Version single source of truth: `const Version` in `internal/sbctl/common.go`; default agent image single source of truth: `internal/sbctl/node_bootstrap.go`.

## 2. Frontend 3-Layer Map (`web/src/` — Enforced by ESLint & `architecture-fitness.test.ts`)

Strict unidirectional dependency flow (`routes` -> `features/<slice>` (`index.ts` barrel only) -> `shared` / `api`), **0 circular dependencies**:
- **API Contract Layer**: `api/client.ts` (sole HTTP client), `api/types.ts`, `api/generated/schema.d.ts` (generated from `contracts/openapi.json`).
- **Route Layer**: `router.tsx`, `routes/{shell,overview,nodes,users,usage,operations,secondary}.tsx`.
- **Feature Slices (`features/<slice>/index.ts` public barrel per slice)**:
  - `features/overview`: 3D Globe, Atlas view, region overview, daily traffic summary, recent operations.
  - `features/nodes`: Node directory, fleet matrix, setup/onboarding, cluster join, protocols, config diff, diagnostics, TLS, probes, tasks, quick/edit drawers.
  - `features/routing`: Routing templates, template editor/revisions, node binding drawer, external outbounds, route simulator.
  - `features/traffic`: Traffic ledger, `traffic-live.tsx` + `live-{throughput,ranks}-panel.tsx`, `traffic-connections.tsx` + `connection-{kpi-strip,insights-panel,grouped-view,table-columns,detail-drawer}.tsx` + lazy-split audit visualizations (regions, treemap, Sankey, heatmap, node matrix, multi-dim matrix), quick block, NOC wallboard.
  - `features/users`: User directory, create/edit/batch actions, group manager, endpoint grants, plan presets, quota controls.
  - `features/subscriptions`: Subscription delivery, link cards, format preview, publication history, token reset, access audit.
  - `features/operations`: Operation progress, audit log, alerts center, system health, local/remote backup, system upgrade, failover, notifications, security/TOTP.
- **Shared Layer (`shared/`)**:
  - `shared/ui/`: Ant Design v6 (`antd`) + Phosphor Duotone (`shared/ui/icons.tsx`), `console-theme.tsx`, `common.tsx`, `data-table.tsx`, `status.tsx`, `workspace-tabs.tsx`, accessible form/dialog primitives (`lucide-react`, `shadcn`, and `class-variance-authority` are completely removed and banned).
  - `shared/lib/` & `shared/hooks/`: `format.ts`, `timezone.ts`, `i18n.tsx`, `theme.tsx`, `traffic.ts`, `connection-analysis.ts`, `ip-geo.ts`, `service-intel.ts`, `grants.ts`, `quota.ts`, `node-draft.ts`, `protocol-snippet.ts`, `pending-request.ts`, `backup-request.ts`, `regions.ts`.
  - `shared/locales/`: `types.ts`, `{zh-CN,zh-TW,en-US}.ts`, `runtime-i18n.ts` (async DOM translator covering backend Chinese Fault/alert/audit strings).

## 3. Four-Point Contract & Agent Sync Checklist

Whenever changing an API route, payload field, or Agent command, update **all 4** places:
1. `contracts/openapi.json` (use `jq` to inspect/query paths & schemas instead of reading the whole file!)
2. Go backend (`internal/sbctl/api.go` / `api_routes_*.go` + domain package + `jsonschema/v6` contract test)
3. Generated TS types (`pnpm --dir web api:generate` and verify `pnpm --dir web api:check`)
4. Synthetic Agent (`scripts/http-lifecycle-smoke.mjs`) if the worker sends a new Agent command.

## 4. Fast `jq` Recipes for `contracts/openapi.json` (Save ~75K Tokens)

```sh
jq '.paths | keys' contracts/openapi.json
jq '.paths["/api/v1/nodes/{id}/probe"]' contracts/openapi.json
jq '.components.schemas.Node' contracts/openapi.json
```

## 5. Test Isolation & Concurrency Rules

- Extracted Go packages (`internal/{kernel,sqlitepool,vault,qr,singbox,subrender,publicstore,geoip,node,billing,routing,user,traffic,query,agent,ops}`) and isolated `t.TempDir()` tests run with `t.Parallel()`.
- **Do NOT add `t.Parallel()`** to tests that call `t.Setenv`, mutate process-wide singletons (`activeArgon2Params`, `accessPruneAt`, `globalMetrics`), or test fixed port bindings.
- **Playwright screenshots**: Always guard `.screenshot()` calls with `if (process.env.SBCTL_CAPTURE_CONSOLE === '1')` so default E2E runs avoid writing 20–30 MB of PNGs.
- **Playwright server**: `:14186` runs `vite preview` (production build) with `page.route()` API fixtures.

## 6. Local Gate Commands

```sh
make script-check     # version-check + shellcheck + preflight + release-gate
make check            # go vet + go test -race ./... (includes TestModularMonolithArchitectureFitness)
make web-check        # api:check + vitest (includes architecture-fitness) + lint + typecheck + build
make check-all        # all of the above
```
