# AGENTS.md — `sbctl` Codebase Index & AI Agent Rules

Compact structural map for AI coding agents. Detailed conventions live in [CLAUDE.md](CLAUDE.md).

## Living map — required for every subfeature

For every feature, fix, module split, move or layer change, update this index, [architecture](docs/ARCHITECTURE.md) and **each affected [module guide](docs/STRUCTURE.md)** together. Describe the entry point, data ownership, downstream effects, failure behavior and verification in the relevant sections. Keep operator instructions current for visible changes.

**300 physical lines per code file**, including comments, blank lines, tests, scripts, workflows and generated declarations. Split by responsibility before exceeding the cap. Preserve public entry points, transaction and lock boundaries. Avoid minification and numbered hand-written fragments. Change the generator for generated files.

Use [project-map.mjs](scripts/project-map.mjs) for ownership. Run `make map` after adding, deleting or moving files, then `make map-check` locally or `make map-check BASE=origin/main` on a branch. Review both sides of moves. [Gate tests](scripts/project-map.test.mjs) cover untracked files, staged changes, branch diffs, document drift and line limits.

Keep routes thin. Separate transport, domain rules, persistence and presentation. Use domain files in the existing Go package and focused TS modules. Introduce an interface only for an actual boundary. Never combine quota, proxy or NIC totals. Every displayed IP needs an attribution or an explicit unavailable/private state.

### Feature entry points

