# sbctl

源码仓库与 GHCR 镜像均已公开。默认镜像 `ghcr.io/domoxiaojun/sbctl:latest` 支持匿名拉取，提供 Linux amd64/arm64 两种架构。

集中管理 sing-box 节点、用户授权、实时/多维流量与订阅的控制台。主控使用 **Go**（单二进制 `cmd/sbctl`），前端使用 React；受管节点采用**零 SSH 单容器自研 sing-box 架构**（无需安装宿主机 `sbctl-node` 二进制、无需配置 SSH 密钥或双系统账号，由单容器内嵌监管器经 Tailscale 主动连接主控领取配置并上报实时遥测）。从 [运维速查](docs/operator-quick-reference.md) 开始；安装见 [主控说明](ops/controller/README.md)，节点见 [单容器示例](ops/controller/sing-box.compose.example.yaml)，发行和回退见 [发行手册](ops/controller/release.md)。

v0.11.x 宿主节点架构记录（历史归档）：配置守卫不再锁定整份 JSON 的字节哈希。管理员手工修改节点配置并重启后，主控自动发现并更新入口、受管凭据和订阅；尚未重启的修改标记为待重启，全量快照加密保存（该架构现已由上文零 SSH 单容器架构取代）。

## 本地运行

使用仓库 `.node-version` 指定的 Node.js 26.12.1 和 `web/package.json` 指定的 pnpm 12.18.0：

```sh
cd web
pnpm install --frozen-lockfile
pnpm dev
```

打开 `http://127.0.0.1:5186`。开发模式由 `web/.env.development` 显式启用演示数据，页面顶部持续显示演示标记；操作只改变当前标签页的模拟状态。注销后的演示登录接受任意非空内容，请勿输入真实密码。

若本机 pnpm 版本不同，可使用已验证的固定版本入口，例如 `npm exec --yes --package=pnpm@12.18.0 -- pnpm dev`。不需要本机数据库或 Docker。

## 小时趋势与导出

流量统计的趋势图可在“按小时 / 按日 / 按月”之间切换，选择保存在网址中。按小时一次最多查看 7 天，未选日期时显示昨天和今天；超过 7 天的区间自动回到按日。按月由每日明细折叠而成，未选日期时显示最近 12 个月，点击某个月定位到整月；月内有缺失日期时标为记录不完整。小时明细与日期明细使用同一套归属和完整性规则，从升级后开始记录，保留约 62 天；更早的时段显示为无明细，不按零流量绘制。点击某个小时定位到当天。

“导出 CSV”下载当前筛选结果（协议入口或节点本地用户），字节数为精确整数，文件为带 BOM 的 UTF-8，可直接用表格软件打开。

历史明细文件在 API 进程内按文件缓存，长日期区间和 15 秒自动刷新不再每次重读全部文件。

## 当前可用内容

- 总览、节点与用户列表／详情、流量统计、操作记录、告警与主题设置。
- sing-box 全入口累计、协议汇总与节点本地命名用户用量；显示统计起点和数据质量，匿名/共享密码流量只归属入口，代理累计与可选的 VPS 网卡采样分别展示。
- 节点 Tailscale 发现或手动添加、只读检查与确认接管、名称/地区/分组编辑、Compose 升级后的绑定核对、运行与采样诊断；[接入和维护说明](ops/controller/README.md)。
- 全局搜索、筛选、整数累计排序和分页，URL 保存列表状态。
- 添加用户和节点组选择、显式获取订阅链接、禁用确认、逐节点操作进度。
- 新增及禁用的响应丢失后找回原操作；仅暂存请求 key、操作类型和非秘密对象 ID。
- 浅色、深色、跟随系统主题，以及手机卡片列表和导航抽屉。
- 开发专用 `/components` 页面，包含表单、弹窗、表格、图表和加载／空／错误／过期状态。

本地演示域名为无效域名，演示进度来自模拟状态。服务器生产包使用真实管理 API，节点应用、协议验证与订阅发布分别确认。

## 控制台板块

