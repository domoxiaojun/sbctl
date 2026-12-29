# 主控、鉴权与存储

## 请求从哪里进入

| 层 | 修改入口 | 责任 |
|---|---|---|
| 进程 | [main.go](../../cmd/sbctl/main.go) → [cli.go](../../internal/sbctl/cli.go) → [cli_control.go](../../internal/sbctl/cli_control.go) | 帮助、只读订阅和恢复命令可先行返回。管理命令加载 Settings，服务生命周期在 [cli_runtime.go](../../internal/sbctl/cli_runtime.go) |
| HTTP | [api.go](../../internal/sbctl/api.go) → [api_request.go](../../internal/sbctl/api_request.go) → [api_compression.go](../../internal/sbctl/api_compression.go) | 统一请求上限、异常映射和压缩。管理路由经 adminRoute 注入管理员，流式传输保留 Flush |
| 身份 | [auth_limits.go](../../internal/sbctl/auth_limits.go)、[auth_session.go](../../internal/sbctl/auth_session.go)、[totp.go](../../internal/sbctl/totp.go)、[admin_security.go](../../internal/sbctl/admin_security.go)、[admin_totp.go](../../internal/sbctl/admin_totp.go) | 登录限流、会话、一次性验证码、密码与二次验证生命周期分别维护 |
| 读写 | [control.go](../../internal/sbctl/control.go)、[views.go](../../internal/sbctl/views.go)、[database.go](../../internal/sbctl/database.go) | Control 按 actor、路径与请求键识别重试。Views 读取快照并分页。transaction 管理提交与回滚 |
| 维护 | [control_health.go](../../internal/sbctl/control_health.go) → [backup.go](../../internal/sbctl/backup.go) → [backup_verification.go](../../internal/sbctl/backup_verification.go)、[backup_restore.go](../../internal/sbctl/backup_restore.go) | 健康页只返回策略摘要。区分备份完成、独立恢复验证与最近有效恢复点 |

## 改动边界

- 新增管理写操作时沿用会话、Origin、CSRF 和请求键检查。校验版本后再改状态，业务写入与持久幂等结果同一事务提交。短时敏感结果沿用内存重放路径。
- 新表同时检查 [初始化 SQL](../../internal/sbctl/schema/control.sql)、[database_migrations.go](../../internal/sbctl/database_migrations.go) 的增量迁移与 [database_init.go](../../internal/sbctl/database_init.go) 的已有库检查。连接池驱逐在 [database_pool.go](../../internal/sbctl/database_pool.go)，维护操作在 [database_maintenance.go](../../internal/sbctl/database_maintenance.go)。
- 密钥载入及密文处理见 [security.go](../../internal/sbctl/security.go)，轮换与中断恢复见 [key_rotation.go](../../internal/sbctl/key_rotation.go)、[key_rotation_recovery.go](../../internal/sbctl/key_rotation_recovery.go)。日志经 [observability.go](../../internal/sbctl/observability.go) 脱敏。告警设置、投递重试和 Prometheus 输出分别看 [notification_settings.go](../../internal/sbctl/notification_settings.go)、[webhook_delivery.go](../../internal/sbctl/webhook_delivery.go)、[prometheus.go](../../internal/sbctl/prometheus.go)。

## 验证

运行 `go test ./internal/sbctl -run 'Test(ContractListener|EnrollmentUsesActualListener|TOTPAntiReplay|BackupVerification|DatabaseReadWrite)' -count=1`。登录、恢复或迁移变化还要走临时数据库的失败和重试路径。

[结构树](../STRUCTURE.md) · [系统架构](../ARCHITECTURE.md) · [修改与验收](../WORKFLOW.md)
