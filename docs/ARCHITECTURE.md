# sbctl 系统架构说明

本文件描述 `sbctl` 当前（零 SSH 单容器架构）的整体拓扑、核心数据流与安全边界。

## 维护地图

从 [项目结构树](STRUCTURE.md) 按目录和职责定位文件，或按下表从操作追到存储。每次修改功能、模块或层级，同批更新本页、[AGENTS.md](../AGENTS.md) 和涉及的模块开发文档。操作步骤放在 [管理手册](management.md)，发布历史归 [CHANGELOG](../CHANGELOG.md)。

| 层 | 入口和职责 | 依赖边界 |
|---|---|---|
| 展示 | web/src/routes 负责 URL、选中项和页面编排，components/business 负责交互，lib 负责纯计算 | 仅经 api/client.ts 访问主控，演示在 demo/transport.ts 同步契约 |
| 接口 | cmd/sbctl → cli.go → api.go，contracts/openapi.json 描述 JSON | 管理、Agent、公开订阅分别鉴权和路由，接口层不做计量 |
| 业务 | Control 处理写意图与幂等，Views 读模型，Worker 异步投递和对账 | 按业务文件组织，跨模块通过领域函数交互，网络调用放在写事务外 |
| 存储 | database.go 与 schema，控制库保存意图、回执，流量库保存独立计量，publication 保存交付快照 | 迁移在 database_migrations.go 的 schemaMigrations 同步，公开服务仅挂载发布目录和访问记录目录 |
| 节点 | 独立 sing-box 仓库 common/sbctlagent 执行命令，sbctlstats 采样 | 主控不直接操作远端 Docker，配套镜像与回执证据决定可用能力 |

### 从操作定位到代码

| 管理任务 | 控制台入口 | 主控调用路径和数据 | 验证重点 |
|---|---|---|---|
| 接入节点 | [部署向导](../web/src/components/business/node-setup.tsx) | [EnrollNode](../internal/sbctl/node_enrollment.go) → [AgentRegister](../internal/sbctl/agent_registration.go) → agents、node_jobs | 登记 IP、一次性注册码、独立节点身份 |
| 发现入口与授权 | [协议目录](../web/src/components/business/node-protocols.tsx) → [管理用户](../web/src/components/business/inbound-users-modal.tsx) | [protocolRequest](../internal/sbctl/protocol_discovery.go) → Agent `discoverEndpoints` → `node_catalog` 与 `nodes.endpoints_json` → [UpdateInboundUsers](../internal/sbctl/inbound_users.go) | 仅登记同步快照与 Agent 共同确认的入口，发现时不发凭据 |
| 修改入口 | [协议目录](../web/src/components/business/node-protocols.tsx) | [SubmitNodeJob](../internal/sbctl/node_management.go) → [executeNodeAction](../internal/sbctl/node_actions.go) → node_catalog | 按版本预检，停用或删除前确认入口退役 |
| 配置变更 | [配置比较](../web/src/components/business/node-config-diff.tsx) | [配置同步](../internal/sbctl/config_sync.go) → node_config_snapshots、node_config_history | 分辨待重启、冲突、已应用，保留回滚证据 |
| 分享和撤销 | [用户授权](../web/src/components/business/user-grants.tsx) | [PreviewGrants / UpdateGrants](../internal/sbctl/user_grants.go) → [Worker](../internal/sbctl/worker.go) → operation_targets → [PublicStore](../internal/sbctl/subscriptions.go) | 已应用与已验证分开，索引改变与节点撤销分开 |
| 实时与历史 | [流量路由](../web/src/routes/usage.tsx) | [Ingest](../internal/sbctl/traffic.go) → snapshots， [IngestConnectionBatch](../internal/sbctl/connection_sync.go) → connections | 实时速率、历史累计与采样覆盖分开 |
| 额度和账单 | [用户配额](../web/src/components/business/user-quota-controls.tsx)、[节点结算](../web/src/components/business/node-billing-editor.tsx) | [用户基线](../internal/sbctl/user_quota.go)、[节点账期](../internal/sbctl/billing.go)、[网卡](../internal/sbctl/host_interface.go) | 各自账期与计费方向，缺采样不补零 |
| 健康与恢复 | [系统维护](../web/src/components/business/settings-system.tsx) | [SystemHealth / TriggerBackup](../internal/sbctl/control_health.go) → [备份](../internal/sbctl/backup.go) → [恢复验证](../internal/sbctl/backup_verification.go) | 备份存在、隔离恢复成功和异地留存分别核验 |

