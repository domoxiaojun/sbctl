# sbctl 系统架构说明

本文件描述 `sbctl` 当前（零 SSH 单容器架构）的整体拓扑、核心数据流与安全边界。

## 1. 系统拓扑

```mermaid
flowchart LR
    Admin["管理员浏览器"] -->|"HTTPS (Cookie + CSRF)"| Proxy["外部 HTTPS 反代 (1Panel/OpenResty)"]
    Client["代理客户端 (Surge/Mihomo/sing-box)"] -->|"HTTPS /s/{token}/{format}"| Proxy
    Node["受管 VPS (定制 sing-box 容器 + sbctlagent)"] -->|"HTTPS 长连接 /api/v1/agent/*"| Proxy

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
| **主控 API（`api`）** | `cmd/sbctl` (`sbctl serve`) | 托管内嵌 React 控制台（三语 i18n）、管理 API、后台异步 `Worker`、`AgentHub` 内存唤醒信道、SSE 实时流量流、分流模板编译、告警 Webhook / Telegram 双向机器人与定时维护任务 |
| **公开订阅（`subscriptions`）** | `cmd/sbctl` (`sbctl subscriptions`) | 以独立低权限 UID (`10003`) 只读提供五合一纯节点列表订阅与只读自助门户，不挂载 `control.db` 与 `master.key` |
| **受管节点（`sing-box`）** | `ghcr.io/domoxiaojun/sing-box` | 单容器内嵌 `sbctlagent.Supervisor` 与 `sbctlstats`：首次用一次性注册码换取持久 Token（支持零填项自动识别锁定 IP），经长轮询接收 6 配置段/入站/出站变更与日志/资源诊断指令、执行预检/热重载/回滚并上报带用户归属的实时与历史遥测 |

## 3. 核心数据流

### 3.1 授权变更与零停机热重载
1. 管理员发起变更（需会话 Cookie + `Origin` + `X-CSRF-Token` + `Idempotency-Key` + `revision` 并发校验）。
2. `Control` 在同一 SQLite 事务中记录幂等键、目标意图与 `outbox` 任务，并唤醒 `AgentHub` 内存信道。
3. 节点 `Agent` 通过 `/api/v1/agent/poll` 瞬时领取指令：
   - **纯用户凭据变更**：优先经 `UpdateSBCTLUsers` 在内存中无中断增量同步。
   - **端口/协议/配置片段变更**：先持久化当前周期流量与连接增量，再在进程内预检并热替换 `Box` 实例，失败自动回滚。
4. `Agent` 回传回执（`/api/v1/agent/receipt`）并完成运行探针校验后，`Worker` 才将该节点纳入原子发布的订阅索引（`PublicIndexBatch`）；未验证或撤销中的入口不会错误发布。

### 3.2 流量统计与实时监控
- **实时层**：节点内存维护滑动窗口上下行速率与活跃连接；无 SSE 观察者时每 5 秒上报，有管理页订阅 `/api/v1/traffic/live/stream` 时切换至 1.5 秒高频推送；同时保存 7 天内分钟级回看。
- **持久层（`traffic.db`）**：
  - 入口（`inbounds`）、出站（`outbounds`）、节点本地用户（`local`）与授权用户（`managed_users`，含按日 `managed_usage_days` 与按小时 `managed_usage_hours`）四维度独立建账，互不混淆或相加。
  - 小时明细保留约 62 天（用户小时粒度保留 14 天），日报长期保留；连接明细（含 `user_id` 用户归属索引）默认保留 90 天（有界裁剪 50 万行），支持 17 维组合筛选、单用户全量审计与 CSV 导出，并内置 4 槽离线 IP 归属地与 ASN 引擎。
  - 节点账本发生重装/换卷时触发 `LEDGER_CHANGED` 断档保护，由管理员确认账本换代后延续历史累计与配额统计。

## 4. 数据与安全边界

- **契约单一事实源**：`contracts/openapi.json` 嵌入主控二进制；后端单测按 JSON Schema 校验响应，前端经 `openapi-typescript` 生成类型并在 CI 中做零漂移检查（`pnpm api:check`）。
- **加密与脱敏**：代理凭据、订阅 Token、节点配置快照均经 `Vault`（AES-GCM，`master.key`）加密存库，Token 与恢复码仅存哈希；公开订阅路径禁止反代记录访问日志。
- **Agent 双重准入**：`/api/v1/agent/*` 解析受信任反代后的真实对端 IP，强制校验（1）命中 `agent_allowed_cidrs` 白名单（默认空数组拒绝全部非回环来源，禁止 `/0`）；（2）精确匹配该节点的 `management_address`。公网控制地址强制 HTTPS。
- **防误操作与恢复**：主控支持在线一致性双库备份、`backup-docker.sh --verify` 离线只读隔离恢复演练、`sbctl rotate-key` 离线主密钥轮换及 `sbctl reset-password` / `sbctl reset-totp` 宿主机应急恢复。

## 5. 代码目录结构

```text
cmd/sbctl/                 # 唯一 Go 二进制入口
internal/sbctl/            # 主控核心领域逻辑、API、Worker、AgentHub、存储与测试
  ├── bootstrap/install.sh # 单容器节点一键部署脚本模板
  ├── schema/              # control.sql / traffic.sql（node.sql / ledger.sql 仅用于单测模拟）
  └── sim_*_test.go        # 内存节点模拟测试夹具（不编译进生产二进制）
contracts/                 # OpenAPI 3 契约及 Go embed 包装
web/                       # React 19 + Vite + TanStack + Tailwind 4 前端控制台
  ├── src/api/             # 唯一 API 客户端与生成类型
  ├── src/demo/            # 仅开发态加载的内存演示后端（构建门禁确保不进入 dist）
  ├── tests/               # Vitest 单元测试与契约回归
  └── e2e/                 # Playwright 浏览器端到端测试
ops/controller/            # 主控 Compose、Dockerfile、冷启动/备份脚本与稳定版审批模板
scripts/                   # 离线门禁、冒烟测试、版本同步与发布校验脚本
docs/                      # 架构、路线图、研发流程、管理手册与运维速查
```
