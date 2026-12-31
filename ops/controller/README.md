# 主控部署与运维指南

主控以单二进制 `cmd/sbctl` 封装管理 API、前端控制台与只读订阅服务，采用纯 Go SQLite（WAL 模式，无外部数据库依赖）。生产环境推荐通过 Docker Compose 运行，不内置 Nginx/Caddy，直接对接外部 1Panel（OpenResty）等 HTTPS 反向代理。

## 服务结构

主控由 `/opt/sbctl/compose.yaml`（模板见 [compose.yaml](compose.yaml)）管理两个最小隔离容器：

| 服务 | 命令 | 职责与健康探针 |
| --- | --- | --- |
| `api` | `sbctl serve` | 前端静态资源、管理 API、内嵌异步 Worker、AgentHub 零轮询唤醒与 SSE 实时遥测；内建 `/readyz` 健康探针 |
| `subscriptions` | `sbctl subscriptions` | 只读公开订阅分发（UID `10003`），不接触控制库和主密钥；内建 `/healthz` 健康探针 |

Worker 与配置同步默认以 4 路并行处理不同节点（`--parallel N`，范围 1–32）。同一节点的授权与维护任务互斥，且 Worker 始终保留 1 路专供授权与撤销，避免单台节点失联拖慢其他节点的撤销。

| 路径 | 后端监听（默认） | 外部反代要求 |
| --- | --- | --- |
| `/`、`/api/v1/*`、`/api/v1/agent/*` | `http://127.0.0.1:18100` | 外部提供 HTTPS；覆盖 `X-Forwarded-For` 为 `$remote_addr` |
| `/api/v1/traffic/live/stream` | `http://127.0.0.1:18100` | 关闭反代缓冲与压缩（`proxy_buffering off; gzip off; proxy_read_timeout 3600s;`） |
| `/s/*` | `http://127.0.0.1:18101` | `proxy_pass` 末尾**不加 `/`** 以保留完整路径；关闭访问日志（`access_log off;`）防止 Token 落盘 |
| `/readyz`、`/healthz` | 对应本地端口 | 仅本机/内网健康检查使用 |
| `/metrics` | `http://127.0.0.1:18100` | 仅允许本机回环或已登录管理员会话访问，**在外部反代中直接 `return 403;`** |

Compose 默认引用 `ghcr.io/domoxiaojun/sbctl:latest`；**生产环境必须在 `.env` 中通过 `SBCTL_IMAGE` 固定 `release.json` 中的精确 `sha256` 摘要**。发行、升级与回退详见 [发布、升级与回退](release.md)。

## 从零冷启动主控

仓库提供一键冷启动脚本 [bootstrap-controller.sh](bootstrap-controller.sh) 与在线一致性备份脚本 [backup-docker.sh](backup-docker.sh)：

1. 核对所选版本的 GitHub Release、源码提交与 `release.json` 后，在装有 Docker、Compose v2、`jq`、`flock` 的 Linux 主机执行（无需 Tailscale；可通过 `SBCTL_AGENT_ALLOWED_CIDRS` 传入首个节点公网 IP/32，留空则默认拒绝全部非回环 Agent 来源）：

   ```sh
   image=$(jq -er '.image | select(test("^ghcr[.]io/domoxiaojun/sbctl@sha256:[0-9a-f]{64}$"))' release.json) &&
     sudo SBCTL_IMAGE="$image" \
       SBCTL_DOMAIN=panel.example.com \
       SBCTL_AGENT_ALLOWED_CIDRS="198.51.100.10/32" \
       bash ops/controller/bootstrap-controller.sh
   ```

   > 若在独立测试环境使用本机构建的候选镜像，显式传入 `SBCTL_IMAGE=sbctl:canary-<短SHA>` 与 `SBCTL_LOCAL_ONLY=1`（强制 `--pull never` 且拒绝 `latest`）。

   脚本会自动完成 `flock` 互斥防重、目录权限收紧（`.env` 与 `server.toml` 设为 `0640` `0:10001`，`admin.initial` 设为 `0600` `0:0`）、复制 `backup-docker.sh` 至 `/opt/sbctl/`、初始化 `master.key` / 双 SQLite 库 / 初始管理员密码，并拉起双容器校验 `/readyz` 与 `/healthz`。

