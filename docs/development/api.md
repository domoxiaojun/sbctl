# 接口契约与演示服务

## 从契约到调用方

1. [OpenAPI JSON](../../contracts/openapi.json) 由 [embed.go](../../contracts/embed.go) 嵌入。按路径用 jq 查询。新增字段确认必填、可空、字节字符串和错误响应。
2. [api.go](../../internal/sbctl/api.go) 管理会话和管理路由注册，[api_nodes.go](../../internal/sbctl/api_nodes.go)、[api_users.go](../../internal/sbctl/api_users.go)、[api_traffic.go](../../internal/sbctl/api_traffic.go) 分域处理。[api_public.go](../../internal/sbctl/api_public.go) 与 [api_agent.go](../../internal/sbctl/api_agent.go) 分别服务公开读取和节点请求。用 [contract_helpers_test.go](../../internal/sbctl/contract_helpers_test.go) 对实际 HTTP 响应做 JSON Schema 验证。
3. 在 web 下运行 `pnpm api:generate`。[生成脚本](../../web/scripts/check-contract.mjs) 按完整类型成员拆分 paths、operations 和 components.schemas，入口仍为 ~api/generated/schema.d.ts。只修改契约或生成器。`pnpm api:check` 比较缺失、过期和多余的生成分片。
4. [api/types.ts](../../web/src/api/types.ts) 提供业务类型，[api/client.ts](../../web/src/api/client.ts) 是控制台请求边界。修改 Agent 命令还须同步 [模拟 Agent](../../scripts/synthetic-agent.mjs) 和配套内核实现。

## 演示状态与失败行为

[demo/transport.ts](../../web/src/demo/transport.ts) 按原顺序处理会话、CSRF、节点请求、请求键和路由分派。[demo/state.ts](../../web/src/demo/state.ts) 载入合成数据、推进操作并维护发布记录。节点管理有独立的任务与幂等状态，投影逻辑见 [demo/node-projections.ts](../../web/src/demo/node-projections.ts)。其余处理器按领域分布在 demo 下的路由文件中。

未匹配路由返回 404。重复键与不同请求内容冲突时拒绝覆盖。[批量创建](../../web/src/demo/batch-routes.ts) 与单人创建共用授权范围解析，分组、整节点和精确入口都可独立提交。演示存储不可用时保留内存会话。演示模块仅在开发模式加载，[生产包检查](../../web/scripts/check-production.mjs) 会拒绝合成数据标记。

## 验证

运行 `go test ./internal/sbctl -run 'Test(APIContractFlow|AgentHTTP|BidirectionalGrantsAPIContract)'` 与 `make web-check`。契约回归分布于 [基础契约](../../web/tests/contracts.test.ts) 与 [系统契约](../../web/tests/system-contracts.test.ts)。演示测试通过后仍须跑真实 HTTP 冒烟。

[结构树](../STRUCTURE.md) · [系统架构](../ARCHITECTURE.md) · [修改与验收](../WORKFLOW.md)
