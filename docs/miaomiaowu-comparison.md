# 妙妙屋的哪些做法适合 sbctl

2026-11-30 对照妙妙屋的订阅链接、客户端配置、订阅管理、模板、代理集合与探针文档，以及 sbctl 当前工作树。两者的交集是把正确的节点交付给用户。sbctl 还负责把凭据落实到自管节点，节点验证和撤销结果直接决定能交付哪些入口。[妙妙屋文档首页](https://docs.miaomiaowu.net/) · [官方中文文档原文](https://raw.githubusercontent.com/mmwx-group/miaomiaowu-docs/main/src/i18n/locales/zh/docs.json) · [sbctl 发布逻辑](../internal/sbctl/user_grants.go)

| 优先级 | 妙妙屋的做法 | sbctl 的选择与理由 |
| --- | --- | --- |
| 已在本地实现 | 订阅卡片支持复制、扫码和唤起客户端 | sbctl 已按用户发布 Surge 和 Mihomo 两份配置。两种格式都可在浏览器内生成二维码，同机可打开 Surge 或 Clash Verge Rev。沿用原链接、获取审计和吊销流程。 |
| 已在本地实现 | 展示订阅版本和配置详情 | 用户订阅面板列出实际发布的入口、尚待验证或发布的入口，以及相邻版本增减和字段变化。重置链接单独提示。 |
| 第二顺位 | 按地域或协议组织代理组，使用模板生成配置 | 当前两种配置都把全部入口放入一个 `SBCTL` 手选组。可以先提供可选的按地区分组，用已有节点地区和显示名称生成，只列出本次发布包含的入口。用户仍能从总组选择所有已授权入口。 |
| 按需 | 动态代理集合及外部订阅 | 自带 DNS 和分流规则的 Mihomo 用户，可以受益于只提供授权节点的 `proxy-provider` 订阅。先确认有这类使用场景。导入第三方节点还需要独立标明凭据来源、谁能验证、谁负责撤销。 |
| 暂缓 | 为订阅用户显示已用、剩余流量和到期时间，支持绑定探针 | sbctl 的代理入口、节点本地命名用户和 VPS 网卡各有统计范围。同一节点可服务多位授权用户，整机流量无法归属到个人；个人配额需要另建可核对的授权用户账本。 |

## 发布明细的验收方式

给同一节点配置 AnyTLS 和 TUIC，只让一个入口完成验证。管理员应能在已发布清单中看到具体的入口，在待处理清单中看到另一个入口及原因。撤销后应能查到该入口在哪一版移除。明细取自实际发布成功的版本，向管理界面返回节点名、入口标识和协议，凭据只出现在显式获取的配置中。[当前订阅状态接口](../internal/sbctl/views.go) · [订阅渲染与发布存储](../internal/sbctl/subscriptions.go)

妙妙屋的功能总览提到回退，订阅管理详页将“版本回退”标为 TODO。对 sbctl，旧配置可能包含已撤销的凭据。将来若支持恢复旧分组或模板，应按当前有效授权重新生成订阅。[妙妙屋订阅管理详页源码](https://raw.githubusercontent.com/mmwx-group/miaomiaowu-docs/main/src/routes/docs/subscribe-files.tsx)

## 本轮交付

用户列表和详情共用订阅交付面板。管理员获取链接后，可在装有客户端的设备上打开导入页，也可展开二维码给另一台设备扫描。二维码内容与对应格式的 HTTPS 订阅链接一致。隐藏链接、关闭订阅管理或完成重置会收起凭证。[操作说明](management.md) · [Surge URL Scheme](https://manual.nssurge.com/tools/url-scheme.html) · [Clash Verge Rev URL Schemes](https://www.clashverge.dev/guide/url_schemes.html)
