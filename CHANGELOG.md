# Changelog

本文件遵循 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/) 规范，版本号遵循 [Semantic Versioning](https://semver.org/lang/zh-CN/)。

所有功能开发、缺陷修复与破坏性变更在合并到 `main` 时先记录在 `[Unreleased]` 下，发版时归入对应版本号。

## [Unreleased]

## [0.36.1] - 2027-01-02

### Security
- **主密钥轮换与备份恢复加固**：主密钥轮换不再盲目用新主密钥重签旧备份清单（确保轮换前备份可配合归档旧密钥完整恢复），清理陈旧恢复校验标记；`recoverMasterKey` 加进程锁、事务失败回滚清理 `.rotation` 并补齐 `node_jobs` 内 `config_change.content_enc` 重加密；远端拉回备份在落盘 `backups/` 前完成 SHA-256 与 SQLite/Vault 完整性校验；隔离恢复自动清空升级器与 Webhook 凭据。
- **配置注入与 SSRF 统一收口**：新增 `internal/kernel/net.go` 统一剥离 IPv6 zone 并拦截内网/回环/NAT64/6to4 及 `.internal`；移除 `tor` 出站并通过 `ValidateSafeOutboundMap` 拦截 `executable_path`/`extra_args`/`*_path`/`bind_interface` 及非白名单 SS 插件；禁止 `create_raw` 注入 `file://` 伪装及越权证书路径；统一 `DecodeLimited` 的 Unicode `SimpleFold` 重复键校验（阻止 `U+017F`/`U+212A` 碰撞绕过并保留嵌套 map 大小写区分）；Agent 白名单拦截 `/1` 拆分绕过且配置损坏 fail-closed。
- **前端 CSP 与凭据状态隔离**：将内联主题初始化脚本迁至同源 `/theme-init.js` 并纳入生产构建 CSP 检查；`api/client.ts` 引入 `sessionEpoch`/`etagEpoch` 阻止登出后晚到响应复活会话或污染 ETag 缓存；修复 TOTP 空码探针限速、`/cluster/join-token` 缓存/压缩隔离及 `/metrics` 代理头校验。

### Fixed
- **核心可靠性与并发竞态修复**：
  - 修复 `kernel.Str(float64)` 科学计数法截断导致 `AgentRegister` 时间戳解析退化的问题，并补齐 `AgentTransport` 上下文取消。
  - 修复 `EditUser`/`BatchEditUsers`/`ResetUserQuota` 异常路径跳过释放 `publication.lock` 导致全进程死锁的问题，以及 `autoReenableQuotaUser` 凭据变更与旧订阅撤回顺序问题。
  - 修复预渲染订阅 `preRenderedPublication` TOCTOU（写事务内复核 `stateSig`），并将预渲染与写盘移出 `Public.Lock()` 消除高并发锁竞争；`BatchUpdateGrants` 保留已发现排除项并在 `remove` 模式不被无关离线节点阻塞。
  - 修复离线 IP 归属地热重载与 2 分钟 CSV 导出竞态（引入互斥重载与引用计数 `acquireGeo()`）；修复 `history_hours` 清理误用 UTC 边界、分流模拟未读取 `storedAuditNodeApplied`、Telegram `/probe` 字段错位及群聊越权、Clash 带宽字符串解析 panic、`v2ray.txt` 脱敏遗漏及空节点订阅崩溃、`sqlitepool` `ROLLBACK` 失败脏连接回收、`LiveMinuteBuffer` 丢弃/刷盘竞态、`billing` 夏令时续费天数偏差等全仓高危缺陷。
- **前端交互与运维脚本修复**：
  - 修复路由模拟器域名误判 IP、节点升级/TLS 命令 shell 引号转义、监控大屏独立 SSE 心跳看门狗与时钟重渲染、历史连接空数组污染热力图缓存、审计策略弹窗强制 remount、快捷封禁多租户云后缀保护、批量删除/批量授权幂等键与跳过明细展示、SSE 主控重启版本号重置冻结及 URL 数组参数绕过。
  - 修复 `bootstrap-controller.sh` 继承一次性 shell 环境变量覆盖 `server.toml` 的问题，加固 `sbctl-updater.service` 只读路径隔离，并为 `.github/workflows/release.yml` 补充 `sbctl-stable-latest` 并发锁与先建 Release 再推 `:latest` 顺序。

## [0.36.0] - 2027-01-02

### Added
- **管理员会话支持默认 90 天保持与活跃自动滑动续期**：
  - 默认 `session_seconds` 由 8 小时提升至 90 天（`7776000` 秒，支持 5 分钟至 365 天，同步更新部署模板与 `bootstrap-controller.sh`）；
  - 认证中间件内置节流式滑动续期（90 天会话每 12 小时活跃访问自动顺延数据库过期时间并刷新浏览器 `HttpOnly` Cookie，热路径零写库开销，且不会复活已注销或被踢出的会话）；
  - 新增 `POST /api/v1/session/policy` 并在「系统与安全 → 账号安全」支持查看当前会话有效期及在线调整登录保持时长（即时生效并刷新 Cookie，老部署无需手动改 `server.toml` 重启）。
- **连接记录与实时活跃连接全链路补齐用户归属展示与筛选**：
  - 后端 `/api/v1/traffic/connections` 与 `/api/v1/traffic/live`（含 SSE）自动关联 `control.db` 补齐 `user_name`（兼容已归档用户）；`summary` 新增 `users` 排行维度，`source_ips` 与 `source_ip_regions.top_ips` 附带关联用户（`users` / `user_count`），`audit_insights` 新增 `unique_users`；模糊搜索 `q` 同步支持按用户名称/ID 检索，`user_id` 精确筛选兼容非托管本地用户名，CSV 导出同时提供「归属用户」与「用户 ID」两列；
  - 前端连接明细表格默认展示「用户」列（支持从旧版列设置平滑迁移，隐藏列时自动回退内联于来源 IP 下方），分组模式新增「按用户分组」；顶部 KPI 卡片、热门排行维度、来源 IP 下拉/全量排行/地区/画像抽屉、桑基流量流向图、连接详情抽屉及实时活跃连接均统一展示用户名称并支持点击下钻筛选。
- **架构适应性与 UI 设计规范自动化门禁**：
  - Go 后端新增 `arch_fitness_test.go` 校验 17 个模块化包的严格无环依赖与隔离边界（`publicstore` 零依赖 `vault` / `sqlitepool`）；
  - 前端新增 `architecture-fitness.test.ts`、`ui-design-guardrails.test.ts` 与 `check-style-guardrails.mjs`，强制守护零循环依赖、`routes → features/<slice> → shared` 分层边界、组件行数上限、全站 `>= 12px` 字号底线、禁用旧版 `ui/button`/`ui/dialog`、`!important` 数量上限、文案规范与内置 WOFF2 字体子集完整性。

### Changed
- **前后端模块化单体架构重构**：
  - Go 后端按职责拆分为 17 个内聚子包（`internal/{kernel,sqlitepool,vault,auth,publicstore,agenthub,geo,routing,protocol,billing,audit,backup,notify,upgrade,observability,traffic,sbctl}`），并补齐 Windows 跨平台文件锁与原子落盘适配（`fs_windows.go`）；
  - 前端目录收敛为 `routes/` → `features/{nodes,operations,overview,routing,subscriptions,traffic,users}` → `shared/{ui,lib,hooks,locales}` 三层架构，彻底移除 `lucide-react` 与 `class-variance-authority`，统一使用 Ant Design v6 组件与 Phosphor 图标并在 `vite.config.ts` 启用未用字重自动裁剪（`phosphorWeightPrune`）；
  - 统一 `palette.json` 尺度/语义令牌与 `theme:check` 校验，清除全站 sub-12px 任意字号、冗余 `!important` 覆盖与营销式微文案，并补全多语言运行时翻译表。
- **正式版本发布自动同步 `Latest` 指针**：
  - 推送非 `*-rc.*` 正式版本标签（`vX.Y.Z`）通过全部校验与双架构构建后，`.github/workflows/release.yml` 自动将 GHCR `:latest` 与 GitHub Release `Latest` 同步指向新版本（内置 `release_assert_forward` 防止版本回退）；`*-rc.*` 预发行版仍保持 `--prerelease --latest=false` 不影响稳定指针。

### Fixed
- 修复切换至「流量流向 / 时段热力 / 节点分时」重型图标签时，因 `summary_by=none&include_insights=true` 未计算独立维度基数而导致顶部 KPI 卡片将「来源 IP 独立数」「域名 / 目标 IP 数」覆盖显示为 `0` 的问题。
- 修复移动端（`390px` 视口）在节点编辑抽屉、舰队矩阵、路由模板、审计策略弹窗、连接筛选栏、监控大屏与用户批量操作弹窗中的横向溢出与控件换行挤压问题，并补充移动端响应式 E2E 回归用例。

## [0.35.0] - 2027-01-02

### Added
- **全局总览新增全集群每日总流量统计**：
  - 新增轻量只读接口 `GET /api/v1/overview/daily-traffic`（支持 `days=1..90`，默认 7 天，UTC+8 自然日口径，与流量总览保持字节级一致，并区分无明细与不完整状态）；
  - 总览左侧主面板新增「每日总流量」模块，展示当前选中日期（默认今日）的总使用量、下载量与上传量，支持 `7天 / 14天 / 30天` 窗口切换、每日堆叠柱状图悬停/点选查看、原地切换每日明细列表以及一键下钻至对应日期的流量统计页，同时优化左侧面板垂直排布以消除顶部留白。
- **实时状态推送（SSE）、条件 GET（ETag/304）与轻量摘要列表接口**：
  - 新增 `GET /api/v1/events/stream`（SSE 推送状态变更范围并做 150ms 突发合并）与全局 JSON 弱 ETag / `If-None-Match` 304 响应，大幅降低前台多标签页轮询流量与主控序列化开销；
  - `/api/v1/nodes` 与 `/api/v1/users` 新增 `view=summary` 轻量模式（支持 `page_size<=500`，纯读 `control.db` 零 `traffic.db` 依赖），供授权选择器、路由编辑器与总览快速拉取；
  - 新增节点信息快速编辑抽屉（`node-edit-drawer`）与协议端口防火墙放行提示组件（`firewall-hint`），同时为地球视图增加可持久化的「收起/展开地球」开关。
- **双 SQLite 存储层精细可观测性指标**：
  - `/metrics` 新增 `control.db` 与 `traffic.db` 读写事务分阶段耗时观测（`conn_wait` / `lock_wait` / `exec` / `commit` 与滑动窗口 P50/P95/P99）、`-wal` 体积及非阻塞 `PRAGMA wal_checkpoint(PASSIVE)` 探针指标。

### Changed
- **双 SQLite（`control.db` + `traffic.db`）实证深度性能调优（严守 `WAL + synchronous=FULL` 持久性契约）**：
  - 裁撤 `connections` 表 5 个低效/冗余写入放大索引（`traffic_connections_started`、`traffic_connections_node_started`、`traffic_connections_upload_sort`、`traffic_connections_download_sort`、`traffic_connections_bytes_sort`），补充活跃在线用户及用户×节点查询部分索引（`traffic_connections_active_user`、`traffic_connections_user_node_time`、`managed_usage_spans_user`）并修复部分索引谓词激活问题，大幅降低写入放大与 `-wal` 体积；
  - 将 `TrafficConnectionsWithGeo` 的多维聚合、审计洞察、桑基图、热力图与节点分时矩阵融合为单趟流式扫描并引入封存日审计缓存（`historicalConnectionAudits`），把 Top-N 排序、带批内去重缓存的 GeoIP 聚合与中转标注全部移出 SQLite 读事务，消除长查询引发的 WAL Checkpoint 饥饿，同时新增 `include_insights` 开关支持前端按需延后拉取重型图表；
  - 补齐建库/压缩期 `PRAGMA optimize=0x10002` 与 6 小时节流周期 `PRAGMA optimize`；为 `history_days` / `history_hours` 引入整数 `version` 乐观锁替代大 JSON 文本比对清理 `dirty`，并引入内存遥测快照缓存（`trafficTelemetryMem`）、账期流量缓存（`inboundCycleCache`）与 30s 合并落盘及批量目录 `fsync`；
  - 收缩写锁临界区（将 `managed_usage` 清理、`live_minutes` 裁剪与连接上限分批裁剪中的只读计算移出写事务），并将默认连接明细留存收紧为 `14` 天 / `200,000` 行上限（完整保留管理员自定义留存天数）；同步将 worker 默认并发提升至 `12` 并新增执行计划与一致性的防回退守护测试。

### Fixed
- **大幅精简节点协议与配置版本校验并消除无效 409 冲突**：
  - 彻底解除 `verify_inbounds` 的 `template_hash` / `endpoints_json` 双哈希死锁（消除修改域名/路由后必报「节点拨测结果与当前配置版本不符」），并在协议入口页精简移除冗余「连通性检测」按钮与小字，统一以「延迟巡检」真实可达结果为准；
  - 节点任务提交与执行时自动读取数据库最新连接信息与版本，不再因 Agent 心跳更新版本号或修改节点名称/分组/计费导致只读同步、重启或协议/配置编辑报 `STALE_REVISION`；
  - `protocol_change` / `config_change` / `outbound_change` 新增旧版 Agent 兼容的 `nodeLock` 自动重基准（遇到过时 `base_hash` 自动拉取节点最新哈希重试一次，以最新提交为准），同步解除前端弹窗与配置片段编辑器的过严 `stale` 锁死；
  - 节点配置同步遇到序号倒退或同序号分叉（如容器重建、配置回退）且 `sing-box` 已运行合法配置时，自动续接同步为 `synced` 并入队 `reconcile_config` 权威对账授权与撤销黑名单（记录 `config_rebased` 审计），不再将节点锁死在 `conflict` 且确保已撤销用户永不复活。
- **彻底重构连接采集缺口机制（消除永久粘性误报并提升高并发排空吞吐）**：
  - `traffic.db` 新增 `connection_gap_events` 缺口事件表与 `connection_cursors` 扩展列（`last_page_gap`/`last_gap_at`/`last_gap_reason`/`gap_count`），升级迁移一次性清理旧版无时间戳的永久粘性 `history_gap` 标记并预置边沿状态，防止粘性 Agent 重复刷出假警报；
  - 重构 `ingestConnectionBatchTx` / `syncConnectionPages`：按上升沿去重 `pageGap`、精确区分序号跳空/游标断层/首次接入偏移/节点缓冲溢出并 60 秒同类合并，彻底消除节点账本换代后的误报；
  - 节点上报连接存在队列积压时自动将 `next_interval_ms` 缩短至 `1000ms` 加速 5 倍排空，并将单批连接上限放宽至 `1024` 条；
  - `/api/v1/traffic/connections` 改为严格按当前查询时间窗聚合未确认缺口并返回 `history_gap_details`（含原因、发生时间、次数与估算缺失条数），同步联动留存裁剪与手动清理历史自动过期；
  - 新增 `POST /api/v1/traffic/connections/gaps/ack`（含幂等与审计日志 `ack_connection_gaps`）及前端缺口明细弹窗，支持按节点或一键忽略已阅缺口提示。

## [0.34.0] - 2027-01-01

### Added
- **历史连接支持集群中转节点自动识别与来源 IP 排除过滤**：
  - 后端 `/api/v1/traffic/connections` 与 `/api/v1/traffic/connections/export.csv`（及单用户连接端点）新增 `exclude_relay` 与 `exclude_source_ips` 查询参数，对照已登记节点的管理 IP / 公网 IP 自动识别中转转发来源，在响应中注入 `relay_node_id` / `relay_node_name` 并在 `audit_insights` 返回 `relay_connections` 统计；
  - 历史连接页快筛新增「隐藏节点中转（带命中数）」，来源 IP 排行、全量抽屉与明细行自动标注 `中转 · <节点名>` 徽标，并为任意来源 IP 提供快捷「排除此 IP」操作（支持在条件栏逐个恢复）。

### Changed
- **全站视觉语言重塑与像素级层次精修**：
  - 重调暗/亮色 `palette.json` 及全局样式表：收敛过重的荧光青描边、背景点阵与霓虹顶线，改用中性炭灰/浅灰 4 阶表面阶梯区分层次，统一卡片圆角、表格间距与百分比小数位对齐；
  - 统一全站二级导航：将「操作记录」与「系统设置」的浮空胶囊切换条收口为与其他工作区一致的左对齐下划线 `WorkspaceTabs`；
  - 拍平节点详情（基本信息 7 格小盒）、用户详情（虚线框与双列布局）、系统备份与 Agent 访问控制中的多层嵌套边框，改用清爽的标题带与 1px 分割线；平衡通知设置与账号安全的双列高度；
  - 重构全屏监控大屏（`NocWallboard`）：改用中性深空面板、顶部 4 列对齐指标与定宽表格式榜单，移除单条榜单外框与双箭头/双斜杠冗余字符。
- **全站文案清洗与多语言术语统一**：
  - 统一核心术语（来源 IP、来源 IP 详情、连接的节点、异常与拦截、隐藏端口转发、全局拦截规则、监控大屏、系统备份、恢复测试、运维日报、节点组管理、中转与别名、流量配额、增加配额等），替换全站过重的 AI 腔与营销用语；
  - 修正离线归属库引导路径、协议/分流下发重启提示、节点重启提示、Reality 密钥提示及升级服务描述；补齐 `zh-CN` / `zh-TW` / `en-US` 与 `runtime-i18n.ts` 的 `on/off` 状态、重键及错译。

### Fixed
- **修复 4 项全站视觉与界面缺陷**：
  - 修复全屏监控大屏挂在 `<main>` 局部层叠上下文内被顶部导航栏压盖且截断底部 3 分钟波形卡的问题（改用 `createPortal(..., document.body)` 顶层渲染）；
  - 修复实时监控右侧「来源 IP」排行操作图标紧贴压字重叠问题；
  - 修复「备份与恢复」保留份数在策略字段缺省时渲染 `undefined 份` 的问题；
  - 修复「版本检查与升级」版本号为空时拼出孤立 `当前版本 v` 的问题；修复节点列表「月配额」列数字与百分比拥挤贴边问题。

## [0.33.0] - 2027-01-01

### Added
- **全局壳层、导航与快捷命令全面升级**：
  - 顶栏「告警」与移动端底部「更多」/抽屉菜单实时叠加未处理告警红点计数；登录页补齐语言与主题快捷切换；
  - 命令面板（`⌘K`）改为 250ms 防抖后端搜索（解除 50 条节点/用户截断）、全节点延迟巡检支持全量节点、键盘导航自动滚动可视区、新增审计日志 / 历史连接 / 分流模板 / 外部落地池直达，并通过 `/users?action=create` 路由参数消除新建用户弹窗竞态；
  - 节点管理新增「已暂停」筛选状态与用户列表页直达节点组管理入口；新建用户弹窗补齐并发在线 IP 上限/超限策略、`sing-box` 订阅链接卡片及未生效节点明细展示；
  - 系统备份页解除最近 10 份列表死截断（支持「展开全部」）、为单份快照补齐独立「验证」按钮，并新增折叠式 `sbctl restore` 灾备恢复指引；外部落地池新增在线编辑弹窗，费用卡片支持展开查看全部节点。

### Changed
- **全站前端护盾与安全交互加固**：
  - 全局清除全部 28 处裸调 `crypto.randomUUID()` 并写入 ESLint 禁令规则，彻底修复 HTTP 非 HTTPS 局域网管理场景下的崩溃；
  - 收紧自动填充护盾（`autofill-guard.ts`），仅放行显式声明 `data-allow-password-manager="true"` 的登录、改密与 2FA 表单，彻底屏蔽所有 API Token / 密钥 / 搜索框误唤密码管理器；
  - `index.html` 注入首屏同步主题脚本消除深色模式刷白；主控备份下载改为原生流式下载避免大备份 `res.blob()` 内存溢出；
  - 告警中心新增 15s 自动轮询、本页严重度快筛与主控级告警直达链接；全局审计日志大幅补齐中文动作字典、扩展全部系统操作者来源、新增搜索防抖及节点/用户/操作目标直达跳转；
  - 通知与订阅设置拆分为左右独立状态组件避免保存互毁草稿，测试/简报按钮在有未保存改动时自动保护；关闭 Agent 任意来源直连切换严格 IP 白名单及停用 2FA 均增设二次确认防误操作；展示 2FA 一次性恢复码时增加离开页面防护；
  - 简体转繁体引擎增加多义词与专业词组占位保护，语言选项标注 `English (Beta)`。

### Fixed
- **修复后端核心缺陷与统计口径偏差**：
  - 修复节点资源告警级别非法写入 `"warning"`（统一为 `"medium"`）；修复按小时查询跨天用户流量时 `YYYY-MM-DDTHH` 字符串比较丢首日记录及 `UserTopTargets` 不支持逗号多节点筛选的问题；
  - 统一 1 小时拦截激增统计同时覆盖 `block` / `reject` 出站；`NodeConfig` 草稿正确回传 `server_name`；账期续费倒计时严格按节点自身 `cycle_timezone` 计算，总览费用清单过滤已暂停节点并透出 `completeness`；
  - 告警用户到期时间改用 `UTC+8` 格式化并在新建/启用用户时即时重算；`/api/v1/traffic/live` 与 SSE 流新增服务端 `user_id` 实时过滤聚合，彻底解决实时页用户视角假筛选与 Top 100 截断；
  - 历史连接 `audit_insights` 新增去重后的 `anomaly_connections` 防单连接多标重复累加；连接明细 CSV 导出补齐连接 ID 与归属用户并透出 `X-Export-Truncated` 截断头，前端改用鉴权下载并提示截断上限；
  - `PaginateUsers` 运营关注计数与当前筛选条件对齐；`BatchUpdateGrants` 批量移除支持拆解节点组与通配符授权；分流模板 `tpl-ai-unlock` 补齐 `geosite-google-gemini` 且清空绑定时正确标为 `drifted` 以允许下发清理。
- **修复节点配置、协议编辑、批量授权与流量审计高频交互 Bug**：
  - 修复中转出站构建器 `page_size: 100` 触发 422 瘫痪、协议编辑器 ACME 切免证书死锁及空端口静默落回 443、配置历史回滚写回脱敏占位符（改为后端真实回滚 API）；
  - 修复批量移除授权取消单个节点/协议时反向展开同组其他节点、编辑/重置/快捷续期自动解封人工禁用账号、以及删用户半途归档失败提示缺失；
  - 重写快捷封禁 `parentDomainSuffix()` 内置常见公共二级后缀表（根治 `*.com.cn` 等灾难误封）；修复审计策略保存后同步回执瞬间消失并补 3s `pending` 轮询；修复多选节点打开历史清理时静默退回全库清理并补齐全部缓存失效键；
  - 修复全量来源 IP 排行主指标与百分比口径不一致及导出未跟随筛选问题；统一 7×24 热力图、IP 360° 档案与节点健康矩阵时区，节点健康矩阵仅展示已选节点；拆分备份盘 0 B 锁定范围避免锁死删除旧备份与策略调整；修复节点切换时网卡名跨节点串台。

## [0.32.4] - 2027-01-01

### Added
- **被拦截连接智能原因诊断（列表摘要 + 抽屉置顶诊断卡）**：
  - 新增拦截规则归因解析引擎（`web/src/lib/block-reason.ts`），自动将 `sing-box` 原始规则（`protocol`、`ip_is_private`、`port`/`port_range`、`domain`/`domain_suffix`/`domain_keyword`/`domain_regex`、`ip_cidr`/`source_ip_cidr`、`rule_set`、取反/逻辑组合规则）精准翻译为可读中文原因，高亮当前连接实际命中的具体端口/域名后缀/规则集类型，并与集群「审查封禁策略」交叉匹配来源；
  - 连接详情抽屉针对已拦截连接在顶部新增醒目的「拦截原因诊断卡」，完整多行展示原始规则表达式（不再单行截断），提供一键复制与按此规则筛选；对于未回传规则的默认 `block`/`reject` 出站兜底拦截给出清晰的排查原因说明；
  - 历史连接列表、实时连接列表与移动卡片在「拦截」标签下方直接展示可读拦截原因摘要，详情抽屉底部「命中规则」格同步改为全宽多行完整展示。

### Changed
- **明确流量上传/下载方向提示**：保持业界标准的客户端会话视角（`↓ 下载 = 目标站→节点→客户端`，`↑ 上传 = 客户端→节点→目标站`），并在历史连接、实时监控与连接详情抽屉的流量统计处补充清晰的方向说明，消除与节点物理网卡视角的歧义。

### Fixed
- **对齐被拦截连接筛选与统计口径**：后端 `GET /api/v1/traffic/connections` 筛选 `outbound_type=block` 时同步匹配 `block` / `reject` 出站与类型，与 `audit_insights.blocked_connections` 统计严格一致。

## [0.32.3] - 2027-01-01

### Added
- **全量来源 IP 排行（历史连接 + 实时监控双视角）**：
  - 后端 `GET /api/v1/traffic/connections` 新增可选 `rank_limit` 参数（默认 20，最大支持 10,000）与 `summary_totals` 去重总数统计，采用 $O(N \log N)$ 高速排序并自动覆盖全量离线 IP 归属与 ASN 标注；
  - 历史连接「热门来源 IP」默认拉取全量（最高 5,000，超限时可一键拉满 10,000），侧边列表新增总数徽标、内置 IP/地区/运营商即时搜索与渐进展开，并新增宽屏分页「全量来源 IP 排行」抽屉（支持 IPv4/IPv6 快筛、四维排序、一键筛明细、360° IP 档案及含归属地/ASN 的全量 CSV 导出），发起 IP 筛选下拉框同步获得全量候选；
  - 实时监控「来源 IP」排行移除原 15 条硬截断（支持查看全部在线来源 IP、即时筛选、一键导出全量 CSV），「来源地区」展开列表支持展开该地区全部在线 IP。
- **移动端全面响应式适配与 Liquid Glass 底部导航**：
  - 新增固定底部 5 格磨砂导航栏（总览 / 节点 / 用户 / 流量 / 更多）与精炼移动顶栏，完整适配 `viewport-fit=cover` 与 iOS 刘海/安全区底边距，并避免 iOS 输入框自动放大；
  - 全站 6 个核心业务抽屉（节点快捷抽屉、用户快捷抽屉、连接详情、发起 IP 360° 档案、节点分流绑定、分流历史）手机端自适应 100% 全宽；
  - 实时连接与列表视图新增移动端卡片流，2×2 紧凑指标卡、单行横滑快筛胶囊条与 NOC 全屏大屏移动端纵向自由滚动摘要条，大画布图表（热力图、树图、桑基图、节点矩阵等）消除固定宽度溢出并增加横滑提示；
  - 新增 `web/e2e/mobile-responsive.spec.ts` 375px 移动端视口专项 Playwright 回归用例。

### Changed
- **全站四阶物理表面景深与 UI/UX 视觉层次感升级**：
  - 重构亮/暗双色阶色板（`palette.json` / `palette.generated.css`）：拉开底层画布 → 凹槽控制/数据区（`.surface-well`）→ 独立浮起主面板（`.panel`）→ 立体数据瓷砖（`.kpi-tile`）四阶亮度与描边/投影台阶；
  - 统一全站业务面板渐变头带（`.panel-header-band`）、凹槽筛选栏（`.filter-bar`）、带顶部 2px 语义光条的立体 KPI 瓷砖（`.kpi-tile`）、深度分段器轨道（`Segmented`）与底部导航激活态发光指示灯条；
  - 升级全局总览 3D 地球观测舱空间景深底幕、系统健康 4 格瓷砖、离线 IP 归属库状态槽位、分流规则模板卡、外部落地池以及节点/用户/实时连接/历史审计/发起 IP 地区统计的视觉分层与移动端独立浮起卡片堆栈。

### Fixed
- **修复非登录下拉框/搜索框（如「全部节点（可多选）」）误唤出 Bitwarden 等密码管理器弹窗**：新增全站自动填充护盾（`autofill-guard.ts`）与筛选容器防误触属性，自动为全部非凭证输入框与 Ant Design `Select` 搜索框标记 `data-bwignore` / `data-1p-ignore` / `data-lpignore` / `data-protonpass-ignore` / `data-form-type="other"`，彻底屏蔽误弹「填充已生成的密码」同时完整保留登录、改密与 2FA 表单的自动填充体验。

## [0.32.2] - 2027-01-01

### Added
- **发起 IP 地区分布统计（历史审计 + 实时监控双视角）**：
  - 后端 `/api/v1/traffic/connections` 新增 `source_ip_regions` 零额外 SQL 内存聚合，按地区（中国大陆按省细分、海外按国家/地区）精确统计去重后的独立发起 IP 数、IPv4/IPv6 双栈拆分、总流量、连接数、下级城市/区县分布及代表 IP；
  - 历史连接新增高顺位「发起 IP 地区」Tab 及 KPI 快捷直达入口，支持「国内按省细分 / 按国家汇总」切换、多维排序、搜索过滤、下钻城市与 Top IP（一键筛选明细 / 360° IP 档案）及 CSV 导出；
  - 实时监控热点排行同步新增「来源地区」维度，即时统计当前在线独立发起 IP 的地区分布。

### Changed
- **IP 归属四库最高精度字段级融合与多方案特征对比界面**：
  - 离线 IP 解析引擎查询国内 IPv4 时自动对 `GeoCN.mmdb` 与 `qqwry.ipdb` 做字段级双向融合（省·市·区县 + 宽带/基站 + 云厂商/机房），并严格保护同名省市（如吉林省/吉林市）不误折；海外 MaxMind 城市有效精度半径上限放宽至 `<= 250 km`；
  - 系统设置「离线 IP 归属库」保留全部 4 套数据源方案（四库融合默认推荐、DB-IP 海外增强、MaxMind 官方直连、自定义 HTTPS 直链），升级为并排对比卡片并清晰标注各方案的数据源构成、核心特征、差异与适用场景。

### Fixed
- **修复节点「配置与协议」无法编辑原版无用户入站及 `422 INVALID_REQUEST` 报错**：
  - 兼容线上 `v1.14.4-sbctl.13` Agent 在 `protocols` 回包中附带的 `supports_presets` 等特性标志字段并移除请求中的冗余 `include_features`，彻底解决节点协议目录同步失败导致的「请求参数不符合接口约定」与编辑/停用/删除按钮置灰问题（仅升级主控即可自动恢复，无需变更节点镜像）；
  - 修复原版无转发目标的 `direct` 入站不可编辑、无分组节点执行只读/协议任务被误拦、以及 `socks`/`http`/`mixed`/`naive` 使用 `username` 字段的静态账号显示为「未命名」的问题。

## [0.32.1] - 2027-01-01

### Added
- **高精度国内 IPv6 离线库与省市区县解析**：
  - 离线 IP 归属地默认套餐新增 `GeoCN.mmdb`（含 `ip2region_v6.xdb` 兜底）并内嵌完整 GB/T 2260 行政区划码表，国内 IPv6 与直辖市（京津沪渝）精准展示省/市/区县与运营商信息。
- **流量统计与连接审计全面重构 + 8 项前沿可视化能力（0 新增第三方依赖）**：
  - 后端 `/api/v1/traffic/connections` 新增精确时间切片（`from_ts`/`to_ts`）、端到端桑基流向（`flow_links`）、7×24 节律热力（`activity_heatmap`）、节点×24h 矩阵（`node_hourly`）与连接级 `user_id` 透出；
  - 前端新增应用/服务智能识别引擎（`service-intel.ts`）、应用矩形树图、4 阶发光 SVG 桑基流向图、7×24 小时节律热力矩阵、节点×24h 集群健康矩阵、发起 IP 360° 行为档案抽屉、图表拖拽框选与运维变更事件标旗、3D 地球实时地理飞线脉冲、全屏 NOC 实时态势大屏，以及连接明细卡片详情抽屉、平铺/按发起 IP/按应用分组三视图与顶部同步横向滑动条。
- **节点地区一键自动识别与无感自动纳管增强**：
  - 新增 `POST /api/v1/nodes/auto-detect-regions`，自动基于离线 IP 库与节点名称回填未知地区；`AgentJoin` 与 Agent 端同步加固协议发现与 TLS 证书 SNI 自动提取。

### Changed
- **后端连接聚合引擎深度性能优化**：引入 `fastByteCounter` 零堆分配累加、小时前缀缓存与同日历天快速时长计算，国家/ASN 过滤与 CSV 导出全面改为强类型流式扫描 + 条件短路缓存，桑基图移除 24 边截断保障流量严格守恒。
- **前端全屏大屏与 3D 地球渲染优化**：3D 地球预计算 SLERP 弧线采样点降低 60fps CPU 占用；打开全屏大屏时自动复用实时 SSE 并暂停底层地球与轮询；全量图表与切片标签改用结构化时区格式化，彻底修复不同 locale 与跨日切片显示异常。
- **配套节点镜像升级至 `v1.14.4-sbctl.13`**：修复通配符 `fullchain.pem` 误取中间 CA 名称、数组内联证书解析及自动纳管脏状态清理，默认镜像摘要更新至 `ghcr.io/domoxiaojun/sing-box@sha256:b13dda0365397ccd4b1162dcffc8a7d7a6a2ea732a1a6bc44d82a97516cbb374`。

## [0.32.0] - 2027-01-01

### Added
- **集群通用接入码（`SBCTL_JOIN_TOKEN`）与 3 秒自动发现纳管**：
  - 新增 `GET/POST /api/v1/cluster/join-token` 与 `POST /api/v1/agent/join` 及自动纳管任务 `auto_adopt`；集群接入码经 `Vault` AES-GCM 加密存库并支持随时开关与一键轮换（轮换不影响已接入节点）；
  - 配套节点镜像 `v1.14.4-sbctl.12` 支持仅凭 `SBCTL_CONTROL_URL` + `SBCTL_JOIN_TOKEN`（无需手写 `SBCTL_NODE_ID` 或逐台预建注册码）启动自动注册、按主机名分配唯一节点 ID 并自动发现接管容器内现有 `sing-box` 协议入口；
  - 前端「节点与协议 → 添加节点」新增「集群快速接入」首选面板，一键复制 3 行存量容器接入片段与完整 `compose.yaml` 模板。

### Changed
- **节点镜像滚动升级免手动更新绑定**：
  - 主控下发授权不再强锁 `EngineBuildID`，节点端 `rpcSubmit` 同步解除二进制构建哈希拦截；Agent 心跳/遥测上报新 `engine_build_id` 时自动刷新 `nodes.image_digest` 并唤醒队列，兼容旧版节点自动自愈。
- **默认凭强 Token 鉴权直连，IP 白名单改为可选加固**：
  - `GET/POST /api/v1/settings/agent-access` 新增 `allow_any_ip` 主开关（未在 `server.toml` 显式配置自定义白名单时默认开启，已配置静态白名单的老主控也可在页面热开启免重启）；开启后节点凭高熵通信 Token / 接入码即可从任意合法 IP 接入，支持换 IP 与 IPv4/IPv6 双栈切换；关闭即切回严格白名单与固定来源 IP 校验模式。
- **配套节点镜像升级至 `v1.14.4-sbctl.12`**：默认一键部署镜像摘要更新至 `ghcr.io/domoxiaojun/sing-box@sha256:47b08e79cc45de8205c8eea678011c895366659fe5c1c20b937b6e6f6a5fad0a`。

## [0.31.0] - 2026-12-31

### Added
- **Liquid Glass 2.0 全站视觉与微交互升级**：
  - 新增零依赖 GPU 弹性滑动胶囊组件（`SlidingPillTrack`），为顶部主导航、设置子分类与操作记录视图切换提供 60fps 弹簧滑行交互；
  - 升级首页 3D 交互地球（`Globe`）：新增菲涅尔大气边光、左上角镜面反光、前后 3D 遮挡双轨道与巡航遥测光点、选中地区双相雷达脉冲波纹/旋转准星与防溢出磨砂地区标牌，并在不可见或后台标签页自动停帧零空耗；
  - 升级首页指挥舱（`Overview`）边框聚光灯、平滑贝塞尔吞吐曲线（带末端呼吸光点）、流光比例条、KPI 光学磁贴，以及全站精密微点阵背景、镜面光谱高光边框、旗舰级毛玻璃登录页与状态徽章描边呼吸光环。
- **性能基准与缓存一致性测试套件**：新增 `internal/sbctl/perf_bench_test.go`，覆盖热路径基准测试与会话/订阅缓存失效回归校验。

### Changed
- **全栈热路径性能优化**：
  - Go 后端：`/assets/*` 静态资源内存预压缩 + ETag 304（提速 69.7x–75.6x）与 API `gzip.BestSpeed`；会话认证零分配热缓存（提速 54.6x，全写点精确失效）；公开订阅防篡改文件缓存（提速 19.1x，内存降低 99.2%）；首页 `Overview()` 单事务轻量投影（提速 10.1x）与 `PaginateUsers`（提速 2.1x）；受管流量批量预取与预编译 UPSERT（提速 3.83x）；连接报表 `uint64` 快速累加、`WriteExport` `json.RawMessage` 透传及连接批量预编译写入。
  - Web 前端：移除 3 处 `motion/react` 运行时依赖并将非默认语言包及对应 `antd` / `dayjs` locale 改为按需动态加载，显著降低首屏初始 JS 体积。
- **前后端深度结构性重构与代码整治**：
  - Go 后端拆分 `api_routes_{system,traffic,nodes,users}.go`、`worker_reconcile.go`、`telegram_bot_commands.go`，合并入站生命周期为 `inbound_lifecycle.go`；
  - Web 前端拆分 `traffic-connections`、`routing-templates-view`、`node-routing-editor`、`traffic-audit-policy-modal` 等大型组件为高内聚模块；
  - 开发态 `vite.config.ts` 改为直接代理 `/api` 至 `SBCTL_API_TARGET`（默认 `http://127.0.0.1:8080`）。
- **配套节点镜像升级至 `v1.14.4-sbctl.11`**：默认一键部署镜像摘要更新至 `ghcr.io/domoxiaojun/sing-box@sha256:d45da9073d67e346f85e5cb5ee960b5e9864cdd13c69fb1aea4882bb8ca84856`，节点侧 `sbctlagent` 配置写入全面改用 2 空格缩进换行格式化并在首次修改前自动保留 `config.json.orig`。

### Removed
- **彻底移除前端 Demo 模式与冗余死代码**：删除 `web/src/demo/` 全部演示夹具、`web/.env.development`、全仓 `isDemo` 运行时分支、2 个旧假后端单测及 30 个依赖 Demo 环境的旧 Playwright E2E（保留直连生产预览服与 `page.route` 的核心 E2E）；清理后端 13 个未引用死符号与冗余碎片文件。

## [0.30.0] - 2026-12-31

### Added
- **流量统计多维分析重构与手动清理历史**：重构流量统计页面（总览 / 实时监控 / 历史连接三栏顶导、全局多选节点与单用户/全订阅统计切换、上传/下载拆分、时间/时长拆分、可自定义显隐与排序的连接明细列）；新增 `POST /api/v1/traffic/history/purge` 与前端历史记录手动清理弹窗；升级流量审计与屏蔽规则弹窗支持目标节点多选、内置规则全选及高危端口复选矩阵。
- **用户系统批量授权、快捷续期与服务端关注筛选**：新增 `POST /api/v1/users/batch-grants` 支持对已选用户批量追加/移除/替换节点与协议授权；升级 `GET /api/v1/users` 支持服务端跨页按分组、订阅状态与运营关注（`expiring_7d` / `expired` / `quota_warning` / `quota_exceeded` / `ip_exceeded`）过滤并返回全局 `attention_counts`；用户列表与快捷抽屉新增一键续期（`+30天`/`+90天`/`+1年`）与快捷流量加油包（`+50`/`+100 GiB`）。
- **三态主题菜单与默认跟随系统**：顶栏主题按钮升级为三态下拉菜单（跟随系统 / 浅色 / 深色）并与 `⌘K` 命令面板联动；全链路默认跟随系统深浅色，在严格遵守后端 CSP（无内联脚本）前提下通过 `color-scheme` / `theme-color` 与 `@media (prefers-color-scheme: dark)` 规则消除深色系统首屏闪白。
- **多格式节点解析与全局外部落地池**：新增 `GET/POST/PATCH/DELETE /api/v1/external-outbounds`、`POST /api/v1/external-outbounds/parse`、`POST /api/v1/external-outbounds/{id}/probe`、`POST /api/v1/external-outbounds/probe-all` 与 `POST /api/v1/external-outbounds/{id}/push`；支持纯本地解析 URI（`vless`/`vmess`/`trojan`/`ss`/`hysteria2`/`hysteria`/`tuic`/`anytls`/`socks5`/`http`）、Base64 订阅、Clash/Mihomo YAML 与 sing-box JSON，凭据经 `Vault` AES-GCM 加密存储并随主密钥轮换自动重加密；前端在「节点 → 外部落地池」及节点出站构建器中支持多格式一键导入、测速与批量推送至受管节点。
- **按用户分流（`auth_user`）与路由模拟联动**：离线路由命中模拟器（`POST /api/v1/nodes/{id}/route/simulate`）与前端节点可视化分流编辑器补齐 `auth_user` 匹配条件与用户选择器。
- **用户自助门户凭据同步提示**：只读订阅门户在存在尚未完成热同步的节点时顶部展示多语言同步提示条（`pending_nodes`）。
- **可读的 `config.json` 缩进换行落盘**：`node_bootstrap.go` 初始配置及配套 `sing-box` `sbctlagent` 配置写入改用 2 空格缩进换行格式化（保持 `TemplateHash` 协议兼容，并在节点首次修改前留存 `config.json.orig` 备份）。

### Changed
- **节点详情页精简与信息架构优化**：顶部新增 4 格跨页签核心摘要卡片与快捷测延迟按钮；「配置与协议」页首屏直出协议入口列表；「运行状态」页将运行日志融合进服务器资源诊断卡片（页面高度精简约 35%），去重 24 小时延迟图同分钟刻度，统一工具栏按钮尺寸并将全局 Toast 偏移至顶栏下方（`top: 72px`）。
- **全站界面文案通俗化与三语切换完善**：全面整治全站界面及审计日志操作类型中文文案（去除晦涩工程术语与 AI 味表达）；修复英文顶栏溢出截断、繁体字形误转换与动态属性翻译监听，补齐业务数据 `data-no-i18n` 保护。

### Removed
- **遗留与冗余功能清理**：移除已下线的节点本地密码一键升级链路（`inbound_upgrade.go`、`local_activity.go`、`upgrade-users` 接口及旧版克隆模板必填本地密码表单）、已退役的 Tailscale 主机发现接口（保留 `server.toml` 旧字段反序列化兼容）、旧版独立用户流量组件（合并至统一单用户视图），以及演示组件画廊 `/components` 页面。

### Security
- **依赖与 SDK 全面升级与漏洞清零**：升级 Go 依赖（`geoip2-golang/v2` `v2.6.1`、`maxminddb-golang/v2` `v2.10.1`、`modernc.org/libc` `v1.83.6`、`go-strftime` `v1.3.0`）与前端全部核心依赖（`pnpm` `12.31.0`、`antd` `6.7.5`、`@tanstack/react-query` `5.109.0`、`@tanstack/react-router` `1.172.1`、`recharts` `3.11.3`、`lucide-react` `1.97.0`、`motion` `15.0.4`、`tailwind-merge` `3.7.3`、`vite` `8.4.6`、`@vitejs/plugin-react` `6.4.0`、`typescript-eslint` `8.79.0`、`globals` `17.15.1`），并通过 `overrides` 锁定 `js-yaml@4.3.3` 与 `minimatch@11.0.31` 消除全部高/中危审计漏洞（`pnpm audit` 0 漏洞）。
- **外部凭据与日志防泄漏**：`sanitizeErrorMessage` / `sanitizeExternalError` 统一脱敏 Telegram `/bot<id>:<token>/` 与带鉴权 URL `://user:pass@`；`config_history` 敏感键识别归一化 `-`/`_` 并补充 `authorization` / `proxy_authorization` / `cookie` / `credential`；`v2ray.txt` 脱敏覆盖 query 参数（`auth`/`obfs-password`/`pbk`/`sid` 等）；`/s/` 公开订阅排除 gzip 防 BREACH，`/metrics` 本机放行校验 `Host` 头，公开订阅端口补充限流器与可信反代 HSTS 传递。
- **JSON 与登录安全加固**：`decodeLimited` 对结构体目标拒绝大小写重复键；`LoginWithTOTP` 优化信号量与限流扣减顺序（`TOTP_REQUIRED` 退回计数、改密仅清本账号失败记录）；`PasswordValid` 解析 PHC `m/t/p` 参数平滑兼容轮换；`RotateMasterKey` 拒绝对运行中主控热轮换并同步重封备份清单与校验回执；前端 `api/client.ts` 严格拦截跨账号 CSRF 切换静默重放（返回 `409 SESSION_CHANGED`）。
- **Telegram 群组与 Updater 防重放**：Telegram 双向机器人拒绝群组内写命令/写回调并持久化 `last_update_id` 防重启重放；`updater_daemon` 补充 5 分钟签名防重放缓存、`/status` 探针、独立回滚超时上下文及原子写 `.env`，`compose.updater.yaml` 对齐宿主机 systemd `sbctl-updater.service`。

### Fixed
- **P0 功能链路修复**：
  - 修复 `bootstrap/install.sh` 对空 `management_address` 报错导致免填 IP 一键部署失败的问题；
  - 修复远端备份拉回 `PullRemoteBackupSnapshot` 校验旧 `manifest.json` 导致无法还原新加密备份 `manifest.enc` 的问题，并补齐流式限额解压、防覆盖本地快照、`.backup.lock` 并发锁与严格幂等；
  - 修复全局分流模板与全局审计策略推送失败/挂起时提前标记 `synced`、丢失 `job_id` 以及 `RoutingTemplateRevision.SetCount` JSON 标签不匹配的问题；
  - 修复隔离恢复 `restoreControllerFromManifest` 未关闭 DB 内 Webhook/Bot/异地推送/定时备份导致演练误触发生产告警的问题；
  - 修复 Telegram Bot `/backup`、`/users`、`/user`、`/probe`（`udp_skipped`）与 `cb:status` 回调运行时缺陷；
  - 修复 `observability.go` 拒绝 `"portal"` 订阅指标及 Prometheus 标签双重转义问题。
- **后端并发、节点与流量修复**：
  - 统一 `outbound_change` / `verify_inbounds` 写入互斥检查与 `inFlightNodeJobs` 清理；修复 `worker.go` 账期预警误跳过 `auto_drain_percent`、Webhook 4xx 队头阻塞、`loadAgentAllowlistCache` 零值缓存污染及 `AgentPollWaitPeer` 取消回滚；
  - 修复 `AnyTLS` 误注入 `"h3"` ALPN 与 IP 回退 SNI；修复 `local_activity` 时区窗与 `user_traffic_analytics` `connectionTime` 过滤、`live_minutes` 并发刷盘竞态、`billing.go` 误标 `partial`、`UpdateInboundUsers` 破坏分组授权等问题；
  - `traffic.sql` 与增量迁移补充 `managed_usage_days(user_id, day DESC)` 索引并扩展 `connection_revision_update` 触发器监控 `user_id` 与 `closed_at`。
- **前端体验、契约与测试修复**：
  - 修复 `i18n.tsx` `MutationObserver` 覆盖 React 动态文本、非安全上下文 `crypto.randomUUID`/`crypto.subtle` 异常、`settings-notifications` 双卡片相互覆盖、`overview.tsx` 伪造 sparkline 样本、`traffic-connections` 硬编码 `+08:00` 留存判断、`user-batch` 提交期间改写错位、`useNodeCommand` 任务完成后清空 `jobId` 导致重启回执瞬间消失、`SubscriptionDelivery` 重置订阅链接后重挂载竞态导致获取链接闪退，以及多个设置卡片出错时静默消失的问题；
  - 补齐多处高危操作 `Popconfirm`/`Modal.confirm` 二次确认、`STALE_REVISION` 自动刷新与慢端点 180s 超时配置；
  - 同步 `contracts/openapi.json`（补齐 18 个路由 `Idempotency-Key`、6 段回滚枚举、`endpoints` 数组类型、`AgentTelemetryRequest` 字段与 `user_ip_limit` 告警类目），更新模拟 Agent (`scripts/http-lifecycle-smoke.mjs`) 与项目文档。

## [0.29.0] - 2026-12-30

### Added
- **分流模板 Diff 预览、版本历史与一键回滚**：
  - 新增 `POST /api/v1/routing/preview`、`GET /api/v1/routing/templates/{id}/history`、`POST /api/v1/routing/templates/{id}/rollback`，支持同步前逐节点查看规则增删差异、留存最多 20 个历史修订版本并一键回滚；离线路由模拟器补齐 10 个官方 SagerNet `rule_set` 内置匹配。
- **远端备份在线快照清单与一键拉回/校验**：
  - 新增 `GET /api/v1/system/backup/remote/snapshots` 与 `POST /api/v1/system/backup/remote/pull`，支持浏览 S3/R2 与 WebDAV 远端备份压缩包并安全拉回本地备份目录（可选立即执行完整性校验）。
- **用户并发在线 IP 上限与超限处置**：
  - `user_management` 新增 `max_online_ips` 与 `ip_limit_action`（`alert` / `disable`），实时跨全节点汇总活跃连接去重来源 IP，超限时自动告警或停用吊销订阅。
- **节点原生 ACME 自动证书状态监测**：
  - 配套节点镜像 `v1.14.4-sbctl.10` 上报 `tls.acme.data_directory` 证书签发/剩余天数状态，主控主机资源面板直观展示各入站 ACME 证书健康状态。
- **全量三语 i18n（控制台 + 用户自助门户）**：
  - 全控制台业务面板、弹窗、抽屉与 Toast 提示全面支持 `简体中文 / 繁體中文 / English` 实时切换（`zh-CN` 保持原样零回归）；用户自助订阅门户 `/s/{token}/portal` 新增浏览器语言自动识别与顶部三语切换器。
- **L4 端口转发连接标识与一键排除过滤（`exclude_direct`）**：
  - 后端 `/api/v1/traffic/connections`、`export.csv` 与 `/api/v1/users/{id}/{traffic,connections,connections/export}` 新增 `exclude_direct` 查询参数，节点端实时目标排行自动跳过 `direct` 入站，前端提供一键「隐藏 L4 转发」筛选开关。

### Changed
- **配套节点镜像升级至 `v1.14.4-sbctl.10`**：默认一键部署镜像摘要升级至 `ghcr.io/domoxiaojun/sing-box@sha256:988128627075107b5f374e474e4114cba3f1b51627e78162ff3496acecb50d95`，新增节点侧 `outbound_change`、`protocol_change(create_raw)`、14 协议全量凭据映射与原生 ACME 预设。
- **退役后端 Tailscale 二进制依赖**：清理 `DiscoveryExport` 对 `/usr/bin/tailscale` 主机命令的调用，保留 `discovery_file` 兼容结构。

### Fixed
- 修复分流模板总览、同步与预览在读取 `nodes` 状态列与 `node_config_snapshots` 加密快照时的 SQL 列名映射问题。

## [0.28.0] - 2026-12-29

### Added
- **全局分流规则模板库与节点级自定义覆写**：
  - 新增 `GET/POST /api/v1/routing/templates`、`POST /api/v1/routing/templates/{id}/delete`、`POST /api/v1/nodes/{id}/routing-binding`、`POST /api/v1/routing/sync`，内置通用分流模板与 9 个官方 `.srs` 规则集目录。
  - 支持三层编译叠加（节点专属规则 → 按序绑定模板 + 抽象出站槽位映射 + 单条禁用 → 保留前置 `sniff`/`dns` 与手写规则），自动追踪节点 `已同步 / 待同步 / 未绑定` 状态并支持一键批量预检下发。
- **单用户流量分析曲线与全量连接审计**：
  - `traffic.db` 平滑扩展 `managed_usage_hours` 表与 `connections.user_id` 列及索引，新增 `GET /api/v1/users/{id}/traffic`、`GET /api/v1/users/{id}/connections` 与 `GET /api/v1/users/{id}/connections/export`（流式 UTF-8 BOM CSV）。
  - 用户详情新增「流量分析」Tab，支持每日 / 每小时渐变面积曲线、协议排行、Top 域名排行、节点/规则分布、一键下钻至全量连接审计工作台（多维组合检索、仅看已拦截、分页、一键封禁处置与全量 CSV 导出）。
- **全量 sing-box 协议、ACME 与配置段对齐**：
  - 入站/首启/订阅导出补齐 `vless_tls`、`shadowsocks_legacy`、`2022-blake3-chacha20-poly1305`、`naive`、`shadowtls` v3、`socks`、`http`、`mixed`、`hysteria` v1、5 种传输层与 Multiplex；支持 `/nodes/new` 原生 ACME 自动签发证书与免填 IP/名称零门槛一键接入（VPS 首次回连自动识别并锁定公网 IP）。
  - 节点配置编辑与批量下发开放全部 6 个 sing-box 配置段（新增 `endpoints` 与 `certificate` 并内置 WARP / Tailscale / DoH DNS / NTP 快捷模板）；出站向导扩充至 14 种（新增 `urltest`、`selector`、`ssh`、`naive`、`tuic`、`anytls`、`trojan`、`shadowtls`）。
- **三语 i18n（简体中文 / 繁體中文 / English）**：
  - 支持顶栏与「系统与安全 → 界面偏好」双入口实时切换，联动 Ant Design 与 `dayjs` 本地化。

### Changed
- **控制台 UI/UX 全面重构**：
  - 全宽粘性液态玻璃顶栏、自定义双路由几何 S Logo、统一 `SF Pro Display / PingFang SC` 字体与深浅双主题色彩系统；全站清除原生 `<select>` 与冗余 AI 味文案；表格统一垂直居中、表头标准全选 Checkbox（含半选态）、上下文动态批量操作条与右对齐操作列；用户页补齐节点组 / 订阅状态 / 配额与到期多维筛选。

## [0.27.1] - 2026-12-29

### Changed
- **协议入口默认自动发现并纳入订阅托管，移除手动与批量「加入订阅」步骤**：
  - 后端新增 `protocol_discovery.go`（配合 Agent `discoverEndpoints`），节点配置同步及刷新协议清单时自动识别可授权本地入口并纳入托管，同时通过 `inbound_grant_exclusions` 保留已有整节点/分组用户的原访问范围。
  - 前端 `NodeProtocols` 移除「批量加入订阅」、单行「加入订阅」按钮及「检测到 N 个本地代理协议尚未加入订阅托管」提示横幅，删除 `BatchJoinProtocolsModal`；`ProtocolEditor` 新建与从零生成直推协议在节点存在公网地址时默认勾选加入订阅托管。

## [0.27.0] - 2026-12-29

### Changed
- **订阅全面精简为纯净节点列表（Nodelist-Only）**：
  - 订阅交付页、快速获取弹窗、在线订阅预览与子订阅筛选、批量新建/本地密码升级导出、公开只读自助门户（`/s/{token}/portal`）及系统订阅设置均统一聚焦纯净节点列表（自适应 Nodelist `/s/{token}`、Mihomo / Clash `proxies`、`Surge Proxy List`、`sing-box Outbounds JSON` 与 `V2Ray Base64 URI`），移除了冗余的客户端完整分流配置与规则模板 UI，把分流规则交还客户端自行维护（保留历史 URL 向后兼容）。

### Added
- **「真·零手工」全新入站直推、出站增删改热下发与全量快照一键回滚**：
  - `protocol_change` 新增 `create_raw` 动作，支持在「从零生成新协议配置」向导中勾选「同步加入用户订阅托管」后直接将含真实 X25519 / SS2022 密钥的全新入站配置一键下发至节点预检并热重载（`node_jobs` 落盘时全量加密敏感密钥并同步纳入主密钥轮换；旧版节点镜像自动返回清晰升级提示）。
  - 新增节点任务 `outbound_change`（`upsert` / `delete`）：在节点「可视化分流 → 新建中转 / 落地出站」支持直接下发节点中转链或外部 SOCKS5 / WireGuard / Reality / SS2022 / Hysteria2 出站至节点生效，并对非内置自定义出站支持带二次确认的一键删除（内置 `direct` / `block` 强制保护，出站凭据全程加密且不回显明文）。
  - 新增配置历史回滚接口 `POST /api/v1/nodes/{id}/config/history/{historyId}/rollback`（带脱敏占位符安全拦截）；前端「历史对比 (Diff)」在「全部配置」视图下新增「一键回滚差异片段」按钮，支持自动识别并依次校验恢复 `route` / `dns` / `log` / `ntp` 差异片段。
- **零 SSH 排障与节点观测工具箱**：
  - **在线路由命中模拟器**（`POST /api/v1/nodes/{id}/route/simulate`，纯主控即插即用）：按节点最新配置快照逐条演算 `sniff` / `reject`（含全局审计拦截标识）/ `domain` / `domain_suffix` / `domain_keyword` / `domain_regex` / `ip_cidr` / `ip_is_private` / `port` / `final`，附带离线高精度 IP/ASN 归属地与完整匹配轨迹。
  - **节点实时脱敏日志查看器**（`GET /api/v1/nodes/{id}/logs`）：经加密 Agent 通道拉取并服务端二次脱敏 `sing-box` 运行日志，支持按级别（ERROR/WARN/INFO/DEBUG）、关键词、行数筛选及 5 秒自动追踪，旧版节点镜像优雅提示升级。
  - **主机与内核资源监控及高负载告警**（`GET /api/v1/nodes/{id}/metrics` + 心跳实时上报）：观测节点 CPU、Load、系统内存、磁盘、`sing-box` RSS 内存、打开 FD 句柄、Goroutines 与运行时长；后台 `Worker` 周期巡检并在内存/磁盘 ≥ 92% 或 FD ≥ 85% 时自动触发 `node-resource` 告警并推送 Telegram。
- **Telegram 双向机器人升级为完整掌上控制台 + VPS 成本与续费雷达**：
  - `telegram_bot` 新增 Inline Keyboard 快捷按钮与 `callback_query` 鉴权回调处理，并新增远程运维指令 `/user <名>`（含重置流量/启停按钮）、`/reset <用户>`、`/enable <user|node> <目标>`、`/disable <user|node> <目标>`、`/block <域名|*.后缀|IP|端口> [节点ID]`（自动识别类型并热同步全网封禁）与 `/costs`。
  - `node_billing` 扩展费用与续费周期字段（`monthly_cost`、`currency`、`billing_cycle`、`renew_at`、`auto_renew`、`renew_remind_days`），新增 `GET /api/v1/overview/costs` 舰队成本与续费雷达（折合月总支出、每 GiB 实际成本、30 天内待续费倒计时），后台 `Worker` 自动触发到期前 `node-renewal` 告警并联动每日/月度 Telegram 运维简报。

## [0.26.0] - 2026-12-28

### Added
- **流量审查「发现 → 封禁处置」闭环与 ASN/运营商维度透视（17 维）**：
  - `GET /api/v1/traffic/connections` 聚合与筛选引擎新增 `source_asns` / `destination_asns` 两个维度及 `source_asn` / `destination_asn` 下钻筛选参数（共 17 维）；多维结构透视地理卡片升级为 **目标国 / 来源国 / 目标 ASN** 三切视图，一眼洞察去往 Cloudflare、Google、AWS、Hetzner、国内运营商的流量占比。
  - 新增全局流量审计封禁策略接口 `GET/POST /api/v1/settings/audit-policy` 与审查行一键封禁接口 `POST /api/v1/traffic/connections/block`：内置一键防滥用模板（拦 BT/P2P、拦 SMTP 25/465/587 防垃圾邮件、拦私网回环防 SSRF、拦高危端口）及自定义域名/主域后缀/IP CIDR/端口黑名单，智能插入各节点 `route.rules` 的 `sniff`/`hijack-dns` 之后并保留自定义分流规则，通过 `sing-box check` 预检热生效；后台 `Worker` 支持配置 1 小时拦截激增自动告警并推送 Telegram。
  - 实时活跃连接与历史连接明细每行新增「屏蔽」快捷菜单，支持一键全网或单节点屏蔽域名、主域后缀、目标 IP 或端口。
- **Telegram 双向运维机器人（纯 Go 长轮询 · 免开公网端口）**：
  - `NotificationSettings` 新增 `telegram_bot_enabled` 开关，后台 `Worker` 通过 `getUpdates` 长轮询实时响应运维指令，严格校验仅放行已绑定 `chat_id` 并跳过重启前历史积压消息。
  - 支持 `/status`（舰队在线率、实时速率、活跃连接、告警与高精 IP 库状态）、`/nodes`（各节点健康与延迟）、`/users`（活跃用户与用量 Top 5）、`/alerts`、`/ackall`（一键确认全部告警）、`/probe`（手机触发全节点即时延迟巡检）、`/backup`（远程创建双库快照并联动异地推送）、`/ip <地址>`（直接调用主控四槽高精度离线库查询归属地与 ASN）。
- **s-ui 风格一体化协议 / 用户 / 中转落地出站工作台（sbctl 原生视觉风格）**：
  - 新增真实加密密钥生成接口 `POST /api/v1/tools/protocol-keygen`（纯 Go `crypto/ecdh.X25519()` 真实派生 Reality / WireGuard 公私钥对、ShortID、SS2022 16B/32B PSK 与 UUID）及协议/出站模板库 `GET/POST /api/v1/protocol-templates`、`DELETE /api/v1/protocol-templates/{id}`（内置 6 套精选入站与落地模板，支持自定义保存复用）。
  - 节点协议「管理协议授权用户」弹窗新增「现场新建用户并直接绑定」内联表单，免切页面在协议下直接加用户并自动下发凭据与订阅；「新增协议入口」自动推荐不冲突空闲端口与标签，并在「从零生成」模式接入真实 X25519 公私钥与模板库。
  - 节点可视化分流编辑器升级内置「新建中转 / 落地出站」构建器，支持直接下拉选择本面板其他托管节点一键生成中转落地出站（含链式 `detour`）或构建 SOCKS5 / HTTP / WireGuard (WARP) / VLESS Reality / SS2022 / Hysteria2 外部落地并保存至模板库。

## [0.25.0] - 2026-12-28

### Added
- **四槽高精度离线 IP 归属地与 ASN / 运营商情报引擎（零新增依赖）**：
  - 全面升级 [ip_geolocation.go](internal/sbctl/ip_geolocation.go) 为 **全球高精城市/企业库 (`world`) + 全球双栈 ASN/机房库 (`asn`) + 国内 IPv4/IPv6 高精库 (`china_ipv4`/`china_ipv6`)** 四槽融合架构：
    - 全球库支持 **MaxMind `GeoIP2-Enterprise` / `GeoIP2-City` / `GeoLite2-City`**、**DB-IP `DBIP-City-Lite` / `DBIP-City` / `DBIP-Location-ISP`**（修复 DB-IP 半径为 `0` 时误丢城市的问题）以及基于 `maxminddb-golang/v2` 原生解析的 **IPinfo `ipinfo_core` / `ipinfo_city` / `ipinfo_lite` MMDB**；企业版与 IPinfo 单库即可同步提取城市与 ASN/ISP，国家粗粒度库将在界面明确标示「仅国家·非高精」。
    - 新增 `ip_geo_asn_mmdb` 独立槽位，支持 **MaxMind `GeoLite2-ASN` / `GeoIP2-ISP`**、**DB-IP `DBIP-ASN-Lite` / `DBIP-ISP`** 与 **IPinfo ASN**，为境内外所有公网 IPv4/IPv6 标注 `AS 号` 与组织/云厂商/CDN（如 `AS13335 Cloudflare, Inc.`、`AS24940 Hetzner Online GmbH`、`AS54113 Fastly, Inc.`）。
    - 国内 IPDB 完整提取 **区县 (`district`)** 与 **运营商 (`isp`)**，并与 ASN 情报正交融合；流量审计 CSV 导出同步新增「来源运营商/ASN」与「目标运营商/ASN」两列。
- **免 SSH 控制台高精度 IP 库一键拉取与定时自动更新**：
  - 新增 `POST /api/v1/settings/ip-geo/config` 与 `POST /api/v1/settings/ip-geo/update`，内置 4 套高精度方案（无轻量国家库预设）：**免 Key 高精全套（GeoLite2-City + GeoLite2-ASN + 国内双栈城商库）**、**DB-IP 海外高细度全套（~119 MB City + ASN + 国内双栈）**、**MaxMind 官方直连（商业 GeoIP2-Enterprise / GeoIP2-City+ISP / GeoLite2）**、**商业高精度直链（IPinfo Core/City / DB-IP / IPIP 商业版）**。
  - 支持 `.mmdb` / `.gz` / `.tar.gz` / `.ipdb` 流式安全解压（256 MiB 上限防炸弹 + HTTPS/SSRF 校验 + 跨源重定向自动剥离 Authorization）、先加载解析校验再原子重命名替换（校验失败保留旧库不中断）、自动热重载并支持后台 Worker 按 1–30 天周期自动刷新。
  - 升级前端 `IPGeoBadge`（展示省市区县 + 运营商/ASN 微标签与完整悬停明细）及「系统与安全 → 运行状态 → 高精度离线 IP 归属地与 ASN 情报库」四槽状态与一键拉取面板。

## [0.24.1] - 2026-12-28

### Fixed
- **离线 IP 归属地识别准确率与主流数据库兼容性修复（基于 39 组真实 IPv4/IPv6/Anycast 样本实测）**：
  - 修复 MaxMind `GeoLite2-City.mmdb` / `GeoIP2-City.mmdb` 查询全球 Anycast 段（如 Cloudflare `1.1.1.1` / `1.0.0.1` / `2606:4700:4700::1111`、Quad9 `9.9.9.9`）返回空白的问题：`readMMDB` 在 `Country` 为空时安全回退至 `RegisteredCountry` / `RepresentedCountry`，并对 `IsAnycast` 及回退记录严格只展示国家/地区、绝不编造城市（Anycast 命中率由 33.3% 提升至 100%）。
  - 扩展全球双栈 MMDB 格式支持：`openGeoWorld` 新增兼容 `GeoLite2-Country` / `GeoIP2-Country`（含社区常见 `Country.mmdb`）、`GeoIP2-Enterprise` 以及 `DBIP-City-Lite` / `DBIP-Country-Lite` / `DBIP-Country`；同步忽略社区库可能返回的 `PRIVATE`/`LAN` 伪代码，并放宽 `source_country` / `destination_country` 筛选校验以支持点击下钻社区库服务商标签（如 `CLOUDFLARE` / `GOOGLE` / `FASTLY`）。
  - 优化直辖市与城邦去重逻辑（如 `上海`/`上海市`、`香港`/`香港特别行政区`、`新加坡`/`新加坡`），同时避免误合并 `吉林省`/`吉林市` 等同名省市。

## [0.24.0] - 2026-12-28

### Added
- **全站 IP 归属地 100% 覆盖与免重启热重载管理**：
  - 后端统一复用内存常驻离线 IP 库（MaxMind MMDB + IPIP IPv4/IPv6 IPDB，零外发 DNS/第三方查询），全面补齐所有展示 IP 的接口归属地标注：
    - **实时流量 (`GET /api/v1/traffic/live` & `/stream`)**：`active_items` 补齐 `source_ip` 并同时注入 `source_geo` / `destination_geo`；实时目标排行 `rankings.destination_ips` 注入 `geo`；前端活跃连接表新增「来源 IP / 归属地」列与实时过滤栏，点击来源/目标 IP 可一键下钻历史审查。
    - **节点管理 (`GET /api/v1/nodes` & `/nodes/{id}`)**：为 `management_address`、`public_ipv4`、`public_ipv6` 按需注入 `management_geo` / `public_ipv4_geo` / `public_ipv6_geo`（纯 IP 字面量才查库，绝不解析域名）；节点详情「节点资料」与节点快捷预览抽屉紧邻每个 IP 显示归属地标签，非公网地址自动识别标注 `CGNAT 内网` / `私有内网` / `本机回环`。
    - **用户订阅拉取审计 (`GET /api/v1/users/{id}/subscription-access`)**：改为复用常驻内存 `connectionGeo` 消除每次请求重复开库开销，并补齐私网语义识别。
  - 新增 `GET /api/v1/settings/ip-geo`、`POST /api/v1/settings/ip-geo/reload`（免重启热重载磁盘最新库文件）与 `POST /api/v1/settings/ip-geo/lookup`（单 IP 即时归属地自测），在「系统与安全 → 运行状态」新增「离线 IP 归属地库」状态与即时验真卡片。
- **深度多维流量审查工作台（15 维透视 · 风险快捷场景 · 模糊搜索 · CSV 审计导出）**：
  - `GET /api/v1/traffic/connections` 聚合引擎新增 `outbound_types`、`ip_versions`、`source_countries`、`destination_countries`（共 15 个聚合维度），并在单趟扫描中同步输出 `audit_insights`（独立来源 IP / 独立域名 / 独立目标 IP、TCP vs UDP 占比、IPv4 vs IPv6 双栈占比、大象流 ≥50 MiB、高上传异常、敏感/高危端口、被拦截流量与 ≥10 分钟长连接计数）。
  - 新增审查筛选参数：`q`（跨域名/IP/入站/出站/规则全字段模糊检索）、`min_bytes`、`min_duration_sec`、`direction`（`upload_heavy` / `download_heavy`）、`port_group`（`web` / `dns` / `ssh_rdp` / `mail` / `sensitive` / `high_ports`）、`ip_version`（`ipv4` / `ipv6`）、`source_country`、`destination_country`。
  - 新增 `GET /api/v1/traffic/connections/export.csv` 流式明细导出接口（UTF-8 BOM、防表格公式注入），完整导出来源/目标 IP 归属地、端口服务识别、持续时长与上下行字节。
  - 历史连接分析界面新增「审查快捷场景」带实时计数芯片、「多维结构透视」四联分布卡片（传输层/双栈、出站类型、高发端口与服务、来源/目标国家地理分布，全项支持点击下钻）及常见/高危端口服务标签（HTTPS / DNS / SSH / RDP / SMB / SMTP 等）。
- **授权用户各节点流量拆解 & 用量账本地区多维分布**：
  - `GET /api/v1/traffic/managed-users` 支持 `q` 模糊搜索，每行新增 `node_breakdown`（各节点上传/下载拆解）、用户状态与当前配额进度；前端支持点击任意用户行展开各节点流量拆解卡片与一键导出用户 CSV。
  - 用量账本排行补齐精确占比与上下行拆解，多地区部署时新增「地区用量分布」多维对比卡片。

## [0.23.0] - 2026-12-28

### Added
- **Telegram 深度运维推送中心与每日舰队简报（直填 Bot Token · HTML 富文本 · 细粒度事件开关）**：
  - `POST /api/v1/settings/notifications` 支持直接粘贴 Telegram `bot_token`（自动标准化为加密存储的 `https://api.telegram.org/bot<TOKEN>/sendMessage`，保留自定义反代地址支持），新增细粒度推送开关 `notify_events`（`alerts` / `failover` / `backups` / `upgrades` / `digest`）及每日运维简报推送时间（`digest_hour` / `digest_timezone`）。
  - 全面升级 Telegram 告警与运维通知模板为结构化 HTML（`parse_mode: "HTML"`），包含 🚨/✅ 状态标识、真实告警标题与详细描述；后台 `Worker` 按设定小时定时汇总舰队在线率、24h 流量、活跃连接、待处理告警、隔离节点与备份健康并推送每日运维简报，同时支持 `POST /api/v1/settings/notifications/digest` 随时手动推送。
  - 版本雷达检测到新稳定版时自动向 Telegram 推送一次版本升级提醒（按版本去重），触发主控升级后同步发送升级回执通知。
- **全自动异地容灾备份（Telegram 文件推送 / WebDAV / S3 & Cloudflare R2 · 零新增依赖）**：
  - 新增 `GET/POST /api/v1/system/backup/remote` 与 `POST /api/v1/system/backup/remote/sync`，纯 Go 实现加密备份快照（`.tar.gz`）向 **Telegram**（`sendDocument` `multipart/form-data`，支持零重复配置直接复用通知通道 Bot & Chat ID，内置 49 MiB 上限保护）、**WebDAV**（HTTPS `PUT` + Basic Auth + `keep_remote` 自动轮转清理）及 **S3 / Cloudflare R2 / MinIO**（纯 Go `AWS4-HMAC-SHA256` SigV4 签名 `PUT` 与远端轮转清理）的推送。
  - 开启 `auto_push` 后，每次手动创建或定时自动备份完成时在后台异步推送到异地存储，失败自动写入 `controller-backup:remote` 告警并推送通知。
- **故障节点自动订阅摘除与恢复自愈（高可用 HA）**：
  - 新增 `GET/POST /api/v1/settings/failover` 与 `POST /api/v1/nodes/{id}/failover/clear`，节点视图新增 `failover_isolated` / `failover_reason` / `failover_since` 状态。
  - 开启后，当节点连续入口巡检不可达达到阈值（2–5 次）或 Agent 心跳离线超时（5–60 分钟）时，自动将该节点从用户已发布订阅中暂摘（**不吊销节点上已有用户凭据**）并推送 Telegram 故障摘除通知；待巡检或心跳恢复后自动放回订阅并推送自愈通知，也支持在节点列表、节点详情与「系统与安全 → 运行状态」一键手动放回。
- **本地密码迁移 24h / 7d 活跃度观测与订阅节点智能排序**：
  - `GET /api/v1/nodes/{id}/config` 的 `local_entries` 结合 `traffic.db` 历史账本自动附加 `bytes_24h`、`bytes_7d`、`last_seen_at` 与 `activity_state`（`active` / `idle` / `unknown`），在协议入口详情与「本地密码升级为用户级」弹窗直观标出「活跃」与「近 7 天无流量 · 可安全清理」，助力无痛下线旧密码。
  - `NotificationSettings` 新增 `subscription_node_order`（`default` / `region` / `latency`），支持按地区或最新巡检延迟自动排序客户端订阅节点；`PublicStore` 元数据 `_meta.json` 同步写入各节点延迟并在自助订阅门户 `/s/{token}/portal` 展示参考延迟（ms）。

## [0.22.0] - 2026-12-28

### Added
- **版本雷达与主控全自动升级（零 SSH · 自动备份校验 · 异常自动回滚）**：
  - 新增 `GET /api/v1/system/releases` 版本雷达（6 小时缓存，支持 `?refresh=1`），自动检测 GitHub Releases 最新稳定版并提取官方固定摘要 `ghcr.io/domoxiaojun/sbctl@sha256:...` 与配套节点 `sing-box@sha256:...` 镜像。
  - 新增 `POST /api/v1/system/upgrade/policy` 与 `POST /api/v1/system/upgrade`：支持面板一键升级及后台 `Worker` 无人值守定时自动升级；每次升级前强制创建一致性双库备份并可选执行隔离恢复验证，随后通过回环 HMAC-SHA256 双向签名通道调用独立 `sbctl updater` 守护进程（新增 `ops/controller/compose.updater.yaml` 与 `ops/controller/sbctl-updater.service`），主控容器保持只读无 `docker.sock` 挂载；升级后自动等待 `/readyz` 就绪（45 秒超时），若异常则自动还原 `.env` 并回滚至旧版本。
  - 节点镜像升级弹窗同步接入实时官方配套 `sing-box` 固定摘要，并新增「无人值守自动更新（Watchtower Opt-in）」配置引导。
- **已有节点协议本地密码一键升级为面板用户级托管**：
  - `GET /api/v1/nodes/{id}/config` 的 `ProtocolItem` 新增 `local_entries`（结构化识别 `users[]` 具名用户、未命名 `#1/#2` 密码以及旧式顶层单密码 `password`，全程不暴露明文密钥）与 `upgrade_capability`（`ready_to_promote` / `auto_join_and_promote` / `needs_multiuser_config` / `none`）。
  - 新增 `POST /api/v1/nodes/{id}/inbounds/{inboundId}/upgrade-users` 与协议管理页 `InboundUpgradeModal`：支持将已有节点的本地密码平滑升级为独立面板用户（`create_user`）或绑定到已有面板用户（`attach_user`），自动签发不冲突的独立用户密码、立刻解锁分用户实时流量统计、流量配额、有效期与自助订阅门户，并支持一键复制全部链接及导出 CSV；对尚未托管的可授权协议支持向导内一步先加入订阅托管，对传统非 2022 单密码 Shadowsocks 提供 Shadowsocks-2022 多用户迁移指引。
- **零 SSH 运维闭环：动态 Agent 白名单、备份在线下载/删除、全局审计日志与卡住任务重推**：
  - 新增 `GET/POST /api/v1/settings/agent-access`：支持在「系统与安全 → 账号安全」开启「自动放行已登记启用节点的管理 IP」及动态维护附加 IP/CIDR 白名单（依然严格禁止 `0.0.0.0/0` 与 `::/0`），热更新即时生效，无需 SSH 修改 `server.toml`。
  - 新增 `GET /api/v1/system/backup/{name}/download`（流式导出 `.tar.gz`）与 `DELETE /api/v1/system/backup/{name}`（自动保护当前已验证恢复点，返回 `409 BACKUP_PROTECTED` 防误删）。
  - 新增 `GET /api/v1/audit` 全局审计日志分页检索与 CSV 导出（集成至「操作记录与审计 → 全局审计日志」标签页），以及 `POST /api/v1/operations/{id}/retry` 失败/部分完成操作一键立即重推未完成节点。
- **可复用用户套餐模板（`UserPlan`）与自助门户原生扫码二维码**：
  - 新增 `GET/POST /api/v1/user-plans` 与 `DELETE /api/v1/user-plans/{id}`，在「添加用户」「批量添加用户」与「本地密码升级为用户级」弹窗中提供一键套用套餐芯片与模板管理弹窗。
  - 公开订阅门户新增零外部依赖纯 Go ISO/IEC 18004 二维码接口 `GET /s/{token}/qr.svg`（经标准矩阵逐比特校验），并在 `/s/{token}/portal` 各订阅卡片内置按当前筛选参数动态生成的「扫码二维码」展开面板。

## [0.21.0] - 2026-12-28

### Added
- **全 API 化自动定时备份与一键隔离恢复验证（免 SSH）**：
  - 主控后台 `Worker` 新增可配置定时自动备份（关闭 / 每 12 小时 / 每天 / 每周）与保留份数（3–30 份），自动按策略轮转清理旧快照；新增 `POST /api/v1/system/backup/policy` 实时生效，并在 `GET /api/v1/system/health` 中暴露 `backup_policy`。
  - 新增 `POST /api/v1/system/backup/verify`：在隔离临时目录自动还原最新完整备份并执行双库 `Doctor/Readiness` 校验，通过后写入加密签名验证回执并清理临时目录，无需 SSH 运行宿主机脚本即可点亮恢复点。
- **用户到期前 72 小时主动预警与告警上下文精准直达**：
  - `Worker.Reconcile` 新增 72 小时即将到期预警（`user-expiry:<uid>`），自动接入告警中心与 Webhook（同步放行 `user-expiry`、`subscription-leak`、`endpoint-probe`、`controller-backup` 通知事件类型），续期或清空到期时间后自动恢复。
  - `Alert` 视图新增 `user_id` 与细粒度 `category`；告警中心与总览卡片直接提供精准直达链接（证书告警 → `#node-certificates`、配置同步 → `#node-sync`、用户配额/到期/订阅泄露 → 对应用户详情或订阅页）。
- **「续期 / 扩容 / 重置流量」一步自动恢复启用**：
  - `EditUser`、`ResetUserQuota`、`BatchEditUsers` 新增 `auto_reenable` 选项，对非归档的已禁用用户在满足有效期与配额条件时原子提交重新启用与新订阅签发，免去保存后再手动切页启用。
- **节点关键变更后事件驱动定向巡检**：
  - 修改节点公网地址/域名、通过 `protocol_change` 新增/编辑/启用协议入口或恢复启用节点后，通过 `AgentHub` 防抖队列自动唤醒 `Worker` 定向执行 `autoProbeNodeEndpoints` + `probeNodeTLS`，几秒内刷新状态并消警。
- **高频交互便利性升级**：
  - 用户列表批量工具栏补齐「批量禁用」「批量启用」「批量重置流量」；用户快捷抽屉补齐「复制门户链接」与「禁用 / 重新启用」按钮。
  - 批量创建用户弹窗新增「节点组 + 直选节点/协议」能力，并在下发完成后直接在弹窗内汇总所有新建用户的自助门户与订阅链接，支持「一键复制全部」与「导出 CSV」；单用户/批量创建在系统仅有单个节点组时自动预选。
  - 节点目录 / 舰队健康矩阵切换持久化至 URL 参数（`nodes_view=matrix`）；`Cmd+K` 全局命令面板新增「添加新用户」「一键全节点延迟巡检」「立即创建主控备份」「一键验证主控恢复点」。

### Fixed
- **订阅发布缓存指纹完整性修复**：
  - `Worker.Reconcile` 的 `globalPubSig` 补齐 `subscription_custom_rules`，`mgmtByUser` 补齐 `quota_reset_day`，修复修改自定义分流规则或用户月度重置日后可能因缓存命中跳过刷新导致订阅或门户重置日未更新的问题。

## [0.20.0] - 2026-12-28

### Added
- **用户只读自助订阅门户（`GET /s/{token}/portal`）**：
  - 在独立公开订阅面新增零外链、自适应明暗主题的只读状态与下载页，直接基于 `PublicStore` 中的 `userinfo`、`portal` 元数据与内部 `_meta.json` 渲染，零主控库耦合且禁用/轮换后即时失效，严格拦截爬虫并受内联 CSP 保护。
  - 用户可自助查看剩余流量进度条、账号到期时间与月度重置日、按地区/协议/IPv4-IPv6 实时筛选子订阅、一键复制各客户端链接或拉起 Clash / Mihomo / sing-box / Shadowrocket / Surge。
  - `SubscriptionLink` 新增 `portal_url`，用户访问与交付页新增「复制门户链接 / 打开」快捷条。
- **自定义订阅分流规则模板（Clash & sing-box 同步编译）**：
  - `NotificationSettings` 新增 `subscription_custom_rules`，支持 `DOMAIN`、`DOMAIN-SUFFIX`、`DOMAIN-KEYWORD`、`IP-CIDR`、`IP-CIDR6`、`GEOIP` 指令与 `PROXY / DIRECT / REJECT` 目标，经严格语法与 CIDR 校验后同步编入 `clash.yaml` 与 `sing-box-profile.json` 优先匹配，保存后自动刷新全量活跃用户订阅。
  - 「系统与安全 → 通知与订阅」内置快捷插入模板（AI 服务走代理、流媒体走代理、内网直连、广告拦截）。
- **节点可视化出站与分流管理（`可视化分流` 标签页）**：
  - 在「节点详情 → 配置与协议 → 配置片段」新增与 JSON 源码双向同步的可视化分流编排器，自动列出节点全部出站与入站标签，支持可视化设置默认出站（`route.final`）、增删改排分流规则优先级、快捷场景预设（入口绑定出站、AI 流量分流、私有 IP 直连、广告拦截），无损保留高级字段并经 `sing-box check` 预检原子生效。
- **TLS ACME 自动续签助手与节点镜像安全升级引导**：
  - 节点运行态升级为 `NodeTlsPanel`，在证书临期、过期或域名不匹配时提供一键定位修复引导，并内置 `acme.sh` 续签重载命令与 `sing-box` 原生 `tls.acme` 自动续签配置片段；协议「从零生成」向导同步支持选择 `sing-box` 原生 ACME 模式。
  - 节点配置页新增「升级节点镜像」安全升级弹窗，自动生成带 `config.json` 备份与容器健康核验的一键升级命令。
- **流量库存储可观测、可配留存期与一键空间压缩**：
  - `GET /api/v1/system/health` 的 `storage` 新增 `traffic_connections_count`、`connection_retention_days` 与 `backup_total_bytes`；后台留存清理循环支持动态读取面板配置的留存天数无需重启容器。
  - 新增 `POST /api/v1/system/storage/retention`（7–365 天）与 `POST /api/v1/system/storage/compact` 幂等接口，并在「系统与安全 → 运行状态」集成留存期切换与一键清理压缩控件。

### Changed
- **前后端热点大文件模块化治理**：
  - 后端拆分 `control_agent.go`（→ `control_agent_hub.go` + `control_agent.go`）与 `subscriptions.go`（→ `subscriptions_store.go` + `subscriptions_portal.go` + `subscriptions.go`）。
  - 前端拆分 `routes/nodes.tsx`（抽离 `node-tls-panel.tsx`、`node-group-manager.tsx`、`node-ledger-recovery.tsx`）与 `routes/users.tsx`（抽离 `user-endpoints-panel.tsx`），单文件体积显著收敛。

## [0.19.2] - 2026-12-26

### Fixed
- **修复定时巡检与 TLS 证书检测遗漏未托管协议节点的问题**：
  - 抽取统一探测目标解析函数 `resolveNodeProbeTargets` / `mergeCatalogProbeTargets`，让 `probeEndpoints`、`probeNodeTLS` 以及后台 Worker 的 `runAutoEndpointProbe`（15 分钟自动延迟巡检）与 `runAutoTLSCheck`（定时证书过期巡检）全部基于 `endpoints_json` 与 `node_catalog` 的并集工作，避免仅本地配置协议（`endpoints_json` 为空）的在线节点被定时任务跳过或证书检测返回空列表。
- **全面排查并修复控制台告警与前端像素对齐/布局问题**：
  - 修复节点与用户快速预览抽屉仍传入 AntD 已废弃的 `width` 属性导致的控制台警告（统一迁移至 `size`）。
  - 修复连接明细表头出现重复排序箭头（`↑↓ 流量 ↑ ↓ ↑↓` → 简洁 `流量 | 上传 下载`）以及连接分析工具栏筛选下拉框（`32px`）和明细排序按钮（`40px`）高度不齐问题；修复流量账本搜索框高度（`44px` → `40px`）与搜索图标垂直偏心问题。
  - 统一节点配置页 `Segmented` 控件与「读取配置」按钮高度（`40px`）、协议入口表格中 `.protocol-tag` 标签与延迟/在线状态徽章同高（`24px`）。
  - 优化用户访问与交付页订阅卡片网格（等高卡片、`复制链接` 按钮底边对齐、满宽自适应卡消除孤儿空位、一键导入按钮 2×2 对称网格）。
  - 统一舰队健康矩阵顶部 KPI 卡片为 `.panel` 圆角与留白风格、筛选胶囊与 `Segmented` 同高（`32px`）及节点磁贴等高底边对齐；统一用户审计页、账号安全页、界面偏好页双栏卡片等高底边对齐并美化空状态展示。

## [0.19.1] - 2026-12-26

### Fixed
- **修复节点入口延迟巡检对未加入订阅的活跃协议返回空结果的问题**：`probeEndpoints` 在探测受管 `endpoints_json` 之外，自动合并探测 `node_catalog` 中已发现的所有启用代理协议（自动跳过 `direct` 转发口），并对未托管的 VLESS Reality 入口改用纯 TCP 探测以避免误报 TLS SNI 不匹配；当节点无可测 TCP 入口时前端给出明确提示而非静默成功。
- **全站界面像素对齐与留白体系精修**：
  - 将全站交互控件收敛到统一 `24 / 32 / 36 / 40px` 栅格（修复顶栏三件套 `32/36/40px` 高度不齐、侧栏 Logo 与顶栏 1px 底边错位、节点页操作栏 `40/44px` 阶梯、分页栏 `40/32/36px` 错位、搜索框放大镜垂直偏心及 `Button size="sm/lg"` 高度错位）。
  - 统一用户概况页双栏卡片等高底边对齐与等高操作按钮、通知与订阅双栏卡片标题分隔线对齐、流量统计页全宽标签栏底线、节点运行态三联健康卡片统一 `.panel` 圆角与内边距、表格勾选列居中对齐及增大表格行内呼吸留白。
  - 修正亮色模式下语义状态标签背景发暗问题，将延迟徽章重构为与在线状态徽章同高（24px）、高对比度半透明样式并适配跨洲主控探测阈值。

## [0.19.0] - 2026-12-26

### Added
- **完整客户端订阅配置与可配分流策略**：
  - 公开订阅新增 `/s/{token}/clash.yaml`（Clash / Mihomo 完整配置，含 DNS、`proxy-groups` 与分流 `rules`）与 `/s/{token}/sing-box-profile.json`（sing-box 1.12+ 完整客户端配置，含 `dns`、`inbounds`、selector/urltest `outbounds` 与 `route`），`SubscriptionLink` 同步返回 `clash_url` 与 `singbox_profile_url`，客户端一键唤起导入默认指向完整配置。
  - 「系统与安全 → 通知与订阅」新增全局「完整订阅分流策略」配置（`balanced` 均衡分流 / `global` 全局代理 / `minimal` 极简模式），保存后自动刷新所有活跃用户订阅。
  - 新增覆盖全部 7 种受管协议（`anytls`、`tuic`、`vless` Reality、`vmess` WS/TLS、`trojan`、`hysteria2`、`shadowsocks` 2022）与 3 套分流预设的客户端语法兼容性回归测试。
- **无状态子订阅筛选与在线脱敏预览**：
  - 公开订阅接口支持通过查询参数 `?region=...&protocol=...&stack=...&q=...` 无状态按地区、协议、IP 协议栈或关键词切分子订阅（基于内部非公开 `_meta.json` 索引，直接访问 `/_meta.json` 严格返回 404）。
  - 新增 `POST /api/v1/users/{id}/subscription-preview` 管理接口与用户详情「在线预览与筛选子订阅」弹窗，支持格式切换、实时语法校验、密码/UUID 脱敏开关以及一键复制带筛选参数的子订阅链接。
- **订阅访问审计与防泄露告警增强**：
  - `GET /api/v1/users/{id}/subscription-access` 自动识别拉取客户端（`client_name`）、离线 GeoIP 解析归属地（`ip_location`）并统计 24 小时独立归属地数（`unique_locations_24h`）与异常原因（`anomaly_reasons`）；后台 Worker 每 2 分钟巡检并对疑似多地/多 IP 分享的用户去重触发 `subscription-leak:{uid}` 告警。
  - 同步升级用户审计页「订阅拉取与防泄露审计」展示并修复模板字符串字面量转义问题。
- **定时入口延迟巡检、24h 趋势图与连续故障自愈告警**：
  - `control.db` 新增 `node_probe_history` 表及自动无损迁移 `migration:node-probe-history`（自动保留 48h / 200 条上限），后台 Worker 每 15 分钟并发安全执行自动 TCP 延迟巡检；连续 2 次全 TCP 入口不可达自动触发高危告警 `endpoint-probe:{id}`，恢复后自动标记已解决。
  - 新增 `GET /api/v1/nodes/{id}/probe/history` 接口，并在节点详情「运行状态」页集成 24 小时延迟与可用率趋势图（Recharts AreaChart）。
- **配置历史 Diff 一键回滚与多节点舰队健康矩阵**：
  - 节点配置「历史对比 (Diff)」在选中 `route` / `dns` / `log` / `ntp` 片段时支持一键回滚至所选历史快照，经由实时 `config` → `config_change` 预检并热重载生效（失败自动回滚）。
  - 节点页顶栏新增「节点目录 / 舰队健康矩阵」视图切换，支持按地区或节点组聚合展示在线率、全网均值延迟、sing-box/Agent 版本灰度一致性、配额预警与配置漂移，并提供一键问题筛选。

### Changed
- **全栈工程模块化与性能/CI 加固**：
  - 将 812 行的 `web/src/routes/secondary.tsx` 拆分为 `alerts-center.tsx`、`settings-system.tsx`、`settings-security.tsx` 与 `settings-notifications.tsx` 四个职责清晰的业务模块，并将侧栏折叠 Tooltip 与抽屉等残余组件彻底收敛至 Ant Design 6（零 `@base-ui/react` 依赖）。
  - 并行化 GitHub Actions `CI`（拆分 `scripts-and-security` / `go-check` / `web-build` / `web-e2e` 四个任务）与 `Release`（前端只构建一次并启用 Docker GHA 缓存），显著缩短构建与发布耗时，同时新增 `AGENTS.md` 代码库索引。

## [0.18.0] - 2026-12-26

### Added
- **批量协议纳管与从零生成新协议配置向导**：
  - 节点「协议入口」支持对未加入订阅的本地代理协议一键打开「批量加入订阅托管」弹窗，按序执行远端托管并可选立即分配给指定活跃用户，全程展示逐入口执行进度。
  - 「新增协议入口」弹窗新增「从零生成新协议配置」标签页，内置 VLESS + Reality（自动生成符合 X25519 规范的私钥、ShortID 与 UUID）、Shadowsocks 2022、AnyTLS、TUIC v5、Hysteria2、Trojan、VMess + WS/TLS 的标准 `sing-box` 入站 JSON 生成器，支持一键重新生成密钥与复制配置。
- **用户详情单节点分享扫码与单协议快捷移除**：
  - 用户详情「已授权节点与协议」卡片新增每节点「分享 / 扫码」气泡面板（直接展示该节点的单条分享 URI 复制与二维码），并在每个协议标签旁提供一键「移除」二次确认，仅撤销目标协议凭据。
- **节点配置历史版本对比（Diff）**：
  - `control.db` 新增 `node_config_history` 表及自动无损迁移，在每次同步新配置快照时按语义哈希去重归档最近 20 份已脱敏配置（服务端递归隐藏密码、UUID、私钥等敏感字段）。
  - 新增 `GET /api/v1/nodes/{id}/config/history` 接口与节点配置页「历史对比 (Diff)」可视化对比视图，支持任意两版本比对、按 `全部 / inbounds / route / dns / log / ntp` 片段过滤、变更上下文折叠与一键复制 Diff。
- **多节点批量配置片段下发**：
  - 节点列表页顶栏与批量操作条新增「批量配置下发」弹窗，支持从任意现有节点导入 `route` / `dns` / `log` / `ntp` JSON 模板，并向多台节点并发独立执行「读取基线 → 预检校验 → 生效重启」，单台失败自动回滚、互不影响。
- **节点入口可达性与延迟巡检**：
  - 新增 `POST /api/v1/nodes/{id}/probe` 接口与持久化 `Node.endpoint_probe` 字段，对已托管 TCP/TLS 入口执行受 SSRF 防护的直连耗时检测（UDP 协议自动标记 `UDP` 跳过）。
  - 在节点列表、节点运行状态卡片与协议入口表格展示分色延迟徽章（`<150ms` 绿 / `150–350ms` 橙 / `>350ms` 或不可达红），并提供单节点与多节点批量「测延迟 / 延迟巡检」操作。

### Changed
- **彻底移除 `@base-ui/react` 依赖并收敛至 Ant Design 6 与原生轻组件**：
  - 重写 `web/src/components/ui/` 下全部 7 个基础交互组件（`dialog`、`select`、`checkbox`、`tooltip`、`button`、`input`、`badge`），生产包实现零 `@base-ui/react` 代码，前端 `vendor-ui` chunk 体积由约 181 KB 骤降至 24 KB（降幅约 87%）。
  - 将节点配置、部署向导、网卡明细与流量记录范围中的原生 `<details>` 折叠面板统一升级为 Ant Design `Collapse`。
  - 拆分 71 KB 的 `node-management.tsx` 为 `node-billing-editor.tsx`、`node-setup.tsx`、`node-management.tsx` 与 `lib/node-draft.ts` 四个职责清晰的模块。
- 修复 `contracts/openapi.json` 中 `Node.protocols` 过窄的旧版二元枚举限制，允许返回全部受支持协议显示名称。

## [0.17.0] - 2026-12-26

### Added
- **用户与协议双向精细直授模型**：
  - `control.db` 新增 `user_inbound_grants(user_id, node_id, inbound_id)` 表及无损自动迁移，支持在保留「节点组」作为快捷套餐的同时，按单节点（`*`）或单个协议入口精细增删用户授权。
  - 新增 `POST /api/v1/nodes/{id}/inbounds/{inboundId}/users` 接口：直接在节点协议入口侧批量添加或移除授权用户；移除来自节点组或整节点通配授权的用户时，自动将其余有效节点与协议无感物化为显式直授，只撤销目标协议密码、绝不中断该用户其他节点与协议的连接。
  - `CreateUser`、`BatchCreateUsers`、`PreviewGrants`、`UpdateGrants` 均扩展支持直接传入 `endpoints` 精细节点/协议授权，且 `EnableUser`、`RotateCredentials`、月配额自动恢复与 `reconcileNodeUsers` 均完整继承并还原用户的直授与分组授权并集。
  - `Node` 视图新增 `managed_endpoints`、`User` 视图新增 `direct_grants` 与 `active_endpoints`，同步更新 OpenAPI 契约与全量契约校验测试。
- **用户详情首屏直管节点与协议**：
  - 用户详情默认「用户概况」首屏新增「已授权节点与协议」面板及「编辑节点与协议」主按钮（右侧预览抽屉同步接入），支持搜索节点与逐个协议勾选/取消，对随组授权节点取消单条协议时自动拆分物化；对组内暂无托管协议的节点明确给出原因与「前往节点开启协议托管」快捷入口。
  - 新建用户弹窗支持脱离节点组直接勾选具体节点或协议创建用户。
- **节点协议入口直接添加与移除用户**：
  - 节点「配置与协议 → 协议入口」表格行与展开详情新增「管理用户」按钮与 Ant Design 用户勾选弹窗（支持搜索、全选活跃用户、实时高亮 `+ 新增` / `- 移除` 变更），并在已授权用户列表提供一键移除确认与直达用户详情链接。
  - 检测到未加入订阅的本地代理协议时在顶部给出明确引导，开启托管弹窗自动回填节点域名或地址。

### Changed
- `Worker.Deliver` 在验收 `update_grants` / `rotate_credentials` 任务时由“是否仍有凭据”升级为精确比对目标节点上的活动凭据 ID 集合，并在订阅发布指纹中纳入 `user_inbound_grants`。

## [0.16.0] - 2026-12-25

### Added
- **节点主域名 + 独立 IPv4 / IPv6 与订阅双栈/拆条模式**：节点支持同时维护公网主域名（`public_host`）、IPv4 地址或 v4 域名（`public_ipv4`）、IPv6 地址或 v6 域名（`public_ipv6`），并支持按节点选择订阅地址导出模式（`dual_stack` 双栈主域名、`split_v4_v6` IPv4/IPv6 拆条复用同一凭据与流量统计、`ipv4_only` 仅 IPv4、`ipv6_only` 仅 IPv6）；切换为 IP 接入时自动保留 TLS SNI，中转路由覆盖继续优先生效。
- **用户列表一键订阅与弹窗内直出链接**：添加用户后直接在弹窗内展示节点下发进度与就绪后的订阅链接/二维码（不再强制跳转操作审计页）；用户列表行新增「订阅」快捷按钮，一键查看/复制/扫码。
- **流量统计顶栏收敛为「实时 / 统计」双视图 + 全站表格点击列头排序**：流量页顶层精简为「实时」（含实时速率与分钟回看）和「统计」（含用量账本、授权用户与历史连接）；全站核心表格（实时活跃目标、实时活跃连接、用量明细、授权用户流量、历史连接明细、节点列表、用户列表与协议入口）全面支持点击列头升降序排序。
- **节点协议自动发现 + 一键加入订阅并自动同步分组用户**：主控在节点首次接入、`SyncConfigSnapshots` 同步到新配置快照或检测到协议清单缺失时自动刷新 `node_catalog`，打开「配置与协议」即可直接管理所有协议（含节点 `config.json` 手工新增的协议）；节点「协议入口」支持对未纳管协议一键点击「加入订阅」，生效后主控自动为同分组活跃用户下发凭证并刷新订阅，无需再手动执行「同步分组授权」。
- **用户月度流量配额自动重置与超额自动恢复**：用户支持设置 `quota_reset_day`（`0` 关闭、`1–31` 按 UTC+8 每月重置，小月自动对齐月末）；后台 `Worker.Reconcile` 到期自动清零已用流量基准并解除配额告警，因超额自动禁用的未过期用户同步自动恢复启用（手动禁用或已到期用户保持禁用）。
- **用户快捷续期/配额按钮与行内快速编辑**：新建、编辑及批量编辑用户弹窗新增 `+7天 / +30天 / +90天 / +1年 / 永久`、`50 / 100 / 500 GiB / 1 TiB / 不限` 及每月重置日快捷按钮；用户列表行直接提供「编辑」快捷入口。
- **告警通知可视化配置、一键测试发送与订阅节点友好命名**：新增 `GET/POST /api/v1/settings/notifications` 与 `POST /api/v1/settings/notifications/test` 接口及「系统与安全 → 通知与订阅」配置页，支持 Telegram / Bark / Slack / JSON Webhook 主密钥加密存储、动态热加载与一键测试发送，并支持切换全局订阅节点命名方式（节点 ID 或「节点名 · 协议」友好名称）且自动刷新活跃用户订阅。
- **客户端一键唤起导入与单节点分享链接**：`POST /api/v1/users/{id}/subscription-link` 新增 `nodes` 单节点分享 URI 列表；订阅交付卡片与快捷弹窗新增 Mihomo/Clash、Shadowrocket、sing-box、Surge 一键唤起导入按钮，以及可折叠的单节点复制与扫码弹窗。
- **全局 `⌘K / Ctrl+K` 快捷命令面板**：集成 `cmdk` 与 Ant Design 弹窗，支持一键跳转任意页面、切换主题以及实时检索并直达节点与用户详情页。

### Changed
- **前端 UI/UX 全面收敛至 Ant Design 6 组件体系**：
  - 全局接入 AntD `<App>` 主题感知轻提示（`toast`），在复制链接/节点 URI/ID、保存用户与分组、重置配额与订阅、确认告警、保存与测试通知等高频操作提供即时反馈；
  - 将全站浏览器原生 `datetime-local` 全面升级为中文本地化的 AntD `DatePicker`（`showTime`），并将统计日期选择弹窗迁移至 AntD `Popover`；
  - 在用户列表与节点列表新增 AntD 侧滑快速预览抽屉（`Drawer`），无需离开列表即可查看实时速率、配额进度、订阅地址模式、活跃协议并执行快捷编辑与订阅交付；
  - 将 `DataState`（加载骨架/空状态/错误重试）、`StaleErrorBanner` 与多处原生 `<details>` 折叠区升级为 AntD `Skeleton` / `Empty` / `Result` / `Alert` / `Collapse` 组件。
- **全栈性能优化**：主控 HTTP 服务新增池化 Gzip 响应压缩（自动跳过 SSE 流、会话敏感接口与已压缩静态资源）、`/assets/` 静态资源开启 `Cache-Control: public, max-age=31536000, immutable` 强缓存、SQLite 只读连接池开启 `mmap_size=64MiB`；前端 TanStack Query 统一禁用窗口焦点抖动重拉并在分页/筛选列表启用 `keepPreviousData` 消除翻页骨架屏闪烁。
- **面板交互精简与全站文案白话化（阶段一）**：
  - 展平用户详情页内被折叠隐藏的常用操作（重置订阅链接、重置已用流量、轮换密码、禁用、归档、删除）；禁用且撤销完成的用户支持一步永久删除（自动完成归档前置流程）；常规操作弹窗的“原因”输入改为可选并内置默认值。
  - 优化节点「协议入口」与「编辑协议入口」体验：未读取协议配置前给出明确主按钮与引导提示，内联展示协议变更实时进度与成功/失败反馈，提供显式「加入用户订阅」勾选框并自动预填节点主域名。
  - 将内部术语与冗长免责声明改写为直观易懂的中文（如「账本换代待确认」→「节点流量记录已重置，需要确认」、「节点侧拨测」→「连通性检测」、「暂停排空」→「暂停节点」、「凭据代数」→「密码版本」等）。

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
