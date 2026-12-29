# AGENTS.md — `sbctl` Codebase Index & AI Agent Rules

Compact structural map for AI coding agents. Detailed conventions live in [CLAUDE.md](CLAUDE.md).

## 1. Go Backend Map (`internal/sbctl/` — single package)

| Domain | Primary Files | Key Tables / Globals |
| --- | --- | --- |
| Entry & HTTP API | `cmd/sbctl/main.go`, `cli.go`, `api.go`, `transport.go` | Routes (`AdminOnlyAPI`, `AgentAPI`, `PublicAPIWithOptions`), `protect`, gzip |
| Storage & Migrations | `database.go`, `schema/control.sql`, `schema/traffic.sql` | `dbPool`, `schemaMigrations`, `incrementalVacuum` |
| Auth, Crypto & Key Rotation | `security.go`, `totp.go`, `key_rotation.go`, `agent_allowlist.go` | `Vault` (AES-GCM), `admins`, `sessions`, `admin_totp`, `login_failures`, `meta` (`enc:`) |
| Core Control & Views | `control.go`, `views.go`, `common.go`, `wire.go` | `fail`/`check`/`Attempt`, `decode`/`decodeTrusted`, `Views`, `Paginate`, `telemetryCache` |
| Agent Channel & Hub | `control_agent.go`, `control_agent_hub.go`, `node_bootstrap.go` | `AgentHub` (`hubRegistry`), `agents`, `agent_registrations`, `agent_commands` |
| Background Worker & Ops | `worker.go`, `telemetry_export.go`, `node_failover.go`, `system_upgrade.go`, `updater_daemon.go` | `outbox`, `operations`, `operation_targets`, `Reconcile`, `Claim`, `Deliver` |
| Nodes, Protocols, Routing & Config | `node_management.go`, `node_lifecycle.go`, `node_actions.go`, `node_ops.go`, `node_inspection.go`, `node_diagnostics.go`, `protocol_management.go`, `protocol_discovery.go`, `protocol_templates.go`, `routing_templates.go`, `config.go`, `config_management.go`, `config_sync.go`, `config_history.go`, `inbound_retirement.go`, `inbound_upgrade.go`, `inbound_verification.go` | `nodes`, `node_management`, `node_jobs`, `node_catalog`, `node_config_snapshots`, `node_config_history`, `routing_templates`, `node_routing_bindings` |
| Users, Grants, Quotas & Subscriptions | `user_management.go`, `user_grants.go`, `user_quota.go`, `user_plans.go`, `group_management.go`, `subscriptions.go`, `subscription_profiles.go`, `subscription_history.go`, `subscriptions_portal.go`, `subscriptions_store.go`, `qr_svg.go` | `users`, `groups`, `group_nodes`, `grants`, `user_inbound_grants`, `inbound_grant_exclusions`, `credentials`, `revocations`, `subscriptions`, `subscription_publications`, `PublicStore` |
| Traffic, Audit, Geo & Billing | `traffic.go`, `traffic_history.go`, `traffic_history_series.go`, `connection_report.go`, `connection_audit.go`, `connection_sync.go`, `connection_retention.go`, `connection_targets.go`, `audit_rules.go`, `live_minutes.go`, `live_targets.go`, `local_activity.go`, `managed_traffic.go`, `user_traffic_analytics.go`, `history_attribution.go`, `billing.go`, `host_interface.go`, `statistics_config.go`, `ip_geolocation.go`, `ip_geo_updater.go` | `snapshots`, `connections` (`user_id`), `connection_day_revisions`, `live_minutes`, `history_days/hours`, `host_interfaces`, `managed_usage_days/hours` |
| Alerts, Telegram, Backup & Metrics | `alert_webhook.go`, `telegram_bot.go`, `telegram_ops.go`, `backup.go`, `backup_policy.go`, `backup_remote.go`, `operations_health.go`, `observability.go`, `acceptance.go` | `alerts`, `alert_webhook_*`, `globalMetrics` |

## 2. Frontend Map (`web/src/`)

- **API & Types**: `api/client.ts` (sole HTTP client), `api/types.ts`, `api/generated/schema.d.ts` (generated from `contracts/openapi.json`).
- **Demo Backend (DEV only)**: `demo/{transport,fixtures,node-management,traffic,routing-templates,user-traffic,subscription-publications,components-page}.ts`.
- **Routes**: `routes/{shell,overview,nodes,users,usage,operations,secondary}.tsx`, `router.tsx`.
- **Business Components**: `components/business/*` (incl. `routing-templates-view.tsx`, `user-traffic-analytics.tsx`, `node-routing-editor.tsx`, `node-setup.tsx`, `node-config.tsx`, `traffic-connections.tsx`), `components/atlas/*`.
- **i18n**: `lib/i18n.tsx` + `locales/{zh-CN,zh-TW,en-US}.ts` (synced with Ant Design & `dayjs`).
- **UI & Lib**: Converging on `antd` (v6) + Phosphor Duotone (`components/ui/icons.tsx`); avoid adding new `components/ui/*` thin wrappers. Utilities in `lib/{format,timezone,traffic,quota,grants,node-jobs,node-draft,protocol-snippet,ip-geo,pending-request,backup-request}.ts`.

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
