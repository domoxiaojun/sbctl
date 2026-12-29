# sbctl 项目结构树

由 `make map` 生成。修改模块归属请编辑 [project-map.mjs](../scripts/project-map.mjs)。

从 [架构与调用链](ARCHITECTURE.md) 查业务流程，从 [维护索引](../AGENTS.md) 查验证入口。下表的文件数包含测试、配置和资源。

| 模块开发文档 | 文件数 |
|---|---:|
| [主控、鉴权与存储](../docs/development/control.md) | 94 |
| [Agent 通道与任务调度](../docs/development/agent.md) | 37 |
| [节点、协议与配置](../docs/development/nodes.md) | 91 |
| [用户、授权与订阅](../docs/development/access.md) | 82 |
| [流量、账期与定位](../docs/development/traffic.md) | 91 |
| [控制台框架与交互](../docs/development/console.md) | 68 |
| [接口契约与演示服务](../docs/development/api.md) | 60 |
| [构建、部署与验证](../docs/development/delivery.md) | 64 |

## 目录层级

```text
sbctl/
├── .github/
│   ├── ISSUE_TEMPLATE/
│   └── workflows/
├── cmd/
│   └── sbctl/
├── contracts/
├── docs/
│   └── development/
├── internal/
│   └── sbctl/
│       ├── bootstrap/
│       ├── schema/
│       └── testdata/
│           └── ip-geo/
├── ops/
│   └── controller/
│       └── evidence/
├── scripts/
└── web/
    ├── e2e/
    ├── patches/
    ├── public/
    │   └── licenses/
    ├── scripts/
    ├── src/
    │   ├── api/
    │   │   └── generated/
    │   ├── components/
    │   │   ├── atlas/
    │   │   ├── business/
    │   │   └── ui/
    │   ├── demo/
    │   ├── hooks/
    │   ├── lib/
    │   ├── routes/
    │   └── styles/
    │       └── fonts/
    └── tests/
```

## 按职责查找文件

### 主控、鉴权与存储

| 目录 | 文件 |
|---|---|
| `cmd/sbctl/` | [main.go](../cmd/sbctl/main.go) |
| `./` | [go.mod](../go.mod) · [go.sum](../go.sum) |
| `internal/sbctl/` | [admin_security.go](../internal/sbctl/admin_security.go) · [admin_totp.go](../internal/sbctl/admin_totp.go) · [alert_webhook.go](../internal/sbctl/alert_webhook.go) · [alert_webhook_test.go](../internal/sbctl/alert_webhook_test.go) · [api.go](../internal/sbctl/api.go) · [api_compression.go](../internal/sbctl/api_compression.go) |
|  | [api_preflight_test.go](../internal/sbctl/api_preflight_test.go) · [api_request.go](../internal/sbctl/api_request.go) · [audit_control_test.go](../internal/sbctl/audit_control_test.go) · [audit_remediation_test.go](../internal/sbctl/audit_remediation_test.go) · [audit_runtime_test.go](../internal/sbctl/audit_runtime_test.go) · [auth_limits.go](../internal/sbctl/auth_limits.go) |
|  | [auth_session.go](../internal/sbctl/auth_session.go) · [backup.go](../internal/sbctl/backup.go) · [backup_catalog.go](../internal/sbctl/backup_catalog.go) · [backup_restore.go](../internal/sbctl/backup_restore.go) · [backup_storage_test.go](../internal/sbctl/backup_storage_test.go) · [backup_test.go](../internal/sbctl/backup_test.go) |
|  | [backup_verification.go](../internal/sbctl/backup_verification.go) · [backup_verification_test.go](../internal/sbctl/backup_verification_test.go) · [cli.go](../internal/sbctl/cli.go) · [cli_control.go](../internal/sbctl/cli_control.go) · [cli_runtime.go](../internal/sbctl/cli_runtime.go) · [common.go](../internal/sbctl/common.go) |
|  | [config.go](../internal/sbctl/config.go) · [config_network.go](../internal/sbctl/config_network.go) · [control.go](../internal/sbctl/control.go) · [control_alerts.go](../internal/sbctl/control_alerts.go) · [control_health.go](../internal/sbctl/control_health.go) · [controller_enhancements_test.go](../internal/sbctl/controller_enhancements_test.go) |
|  | [core_test.go](../internal/sbctl/core_test.go) · [database.go](../internal/sbctl/database.go) · [database_init.go](../internal/sbctl/database_init.go) · [database_maintenance.go](../internal/sbctl/database_maintenance.go) · [database_migrations.go](../internal/sbctl/database_migrations.go) · [database_pool.go](../internal/sbctl/database_pool.go) |
|  | [db_bloat_regression_test.go](../internal/sbctl/db_bloat_regression_test.go) · [evals_regression_test.go](../internal/sbctl/evals_regression_test.go) · [file_store.go](../internal/sbctl/file_store.go) · [hardening_regression_test.go](../internal/sbctl/hardening_regression_test.go) · [key_rotation.go](../internal/sbctl/key_rotation.go) · [key_rotation_recovery.go](../internal/sbctl/key_rotation_recovery.go) |
|  | [key_rotation_recovery_test.go](../internal/sbctl/key_rotation_recovery_test.go) · [metrics.go](../internal/sbctl/metrics.go) · [notification_settings.go](../internal/sbctl/notification_settings.go) · [notification_settings_test.go](../internal/sbctl/notification_settings_test.go) · [notification_test_send.go](../internal/sbctl/notification_test_send.go) · [observability.go](../internal/sbctl/observability.go) |
|  | [operation_views.go](../internal/sbctl/operation_views.go) · [operations_health.go](../internal/sbctl/operations_health.go) · [operations_health_test.go](../internal/sbctl/operations_health_test.go) · [ops_enhancements_test.go](../internal/sbctl/ops_enhancements_test.go) · [overview.go](../internal/sbctl/overview.go) · [overview_regions_test.go](../internal/sbctl/overview_regions_test.go) |
|  | [perf_enhancements_test.go](../internal/sbctl/perf_enhancements_test.go) · [phase1_hardening_test.go](../internal/sbctl/phase1_hardening_test.go) · [phase3_phase4_test.go](../internal/sbctl/phase3_phase4_test.go) · [production_admin_test.go](../internal/sbctl/production_admin_test.go) · [production_e2e_test.go](../internal/sbctl/production_e2e_test.go) · [production_health_test.go](../internal/sbctl/production_health_test.go) |
|  | [production_readiness_test.go](../internal/sbctl/production_readiness_test.go) · [production_security_test.go](../internal/sbctl/production_security_test.go) · [prometheus.go](../internal/sbctl/prometheus.go) · [review_fixes_test.go](../internal/sbctl/review_fixes_test.go) · [security.go](../internal/sbctl/security.go) · [security_review_test.go](../internal/sbctl/security_review_test.go) |
|  | [stability_hardening_test.go](../internal/sbctl/stability_hardening_test.go) · [stability_runtime_test.go](../internal/sbctl/stability_runtime_test.go) · [storage_durability_test.go](../internal/sbctl/storage_durability_test.go) · [totp.go](../internal/sbctl/totp.go) · [v19_enhancements_test.go](../internal/sbctl/v19_enhancements_test.go) · [values.go](../internal/sbctl/values.go) |
|  | [views.go](../internal/sbctl/views.go) · [webhook_delivery.go](../internal/sbctl/webhook_delivery.go) · [wire.go](../internal/sbctl/wire.go) |
| `internal/sbctl/schema/` | [control.sql](../internal/sbctl/schema/control.sql) |
| `web/e2e/` | [attention-settings.spec.ts](../web/e2e/attention-settings.spec.ts) · [backup-recovery.spec.ts](../web/e2e/backup-recovery.spec.ts) · [operations-attention.spec.ts](../web/e2e/operations-attention.spec.ts) · [session-boundary.spec.ts](../web/e2e/session-boundary.spec.ts) |
| `web/src/components/business/` | [alerts-center.tsx](../web/src/components/business/alerts-center.tsx) · [operation-progress.tsx](../web/src/components/business/operation-progress.tsx) · [settings-notifications.tsx](../web/src/components/business/settings-notifications.tsx) · [settings-security.tsx](../web/src/components/business/settings-security.tsx) · [settings-system.tsx](../web/src/components/business/settings-system.tsx) |
| `web/src/lib/` | [backup-request.ts](../web/src/lib/backup-request.ts) · [operations-attention.ts](../web/src/lib/operations-attention.ts) |
| `web/src/routes/` | [operations.tsx](../web/src/routes/operations.tsx) |
| `web/tests/` | [backup-request.test.ts](../web/tests/backup-request.test.ts) · [operations-attention.test.ts](../web/tests/operations-attention.test.ts) · [session-lifecycle.test.ts](../web/tests/session-lifecycle.test.ts) |