### 子功能索引

**授权与分享** · 单人创建、批量创建和编辑共用 `NodeEndpointPicker` → `grantScope` → `GrantSelection`。协议筛选或搜索期间的行选择以及地区和协议批量操作固化为 `(node_id, inbound_id)`，替换时清除组，追加时保留组。整节点通配和随组授权可覆盖新增入口。批量创建经 `BatchCreateUsers` 按选中范围向每个账号写入独立凭据，每节点合并一次下发。`user_inbound_grants` 限制服务端权限，订阅 URL 参数仅筛选下载内容。`subscriptions.user_id` 是主键，重置链接、轮换凭据、禁用账号分别处理，离线撤销以 Agent 回执为准。

**离线定位** · 主控启动时 `loadConnectionGeo` 只打开一次数据源。历史连接和订阅拉取共用读取器。节点和实时列表 → `IPHint` → 登录后 `POST /api/v1/traffic/ip-locations`（一次最多 100 条，按顺序返回）。非公网、未知、缺库分开呈现。全球 MMDB 确认境外后不被覆盖，大陆每种地址族选 IPDB 或 XDB。查询不发给第三方、不写流量库、不覆盖登记地区。详见 [定位部署](ip-geolocation-evaluation.md)。

**授权流量透视** · `recordManagedTraffic` 写入 `managed_usage_days`、`managed_usage_spans` 和覆盖区间。`ManagedUserTraffic` 在一次流量库读取内按 `user`、`node` 和日期（含近 7 天和近 30 天）筛选，`breakdown=1` 返回前 50 名的用户节点分布与每日合计。跨日样本只在完整覆盖时计入区间，单列未分日字节。累计使用快照与换代账本，无每日拆分。`UserNodeFlow` 通过 URL 选中账号或节点，图形最多六行，明细保留返回的全部连线。

**入口维护** · `ProtocolEditor` 按目录能力选择模板克隆或 `ScratchProtocolGenerator`。主控请求 `protocols` 时带 `include_features`，Agent 回传 `supports_presets` 才允许提交结构化预设。`ProtocolChange.Validate` → 加密任务 → `protocol_change` → Agent `protocolSource` → 同一预检、回执和回滚路径。创建时按已保存的公网主地址、IPv4、IPv6 顺序补齐连接地址，保留入口覆盖值，不回退到管理 IP。新建及恢复入口按组和整节点授权补齐缺失凭据，保留存量排除项。节点详情沿用已有节点轮询，配置事件或入口变化时刷新协议清单。旧 Agent 可复制预设到本地导入。UDP 跳过 TCP 巡检不代表实测可用。

**存量入口** · 后台同步和手动刷新共用 `protocolRequest`。从已同步的加密快照筛选可用入口，向 `protocols` 附加标签、公网地址及配置和模板摘要。Agent 核对当前运行实例、磁盘和模板，只持久化入口映射，不重载服务。旧 Agent 忽略扩展时未确认的入口仍不可授权。主控按回执 ID 保存映射，同时将已有分组和整节点用户写入 `inbound_grant_exclusions`。重新对账、恢复节点、按原授权重发凭据和拆分授权均排除这些入口。直接授权清除对应例外，确认完整授权预览后以新范围为准。配置冲突或待重启期间暂停授权。

**通信与交付** · `serve` 解析启动参数、环境变量和配置，`SystemHealth.access_policy` 只返回监听模式、白名单与受信反代条数、地址未匹配数及 Secure Cookie 开关，不推断公网反代是否正确。`probeEndpoints` 和 `probeNodeTLS` 将仅有 UDP 的巡检记为 `udp_skipped`。24 小时 TCP 可用率用全可达样本数除以含 TCP 的巡检次数。订阅响应使用私有禁止存储策略，自适应内容按 User-Agent 区分；离线撤销在操作页单独显示。