- **总览**：运行摘要、全网实时上下行吞吐速率（B/s ~ GiB/s）、活跃连接数、待办和板块入口。
- **节点与协议**：零 SSH 单容器登记（生成一次粘贴的部署命令、固定镜像摘要或自定义仓库前缀 `allowed_agent_image_prefixes`，支持 **VLESS Reality**、**Shadowsocks 2022**、**TUIC**、**Hysteria2**、**Trojan**、**VMess**、**AnyTLS** 免 SSH 首启预设及 TLS 目录挂载 `mount_dir` 兼容自动续期）或在线容器接管；支持 Web 界面直接确认 **`LEDGER_CHANGED` 账本换代**、**TLS 证书到期在线检测**（不足 14 天预警、过期高危告警）、可选公网网卡 RX/TX 及账期覆盖，并单独计算代理入口月流量配额（自定义账单重置日 1–31、双向/单向计费模式与阈值预警进度条）、实时速率、协议入口增删改与配置片段热重载。
- **用户与授权**：支持单用户及**批量添加**（单次 1–50 位用户聚合下发）、用户资料编辑（含到期时间与流量配额）、节点组授权、启用/禁用、纯 Nodelist 五合一订阅交付（`surge.conf`、`mihomo.yaml`、`proxies.yaml`、`sing-box.json`、`v2ray.txt`，输出实时 `Subscription-Userinfo` 与 `Profile-Update-Interval: 24`）及链接重置、配额预警（80%）与超额自动禁用/手工重置配额（`quota-reset`）、归档/恢复与删除。支持 AnyTLS、TUIC v5、VLESS（TLS/Reality+Vision）、VMess、Trojan、Hysteria2 与 Shadowsocks（2022/AEAD 多用户）七协议核心矩阵。
- **流量与实时监控**：查看当前速率、采样覆盖、活跃域名和路由目标 IP，直接定位其历史连接。分钟回看可在近 7 天内选择 1、6、24 小时，显示均值、单节点峰值与空缺。历史连接可按节点、域名、目标 IP、端口、协议、传输层、入口、出站和规则组合筛选，按总字节、上下行或连接数排行；实时及历史排行可分别导出 CSV。协议入口、出站与节点本地命名用户仍各有累计账本及小时／日／月趋势。
- **运维与系统安全**：操作记录追踪用户与授权变更；告警中心追踪节点异常、TLS 证书临期、账本换代与月流量配额超限告警；**「系统与安全」中心**（`/settings`）集中展示 `/readyz` / `/api/v1/system/health` 健康体检、一键在线一致性备份、管理员密码修改、活动会话撤销与标准 RFC 6238 **TOTP 两步验证**（含备用恢复码与 `sbctl reset-totp` CLI 应急恢复），并保留主题偏好设置。

保留已有路由；跨板块跳转清理无关筛选。验收见 [板块整理报告](docs/qa/console-organization-20261116/report.md)。

新增管理能力使用说明见 [用户、节点与协议管理](docs/management.md)。

## 流量筛选与日期查询（0.7.0）

流量统计页统一查看全部协议入口、出站与节点本地命名用户用量；支持节点、协议、入口/用户名、端口、当前/已移除记录筛选和用量排序，筛选条件保存在网址中。连接历史与统计排行仅记录协议入口、出站与本地身份，不将授权用户明细暴露在连接排行榜中；用户配额统计（`managed_users` 与重置基线）独立服务于用户配额告警、超额自动停用与订阅 `Subscription-Userinfo`。

“全部累计”保留原账本总量；“今天”“昨天”“近 7 天”“本月”及自选起止日期查询区间用量。日期按 UTC+8，包含结束日期全天，一次最多 366 天。页面每 15 秒更新，也可手动刷新；采样和同步仍可能有数十秒延迟。

日期明细从第一对可比较的累计读数开始建立。同一账本的可信增量按完整采样区间归属。例如同一天断报 10 分钟后累计增加 100 MiB，日报和覆盖该区间的账期都计入 100 MiB。若这段时间跨过账期重置点，节点页显示跨界待归属量的上界，配额预警按已确认的本期用量判断。查询覆盖整段的日期范围可以计入一次完整增量，因此区间合计可能高于逐日可归属量之和。

换账本后可按日期查询旧账本的入口、出站和本地用户。升级前已丢弃的区间增量需要当时的原始读数才能补算。旧日报含有跨午夜流量时，主控利用仍能核对的小时明细缩小待归属范围。早期版本的验收记录见[流量查询报告](docs/qa/traffic-query-20261116/report.md)。

实时监控在节点首次采样时先显示活跃连接数，取得有效速率窗口后再显示吞吐。空闲时实测速率显示为 0 B/s。分钟回看按有效速率样本计算均值，连接数使用全部有效连接采样。兼容旧 Agent 时，主控优先采用其上报的速率窗口；只提供速率数值的旧 Agent 沿用原值，升级配套节点后可准确区分首次采样和零速率。