### Agent 通道与任务调度

| 目录 | 文件 |
|---|---|
| `internal/sbctl/` | [agent_fleet_test.go](../internal/sbctl/agent_fleet_test.go) · [agent_http_test.go](../internal/sbctl/agent_http_test.go) · [agent_live_sample.go](../internal/sbctl/agent_live_sample.go) · [agent_live_snapshot.go](../internal/sbctl/agent_live_snapshot.go) · [agent_poll.go](../internal/sbctl/agent_poll.go) · [agent_preflight_test.go](../internal/sbctl/agent_preflight_test.go) |
|  | [agent_registration.go](../internal/sbctl/agent_registration.go) · [agent_request_test.go](../internal/sbctl/agent_request_test.go) · [agent_sessions.go](../internal/sbctl/agent_sessions.go) · [agent_telemetry.go](../internal/sbctl/agent_telemetry.go) · [agent_test.go](../internal/sbctl/agent_test.go) · [agent_transport.go](../internal/sbctl/agent_transport.go) |
|  | [api_agent.go](../internal/sbctl/api_agent.go) · [cluster_faults_test.go](../internal/sbctl/cluster_faults_test.go) · [control_agent.go](../internal/sbctl/control_agent.go) · [control_agent_test.go](../internal/sbctl/control_agent_test.go) · [phase1_agent_test.go](../internal/sbctl/phase1_agent_test.go) · [sim_agent_test.go](../internal/sbctl/sim_agent_test.go) |
|  | [sim_apply_test.go](../internal/sbctl/sim_apply_test.go) · [sim_catalog_test.go](../internal/sbctl/sim_catalog_test.go) · [sim_config_sync_test.go](../internal/sbctl/sim_config_sync_test.go) · [sim_ledger_test.go](../internal/sbctl/sim_ledger_test.go) · [sim_maintenance_test.go](../internal/sbctl/sim_maintenance_test.go) · [sim_protocol_test.go](../internal/sbctl/sim_protocol_test.go) |
|  | [sim_settings_test.go](../internal/sbctl/sim_settings_test.go) · [sim_statistics_config_test.go](../internal/sbctl/sim_statistics_config_test.go) · [sim_statistics_ledger_test.go](../internal/sbctl/sim_statistics_ledger_test.go) · [transport.go](../internal/sbctl/transport.go) · [worker.go](../internal/sbctl/worker.go) · [worker_delivery.go](../internal/sbctl/worker_delivery.go) |
|  | [worker_loop.go](../internal/sbctl/worker_loop.go) · [worker_maintenance.go](../internal/sbctl/worker_maintenance.go) · [worker_operations.go](../internal/sbctl/worker_operations.go) · [worker_parallel_test.go](../internal/sbctl/worker_parallel_test.go) · [worker_probe.go](../internal/sbctl/worker_probe.go) · [worker_publication.go](../internal/sbctl/worker_publication.go) |
|  | [worker_request.go](../internal/sbctl/worker_request.go) |

### 节点、协议与配置

