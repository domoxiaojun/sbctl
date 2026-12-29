# sbctl

自托管的 sing-box 多节点控制端：集中管理多台 VPS 上的 sing-box 节点（零 SSH 接入、协议入口维护与热重载）、用户授权与五合一纯节点列表订阅、以及实时与多维流量统计。

源码仓库与 GHCR 镜像均已公开，镜像支持匿名拉取（Linux `amd64` / `arm64`）：`ghcr.io/domoxiaojun/sbctl:latest`（生产环境建议固定 `sha256` digest）。

## 文档导航

| 文档 | 用途 |
| --- | --- |
| [架构说明](docs/ARCHITECTURE.md) | 系统拓扑、单二进制主控 + 单容器 Agent、数据与安全边界 |
| [项目结构树](docs/STRUCTURE.md) | 完整目录、文件归属和八个模块的开发文档 |
| [运维速查](docs/operator-quick-reference.md) | 候选/稳定版放量门槛、客户端矩阵与 `acceptance` 报告读法 |
| [主控部署与运维](ops/controller/README.md) | Docker Compose 冷启动、1Panel 反代、节点接入与监控 |
| [备份与隔离恢复](ops/controller/backup.md) | 在线一致性备份、`--verify` 隔离演练与主密钥轮换 |
| [发布、升级与回退](ops/controller/release.md) | CI/GHCR 发行、稳定版审批提升与应急回退步骤 |
| [用户、节点与协议管理](docs/management.md) | 控制台日常业务操作手册与本机业务验收 |
| [研发与迭代流程](docs/WORKFLOW.md) | 需求管理、契约开发、版本发布与节点协同迭代 SOP |
| [路线图](docs/ROADMAP.md) / [变更日志](CHANGELOG.md) | 当前待办排期与版本演进记录 |

## 核心架构

- **主控端（Go + React）**：单二进制 `cmd/sbctl` 内嵌 OpenAPI 契约并由容器打包前端静态资源，使用纯 Go SQLite（WAL 模式，无 CGO/外部数据库依赖）。默认以两个隔离 Docker Compose 服务运行：`api`（`sbctl serve`，合并控制台 API、后台 Worker、AgentHub 与 SSE 实时流）与 `subscriptions`（`sbctl subscriptions`，只读订阅分发，不接触主密钥与控制库）。外部 HTTPS 由 1Panel/OpenResty 等反向代理提供。
- **节点端（零 SSH 单容器）**：受管 VPS 仅需运行单个带内嵌监管器的定制 `sing-box` 容器（`ghcr.io/domoxiaojun/sing-box`，见[单容器示例](ops/controller/sing-box.compose.example.yaml)）。Agent 经公网 HTTPS（`agent_allowed_cidrs` 白名单 + 节点登记 IP 双重校验，亦兼容可选私网/Tailscale）主动长连接主控，实现长轮询与事件唤醒、内存增量热同步用户凭据与实时遥测上报。

## 核心能力

开发入口见 [架构活地图](docs/ARCHITECTURE.md) 与 [模块维护索引](AGENTS.md)。每次功能、模块或层级变更同步架构、维护索引和受影响模块的开发文档。代码文件最多 300 行，文件增删移动后执行 `make map`，提交前执行 `make map-check`。节点端预设创建依赖配套 Agent 报告能力，旧节点继续使用模板或本地导入。免费双栈离线归属地配置见 [定位部署](docs/ip-geolocation-evaluation.md)。

- **总览（Network Atlas）**：全局运行摘要、地区分布地球、待办告警、全网实时上下行吞吐与活跃连接数。
- **节点与协议**：零 SSH 一键生成单容器部署命令或接管在线容器；支持 **AnyTLS、TUIC v5、VLESS（TLS/Reality+Vision）、VMess、Trojan、Hysteria2、Shadowsocks（2022/AEAD）** 七协议核心矩阵；支持免证书/共享 TLS 首启预设与目录挂载（`mount_dir` 兼容自动续期）、`route`/`dns`/`log`/`ntp` 配置片段热重载与回滚、TLS 证书到期检测、Web 确认账本换代（`LEDGER_CHANGED`）、节点月度流量配额与可选宿主机网卡 RX/TX 观测。
- **用户与授权**：单用户与批量创建（1–50 位）、节点组授权与变更影响预览、禁用/重新启用/归档/删除、到期时间与流量配额闭环（80% 预警、100% 自动禁用与吊销、`quota-reset` 重置）；可交付 Clash 与 sing-box 完整配置，或五合一纯节点列表订阅（`surge.conf`、`mihomo.yaml`、`proxies.yaml`、`sing-box.json`、`v2ray.txt`），响应头附带实时 `Subscription-Userinfo` 与 `Profile-Update-Interval: 24`，支持订阅版本发布明细对比。
- **流量与实时监控**：SSE 实时速率与活跃连接、分钟回看（7 天内 1/6/24 小时）、历史连接多维分析（按来源 IP、目标域名/IP、端口、协议、入口、出站、规则筛选与排行，支持离线 IP 地理归属库）、协议入口/出站/本地用户/授权用户多维度累计与按小时（62 天）/按日/按月趋势，支持 UTF-8 BOM CSV 导出。
- **运维与安全**：操作审计、告警中心与 HMAC-SHA256 签名 Webhook（含恢复通知）；「系统与安全」中心集中展示健康体检（`/readyz`、`/api/v1/system/health`）、在线一键备份、修改密码、撤销其他会话与 RFC 6238 TOTP 两步验证（含恢复码与 `sbctl reset-totp` CLI 应急恢复）。

## 本地开发与验证

依赖固定版本：Go 1.27.5（见 `go.mod`）、Node.js 26.15.1（见 `.node-version`）、pnpm 12.29.0（见 `web/package.json`）。所有测试均使用临时目录的内嵌 SQLite 与模拟器，**无需本机 Docker 或外部数据库**。

```sh
# 启动前端演示开发服务器（http://127.0.0.1:5186，无需后端）
cd web
pnpm install --frozen-lockfile
pnpm dev
```

若本机 `pnpm` 版本不匹配，可使用固定版本入口：`npm exec --yes --package=pnpm@12.29.0 -- pnpm <命令>`。开发模式默认由 `web/.env.development` 启用内存演示数据（含 `/components` 组件验收页），生产构建会由 `web/scripts/check-production.mjs` 强制确保演示代码不进入 `web/dist`。

```sh
# 后端校验与交叉编译
make check          # go vet + go test -race ./...
make build-linux    # 输出 dist/linux-{amd64,arm64}/sbctl

# 全量本地自检（Go + 前端契约/单测/Lint/构建 + 脚本与版本号校验）
make check-all

# 前端浏览器 E2E 测试
cd web && pnpm exec playwright install chromium && pnpm e2e
```

更多开发规范、版本号同步与发版操作详见 [研发与迭代流程](docs/WORKFLOW.md)。