## 每日趋势与排行

流量统计按“筛选 → 用量汇总 → 每日趋势 → 分类排行 → 明细”展示，默认全部累计，图表展示最近 7 天。日期按钮内提供快捷范围和自定义日历，“高级筛选”展开记录状态和明细排序。从节点详情进入统计时自动定位对应节点；日期、节点、协议及精确本地用户筛选保留在网址中。

日趋势展示每日上传/下载用量，点击柱形或“查看每日数据”中的日期可定位当天。全部累计视图的图表单独标明最近 7 天；无明细日期留空，部分记录明确提示。排行随当前统计范围切换：协议入口看节点和协议，节点本地用户看节点和本地身份。点击排行项继续筛选，明细每页 10 条，汇总与排行覆盖全部筛选结果。

本轮参考 Neko Master 的交互组织，沿用现有 Go、React/Vite 和 Base UI/Recharts 实现；未增加依赖或移植其采集服务。日趋势复用已有账本，不会生成升级前不存在的日期数据。自研 sing-box socket 已提供连接生命周期、域名、目标、规则和出站数据，流量页按主控保留设置查询历史连接，默认保留 90 天。验证与上线记录见 [总览与统计改进报告](docs/qa/traffic-dashboard-20261116/report.md) 和 [业务流程审查与实施状态](docs/qa/business-flow-review-20261118/report.md)。

当前界面采用暖白／石墨黑日夜主题，以赤陶橙和紫灰作为强调色；导航、选择器、表单、提示与图表使用 shadcn Base UI 组件。组件网站、配色与新截图见[界面重做记录](docs/ui-refresh.md)。

## 验证与生产构建

```sh
cd web
pnpm api:check
pnpm test
pnpm lint
pnpm build
pnpm exec playwright install chromium
pnpm e2e
```

`build` 包含 TypeScript 检查及演示内容排除检查；输出在 `web/dist`。浏览器测试会自行使用 `15186` 和 `14186` 端口启动开发版与生产预览，拒绝复用已有服务。

生产预览使用 `pnpm preview`，默认监听 `http://127.0.0.1:4186`。生产包请求同源 `/api/v1`，没有管理 API 时显示连接错误，不使用演示数据。ovhus 的站点由用户自行部署，原 sbctl 专属站点配置已撤销；API 服务提供前端文件，API 服务同时处理后台操作和统计上报，独立的订阅服务负责读取发布文件，后端回环端口保留。反代地址见 `ops/controller/README.md`；注意公网 HTTPS 反代应仅转发控制台路径并显式拦截 `/api/v1/agent/`（Agent 控制通道仅限 Tailscale 等受控管理网络直连，主控已拒绝携带代理头的未受信任回环或非受控对端请求）。

后端使用 Go 1.27.5、标准库 HTTP 服务和纯 Go SQLite 驱动；生产程序无 Python 或 CGO 运行依赖。本版程序入口为 `cmd/sbctl`，共享逻辑位于 `internal/sbctl`。

`contracts/openapi.json` 是独立于语言的 API 契约；Go 测试用 JSON Schema 校验实际响应，前端通过 `pnpm api:generate` 生成类型、`pnpm api:check` 检查漂移。`go run ./cmd/sbctl export-openapi /tmp/openapi.json` 可导出随程序嵌入的契约。

`make check` 执行 `go vet` 和竞争检测测试；`make build-linux` 生成 amd64、arm64 的静态程序。测试只使用内嵌 SQLite 临时文件，不安装数据库服务。本机不运行 Docker，镜像在 Linux 服务器构建。

2026-11-15 的 Go 切换按用户要求全新初始化数据，旧 Python 数据库不迁移，schema v2 拒绝误读旧库。此后的 0.6.1 升级保留现有数据库、密码、密钥和账本；初始密码文件仍为 `/opt/sbctl/config/admin.initial`。完整部署方式见 [主控说明](ops/controller/README.md)。

## 开发资料

- [产品开发方案与里程碑](docs/product-development-plan.md)
- [F0 验证与截图](docs/f0-validation.md)
- [开发方案审查记录](docs/development-plan-review.md)
- [执行计划](plan.md)

