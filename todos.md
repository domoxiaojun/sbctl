# sbctl 完善计划

由项目维护者与编码助手共同跟踪演进状态；当前基线为 **v0.15.0**（已同步公网 IP 白名单免 Tailscale 接入、源 IP 与授权用户流量归因及流量分析重构）。

状态：`[x]` 已完成，`[ ]` 未开始，`[~]` 进行中。

## 1. 已完成里程碑（v0.7.0 – v0.15.0）

- [x] **并发执行与恢复**：`Worker.Run` 与 `SyncConfigSnapshots` 支持 `--parallel N` 并行处理，保留授权与撤销优先通道及中断自愈（`1.1`、`2.1`、`2.5`）。
- [x] **零 SSH 单容器架构与接入**：移除宿主机 SSH / `sbctl-node` 分支（旧版宿主模拟器代码隔离在 `internal/sbctl/sim_*_test.go`），改为容器内 `Agent` 主动长轮询与 `AgentHub` 瞬时唤醒（`2.7`、`6.12`）。
- [x] **多节点生命周期、编排与路由自定义**：支持节点禁用/恢复/删除（`2.2`）、多节点组编排与授权同步（`2.4`）、批量操作（`2.3`）以及按节点/入口自定义订阅路由标签与中转覆盖（`6.15`）。
- [x] **完整配置观测与热重载**：支持节点全量配置快照加密观测、接管以及任意结构/片段与核心七协议热重载回滚（`3.1`、`3.2`）。
- [x] **多维度统计、账期与配额联动**：支持小时/日/月趋势与 CSV 导出（`4.1`–`4.4`）、节点账期自定义时区（含 `time/tzdata` 内置）及网卡观测、用户到期时间与流量配额限制及超额自动禁用（`4.5`、`4.6`、`6.14`）。
- [x] **告警推送与可观测性**：支持告警 Webhook（含 `user-quota` 分类、`5xx` 退避重试与恢复通知）与 `sbctl doctor` 自检（`5.2`）。
- [x] **数据库受控迁移与定期清理**：`database.go` 新增 `schemaMigrations` 与并发安全的连接池驱逐；订阅访问日志周期性清理孤儿 `.jsonl`（`5.4`、`6.3`、`6.6`）。
- [x] **登录安全、代理边界与工程门禁**：支持 `sbctl reset-password`（`6.1`）、`trusted_proxies` 登录限流与 `agentPeer` 防反代穿透校验、GitHub Actions 日常 CI 与发版多架构冒烟检查（`1.2`、`5.3`、`6.20`）。
- [x] **2026-12-07 全面审查修复**：补齐 `traffic.db` 故障时配额与订阅安全保护、多组节点元数据保存校验、`node-jobs/{id}/retry` 幂等键、HTTP SSE 优雅关闭及多标签页 `403 CSRF_REJECTED` 自动刷新恢复。
- [x] **2026-12-07 生产就绪三阶段落地**：补齐主控冷启动与离线备份恢复脚本（`bootstrap-controller.sh`、`backup-docker.sh`）、Nginx/Caddy 反代模板、`/readyz` 与 `/api/v1/system/{health,backup}`、零 SSH 多协议首启预设与 TLS 目录挂载（`mount_dir`）、Web 确认 `LEDGER_CHANGED` 账本换代与 TLS 证书到期检测、管理员修改密码/注销其他会话与 RFC 6238 TOTP 两步验证（含 `sbctl reset-totp`）、批量新增用户（`POST /api/v1/users/batch`）以及本地可运行二进制闭环冒烟脚本（`scripts/production-smoke.sh`）。
- [x] **v0.13.0 全量审查与轻量加固**：新增 `--agent-listen` 独立 Agent 监听与 `AdminOnlyAPI` 隔离、`compose.yaml` 切换 `network_mode: host` 保留真实 Tailscale 源 IP；TOTP `last_step` 单调防重放、敏感接口限流与 60s 有界内存短期幂等；TLS 探测 `dialer.Control` 防 SSRF 与并发超时；备份/TLS 同键并发锁；公开订阅爬虫零落盘与日志清洗；消除空闲 SQLite 写锁风暴、`Reconcile` 指纹跳过与自愈、`DeleteNode` 清理运行时流量并保留配额历史、清理过期会话/注册码/终态命令；移除死代码 `ledger` 迁移与冗余前端 `cn` 依赖。
- [x] **生产就绪全面优化（50–100 节点 / 2000+ 用户轻量单主控扩容与加固）**：补齐 `slog` JSON 结构化日志、`/metrics` 访问隔离与 `healthcheck` 子命令、优雅停机协调；修复过期/超额自动禁用 TOCTOU、`ResetSubscription` 文件锁重入死锁及 `DeleteNode` 告警/运行时深度清理；落地 `PublicIndexBatch` 原子发布、异步订阅访问日志批量落盘与 5s 爬虫去重、`user_quota` 增量缓存、`connections` 50 万行裁剪、超 10 用户组变更异步刷新；加固 `binding_presets` `enc:` 加密、Argon2 移出写事务、16-hex 恢复码、`alert_webhook` SSRF 阻断与 HMAC-SHA256 签名、`rotate-key` 离线主密钥轮换 CLI 与 TLS 自动巡检；新增 `POST /api/v1/alerts/ack-batch` 与 `POST /api/v1/users/batch-metadata`；强化容器/Compose/反代模板、CI/Release 门禁、历史脚本归档 `ops/legacy/` 及资产脱敏；完成前端统一时区/DST、API 超时/非 JSON/401/CSRF Single-Flight 容错、分页与批量管理及生产包 demo 隔离回归测试。

## 2. 后续演进建议（待排期）

- [x] **二步验证（TOTP）**：已完成控制台绑定二维码、8 枚一次性备用恢复码与 `sbctl reset-totp`（`6.2`）。
- [x] **主密钥轮换（`master.key` 离线重新加密）**：备份恢复演练已完成自动化脚本（`backup-docker.sh --verify`），`sbctl rotate-key` 离线全表重新加密、清空历史会话与旧密钥自动备份工具已落地并经回归验证（`internal/sbctl/key_rotation.go`、`5.1`、`6.5`）。
- [ ] **配置历史版本对比与多节点批量下发配置**：批量建用户已完成（`POST /api/v1/users/batch`）；节点完整配置历史差异对比与多节点同步下发配置待排期（`3.3`、`3.4`）。
- [ ] **真实多节点与前后端全栈 E2E 集成**：单机完整端到端及契约测试与二进制冒烟测试已落地（`production_e2e_test.go`、`production-smoke.sh`）；多物理节点灰度集群验收与跨地区聚合看板按需演进（`4.2`、`6.19`）。
- [ ] **操作确认约束**：生产部署、节点升级与重启仍严格要求用户明确确认，不随代码修改自动触发。
