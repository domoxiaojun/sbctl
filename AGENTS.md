# AGENTS.md — `sbctl` Codebase Index & AI Agent Rules

Compact structural map for AI coding agents. Detailed conventions live in [CLAUDE.md](CLAUDE.md).

## 1. Go Backend Map (`internal/sbctl/` — single package)

| Domain | Primary Files | Key Tables / Globals |
| --- | --- | --- |
| Entry & HTTP API | `cmd/sbctl/main.go`, `cli.go`, `api.go` | Routes (`AdminOnlyAPI`, `AgentAPI`, `PublicAPIWithOptions`), `protect`, gzip |
| Storage & Migrations | `database.go`, `schema/control.sql`, `schema/traffic.sql` | `dbPool`, `schemaMigrations`, `incrementalVacuum` |
| Auth, Crypto & Key Rotation | `security.go`, `totp.go`, `key_rotation.go` | `Vault` (AES-GCM), `admins`, `sessions`, `admin_totp`, `login_failures`, `meta` (`enc:`) |
| Core Control & Views | `control.go`, `views.go`, `common.go`, `wire.go` | `fail`/`check`/`Attempt`, `decode`/`decodeTrusted`, `Views`, `Paginate`, `telemetryCache` |
| Agent Channel & Hub | `control_agent.go`, `node_bootstrap.go` | `AgentHub` (`hubRegistry`), `agents`, `agent_registrations`, `agent_commands` |
| Background Worker | `worker.go`, `telemetry_export.go` | `outbox`, `operations`, `operation_targets`, `Reconcile`, `Claim`, `Deliver` |
| Nodes, Protocols & Config | `node_management.go`, `node_lifecycle.go`, `node_actions.go`, `node_ops.go`, `protocol_management.go`, `config.go`, `config_management.go`, `config_sync.go`, `config_history.go`, `inbound_retirement.go`, `inbound_verification.go` | `nodes`, `node_management`, `node_jobs`, `node_catalog`, `node_config_snapshots`, `node_config_history` |
| Users, Grants, Quotas & Subscriptions | `user_management.go`, `user_grants.go`, `user_quota.go`, `group_management.go`, `subscriptions.go`, `subscription_history.go` | `users`, `groups`, `group_nodes`, `grants`, `user_inbound_grants`, `credentials`, `revocations`, `subscriptions`, `subscription_publications`, `PublicStore` |
| Traffic, Connections & Billing | `traffic.go`, `traffic_history.go`, `traffic_history_series.go`, `connection_report.go`, `connection_sync.go`, `connection_retention.go`, `connection_targets.go`, `live_minutes.go`, `live_targets.go`, `managed_traffic.go`, `history_attribution.go`, `billing.go`, `host_interface.go`, `ip_geolocation.go` | `snapshots`, `connections`, `connection_day_revisions`, `live_minutes`, `history_days/hours`, `host_interfaces`, `managed_usage_*` |
| Alerts, Ops, Backup & Metrics | `alert_webhook.go`, `backup.go`, `operations_health.go`, `observability.go`, `acceptance.go` | `alerts`, `alert_webhook_*`, `globalMetrics` |

## 2. Frontend Map (`web/src/`)

- **API & Types**: `api/client.ts` (sole HTTP client), `api/types.ts`, `api/generated/schema.d.ts` (generated from `contracts/openapi.json`).
- **Demo Backend (DEV only)**: `demo/{transport,fixtures,node-management,traffic,subscription-publications,components-page}.ts`.
- **Routes**: `routes/{shell,overview,nodes,users,usage,operations,secondary}.tsx`, `router.tsx`.
- **Business Components**: `components/business/*`, `components/atlas/*`.
- **UI & Lib**: Converging on `antd` (v6); avoid adding new `components/ui/*` thin wrappers. Utilities in `lib/{format,timezone,traffic,quota,grants,node-jobs,pending-request,backup-request}.ts`.

## 3. Five-Point Contract & Agent Sync Checklist

Whenever changing an API route, payload field, or Agent command, update **all 5** places:
1. `contracts/openapi.json` (use `jq` to inspect/query paths & schemas instead of reading the whole file!)
2. Go backend (`internal/sbctl/api.go` + domain file + `jsonschema/v6` contract test)
3. Generated TS types (`pnpm --dir web api:generate` and verify `pnpm --dir web api:check`)
4. Demo backend (`web/src/demo/transport.ts` + fixtures)
5. Synthetic Agent (`scripts/http-lifecycle-smoke.mjs`) if the worker sends a new Agent command.

## 4. Fast `jq` Recipes for `contracts/openapi.json` (Save ~75K Tokens)

```sh
jq '.paths | keys' contracts/openapi.json
jq '.paths["/api/v1/nodes/{id}/probe"]' contracts/openapi.json
jq '.components.schemas.Node' contracts/openapi.json
```

## 5. Test Isolation & Concurrency Rules

- Most Go tests use isolated `t.TempDir()` DBs and can safely call `t.Parallel()`.
- **Do NOT add `t.Parallel()`** to tests that call `t.Setenv`, mutate process-wide singletons (`activeArgon2Params`, `accessPruneAt`, `globalMetrics`), or test fixed port bindings.
- **Playwright screenshots**: Always guard `.screenshot()` calls with `if (process.env.SBCTL_CAPTURE_CONSOLE === '1')` so default E2E runs avoid writing 20–30 MB of PNGs.
- **Playwright dual servers**: `:15186` runs Vite dev (demo data); `:14186` runs `vite preview` (production build).

## 6. Local Gate Commands

```sh
make script-check     # version-check + shellcheck + preflight + release-gate
make check            # go vet + go test -race ./...
make web-check        # api:check + vitest + lint + typecheck + build
make check-all        # all of the above
```