| 目录 | 文件 |
|---|---|
| `internal/sbctl/` | [api_nodes.go](../internal/sbctl/api_nodes.go) · [bootstrap_config.go](../internal/sbctl/bootstrap_config.go) · [bootstrap_deployment.go](../internal/sbctl/bootstrap_deployment.go) · [catalog_probe_test.go](../internal/sbctl/catalog_probe_test.go) · [config_adoption_test.go](../internal/sbctl/config_adoption_test.go) · [config_conflict_test.go](../internal/sbctl/config_conflict_test.go) |
|  | [config_history.go](../internal/sbctl/config_history.go) · [config_management.go](../internal/sbctl/config_management.go) · [config_management_test.go](../internal/sbctl/config_management_test.go) · [config_scheduler.go](../internal/sbctl/config_scheduler.go) · [config_snapshot.go](../internal/sbctl/config_snapshot.go) · [config_sync.go](../internal/sbctl/config_sync.go) |
|  | [config_sync_test.go](../internal/sbctl/config_sync_test.go) · [endpoint.go](../internal/sbctl/endpoint.go) · [inbound_decoupling_test.go](../internal/sbctl/inbound_decoupling_test.go) · [inbound_retirement.go](../internal/sbctl/inbound_retirement.go) · [inbound_verification.go](../internal/sbctl/inbound_verification.go) · [node_actions.go](../internal/sbctl/node_actions.go) |
|  | [node_bootstrap.go](../internal/sbctl/node_bootstrap.go) · [node_bootstrap_test.go](../internal/sbctl/node_bootstrap_test.go) · [node_config_view.go](../internal/sbctl/node_config_view.go) · [node_discovery.go](../internal/sbctl/node_discovery.go) · [node_draft.go](../internal/sbctl/node_draft.go) · [node_enrollment.go](../internal/sbctl/node_enrollment.go) |
|  | [node_inspection.go](../internal/sbctl/node_inspection.go) · [node_interruption_test.go](../internal/sbctl/node_interruption_test.go) · [node_job_worker.go](../internal/sbctl/node_job_worker.go) · [node_lifecycle.go](../internal/sbctl/node_lifecycle.go) · [node_management.go](../internal/sbctl/node_management.go) · [node_management_test.go](../internal/sbctl/node_management_test.go) |
|  | [node_metadata.go](../internal/sbctl/node_metadata.go) · [node_ops.go](../internal/sbctl/node_ops.go) · [node_probe_targets.go](../internal/sbctl/node_probe_targets.go) · [node_reconcile.go](../internal/sbctl/node_reconcile.go) · [node_subscription_address_test.go](../internal/sbctl/node_subscription_address_test.go) · [node_tls_dial.go](../internal/sbctl/node_tls_dial.go) |
|  | [node_tls_probe.go](../internal/sbctl/node_tls_probe.go) · [node_views.go](../internal/sbctl/node_views.go) · [phase2_lifecycle_test.go](../internal/sbctl/phase2_lifecycle_test.go) · [preview_probe_test.go](../internal/sbctl/preview_probe_test.go) · [production_bootstrap_test.go](../internal/sbctl/production_bootstrap_test.go) · [protocol_autodiscovery_test.go](../internal/sbctl/protocol_autodiscovery_test.go) |
|  | [protocol_discovery.go](../internal/sbctl/protocol_discovery.go) · [protocol_endpoint.go](../internal/sbctl/protocol_endpoint.go) · [protocol_management.go](../internal/sbctl/protocol_management.go) · [protocol_management_test.go](../internal/sbctl/protocol_management_test.go) · [protocol_preset.go](../internal/sbctl/protocol_preset.go) · [protocol_preset_test.go](../internal/sbctl/protocol_preset_test.go) |
|  | [protocol_quota_matrix_test.go](../internal/sbctl/protocol_quota_matrix_test.go) |
| `internal/sbctl/bootstrap/` | [install.sh](../internal/sbctl/bootstrap/install.sh) |
| `internal/sbctl/schema/` | [node.sql](../internal/sbctl/schema/node.sql) |
| `web/e2e/` | [node-batch-helpers.ts](../web/e2e/node-batch-helpers.ts) · [node-batch-recovery.spec.ts](../web/e2e/node-batch-recovery.spec.ts) · [node-batch.spec.ts](../web/e2e/node-batch.spec.ts) · [node-config.spec.ts](../web/e2e/node-config.spec.ts) · [node-maintenance.spec.ts](../web/e2e/node-maintenance.spec.ts) · [node-operator.spec.ts](../web/e2e/node-operator.spec.ts) |
|  | [node-page.ts](../web/e2e/node-page.ts) · [ops-and-protocols-v18.spec.ts](../web/e2e/ops-and-protocols-v18.spec.ts) |
| `web/src/components/business/` | [bootstrap-presets.tsx](../web/src/components/business/bootstrap-presets.tsx) · [enrollment-progress.tsx](../web/src/components/business/enrollment-progress.tsx) · [latency-badge.tsx](../web/src/components/business/latency-badge.tsx) · [node-batch-config-modal.tsx](../web/src/components/business/node-batch-config-modal.tsx) · [node-batch.tsx](../web/src/components/business/node-batch.tsx) · [node-config-diff.tsx](../web/src/components/business/node-config-diff.tsx) |
|  | [node-config.tsx](../web/src/components/business/node-config.tsx) · [node-fleet-matrix.tsx](../web/src/components/business/node-fleet-matrix.tsx) · [node-management.tsx](../web/src/components/business/node-management.tsx) · [node-probe-chart.tsx](../web/src/components/business/node-probe-chart.tsx) · [node-protocols.tsx](../web/src/components/business/node-protocols.tsx) · [node-quick-drawer.tsx](../web/src/components/business/node-quick-drawer.tsx) |
|  | [node-runtime.tsx](../web/src/components/business/node-runtime.tsx) · [node-setup.tsx](../web/src/components/business/node-setup.tsx) · [node-summary.tsx](../web/src/components/business/node-summary.tsx) · [node-tasks.tsx](../web/src/components/business/node-tasks.tsx) · [protocol-editor.tsx](../web/src/components/business/protocol-editor.tsx) · [scratch-protocol-generator.tsx](../web/src/components/business/scratch-protocol-generator.tsx) |
| `web/src/lib/` | [batch-config.ts](../web/src/lib/batch-config.ts) · [fleet-summary.ts](../web/src/lib/fleet-summary.ts) · [node-check.ts](../web/src/lib/node-check.ts) · [node-config-diff.ts](../web/src/lib/node-config-diff.ts) · [node-draft.ts](../web/src/lib/node-draft.ts) · [node-job-receipts.ts](../web/src/lib/node-job-receipts.ts) |
|  | [node-jobs.ts](../web/src/lib/node-jobs.ts) · [node-view.ts](../web/src/lib/node-view.ts) · [probe.ts](../web/src/lib/probe.ts) · [protocol-snippet.ts](../web/src/lib/protocol-snippet.ts) |
| `web/src/routes/` | [nodes.tsx](../web/src/routes/nodes.tsx) |
| `web/tests/` | [node-config.test.ts](../web/tests/node-config.test.ts) · [node-job-receipts.test.ts](../web/tests/node-job-receipts.test.ts) · [protocol-presets.test.ts](../web/tests/protocol-presets.test.ts) |

