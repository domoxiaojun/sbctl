# Agent 通道与任务调度

## 命令和回执

1. [api_agent.go](../../internal/sbctl/api_agent.go) 区分共享与独立监听。独立监听拒绝代理头，共享监听只采用受信代理解析的转发地址。两者都检查允许网段。[agent_registration.go](../../internal/sbctl/agent_registration.go) 用注册码登记身份，并在后续请求中核对节点管理地址。[control_agent.go](../../internal/sbctl/control_agent.go) 维护每个控制库的 AgentHub 状态，[agent_sessions.go](../../internal/sbctl/agent_sessions.go) 负责轮询会话、唤醒和回执等待者。
2. [worker_loop.go](../../internal/sbctl/worker_loop.go) 调度并行工作。[worker.go](../../internal/sbctl/worker.go) 的 Claim 领取 outbox，[worker_request.go](../../internal/sbctl/worker_request.go) 根据当前意图组装任务，[worker_delivery.go](../../internal/sbctl/worker_delivery.go) 处理投递结果。授权任务和 [node_job_worker.go](../../internal/sbctl/node_job_worker.go) 的维护任务有不同队列。
3. [agent_transport.go](../../internal/sbctl/agent_transport.go) 写 agent_commands 并等待结果。节点主动请求 [agent_poll.go](../../internal/sbctl/agent_poll.go) 的 AgentPollWaitPeer，完成后通过 AgentReceiptPeer 交回结果。内存通知只负责唤醒，持久命令和回执决定状态。
4. [agent_telemetry.go](../../internal/sbctl/agent_telemetry.go) 分发样本。[agent_live_sample.go](../../internal/sbctl/agent_live_sample.go) 接收速率，[agent_live_snapshot.go](../../internal/sbctl/agent_live_snapshot.go) 形成读模型，[api_traffic.go](../../internal/sbctl/api_traffic.go) 提供快照和 SSE。历史账本另见 [流量](traffic.md)。

## 对账顺序和失败处理

- Reconcile 读取用量，先处理月度配额、到期及待撤销事项。读取失败时保留缺失状态，不能将用量写成零。
- [worker_publication.go](../../internal/sbctl/worker_publication.go) 在发布锁内对比现有索引，区分仅更新订阅头和重渲染。释放锁后 [worker_operations.go](../../internal/sbctl/worker_operations.go) 汇总目标、告警及自动排空或恢复。重构时核对锁范围、数据库读写顺序与节点并发限制。
- 节点替换使旧身份失效。断连后区别尚未领取、已领取、已应用、已验证，迟到回执不能推进已被替代的意图。同一节点不得重叠下发授权。`protocols` 可携带 `discovery`，仅提供候选标签、公网地址和摘要。Agent 按请求顺序登记入口元数据，主控按同样的标签顺序校验，避免探针摘要不一致。

## 验证

运行 `go test -race ./internal/sbctl -run 'Test(WorkerRun|AgentFleet|AgentClaim|AgentHTTP|PreflightAgent)'`。新增命令还要更新 [模拟 Agent](../../scripts/synthetic-agent.mjs)，按 [交付流程](delivery.md) 验证双节点与真实进程。

[结构树](../STRUCTURE.md) · [系统架构](../ARCHITECTURE.md) · [修改与验收](../WORKFLOW.md)