2. 后续需增删节点公网 IP 白名单或调整运行参数时，编辑 `/opt/sbctl/config/server.toml`（参考 [server.example.toml](server.example.toml)，可配置 `agent_allowed_cidrs`、`trusted_proxies`、`max_connection_rows`、`connection_retention_days`、`tls_auto_check_hours`、`alert_webhook_url` 等），再执行 `docker compose up -d` 或 `docker compose restart api` 生效。

3. 在外部 1Panel（OpenResty）HTTPS 站点中按上表配置反代规则：
   - 若反代容器运行在 Docker bridge 网络而非 host 网络，将 `.env` 中 `SBCTL_LISTEN` 绑定到宿主机网桥 IP（如 `172.18.0.1:18100`），并在 `server.toml` 的 `trusted_proxies` 中填写对应反代来源 IP。
   - **安全要点**：根反代必须使用 `proxy_set_header X-Forwarded-For $remote_addr;` 覆盖客户端自带头，防止伪造来源 IP。

4. 若初始化中途中断，请保留 `data/control/.init.*` 与现有数据目录，先在隔离目录核对主密钥和数据库，不要直接删除暂存目录强制重跑。

5. 首次登录后立即在控制台修改初始管理员密码并删除宿主机 `/opt/sbctl/config/admin.initial`：

   ```sh
   cd /opt/sbctl
   docker compose ps
   docker compose exec -T api /opt/sbctl/bin/sbctl doctor
   curl -fsS http://127.0.0.1:18100/readyz
   curl -fsS http://127.0.0.1:18101/healthz
   ```

本地可运行 `bash scripts/controller-preflight-test.sh` 离线验证引导与备份脚本守卫（不启动 Docker）。

## 目录布局与紧急维护

主控部署目录默认为 `/opt/sbctl`：

- `/opt/sbctl/compose.yaml`、`/opt/sbctl/.env`：容器编排与镜像摘要
- `/opt/sbctl/config/server.toml`：容器内主控配置
- `/opt/sbctl/config/master.key`：32 字节 Base64url 主密钥（AES-GCM 加密凭据，需独立异地保管）
- `/opt/sbctl/data/{control,traffic,telemetry,inventory,publication,subscription-access,discovery}`：持久化数据目录
- `/opt/sbctl/backups/controller`：一致性恢复点目录（定时任务模板见 [sbctl-backup.service](sbctl-backup.service) 与 [sbctl-backup.timer](sbctl-backup.timer)）

常用紧急维护命令（均在主控宿主机 `/opt/sbctl` 下执行）：

```sh
# 离线一致性备份 + 只读隔离恢复演练（详见 backup.md）
sudo bash /opt/sbctl/backup-docker.sh --verify

# 忘记密码时重置管理员密码（自动结束全部活动会话并清空限流）
docker compose exec -i api /opt/sbctl/bin/sbctl reset-password --password-stdin

# TOTP 验证器与恢复码全部遗失时应急重置
docker compose exec api /opt/sbctl/bin/sbctl reset-totp --login-name admin

# 离线轮换主密钥（详见 backup.md）
sbctl rotate-key --generate
```

## 安全与访问边界