### 用户、授权与订阅

| 目录 | 文件 |
|---|---|
| `internal/sbctl/` | [api_public.go](../internal/sbctl/api_public.go) · [api_users.go](../internal/sbctl/api_users.go) · [control_operations.go](../internal/sbctl/control_operations.go) · [direct_grants_test.go](../internal/sbctl/direct_grants_test.go) · [evals_grants_test.go](../internal/sbctl/evals_grants_test.go) · [grant_contract_test.go](../internal/sbctl/grant_contract_test.go) |
|  | [grant_selection.go](../internal/sbctl/grant_selection.go) · [group_management.go](../internal/sbctl/group_management.go) · [hardening_public_test.go](../internal/sbctl/hardening_public_test.go) · [inbound_users.go](../internal/sbctl/inbound_users.go) · [node_routes.go](../internal/sbctl/node_routes.go) · [phase2_user_test.go](../internal/sbctl/phase2_user_test.go) |
|  | [phase4_groups_test.go](../internal/sbctl/phase4_groups_test.go) · [production_users_test.go](../internal/sbctl/production_users_test.go) · [publication_recovery_test.go](../internal/sbctl/publication_recovery_test.go) · [quota_matrix_test.go](../internal/sbctl/quota_matrix_test.go) · [subscription_access.go](../internal/sbctl/subscription_access.go) · [subscription_access_queue.go](../internal/sbctl/subscription_access_queue.go) |
|  | [subscription_client.go](../internal/sbctl/subscription_client.go) · [subscription_content.go](../internal/sbctl/subscription_content.go) · [subscription_endpoints.go](../internal/sbctl/subscription_endpoints.go) · [subscription_filter.go](../internal/sbctl/subscription_filter.go) · [subscription_history.go](../internal/sbctl/subscription_history.go) · [subscription_history_test.go](../internal/sbctl/subscription_history_test.go) |
|  | [subscription_metrics.go](../internal/sbctl/subscription_metrics.go) · [subscription_preview.go](../internal/sbctl/subscription_preview.go) · [subscription_profiles.go](../internal/sbctl/subscription_profiles.go) · [subscription_protocols.go](../internal/sbctl/subscription_protocols.go) · [subscription_publish.go](../internal/sbctl/subscription_publish.go) · [subscription_read.go](../internal/sbctl/subscription_read.go) |
|  | [subscription_refresh.go](../internal/sbctl/subscription_refresh.go) · [subscription_render.go](../internal/sbctl/subscription_render.go) · [subscription_transport.go](../internal/sbctl/subscription_transport.go) · [subscription_userinfo.go](../internal/sbctl/subscription_userinfo.go) · [subscriptions.go](../internal/sbctl/subscriptions.go) · [user_batch_create.go](../internal/sbctl/user_batch_create.go) |
|  | [user_batch_edit.go](../internal/sbctl/user_batch_edit.go) · [user_delete_test.go](../internal/sbctl/user_delete_test.go) · [user_enable.go](../internal/sbctl/user_enable.go) · [user_expiry_test.go](../internal/sbctl/user_expiry_test.go) · [user_grants.go](../internal/sbctl/user_grants.go) · [user_grants_test.go](../internal/sbctl/user_grants_test.go) |
|  | [user_input.go](../internal/sbctl/user_input.go) · [user_lifecycle.go](../internal/sbctl/user_lifecycle.go) · [user_lifecycle_test.go](../internal/sbctl/user_lifecycle_test.go) · [user_management.go](../internal/sbctl/user_management.go) · [user_management_test.go](../internal/sbctl/user_management_test.go) · [user_quota.go](../internal/sbctl/user_quota.go) |
|  | [user_quota_cycle.go](../internal/sbctl/user_quota_cycle.go) · [user_rotation.go](../internal/sbctl/user_rotation.go) · [user_usage_totals.go](../internal/sbctl/user_usage_totals.go) · [user_views.go](../internal/sbctl/user_views.go) |
| `web/e2e/` | [bidirectional-grants.spec.ts](../web/e2e/bidirectional-grants.spec.ts) · [subscription-publications.spec.ts](../web/e2e/subscription-publications.spec.ts) · [user-grants.spec.ts](../web/e2e/user-grants.spec.ts) · [user-workspace.spec.ts](../web/e2e/user-workspace.spec.ts) |
| `web/src/components/business/` | [group-manager.tsx](../web/src/components/business/group-manager.tsx) · [inbound-users-modal.tsx](../web/src/components/business/inbound-users-modal.tsx) · [node-endpoint-picker.tsx](../web/src/components/business/node-endpoint-picker.tsx) · [node-route-editor.tsx](../web/src/components/business/node-route-editor.tsx) · [pending-request-notice.tsx](../web/src/components/business/pending-request-notice.tsx) · [subscription-delivery.tsx](../web/src/components/business/subscription-delivery.tsx) |
|  | [subscription-link-card.tsx](../web/src/components/business/subscription-link-card.tsx) · [subscription-preview-modal.tsx](../web/src/components/business/subscription-preview-modal.tsx) · [subscription-publications.tsx](../web/src/components/business/subscription-publications.tsx) · [user-actions.tsx](../web/src/components/business/user-actions.tsx) · [user-batch.tsx](../web/src/components/business/user-batch.tsx) · [user-endpoints.tsx](../web/src/components/business/user-endpoints.tsx) |
|  | [user-grants.tsx](../web/src/components/business/user-grants.tsx) · [user-management.tsx](../web/src/components/business/user-management.tsx) · [user-quick-drawer.tsx](../web/src/components/business/user-quick-drawer.tsx) · [user-quota-controls.tsx](../web/src/components/business/user-quota-controls.tsx) · [user-records.tsx](../web/src/components/business/user-records.tsx) · [user-subscription-access.tsx](../web/src/components/business/user-subscription-access.tsx) |
| `web/src/lib/` | [grant-scope.ts](../web/src/lib/grant-scope.ts) · [grants.ts](../web/src/lib/grants.ts) · [pending-request.ts](../web/src/lib/pending-request.ts) · [quota.ts](../web/src/lib/quota.ts) · [user-archive.ts](../web/src/lib/user-archive.ts) |
| `web/src/routes/` | [users.tsx](../web/src/routes/users.tsx) |
| `web/tests/` | [grant-scope.test.ts](../web/tests/grant-scope.test.ts) · [quota.test.ts](../web/tests/quota.test.ts) |