**控制台交互** · `DataTable` 仅处理当前行内非交互区域的点击。弹窗、抽屉和二维码浮层可通过 React Portal 挂到表格外，其事件不能触发行级导航。地图懒加载占位和真实画布各有独立标识。

## 1. 系统拓扑

```mermaid
flowchart LR
    Admin["管理员浏览器"] -->|"HTTPS (Cookie + CSRF)"| Proxy["外部 HTTPS 反代 (1Panel/OpenResty)"]
    Client["代理客户端 (Surge/Mihomo/sing-box)"] -->|"HTTPS /s/{token}/{format}"| Proxy
    Node["受管 VPS (定制 sing-box 容器 + sbctlagent)"] -->|"HTTPS 长连接 /api/v1/agent/*"| Proxy

    Node -.->|"可选独立直连 Agent 端口"| API
    Proxy -->|"127.0.0.1:18100"| API["api 容器 (sbctl serve)"]
    Proxy -->|"127.0.0.1:18101 (无 access_log)"| Sub["subscriptions 容器 (sbctl subscriptions)"]

    API --> ControlDB[("control.db (WAL)")]
    API --> TrafficDB[("traffic.db (WAL)")]
    API --> Vault["master.key (AES-GCM)"]
    API -->|"原子写入 index.json & 订阅文件"| PubDir["publication/subscriptions"]
    PubDir -->|":ro 只读挂载"| Sub
    Sub -->|"异步批量落盘 .jsonl"| AccessDir["subscription-access"]
    AccessDir -->|":ro 只读采集"| API
```

## 2. 组件职责

| 组件 | 入口/镜像 | 职责 |
| --- | --- | --- |
| **主控 API（`api`）** | `cmd/sbctl` (`sbctl serve`) | 托管内嵌 React 控制台、管理 API、后台异步 `Worker`、`AgentHub` 内存唤醒信道、SSE 实时流量流、告警 Webhook 与定时维护任务 |
| **公开订阅（`subscriptions`）** | `cmd/sbctl` (`sbctl subscriptions`) | 以独立低权限 UID (`10003`) 只读提供节点列表、Clash 与 sing-box 完整配置和条件筛选，不挂载 `control.db` 与 `master.key` |
| **受管节点（`sing-box`）** | `ghcr.io/domoxiaojun/sing-box` | 单容器内嵌 `sbctlagent.Supervisor` 与 `sbctlstats`：首次用一次性注册码换取持久 Token，经长轮询接收配置与维护命令、执行预检/热重载/回滚并上报实时与历史遥测 |

## 3. 核心数据流

### 3.1 授权变更与热重载
1. 管理员发起变更（需会话 Cookie + `Origin` + `X-CSRF-Token` + `Idempotency-Key` + `revision` 并发校验）。
2. `Control` 在同一 SQLite 事务中记录幂等键、目标意图与 `outbox` 任务，并唤醒 `AgentHub` 内存信道。
3. 节点 `Agent` 通过 `/api/v1/agent/poll` 长轮询领取指令，默认等待 20 秒，任务入队会唤醒等待者：
   - **纯用户凭据变更**：优先经 `UpdateSBCTLUsers` 在内存中无中断增量同步。
   - **端口/协议/配置片段变更**：先持久化当前周期流量与连接增量，再在进程内预检并热替换 `Box` 实例，失败自动回滚。
4. `Agent` 回传回执（`/api/v1/agent/receipt`）并完成运行探针校验后，`Worker` 才将该节点纳入原子发布的订阅索引（`PublicIndexBatch`）；未验证或撤销中的入口不会错误发布。