Follow [the task-to-source table](docs/ARCHITECTURE.md#从操作定位到代码) to trace a UI action through control, worker, Agent and storage. Keep links relative to the document and use symbol names instead of line numbers. For every new feature, add or revise its row and an entry below.

- Grants · `web/src/lib/grant-scope.ts` + `components/business/node-endpoint-picker.tsx` serve single and batch creation and edits. Keep `user-batch.tsx` and `demo/batch-routes.ts` usable without node groups. Keep scope replacement, additive grants and whole-node wildcards distinct. A protocol filter also limits row checkboxes. Use `fetchGrantInventory` for every page of nodes and users in bounded batches. Scope select/clear to matching users in `inbound-users-modal.tsx`. Verify `web/tests/grant-scope.test.ts`, `web/e2e/bidirectional-grants.spec.ts` and `scripts/http-lifecycle-smoke.mjs`. Update `subscription-delivery.tsx` and `subscription-preview-modal.tsx` together for link semantics.

- IPs · `ip_lookup.go` owns the admin batch boundary, `ip_geolocation.go` normalizes and selects providers, `ip_xdb.go` reads local indexes. Use `ip-location.tsx` for literal addresses, including mobile and drawer variants. Run `TestIPLocationBatchBoundaries`, `TestMainlandXDB`, optional `TestLocalCityXDBReaders` and `connection-ip-location.spec.ts`.

- Traffic · `managed_traffic.go` reads ledger rows, `usage_projection.go` groups integer counters. Update `lib/traffic-flow.ts`, `user-node-flow.tsx`, `traffic-managed-users.tsx` and URL state in `lib/traffic.ts`. Test `TestManagedTrafficPrivateDateLedgerAndCumulative`, `traffic-flow.test.ts` and `traffic-attribution.spec.ts`. Keep spans separate from daily totals. Test date presets at UTC+8 day boundaries.

- Inbound discovery · `protocol_discovery.go` serves both `config_scheduler.go` and `node_actions.go`. Pair with the Agent's `discoverEndpoints`. Check `grant_selection.go`, `node_reconcile.go` and `inbound_users.go` for scope preservation on reissue. Verify `protocol_autodiscovery_test.go`, Agent `TestDiscoveryIndexesWithoutReloadOrUserChanges`, `ops-and-protocols-v18.spec.ts` and `scripts/verify-inbound-discovery.mjs` via native fleet smoke. No manual subscription enrollment.

- Inbound creation · `protocol_preset.go`, `protocol_management.go`, `node_actions.go`, `key_rotation.go`, `lib/protocol-snippet.ts` and `scratch-protocol-generator.tsx` share the typed preset contract. Verify paired `sing-box/common/sbctlagent/protocol_preset.go` and `TestProtocolMatrixSevenProtocolsAndManagedUserStats`. Require feature negotiation, encrypted job secrets and fresh catalog hashes. Test both new and restored inbounds with `TestNewProtocolInheritsPublicAddressAndFollowsGroup` and `TestReenabledInboundFollowsExistingGrants`. Keep `latency-badge.tsx` explicit about untested UDP.

- Health and transport · `cli_control.go`, `control_health.go`, `api_agent.go`, `node_ops.go`, `node_tls_probe.go` → `settings-system.tsx`, `lib/probe.ts`, `node-probe-chart.tsx`, `operation-progress.tsx`. Never publish private policy details to the public listener. Test `TestProdReadyTLSProbeUDPSkipComposeBaselineAndCLIHealthcheckUsage`, `TestPublicSubscriptionETagNotModified` and the lifecycle smoke. `SBCTL_E2E_CHROME=1` selects installed Chrome for Playwright.

- Shared interactions · `data-table.tsx` filters portal and interactive targets for every row action. Keep globe placeholders distinct from `canvas.atlas-globe`. Verify `controller-enhancements.spec.ts`, `console-theme-system.spec.ts` and `managed-workspace.spec.ts` on desktop and mobile.

## 1. Go Backend Map (`internal/sbctl/` — single package)

| Domain | Primary Files | Key Tables / Globals |
| --- | --- | --- |
| Entry & HTTP API | `cmd/sbctl/main.go`, `cli.go`, `cli_control.go`, `api.go`, `api_{agent,public,nodes,users,traffic,request,compression}.go` | Routes (`AdminOnlyAPI`, `AgentAPI`, `PublicAPIWithOptions`), `protect`, gzip |
| Storage & Migrations | `database.go`, `database_{init,pool,migrations,maintenance}.go`, `schema/control.sql`, `schema/traffic.sql` | `dbPool`, `schemaMigrations`, `incrementalVacuum` |
| Auth, Crypto & Key Rotation | `security.go`, `auth_session.go`, `auth_limits.go`, `totp.go`, `admin_totp.go`, `key_rotation.go` | `Vault` (AES-GCM), `admins`, `sessions`, `admin_totp`, `login_failures`, `meta` (`enc:`) |
| Core Control & Views | `control.go`, `views.go`, `common.go`, `wire.go` | `fail`/`check`/`Attempt`, `decode`/`decodeTrusted`, `Views`, `Paginate`, `telemetryCache` |
| Agent Channel & Hub | `control_agent.go`, `agent_{registration,sessions,poll,telemetry,transport}.go` | `AgentHub` (`hubRegistry`), `agents`, `agent_registrations`, `agent_commands` |
| Background Worker | `worker.go`, `worker_{request,loop,delivery,publication,operations}.go`, `telemetry_export.go` | `outbox`, `operations`, `operation_targets`, `Reconcile`, `Claim`, `Deliver` |
| Nodes, Protocols & Config | `node_enrollment.go`, `node_management.go`, `node_job_worker.go`, `node_lifecycle.go`, `node_actions.go`, `node_ops.go`, `protocol_management.go`, `protocol_preset.go`, `protocol_endpoint.go`, `config_scheduler.go`, `config_management.go`, `config_sync.go`, `config_history.go`, `inbound_retirement.go`, `inbound_verification.go` | `nodes`, `node_management`, `node_jobs`, `node_catalog`, `node_config_snapshots`, `node_config_history` |
| Users, Grants, Quotas & Subscriptions | `user_lifecycle.go`, `user_batch_create.go`, `user_management.go`, `grant_selection.go`, `user_grants.go`, `user_quota.go`, `group_management.go`, `subscriptions.go`, `subscription_{publish,render,protocols,read}.go`, `subscription_history.go`, `subscription_profiles.go` | `users`, `groups`, `group_nodes`, `grants`, `user_inbound_grants`, `inbound_grant_exclusions`, `credentials`, `revocations`, `subscriptions`, `subscription_publications`, `PublicStore` |
| Traffic, Connections & Billing | `traffic.go`, `traffic_history.go`, `traffic_history_series.go`, `connection_report.go`, `connection_sync.go`, `connection_retention.go`, `connection_targets.go`, `live_minutes.go`, `live_targets.go`, `managed_traffic.go`, `usage_projection.go`, `history_attribution.go`, `billing.go`, `host_interface.go`, `ip_geolocation.go`, `ip_lookup.go`, `ip_xdb.go` | `snapshots`, `connections`, `connection_day_revisions`, `live_minutes`, `history_days/hours`, `host_interfaces`, `managed_usage_*` |
| Alerts, Ops, Backup & Metrics | `alert_webhook.go`, `webhook_delivery.go`, `control_health.go`, `backup.go`, `backup_verification.go`, `operations_health.go`, `observability.go`, `acceptance.go` | `alerts`, `alert_webhook_*`, `globalMetrics` |

## 2. Frontend Map (`web/src/`)

- **API & Types**: `api/client.ts` (sole HTTP client), `api/types.ts`, `api/generated/schema.d.ts` (generated from `contracts/openapi.json`).
- **Demo Backend (DEV only)**: `demo/transport.ts` dispatches to `demo/*-routes.ts` using `demo/state.ts` and `demo/node-management.ts`. Verify `tests/contracts.test.ts` and `tests/system-contracts.test.ts`.
- **Routes**: `routes/{shell,overview,nodes,users,usage,operations,secondary}.tsx`, `router.tsx`.
- **Business Components**: `components/business/*`, `components/atlas/*`.
- **UI & Lib**: Converging on `antd` (v6); avoid adding new `components/ui/*` thin wrappers. Utilities in `lib/{format,timezone,traffic,quota,grants,node-jobs,pending-request,backup-request}.ts`.

## 3. Five-Point Contract & Agent Sync Checklist

Whenever changing an API route, payload field, or Agent command, update **all 5** places:
1. `contracts/openapi.json` (use `jq` to inspect/query paths & schemas instead of reading the whole file!)
2. Go backend (`internal/sbctl/api.go` + matching `api_*.go` + domain file + `jsonschema/v6` contract test)
3. Generated TS types (`pnpm --dir web api:generate` and verify `pnpm --dir web api:check`)
4. Demo backend (`web/src/demo/transport.ts` + fixtures)
5. Synthetic Agent (`scripts/synthetic-agent.mjs`, exercised by `scripts/http-lifecycle-smoke.mjs`) if the worker sends a new Agent command.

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
make map              # regenerate docs/STRUCTURE.md
make line-check       # full 300-line check
make script-check     # map-check + map-test + version-check + shellcheck + preflight + release-gate
make check            # go vet + go test -race ./...
make web-check        # api:check + vitest + lint + typecheck + build
make check-all        # all of the above
```