### 流量、账期与定位

| 目录 | 文件 |
|---|---|
| `internal/sbctl/` | [agent_billing_test.go](../internal/sbctl/agent_billing_test.go) · [api_traffic.go](../internal/sbctl/api_traffic.go) · [billing.go](../internal/sbctl/billing.go) · [billing_inbound.go](../internal/sbctl/billing_inbound.go) · [billing_interface.go](../internal/sbctl/billing_interface.go) · [billing_view.go](../internal/sbctl/billing_view.go) |
|  | [connection_cache.go](../internal/sbctl/connection_cache.go) · [connection_query.go](../internal/sbctl/connection_query.go) · [connection_report.go](../internal/sbctl/connection_report.go) · [connection_report_test.go](../internal/sbctl/connection_report_test.go) · [connection_retention.go](../internal/sbctl/connection_retention.go) · [connection_scan.go](../internal/sbctl/connection_scan.go) |
|  | [connection_sync.go](../internal/sbctl/connection_sync.go) · [connection_sync_test.go](../internal/sbctl/connection_sync_test.go) · [connection_targets.go](../internal/sbctl/connection_targets.go) · [core_ledger_test.go](../internal/sbctl/core_ledger_test.go) · [evals_billing_test.go](../internal/sbctl/evals_billing_test.go) · [history_attribution.go](../internal/sbctl/history_attribution.go) |
|  | [history_attribution_test.go](../internal/sbctl/history_attribution_test.go) · [history_export.go](../internal/sbctl/history_export.go) · [host_interface.go](../internal/sbctl/host_interface.go) · [host_interface_test.go](../internal/sbctl/host_interface_test.go) · [ip_geolocation.go](../internal/sbctl/ip_geolocation.go) · [ip_geolocation_test.go](../internal/sbctl/ip_geolocation_test.go) |
|  | [ip_lookup.go](../internal/sbctl/ip_lookup.go) · [ip_lookup_test.go](../internal/sbctl/ip_lookup_test.go) · [ip_sources.go](../internal/sbctl/ip_sources.go) · [ip_xdb.go](../internal/sbctl/ip_xdb.go) · [live_benchmark_test.go](../internal/sbctl/live_benchmark_test.go) · [live_buffer.go](../internal/sbctl/live_buffer.go) |
|  | [live_minutes.go](../internal/sbctl/live_minutes.go) · [live_minutes_test.go](../internal/sbctl/live_minutes_test.go) · [live_rate_test.go](../internal/sbctl/live_rate_test.go) · [live_targets.go](../internal/sbctl/live_targets.go) · [managed_traffic.go](../internal/sbctl/managed_traffic.go) · [managed_usage_ledger.go](../internal/sbctl/managed_usage_ledger.go) |
|  | [node_auto_drain.go](../internal/sbctl/node_auto_drain.go) · [node_ledger.go](../internal/sbctl/node_ledger.go) · [phase3_billing_test.go](../internal/sbctl/phase3_billing_test.go) · [production_ledger_test.go](../internal/sbctl/production_ledger_test.go) · [production_retention_test.go](../internal/sbctl/production_retention_test.go) · [snapshot.go](../internal/sbctl/snapshot.go) |
|  | [statistics_config.go](../internal/sbctl/statistics_config.go) · [statistics_test.go](../internal/sbctl/statistics_test.go) · [telemetry_export.go](../internal/sbctl/telemetry_export.go) · [traffic.go](../internal/sbctl/traffic.go) · [traffic_attribution_test.go](../internal/sbctl/traffic_attribution_test.go) · [traffic_history.go](../internal/sbctl/traffic_history.go) |
|  | [traffic_history_replacement_test.go](../internal/sbctl/traffic_history_replacement_test.go) · [traffic_history_series.go](../internal/sbctl/traffic_history_series.go) · [traffic_history_test.go](../internal/sbctl/traffic_history_test.go) · [traffic_hourly_test.go](../internal/sbctl/traffic_hourly_test.go) · [traffic_ledger.go](../internal/sbctl/traffic_ledger.go) · [traffic_preflight_test.go](../internal/sbctl/traffic_preflight_test.go) |
|  | [traffic_runtime.go](../internal/sbctl/traffic_runtime.go) · [traffic_workflow_http_test.go](../internal/sbctl/traffic_workflow_http_test.go) · [usage_projection.go](../internal/sbctl/usage_projection.go) |
| `internal/sbctl/schema/` | [ledger.sql](../internal/sbctl/schema/ledger.sql) · [traffic.sql](../internal/sbctl/schema/traffic.sql) |
| `internal/sbctl/testdata/ip-geo/` | [GeoIP2-City-Test.mmdb](../internal/sbctl/testdata/ip-geo/GeoIP2-City-Test.mmdb) |
| `web/e2e/` | [connection-ip-location.spec.ts](../web/e2e/connection-ip-location.spec.ts) · [traffic-attribution.spec.ts](../web/e2e/traffic-attribution.spec.ts) · [traffic-history.spec.ts](../web/e2e/traffic-history.spec.ts) · [traffic-live.spec.ts](../web/e2e/traffic-live.spec.ts) · [traffic.spec.ts](../web/e2e/traffic.spec.ts) |
| `web/src/components/business/` | [analysis-chart.tsx](../web/src/components/business/analysis-chart.tsx) · [connection-detail-table.tsx](../web/src/components/business/connection-detail-table.tsx) · [connection-filters.tsx](../web/src/components/business/connection-filters.tsx) · [connection-trend.tsx](../web/src/components/business/connection-trend.tsx) · [ip-location.tsx](../web/src/components/business/ip-location.tsx) · [live-sparkline.tsx](../web/src/components/business/live-sparkline.tsx) |
|  | [node-billing-editor.tsx](../web/src/components/business/node-billing-editor.tsx) · [node-interface.tsx](../web/src/components/business/node-interface.tsx) · [protocol-traffic.tsx](../web/src/components/business/protocol-traffic.tsx) · [traffic-connections.tsx](../web/src/components/business/traffic-connections.tsx) · [traffic-context.tsx](../web/src/components/business/traffic-context.tsx) · [traffic-date-picker.tsx](../web/src/components/business/traffic-date-picker.tsx) |
|  | [traffic-explorer.tsx](../web/src/components/business/traffic-explorer.tsx) · [traffic-live.tsx](../web/src/components/business/traffic-live.tsx) · [traffic-managed-users.tsx](../web/src/components/business/traffic-managed-users.tsx) · [traffic-minutes.tsx](../web/src/components/business/traffic-minutes.tsx) · [traffic-rankings.tsx](../web/src/components/business/traffic-rankings.tsx) · [traffic-trend.tsx](../web/src/components/business/traffic-trend.tsx) |
|  | [user-node-flow.tsx](../web/src/components/business/user-node-flow.tsx) |
| `web/src/lib/` | [connection-analysis.ts](../web/src/lib/connection-analysis.ts) · [traffic-flow.ts](../web/src/lib/traffic-flow.ts) · [traffic.ts](../web/src/lib/traffic.ts) |
| `web/src/routes/` | [usage.tsx](../web/src/routes/usage.tsx) |
| `web/src/styles/` | [traffic-flow.css](../web/src/styles/traffic-flow.css) |
| `web/tests/` | [traffic-flow.test.ts](../web/tests/traffic-flow.test.ts) · [traffic.test.ts](../web/tests/traffic.test.ts) |

