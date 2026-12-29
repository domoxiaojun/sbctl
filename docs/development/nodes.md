# 节点、协议与配置

## 按操作追踪

| 操作 | 控制台与主控 | 持久状态和失败条件 |
|---|---|---|
| 登记 | [components/business/node-setup.tsx](../../web/src/components/business/node-setup.tsx) → [components/business/bootstrap-presets.tsx](../../web/src/components/business/bootstrap-presets.tsx) → [api_nodes.go](../../internal/sbctl/api_nodes.go) → [node_enrollment.go](../../internal/sbctl/node_enrollment.go) | [node_draft.go](../../internal/sbctl/node_draft.go) 校验地址，独立 Agent 监听不能向管理地址签发部署配置。首启配置在 [bootstrap_config.go](../../internal/sbctl/bootstrap_config.go)，镜像与安装模板引用在 [node_bootstrap.go](../../internal/sbctl/node_bootstrap.go) |
| 维护 | [components/business/node-management.tsx](../../web/src/components/business/node-management.tsx) → [node_management.go](../../internal/sbctl/node_management.go) → [node_job_worker.go](../../internal/sbctl/node_job_worker.go) → [node_actions.go](../../internal/sbctl/node_actions.go) | 提交时检查版本、并发任务和幂等键。回执丢失先读已知任务，禁止自动重发重启 |
| 比较和采用配置 | [components/business/node-config-diff.tsx](../../web/src/components/business/node-config-diff.tsx) → [lib/node-config-diff.ts](../../web/src/lib/node-config-diff.ts) → [config_scheduler.go](../../internal/sbctl/config_scheduler.go) → [config_sync.go](../../internal/sbctl/config_sync.go) | [config_snapshot.go](../../internal/sbctl/config_snapshot.go) 投影端点。区分外部变更、待重启、冲突和已采用，保留 node_config_history 回滚依据 |
| 巡检与生命周期 | [components/business/node-runtime.tsx](../../web/src/components/business/node-runtime.tsx) → [node_probe_targets.go](../../internal/sbctl/node_probe_targets.go)、[node_ops.go](../../internal/sbctl/node_ops.go)、[node_tls_probe.go](../../internal/sbctl/node_tls_probe.go) → [node_lifecycle.go](../../internal/sbctl/node_lifecycle.go) | 从受管端点和目录解析目标，仅 UDP 的 TCP 巡检标为跳过。暂停排空、恢复授权和删除分别核验 |

## 协议入口的两条路径

- 手动刷新和后台同步经 [protocol_discovery.go](../../internal/sbctl/protocol_discovery.go) 请求目录。Agent 确认配置和模板后才提交已发现端点。入口标签沿用统计模块的 `validStatName` 规则，允许中文和点号，禁止控制字符和统计分隔符。发现存量入口时保留原授权范围，[原生联调](../../scripts/verify-inbound-discovery.mjs) 还核对磁盘配置不变、本地用户继续连接和批量直选不越界。授权变化还需核对 [grant_selection.go](../../internal/sbctl/grant_selection.go) 和 [node_reconcile.go](../../internal/sbctl/node_reconcile.go) 的重算路径。
- 创建及编辑由 [protocol_management.go](../../internal/sbctl/protocol_management.go) 校验。结构化预设需目录能力和新鲜摘要。[node_management.go](../../internal/sbctl/node_management.go) 把默认订阅地址固定在任务副本中，原请求用于幂等。[node_actions.go](../../internal/sbctl/node_actions.go) 保护任务机密。新建和恢复入口的授权关系须按回执和配置同步状态核验。节点详情复用已有轮询，配置事件或可授权入口变化时刷新协议清单。停用或删除前走 [inbound_retirement.go](../../internal/sbctl/inbound_retirement.go)。

## 验证

运行 `go test ./internal/sbctl -run 'Test(ConfigSync|DiscoveredProtocol|NewProtocol|ReenabledInbound|PresetCreation|NodeManagement|ProtocolMatrix)'`，浏览器覆盖 node-operator、node-maintenance、node-config 和 node-batch 系列。涉及 Agent 能力时同时核对配套 sing-box 仓库。

[结构树](../STRUCTURE.md) · [系统架构](../ARCHITECTURE.md) · [修改与验收](../WORKFLOW.md)
