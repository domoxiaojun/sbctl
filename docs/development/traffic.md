# 流量、账期与定位

## 先确定指标口径

| 数据来源 | 写入和读取 | 展示边界 |
|---|---|---|
| 代理账本 | [traffic.go](../../internal/sbctl/traffic.go) 校验 Snapshot，[traffic_ledger.go](../../internal/sbctl/traffic_ledger.go) 记录换代，[history_export.go](../../internal/sbctl/history_export.go)、[traffic_history.go](../../internal/sbctl/traffic_history.go) 维护日报及趋势 | 按节点、入口或出站观察代理字节。换代未确认时保留异常和缺口 |
| 授权用户 | [managed_usage_ledger.go](../../internal/sbctl/managed_usage_ledger.go) 写日、跨日区间和覆盖，[managed_traffic.go](../../internal/sbctl/managed_traffic.go) → [usage_projection.go](../../internal/sbctl/usage_projection.go) 聚合 | 按用户、节点、时间筛选。跨日样本完整覆盖才计入，累计口径不拆成每日。配额基线另见 [授权](access.md) |
| 网卡计费 | [host_interface.go](../../internal/sbctl/host_interface.go) → [billing_interface.go](../../internal/sbctl/billing_interface.go)、[billing_inbound.go](../../internal/sbctl/billing_inbound.go) → [billing_view.go](../../internal/sbctl/billing_view.go) | [billing.go](../../internal/sbctl/billing.go) 决定时区、重置日和账期。根据配置选计费来源、方向。网卡含协议开销，不与代理或用户量相加 |
| 连接和实时 | [connection_sync.go](../../internal/sbctl/connection_sync.go) 接收批次，[connection_query.go](../../internal/sbctl/connection_query.go) → [connection_cache.go](../../internal/sbctl/connection_cache.go) → [connection_scan.go](../../internal/sbctl/connection_scan.go) → [connection_report.go](../../internal/sbctl/connection_report.go) | 连接按节点和入口归属。[live_buffer.go](../../internal/sbctl/live_buffer.go) 和 [live_minutes.go](../../internal/sbctl/live_minutes.go) 保留分钟覆盖。缺样不等于测得零 |

## 控制台与离线归属

[routes/usage.tsx](../../web/src/routes/usage.tsx) 用 URL 保存视图、日期、节点和筛选。[components/business/traffic-connections.tsx](../../web/src/components/business/traffic-connections.tsx) 编排查询，筛选、趋势与明细拆为 connection-filters、connection-trend、connection-detail-table。修改筛选同步检查分页重置、排序、导出和历史回退。

[ip_sources.go](../../internal/sbctl/ip_sources.go) 在启动时打开本地库，[ip_geolocation.go](../../internal/sbctl/ip_geolocation.go) 规范化地址并选取结果。[ip_lookup.go](../../internal/sbctl/ip_lookup.go) 的管理批量查询按原顺序返回。实时与历史列表用 [components/business/ip-location.tsx](../../web/src/components/business/ip-location.tsx) 标出归属、私网或不可用，不向第三方发送查询地址。

## 验证

运行 `go test ./internal/sbctl -run 'Test(ManagedTraffic|ConnectionReport|IPLocation|MainlandXDB|NodeBilling|LiveCoverage)'`。前端覆盖 traffic-flow、traffic-history、traffic-live、traffic-attribution 和 connection-ip-location。检查跨日、夏令时、迟到重放与大整数排序。

[结构树](../STRUCTURE.md) · [系统架构](../ARCHITECTURE.md) · [修改与验收](../WORKFLOW.md)