### 控制台框架与交互

| 目录 | 文件 |
|---|---|
| `web/e2e/` | [console-navigation.spec.ts](../web/e2e/console-navigation.spec.ts) · [console-recovery.spec.ts](../web/e2e/console-recovery.spec.ts) · [console-theme-system.spec.ts](../web/e2e/console-theme-system.spec.ts) · [console-viewport.spec.ts](../web/e2e/console-viewport.spec.ts) · [console.spec.ts](../web/e2e/console.spec.ts) · [controller-enhancements.spec.ts](../web/e2e/controller-enhancements.spec.ts) |
|  | [managed-workspace.spec.ts](../web/e2e/managed-workspace.spec.ts) · [management.spec.ts](../web/e2e/management.spec.ts) · [overview-regions.spec.ts](../web/e2e/overview-regions.spec.ts) · [signal-console.spec.ts](../web/e2e/signal-console.spec.ts) · [v19-delivery-and-fleet.spec.ts](../web/e2e/v19-delivery-and-fleet.spec.ts) · [workflow-guards.spec.ts](../web/e2e/workflow-guards.spec.ts) |
|  | [workspace.spec.ts](../web/e2e/workspace.spec.ts) |
| `web/` | [index.html](../web/index.html) |
| `web/public/` | [favicon.svg](../web/public/favicon.svg) · [theme-init.js](../web/public/theme-init.js) |
| `web/src/components/atlas/` | [atlas-view.tsx](../web/src/components/atlas/atlas-view.tsx) · [globe.tsx](../web/src/components/atlas/globe.tsx) · [land-mask.json](../web/src/components/atlas/land-mask.json) · [region-overview.tsx](../web/src/components/atlas/region-overview.tsx) · [regions.ts](../web/src/components/atlas/regions.ts) |
| `web/src/components/business/` | [command-palette.tsx](../web/src/components/business/command-palette.tsx) · [common.tsx](../web/src/components/business/common.tsx) · [console-navigation.tsx](../web/src/components/business/console-navigation.tsx) · [data-state.tsx](../web/src/components/business/data-state.tsx) · [data-table.tsx](../web/src/components/business/data-table.tsx) · [overview-tasks.tsx](../web/src/components/business/overview-tasks.tsx) |
|  | [sortable-header.tsx](../web/src/components/business/sortable-header.tsx) · [status.tsx](../web/src/components/business/status.tsx) · [workspace-tabs.tsx](../web/src/components/business/workspace-tabs.tsx) |
| `web/src/components/ui/` | [badge.tsx](../web/src/components/ui/badge.tsx) · [button.tsx](../web/src/components/ui/button.tsx) · [chart.tsx](../web/src/components/ui/chart.tsx) · [checkbox.tsx](../web/src/components/ui/checkbox.tsx) · [console-theme.tsx](../web/src/components/ui/console-theme.tsx) · [dialog.tsx](../web/src/components/ui/dialog.tsx) |
|  | [input.tsx](../web/src/components/ui/input.tsx) · [label.tsx](../web/src/components/ui/label.tsx) · [select.tsx](../web/src/components/ui/select.tsx) · [textarea.tsx](../web/src/components/ui/textarea.tsx) |
| `web/src/hooks/` | [use-command-search.ts](../web/src/hooks/use-command-search.ts) · [use-copy-feedback.ts](../web/src/hooks/use-copy-feedback.ts) · [use-mobile.ts](../web/src/hooks/use-mobile.ts) |
| `web/src/lib/` | [format.ts](../web/src/lib/format.ts) · [recent-items.ts](../web/src/lib/recent-items.ts) · [table-sort.ts](../web/src/lib/table-sort.ts) · [theme.tsx](../web/src/lib/theme.tsx) · [timezone.ts](../web/src/lib/timezone.ts) · [toast.ts](../web/src/lib/toast.ts) |
|  | [utils.ts](../web/src/lib/utils.ts) |
| `web/src/` | [main.tsx](../web/src/main.tsx) · [router.tsx](../web/src/router.tsx) |
| `web/src/routes/` | [overview.tsx](../web/src/routes/overview.tsx) · [secondary.tsx](../web/src/routes/secondary.tsx) · [shell.tsx](../web/src/routes/shell.tsx) |
| `web/src/styles/` | [atlas.css](../web/src/styles/atlas.css) · [fonts.css](../web/src/styles/fonts.css) · [globals.css](../web/src/styles/globals.css) · [palette.generated.css](../web/src/styles/palette.generated.css) · [palette.json](../web/src/styles/palette.json) |
| `web/src/styles/fonts/` | [nunito-latin.woff2](../web/src/styles/fonts/nunito-latin.woff2) · [yuan-medium.woff2](../web/src/styles/fonts/yuan-medium.woff2) · [yuan-regular.woff2](../web/src/styles/fonts/yuan-regular.woff2) |
| `web/tests/` | [dependency-security.test.ts](../web/tests/dependency-security.test.ts) · [ops-utils.test.ts](../web/tests/ops-utils.test.ts) · [production-readiness.test.ts](../web/tests/production-readiness.test.ts) · [recent-items.test.ts](../web/tests/recent-items.test.ts) · [stability.test.ts](../web/tests/stability.test.ts) |

