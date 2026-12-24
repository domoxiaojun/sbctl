# Changelog

本文件遵循 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/) 规范，版本号遵循 [Semantic Versioning](https://semver.org/lang/zh-CN/)。

所有功能开发、缺陷修复与破坏性变更在合并到 `main` 时先记录在 `[Unreleased]` 下，发版时归入对应版本号。

## [Unreleased]

## [0.15.3] - 2026-12-24

### Added
- 节点「协议入口」页面新增关联用户列与行选中详情面板：点击任意协议入口可查看该入口下的 sbctl 受管用户列表、节点 `config.json` 本地用户列表（不回显密钥）及快捷编辑/启停操作。
- 后端 `GET /api/v1/nodes/{id}/config` 的 `ProtocolItem` 新增 `local_users` 与 `managed_users` 字段并同步 OpenAPI 契约与前端类型。

### Fixed
- 优化「新增/编辑协议入口」弹窗表单校验反馈：提交按钮不可用时直接展示具体原因（如模板缺失、标签/端口未填或密码不足 16 位）。

## [0.15.2] - 2026-12-24

### Added
- 新增 `sbctl compact [--db all|control|traffic]` 维护命令，用于离线/维护窗口将存量数据库切换为 `PRAGMA auto_vacuum=INCREMENTAL` 并执行 `VACUUM` + `wal_checkpoint(TRUNCATE)` 一次性回收历史空闲页。

### Fixed
- 修复 `SyncConfigSnapshots` 对处于 `pending_restart` / `conflict` 且 `runtime_epoch` 与配置摘要未变化节点每 5 秒重复拉取 `config_snapshot` 的问题，改为 5 分钟兜底核对（节点重启或配置变更时仍立即同步）。
- 优化 `AgentTransport.Call`：同步调用消费完 `done` 响应后立即清空 `agent_commands.response_ciphertext`，并将 `config_snapshot` 终态保留期缩短至 1 小时，防止大密文堆积撑爆 `control.db`。
- 修复增量空间回收机制：`incrementalVacuum` 在 `freelist_count > 0` 时持续按每轮 2048 页回收（不再要求本轮刚删除数据），覆盖 `control.db` 与 `traffic.db`，并在 `-wal` 达到 16 MiB 时触发 `wal_checkpoint(TRUNCATE)`。
- 移除 `traffic.db` 的 `connections` 表上 3 个纯冗余二级索引（`traffic_connections_{domain,outbound,rule}`）并增加存量库自动清理迁移，同时为 `subscription_publications` 增加每用户最近 20 版保留上限。

## [0.15.1] - 2026-12-24

### Changed
- 清理过期历史文档与验收附件（`docs/qa/`、`plan.md`、`todos.md`、`ops/legacy/`、`ops/pilots/` 等），确立文档单一事实源（`README.md`、`CHANGELOG.md`、`docs/ARCHITECTURE.md`、`docs/ROADMAP.md`、`docs/WORKFLOW.md`）。
- 移除 Go 与前端确认零调用的死代码（`authenticateAgent`、`verifyTOTPCode`、`UpdateUserinfo` 及 5 个未引用 UI 模板文件），修正残留的旧架构文案，并脱敏 `web/e2e/traffic-attribution.spec.ts` 中的测试夹具。
- 优化前端 Vite/Rolldown 依赖分包（主入口 chunk 从 780 KB 降至 41.6 KB，消除 >500 KB 分包警告）并清零全部 4 条 ESLint Fast Refresh 警告。
- 优化 Go 单元测试内的 Argon2id 测试参数（生产构建参数 `m=65536,t=3,p=4` 保持不变并补充专项回归校验），显著缩短本地与 CI `go test -race` 耗时。
- 新增统一版本同步与校验脚本 `scripts/bump-version.sh`、`Makefile` 全量自检目标及 GitHub Issue/PR 模板。

## [0.15.0] - 2026-12-23

### Added
- **公网 IP 白名单接入（免 Tailscale 强依赖）**：支持任意单播 IPv4/IPv6 作为节点管理地址，非回环 Agent 来源默认拒绝并禁止 `/0` 通配，公网控制地址强制 HTTPS，支持通过节点元数据编辑更新 `management_address`。
- **来源 IP 与授权用户流量归因**：新增来源 IP 排行与授权用户按节点/日期聚合视图；重构 `/usage` 连接分析页（KPI 条、快速维度切换、堆叠柱状图、占比条、来源 IP/耗时展示与点击下钻、精确 `history_gap_nodes` 及 IP 地理归属丰富）。

### Changed
- 移除内置 Nginx/Caddy 反代模板，统一推荐对接外部 1Panel（OpenResty）等 HTTPS 反向代理。
- `install.sh`、`compose.yaml` 与 `bootstrap-controller.sh` 解除对 `tailscale0` 的强绑定。

## [0.14.0] - 2026-12-18

### Changed
- 配套节点镜像升级至 `v1.14.4-sbctl.6`（`ghcr.io/domoxiaojun/sing-box@sha256:447a2cd35383a146e827c9351e7ced06ec60679cca030e5d609c7966da0a9508`）。
- 升级基础工具链至 Go 1.27.5、Node.js 26.15.1、pnpm 12.29.0，所有 GitHub Actions 按完整提交 SHA 固定。
- 发布流程强制要求目标提交在 `main` 上的 `CI` 与 `Compose onboarding` 全绿，并新增基于 `v0.13.5` 备份的隔离升级与回退演练门禁。
- 加固节点任务重试保护、不确定批量回执对账与模糊备份请求恢复（不误轮换密钥）。

## [0.13.0] - 2026-12-12

### Added
- **生产运维与安全闭环**：`/readyz` 与 `/api/v1/system/{health,backup}`、控制台在线备份、管理员改密/注销其他会话、RFC 6238 TOTP 两步验证（含恢复码与 `sbctl reset-totp`）、`sbctl rotate-key` 离线主密钥轮换 CLI。
- **批量与日常管理**：批量创建用户（`POST /api/v1/users/batch`）、批量编辑用户元数据（`POST /api/v1/users/batch-metadata`）、批量确认告警（`POST /api/v1/alerts/ack-batch`）、Web 确认账本换代（`LEDGER_CHANGED`）与 TLS 证书到期检测（带防 SSRF 与自动巡检）。
- **免 SSH 多协议首启预设与目录挂载**：支持 VLESS Reality、Shadowsocks 2022、TUIC、Hysteria2、Trojan、VMess、AnyTLS 首启预设，支持 TLS 目录挂载（`mount_dir`）以兼容自动续期。
- **高负载与可观测性**：`slog` JSON 结构化日志、`/metrics` 访问隔离、`healthcheck` 子命令、优雅停机、异步订阅访问日志批量落盘、`user_quota` 增量缓存、`connections` 50 万行有界裁剪、Webhook HMAC-SHA256 签名与防 SSRF。

### Changed
- 支持 `--agent-listen` 独立监听与 `AdminOnlyAPI` 隔离；通过只读预检与 `AgentHub` 内存唤醒消除空闲 SQLite 写锁风暴。

## [0.12.3] - 2026-12-03

### Fixed
- 订阅服务审计日志独立目录（`/data/subscription-access`）与受信任代理真实 IP 还原，消除 `:ro` 挂载冲突。
- 修复 `AgentHub` 并发长轮询冲突、鉴权脏写、Worker 优雅停机与前端 4xx 挂起锁释放及 SSE 指数退避重连。

## [0.12.1] - 2026-12-03

### Added
- 扩展七协议核心矩阵（AnyTLS、TUIC v5、VLESS TLS/Reality+Vision、VMess、Trojan、Hysteria2、Shadowsocks）。
- 五合一纯节点列表订阅（`surge.conf`、`mihomo.yaml`、`proxies.yaml`、`sing-box.json`、`v2ray.txt`）与 `Subscription-Userinfo` 响应头。
- 授权用户跨节点配额闭环（80% 预警、100% 自动禁用与吊销、`quota-reset` 重置）。

## [0.12.0] - 2026-11-25

### Changed
- **架构演进（零 SSH 单容器）**：彻底移除宿主机 `sbctl-node` 二进制、受限 SSH 通道与双 Linux 账号，全面切换至受管 `sing-box` 容器内嵌 `sbctlagent` 主动长连接与 `AgentHub` 瞬时唤醒。
- 拆分节点运行状态、Agent 管理通道在线状态与统计新鲜度。

## [0.11.1] - 2026-11-18

### Added
- 接入自研 `sing-box` 原生统计 socket，支持连接生命周期、域名、目标、规则与出站明细（默认保留 90 天）。
- 源码仓库与 GHCR 镜像全面公开，支持匿名拉取。

## [0.6.0] - [0.10.6] - 2026-11-15 to 2026-11-17

### Added
- 主控与工具链全面迁移至 Go 单二进制 + React 19 控制台，确立 `contracts/openapi.json` 单一接口契约。
- 陆续落地用户禁用/重新启用/归档/删除、节点组授权调整与影响预览、双向配置快照同步、按小时/日/月流量趋势与 CSV 导出、以及 Network Atlas 控制台信息架构。