主控正式版 **v0.13.5** 提供 Linux amd64／arm64 程序包与同名 GHCR 镜像，配套 `v1.14.4-sbctl.3` 内嵌 sbctl Agent 的 sing-box 双架构镜像（`ghcr.io/domoxiaojun/sing-box@sha256:08665846f88a6a63dc085ade8e13a420eb1da287b804a9e7292b88f2118082d8`）。可通过 [bootstrap-controller.sh](ops/controller/bootstrap-controller.sh)、[backup-docker.sh](ops/controller/backup-docker.sh)、[nginx-site.example.conf](ops/controller/nginx-site.example.conf)、[Caddyfile.example](ops/controller/Caddyfile.example) 与本地离线闭环冒烟脚本 [production-smoke.sh](scripts/production-smoke.sh) 完成零踩坑初始化与上线验证。旧版 `v1.14.4-sbctl.1` 仅含旧统计接口，现有节点在完成配套迁移前继续使用稳定主控 v0.11.1。[发布及升级流程](ops/controller/release.md)

节点可通过一次性注册码启用主动 Agent。Agent 经 Tailscale 长轮询接收固定操作并回传结果。管理通道失联时，节点任务等待 Agent 重连。配置接管、统计采集和代理拨测分别记录，接管或生成订阅不会自动创建系统拨测账号。

## 重新启用用户（0.6.1 已部署并通过单节点验收）

在已禁用用户的详情页点击“重新启用”，检查当前授权组与节点数量，填写原因后确认。保留原用户身份、创建时间和备注，为当前授权节点生成新的 AnyTLS 密码和 TUIC UUID/密码；旧凭据的撤销记录继续保留。配置通过节点验证后发布新订阅，需要把新链接重新交付给用户。节点重启会造成短暂重连。

旧订阅链接在重新启用提交前再次吊销；无法吊销时拒绝本次启用，不生成可见的新授权。旧节点撤销尚未确认时，新任务仍携带全部旧凭据撤销记录；失联节点恢复后应用最新意图。页面区分“配置中”、逐节点验证和订阅发布，刷新或响应丢失时可找回原操作。

API 为 `POST /api/v1/users/{user_id}/enable`，请求体包含 `revision` 和 `reason`，要求有效会话、CSRF 与 `Idempotency-Key`。维护 CLI 使用同一领域逻辑：

```sh
sbctl enable-user USER_ID REVISION '恢复使用' REQUEST_KEY
```

`REVISION` 取当前用户版本，`REQUEST_KEY` 使用 16–128 位字母、数字、下划线或连字符；重试保留原 key、版本与原因。成功返回操作 ID，不代表节点已生效。此流程的本地验证与后续事项记录在 [执行计划](plan.md)。

## 调整已有用户授权（0.6.1 已部署，跨节点增减待验收）

在已启用用户详情点击“调整授权”，选择节点组后点击“预览授权影响”。确认页列出新增、保留与撤销的节点，填写原因后提交。多个组取节点并集，重叠组不会重复授权；仅移除一个授权来源时，仍由其它所选组授权的节点保留原凭据。至少保留一个有可管理节点的组；停止全部访问使用“禁用用户”。

新增节点生成独立凭据，撤销节点先进入高优先级队列，再次授权已移除的节点使用新代凭据。保留节点的相同配置请求会复用节点回执，不因组来源变化重新生成凭据或重启。用户身份与操作历史保留；失联节点持续重试，未完成的旧撤销会包含在新操作中。节点变更可能短暂中断连接。

订阅链接保持不变，内容仅包含仍授权且已经验证的节点；无就绪节点时暂时返回 404。订阅更新失败会告警和重试，不能阻塞节点撤销；失败期间旧订阅内容可能仍可读取。只有节点目标全部验证且订阅发布成功，操作才显示完成。预览后用户版本、节点组成员、目标绑定或待撤销范围变化时，提交会拒绝覆盖并要求重新预览。

API：`POST /api/v1/users/{user_id}/grants/preview` 接收 `revision`、`group_ids`，只读返回影响和 `preview_hash`；`POST /api/v1/users/{user_id}/grants` 另需 `reason`、`preview_hash` 和 `Idempotency-Key`。两者都要求有效会话及 CSRF。CLI 共用领域逻辑：

```sh
sbctl preview-grants USER_ID REVISION grp_hk,grp_sg
sbctl update-grants USER_ID REVISION grp_hk,grp_sg '调整使用区域' PREVIEW_HASH REQUEST_KEY
```

提交时使用预览输出的摘要，重试保留全部参数及原请求 key。直接节点授权、修改组成员后的自动传播不在此增量中；当前用户可重新预览并提交同一组选择以同步已经变化的组范围。验证记录见 [授权调整报告](docs/qa/user-grants-20261116/report.md)。