### 接口契约与演示服务

| 目录 | 文件 |
|---|---|
| `contracts/` | [embed.go](../contracts/embed.go) · [openapi.json](../contracts/openapi.json) |
| `internal/sbctl/` | [api_contract_test.go](../internal/sbctl/api_contract_test.go) · [contract_helpers_test.go](../internal/sbctl/contract_helpers_test.go) |
| `web/scripts/` | [check-contract.mjs](../web/scripts/check-contract.mjs) |
| `web/src/api/` | [client.ts](../web/src/api/client.ts) · [types.ts](../web/src/api/types.ts) |
| `web/src/api/generated/` | [operations-nodes-1.d.ts](../web/src/api/generated/operations-nodes-1.d.ts) · [operations-nodes-2.d.ts](../web/src/api/generated/operations-nodes-2.d.ts) · [operations-nodes-3.d.ts](../web/src/api/generated/operations-nodes-3.d.ts) · [operations-nodes-4.d.ts](../web/src/api/generated/operations-nodes-4.d.ts) · [operations-nodes-5.d.ts](../web/src/api/generated/operations-nodes-5.d.ts) · [operations-subscriptions-1.d.ts](../web/src/api/generated/operations-subscriptions-1.d.ts) |
|  | [operations-system-1.d.ts](../web/src/api/generated/operations-system-1.d.ts) · [operations-system-2.d.ts](../web/src/api/generated/operations-system-2.d.ts) · [operations-traffic-1.d.ts](../web/src/api/generated/operations-traffic-1.d.ts) · [operations-traffic-2.d.ts](../web/src/api/generated/operations-traffic-2.d.ts) · [operations-users-1.d.ts](../web/src/api/generated/operations-users-1.d.ts) · [operations-users-2.d.ts](../web/src/api/generated/operations-users-2.d.ts) |
|  | [operations-users-3.d.ts](../web/src/api/generated/operations-users-3.d.ts) · [paths-nodes-1.d.ts](../web/src/api/generated/paths-nodes-1.d.ts) · [paths-nodes-2.d.ts](../web/src/api/generated/paths-nodes-2.d.ts) · [paths-subscriptions-1.d.ts](../web/src/api/generated/paths-subscriptions-1.d.ts) · [paths-system-1.d.ts](../web/src/api/generated/paths-system-1.d.ts) · [paths-system-2.d.ts](../web/src/api/generated/paths-system-2.d.ts) |
|  | [paths-traffic-1.d.ts](../web/src/api/generated/paths-traffic-1.d.ts) · [paths-users-1.d.ts](../web/src/api/generated/paths-users-1.d.ts) · [paths-users-2.d.ts](../web/src/api/generated/paths-users-2.d.ts) · [schema.d.ts](../web/src/api/generated/schema.d.ts) · [schemas-nodes-1.d.ts](../web/src/api/generated/schemas-nodes-1.d.ts) · [schemas-nodes-2.d.ts](../web/src/api/generated/schemas-nodes-2.d.ts) |
|  | [schemas-nodes-3.d.ts](../web/src/api/generated/schemas-nodes-3.d.ts) · [schemas-subscriptions-1.d.ts](../web/src/api/generated/schemas-subscriptions-1.d.ts) · [schemas-system-1.d.ts](../web/src/api/generated/schemas-system-1.d.ts) · [schemas-system-2.d.ts](../web/src/api/generated/schemas-system-2.d.ts) · [schemas-traffic-1.d.ts](../web/src/api/generated/schemas-traffic-1.d.ts) · [schemas-traffic-2.d.ts](../web/src/api/generated/schemas-traffic-2.d.ts) |
|  | [schemas-users-1.d.ts](../web/src/api/generated/schemas-users-1.d.ts) |
| `web/src/demo/` | [batch-routes.ts](../web/src/demo/batch-routes.ts) · [components-page.tsx](../web/src/demo/components-page.tsx) · [fixtures.ts](../web/src/demo/fixtures.ts) · [grants-routes.ts](../web/src/demo/grants-routes.ts) · [groups-routes.ts](../web/src/demo/groups-routes.ts) · [metadata-routes.ts](../web/src/demo/metadata-routes.ts) |
|  | [node-checks-routes.ts](../web/src/demo/node-checks-routes.ts) · [node-management.ts](../web/src/demo/node-management.ts) · [node-projections.ts](../web/src/demo/node-projections.ts) · [overview-routes.ts](../web/src/demo/overview-routes.ts) · [paginate.ts](../web/src/demo/paginate.ts) · [queries-routes.ts](../web/src/demo/queries-routes.ts) |
|  | [state.ts](../web/src/demo/state.ts) · [subscription-publications.ts](../web/src/demo/subscription-publications.ts) · [subscription-routes.ts](../web/src/demo/subscription-routes.ts) · [system-routes.ts](../web/src/demo/system-routes.ts) · [traffic.ts](../web/src/demo/traffic.ts) · [transport.ts](../web/src/demo/transport.ts) |
|  | [users-routes.ts](../web/src/demo/users-routes.ts) |
| `web/tests/` | [api-recovery.test.ts](../web/tests/api-recovery.test.ts) · [contracts.test.ts](../web/tests/contracts.test.ts) · [system-contracts.test.ts](../web/tests/system-contracts.test.ts) |

### 构建、部署与验证