### 3.2 流量统计与实时监控
- **实时层**：节点内存维护滑动窗口上下行速率与活跃连接；无 SSE 观察者时每 5 秒上报，有管理页订阅 `/api/v1/traffic/live/stream` 时切换至 1.5 秒高频推送；同时保存 7 天内分钟级回看。
- **持久层（`traffic.db`）**：
  - 入口（`inbounds`）、出站（`outbounds`）、节点本地用户（`local`）与授权用户（`managed_users`）四维度独立建账，互不混淆或相加。
  - 小时明细保留约 62 天，日报长期保留；连接明细默认保留 90 天（有界裁剪 50 万行），支持按来源 IP、目标域名/IP、端口、协议、入口、出站与规则组合分析，可选只读挂载离线 IP 地理库。
  - 节点账本发生重装/换卷时触发 `LEDGER_CHANGED` 断档保护，由管理员确认账本换代后延续历史累计与配额统计。

## 4. 数据与安全边界

- **契约单一事实源**：`contracts/openapi.json` 嵌入主控二进制；后端单测按 JSON Schema 校验响应，前端经 `openapi-typescript` 生成类型并在 CI 中做零漂移检查（`pnpm api:check`）。
- **加密与脱敏**：代理凭据、订阅 Token、节点配置快照均经 `Vault`（AES-GCM，`master.key`）加密存库，订阅 Token 同时存匹配哈希与可轮换密文，Agent Token 和恢复码存哈希；公开订阅路径禁止反代记录访问日志。
- **Agent 双重准入**：`cli_control.go` 按命令行、环境、配置选择监听方式。共用端口时 `api_agent.go` 只接受受信代理提供的转发地址或直接对端。独立 Agent 端口拒绝代理头，管理端口对 Agent 路由返回 404。两种方式都强制校验（1）命中 `agent_allowed_cidrs` 白名单（Go 缺省为回环，示例显式空数组拒绝所有来源，非空环境配置优先，禁止 `/0`）；（2）精确匹配该节点的 `management_address`。公网控制地址强制 HTTPS。
- **防误操作与恢复**：主控支持在线一致性双库备份、`backup-docker.sh --verify` 离线只读隔离恢复演练、`sbctl rotate-key` 离线主密钥轮换及 `sbctl reset-password` / `sbctl reset-totp` 宿主机应急恢复。

## 5. 代码层级与开发文档

[完整目录树与逐文件索引](STRUCTURE.md) 由仓库文件生成。主控领域文件留在同一个 Go 包中，按职责划分读写、传输与存储。前端从路由进入业务组件，共用状态逻辑放 hooks，纯计算放 lib。

| 模块 | 关键调用或交接点 |
|---|---|
| [主控、鉴权与存储](development/control.md) | cli → API 注册 → 会话校验 → Control 或 Views → 数据库事务 |
| [Agent 与任务](development/agent.md) | Claim → Request → Deliver → AgentPollWaitPeer / AgentReceiptPeer。对账先核算用户，再持发布锁更新索引，释放锁后处理操作、告警及节点排空 |
| [节点、协议与配置](development/nodes.md) | 登记 → 节点任务 → 目录发现与配置采用。冲突或待重启时暂停关联授权 |
| [用户、授权与订阅](development/access.md) | 选择范围 → 校验与写入 → 节点验证 → 单入口渲染 → 版本文件 → 批量提交公开索引。失败保留可重试状态 |
| [流量、账期与定位](development/traffic.md) | 遥测分流到代理账本、授权用量、网卡与连接记录。各自处理缺口、归属和时间窗口 |
| [控制台](development/console.md) | 路由保存上下文，业务组件负责工作区与弹窗，客户端统一处理会话失效 |
| [接口契约与演示](development/api.md) | OpenAPI 同时驱动 Go 契约校验与 TS 声明生成，演示服务独立分派，生产构建检测泄漏 |
| [构建、部署与验证](development/delivery.md) | Git 文件清单 → 结构树与模块归属 → 行数、链接和文档变更校验 → 本地与 CI 门禁 |

每个代码文件最多 300 个物理行。新增或移动文件后运行 `make map`，提交前运行 `make map-check`。结构树过期、文件超限、开发文档链接失效或漏更会中止检查。具体范围与评审责任见 [开发流程](WORKFLOW.md)。
