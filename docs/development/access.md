# 用户、授权与订阅

## 写入与授权

- [routes/users.tsx](../../web/src/routes/users.tsx) 编排用户工作区。[components/business/user-records.tsx](../../web/src/components/business/user-records.tsx) 管理列表选择，[components/business/user-endpoints.tsx](../../web/src/components/business/user-endpoints.tsx) 展示有效入口与单节点分享。单人创建、[批量添加](../../web/src/components/business/user-batch.tsx) 和授权编辑共用 [入口选择器](../../web/src/components/business/node-endpoint-picker.tsx) 与 [lib/grant-scope.ts](../../web/src/lib/grant-scope.ts)。节点组可选。节点和用户清单由 `fetchGrantInventory` 每批最多并发四页。
- [api_users.go](../../internal/sbctl/api_users.go) 进入 [user_lifecycle.go](../../internal/sbctl/user_lifecycle.go)、[user_enable.go](../../internal/sbctl/user_enable.go)、[user_management.go](../../internal/sbctl/user_management.go)。批量创建支持与单人创建相同的授权选择，分别生成账号凭据，按节点合并下发。批量创建、批量修改、轮换分别追踪 [user_batch_create.go](../../internal/sbctl/user_batch_create.go)、[user_batch_edit.go](../../internal/sbctl/user_batch_edit.go)、[user_rotation.go](../../internal/sbctl/user_rotation.go)。账号状态、凭据和订阅代次分开保存。
- [grant_selection.go](../../internal/sbctl/grant_selection.go) 解析组、节点通配和精确入口。[user_grants.go](../../internal/sbctl/user_grants.go) 预览或更新用户侧授权，[inbound_users.go](../../internal/sbctl/inbound_users.go) 从入口侧更改用户。自动发现原有入口会写入 `inbound_grant_exclusions`，对账和按原范围重发凭据时保留例外。直接授权清除对应例外。完整授权预览不写库，提交重新校验版本与范围后按确认的选择替换。[control_operations.go](../../internal/sbctl/control_operations.go) 创建凭据及操作目标，后台投递见 [Agent](agent.md)。
- [user_usage_totals.go](../../internal/sbctl/user_usage_totals.go) 读取独立授权用量，[user_quota.go](../../internal/sbctl/user_quota.go) 按基线计算，[user_quota_cycle.go](../../internal/sbctl/user_quota_cycle.go) 处理跨月。用量缺失时不清空旧基线。

## 发布与读取

1. [subscription_refresh.go](../../internal/sbctl/subscription_refresh.go) 和 [worker_publication.go](../../internal/sbctl/worker_publication.go) 调用 [subscription_publish.go](../../internal/sbctl/subscription_publish.go)。[subscription_endpoints.go](../../internal/sbctl/subscription_endpoints.go) 展开地址，[subscription_protocols.go](../../internal/sbctl/subscription_protocols.go) 渲染单入口，[subscription_render.go](../../internal/sbctl/subscription_render.go) 汇总多种格式。
2. [subscriptions.go](../../internal/sbctl/subscriptions.go) 准备不可变版本文件，通过 PublicIndexBatch 提交索引。失败保留重试状态，不能把预写成功当作已发布。
3. [api_public.go](../../internal/sbctl/api_public.go) 只读调用 [subscription_read.go](../../internal/sbctl/subscription_read.go)。[subscription_filter.go](../../internal/sbctl/subscription_filter.go) 和 [subscription_content.go](../../internal/sbctl/subscription_content.go) 仅缩减交付范围。访问记录经 [subscription_access_queue.go](../../internal/sbctl/subscription_access_queue.go) 异步写入独立目录。公开服务不持有主密钥或控制库。
4. 已交付内容、链接失效和远端凭据撤销分别验证。离线节点的撤销要等回执。预览脱敏由 [subscription_preview.go](../../internal/sbctl/subscription_preview.go) 负责。

## 验证

运行 `go test ./internal/sbctl -run 'Test(BidirectionalGrants|IndexFailure|ControlPublish|DirectEndpoint|AuthorizedUserQuota|PublicSubscription)'`。前端覆盖 grant-scope、bidirectional-grants、user-workspace 和 subscription-publications。

[结构树](../STRUCTURE.md) · [系统架构](../ARCHITECTURE.md) · [修改与验收](../WORKFLOW.md)