| 目录 | 文件 |
|---|---|
| `./` | [.dockerignore](../.dockerignore) · [.gitignore](../.gitignore) · [.node-version](../.node-version) · [Makefile](../Makefile) |
| `.github/ISSUE_TEMPLATE/` | [bug.yml](../.github/ISSUE_TEMPLATE/bug.yml) · [config.yml](../.github/ISSUE_TEMPLATE/config.yml) · [feature.yml](../.github/ISSUE_TEMPLATE/feature.yml) |
| `.github/workflows/` | [ci.yml](../.github/workflows/ci.yml) · [compose-onboarding.yml](../.github/workflows/compose-onboarding.yml) · [export-image.yml](../.github/workflows/export-image.yml) · [fleet-native.yml](../.github/workflows/fleet-native.yml) · [promote-stable.yml](../.github/workflows/promote-stable.yml) · [release.yml](../.github/workflows/release.yml) |
| `internal/sbctl/` | [acceptance.go](../internal/sbctl/acceptance.go) · [acceptance_cleanup.go](../internal/sbctl/acceptance_cleanup.go) · [acceptance_cleanup_test.go](../internal/sbctl/acceptance_cleanup_test.go) · [acceptance_evidence.go](../internal/sbctl/acceptance_evidence.go) · [acceptance_test.go](../internal/sbctl/acceptance_test.go) · [test_init_test.go](../internal/sbctl/test_init_test.go) |
|  | [version_test.go](../internal/sbctl/version_test.go) |
| `ops/controller/` | [Dockerfile](../ops/controller/Dockerfile) · [backup-docker.sh](../ops/controller/backup-docker.sh) · [bootstrap-controller.sh](../ops/controller/bootstrap-controller.sh) · [compose.ip-geolocation.yaml](../ops/controller/compose.ip-geolocation.yaml) · [compose.yaml](../ops/controller/compose.yaml) · [sbctl-backup.service](../ops/controller/sbctl-backup.service) |
|  | [sbctl-backup.timer](../ops/controller/sbctl-backup.timer) · [server.example.toml](../ops/controller/server.example.toml) · [sing-box.compose.example.yaml](../ops/controller/sing-box.compose.example.yaml) |
| `ops/controller/evidence/` | [stable.example.json](../ops/controller/evidence/stable.example.json) |
| `scripts/` | [bump-version.sh](../scripts/bump-version.sh) · [candidate-smoke.sh](../scripts/candidate-smoke.sh) · [check-map.mjs](../scripts/check-map.mjs) · [check-map.sh](../scripts/check-map.sh) · [compose-onboarding-smoke.sh](../scripts/compose-onboarding-smoke.sh) · [controller-preflight-test.sh](../scripts/controller-preflight-test.sh) |
|  | [fleet-runtime.mjs](../scripts/fleet-runtime.mjs) · [http-lifecycle-smoke.mjs](../scripts/http-lifecycle-smoke.mjs) · [http-services.mjs](../scripts/http-services.mjs) · [image-drill-runner.sh](../scripts/image-drill-runner.sh) · [native-fleet-smoke.mjs](../scripts/native-fleet-smoke.mjs) · [production-smoke.sh](../scripts/production-smoke.sh) |
|  | [project-map.mjs](../scripts/project-map.mjs) · [project-map.test.mjs](../scripts/project-map.test.mjs) · [release-gate-test.sh](../scripts/release-gate-test.sh) · [release-gate.sh](../scripts/release-gate.sh) · [synthetic-agent.mjs](../scripts/synthetic-agent.mjs) · [verify-inbound-discovery.mjs](../scripts/verify-inbound-discovery.mjs) |
| `web/` | [.env.development](../web/.env.development) · [.npmrc](../web/.npmrc) · [components.json](../web/components.json) · [eslint.config.js](../web/eslint.config.js) · [package.json](../web/package.json) · [playwright.config.ts](../web/playwright.config.ts) |
|  | [pnpm-lock.yaml](../web/pnpm-lock.yaml) · [pnpm-workspace.yaml](../web/pnpm-workspace.yaml) · [tsconfig.json](../web/tsconfig.json) · [vite.config.ts](../web/vite.config.ts) · [vitest.config.ts](../web/vitest.config.ts) |
| `web/patches/` | [deepmerge@4.3.1.patch](../web/patches/deepmerge%404.3.1.patch) |
| `web/scripts/` | [check-production.mjs](../web/scripts/check-production.mjs) · [generate-atlas-land.py](../web/scripts/generate-atlas-land.py) · [subset-console-fonts.py](../web/scripts/subset-console-fonts.py) · [theme-css.mjs](../web/scripts/theme-css.mjs) |

### 文档与许可

| 目录 | 文件 |
|---|---|
| `.github/` | [PULL_REQUEST_TEMPLATE.md](../.github/PULL_REQUEST_TEMPLATE.md) |
| `./` | [AGENTS.md](../AGENTS.md) · [CHANGELOG.md](../CHANGELOG.md) · [CLAUDE.md](../CLAUDE.md) · [README.md](../README.md) |
| `docs/` | [ARCHITECTURE.md](../docs/ARCHITECTURE.md) · [ROADMAP.md](../docs/ROADMAP.md) · [STRUCTURE.md](../docs/STRUCTURE.md) · [WORKFLOW.md](../docs/WORKFLOW.md) · [console-renewal.md](../docs/console-renewal.md) · [ip-geolocation-evaluation.md](../docs/ip-geolocation-evaluation.md) |
|  | [management.md](../docs/management.md) · [operator-quick-reference.md](../docs/operator-quick-reference.md) |
| `docs/development/` | [access.md](../docs/development/access.md) · [agent.md](../docs/development/agent.md) · [api.md](../docs/development/api.md) · [console.md](../docs/development/console.md) · [control.md](../docs/development/control.md) · [delivery.md](../docs/development/delivery.md) |
|  | [nodes.md](../docs/development/nodes.md) · [traffic.md](../docs/development/traffic.md) |
| `internal/sbctl/testdata/ip-geo/` | [LICENSE-MIT](../internal/sbctl/testdata/ip-geo/LICENSE-MIT) · [README.md](../internal/sbctl/testdata/ip-geo/README.md) |
| `ops/controller/` | [README.md](../ops/controller/README.md) · [backup.md](../ops/controller/backup.md) · [release.md](../ops/controller/release.md) |
| `web/public/licenses/` | [lxgw-975-yuan-sc-OFL.txt](../web/public/licenses/lxgw-975-yuan-sc-OFL.txt) · [nunito-OFL.txt](../web/public/licenses/nunito-OFL.txt) |