- **公网 HTTPS 与 Agent 校验**：浏览器管理会话 Cookie 强制 `Secure`。`/api/v1/agent/*` 经 `trusted_proxies` 还原真实对端 IP 后执行双重校验：（1）来源 IP 命中动态放行白名单（`server.toml` 的 `agent_allowed_cidrs` 与控制台「系统与安全 → Agent 访问控制」并集；禁止 `/0` 通配，免填 IP 首次注册时持有效一次性注册码自动识别并锁定公网 IP）；（2）已完成注册的节点要求来源 IP 精确匹配 `nodes.management_address`。如需物理隔离管理端口与 Agent 端口，可通过 `--agent-listen` 启用独立监听。
- **主机回环自动升级（可选）**：主控容器保持只读且不挂载 Docker Socket；如需在控制台触发一键升级，可在宿主机部署 systemd 服务 [sbctl-updater.service](sbctl-updater.service) 并叠加 [compose.updater.yaml](compose.updater.yaml) 注入回环地址与 HMAC-SHA256 密钥。
- **登录限流**：15 分钟窗口内按三层计数（同来源同账号 10 次、同来源 30 次、同账号全局 100 次），单来源耗尽不影响管理员从其他可信地址登录。
- **控制台安全中心（`/settings`）**：集中展示运行健康、SQLite WAL、Worker 心跳与 Agent 在线状态，提供一键在线备份、改密、撤销其他会话及 RFC 6238 TOTP 两步验证。
- **离线 IP 地理库（可选）**：参考 [compose.ip-geolocation.yaml](compose.ip-geolocation.yaml) 与 [IP 定位评估](../../docs/ip-geolocation-evaluation.md) 只读挂载自有授权数据库，查询不外传连接 IP。

## 单容器节点接入（零 SSH）

受管 VPS 只需运行带内嵌 Agent 的自研 `sing-box` 容器（模板见 [sing-box.compose.example.yaml](sing-box.compose.example.yaml)），无需宿主机 `sbctl-node`、SSH 密钥或双系统账号：

1. **零 IP 门槛一键接入（推荐）**：在控制台进入「节点与协议 → 添加节点 → 新 VPS 一键部署」，可全部留空或按需勾选 12 种首启协议预设（含 VLESS Reality / TLS、Shadowsocks 2022 / Legacy、AnyTLS、TUIC v5、Hysteria2、Trojan、VMess、Naive、ShadowTLS v3、SOCKS、Mixed，支持原生 ACME 自动签发证书或已有证书目录挂载 `mount_dir`），复制生成的一次性安装命令在目标 VPS root 终端执行。VPS 首次持一次性注册码（15 分钟有效）回连主控时将自动识别并锁定其公网出口 IP；如需预锁定特定来源 IP，也可在表单中手动填写或提前加入 `agent_allowed_cidrs`。
2. **已有容器接管**：保留原 Compose、配置与状态卷，加入 `SBCTL_CONTROL_URL`、`SBCTL_NODE_ID`、`SBCTL_REGISTRATION_CODE` 与状态卷挂载后，在控制台选择「检查与接管在线容器」。
3. **节点维护与换账本**：在节点详情可触发只读检查、TLS 证书到期检测（<14 天预警、过期告警）、受控重启，或在重装/换卷触发 `LEDGER_CHANGED` 时于 Web 端直接确认账本换代以延续历史统计。

## 统计、告警与上线前验收

- **流量统计口径**：协议入口、出站、节点本地命名用户与授权用户四维度独立计量（互不相加）；连接明细默认保留 90 天（`connection_retention_days` 可配 1–90 天），小时明细保留约 62 天，日报长期保留。
- **可选 VPS 网卡观测**：在节点环境变量设置 `SBCTL_TRAFFIC_INTERFACE=<网卡名>`（如 `ens3`）可额外采集宿主机网卡 RX/TX，按节点账期重置日展示，与代理入口配额相互独立。
- **告警 Webhook**：在 `server.toml` 配置 `alert_webhook_url`（可选签名密钥）即可推送故障与恢复事件，支持 HMAC-SHA256 签名、`Idempotency-Key` 去重与指数退避重试，状态可在 `sbctl doctor` 查看。
- **单主控多节点上线验收**：
  - 本地预检：`go test -race ./internal/sbctl -run 'Test(AgentFleetConfigAndReconnect|AgentTelemetryThrottlesUnchangedVersions|BackupListingAndRetentionRejectIncompleteSnapshots)$' -count=1` 与 `go build -o ./sbctl ./cmd/sbctl && bash scripts/production-smoke.sh ./sbctl`。
  - 实机放量：详见 [运维速查](../../docs/operator-quick-reference.md) 的「先两台，再四台、十台」放量门槛与回退红线。
