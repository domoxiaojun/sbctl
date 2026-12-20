# ovhus Go 主控

2026-11-15 按用户要求，主控 API、CLI、worker、同步进程、订阅读取、节点发布及采集统一使用 Go，已在 ovhus 与 yxvmhk 部署并通过真实新增、禁用和订阅验收。旧 sbctl 数据不迁移；Go 数据库使用 schema v2，拒绝打开旧 schema v1。完整结果见 [迁移验证报告](../../docs/qa/go-migration-20261115/report.md)。

## 服务结构

主控部署（示例内网 `100.64.0.9`），由 `/opt/sbctl/compose.yaml` 管理两个隔离服务：

| 服务 | 命令 | 职责 |
| --- | --- | --- |
| api | sbctl serve | 前端静态文件、登录、管理 API、内嵌异步 Worker、AgentHub 零轮询唤醒与实时遥测接收 |
| subscriptions | sbctl subscriptions | 只读订阅文件，不持有控制库和主密钥 |

worker 与 sync 默认各以 4 路并行处理不同节点，可用 `--parallel N`（1–32）调整。同一节点的授权任务仍然逐个执行，改动节点的维护任务与该节点的授权任务互斥；worker 始终留一路给授权与撤销，节点任务最多占用 N-1 路，因此一台节点的长时间维护或失联不再拖住其它节点的撤销。sync 并行拉取、串行入库。需要恢复逐台串行时在 Compose 的 `command` 中加 `--parallel 1`。

Compose 默认使用 `latest`；生产环境请用[发行回执](release.md)中的主控镜像摘要固定 `SBCTL_IMAGE`。配套 `v1.14.4-sbctl.6` 内嵌 Agent 节点镜像（`ghcr.io/domoxiaojun/sing-box@sha256:447a2cd35383a146e827c9351e7ced06ec60679cca030e5d609c7966da0a9508`）。原有 v0.11.x 节点升级前，请核对配套镜像、数据目录所有权和账本换代步骤。[发布及升级流程](release.md)

| 请求 | 后端地址 |
| --- | --- |
| 页面及 `/api/v1` | `http://127.0.0.1:18100` |
| Agent 直连（Tailscale） | `http://100.64.0.9:18100`，仅 `/api/v1/agent/*` 与 `/healthz`，不是管理页面 |
| `/s/` 订阅路径 | `http://127.0.0.1:18101`，保留完整路径 |
| 就绪与健康 | `GET /readyz`（检查双库、Worker 活性）、`GET /api/v1/system/health` |
| Prometheus 指标 | `GET /metrics`（仅允许本机直连回环或已登录管理员会话访问，勿通过公网反代暴露） |

## 单主控、多节点上线验收

- **部署边界**：一套 [Compose](compose.yaml) 运行一个写入 SQLite 的主控和一个只读订阅服务，不启动多份主控共享数据卷。每台 VPS 使用独立节点 ID、Tailscale 地址、一次性注册码和持久状态卷。不要复制另一台的 Agent 身份或账本。
- **本地预检**：在仓库根目录执行 `go test -race ./internal/sbctl -run 'Test(AgentFleetConfigAndReconnect|AgentTelemetryThrottlesUnchangedVersions|BackupListingAndRetentionRejectIncompleteSnapshots)$' -count=1`，再执行 `go build -o ./sbctl ./cmd/sbctl && bash scripts/production-smoke.sh ./sbctl`。前者模拟两个 Agent 与真实主控队列交互，后者需要 `curl` 和 `jq`，在独立的本机管理、Agent 和订阅端口实跑主控，模拟两个节点注册、A→B→A 轮询，再检查缺件告警、隔离恢复与节点数量。两者都不替代真实节点验收。
- **放量前**：固定主控和节点镜像摘要，先在测试环境接入 A、B，确认两者独立上线、采样、配置同步。只在测试环境停止 A，等主控明确显示 A 离线后，让 B 完成一次新的只读检查并确认采样时间前进。保留原卷重启 A，核对两台身份和各自的 `ledger_id` 不变、`snapshot_seq` 继续增长，A 的 `source_epoch` 更新，B 不受影响。支持 `runtime_epoch` 的 Agent 更换运行实例后触发快照复核；仅上报配置序号与哈希的旧版最多复用 5 分钟，再按同步周期复核。
- **回退**：升级前按[隔离恢复指南](backup.md)执行 `backup-docker.sh --verify`，另存密钥、配置、节点卷和旧镜像摘要。若任一节点串号、账本异常或恢复演练失败，停止放量。回退时先停相关写入，恢复配套版本与状态；核对备份点之后的授权和撤销记录再开放流量。

## 从零冷启动主控

仓库提供了全自动化一键初始化脚本 [bootstrap-controller.sh](bootstrap-controller.sh) 与在线备份脚本 [backup-docker.sh](backup-docker.sh)，以及生产反代配置模板（[nginx-site.example.conf](nginx-site.example.conf) / [Caddyfile.example](Caddyfile.example)）（早期宿主初始化脚本 `prepare_control.sh` 等已归档至 [../legacy/](../legacy/)）：

1. 核对所选版本的 GitHub Release、提交号与 `release.json` 后，在装有本地 Docker（`/var/run/docker.sock`）、Compose v2、`jq`、`flock` 和 Tailscale 的 Linux 主机执行（替换域名及 Tailscale 地址）：

   ```sh
   image=$(jq -er '.image | select(test("^ghcr[.]io/domoxiaojun/sbctl@sha256:[0-9a-f]{64}$"))' release.json) &&
     sudo SBCTL_IMAGE="$image" SBCTL_DOMAIN=panel.example.com SBCTL_TAILSCALE_IP=100.64.0.9 bash ops/controller/bootstrap-controller.sh
   ```

   **未发布的候选代码不能用上述正式版镜像代替。** 如已在独立测试主控上构建本地候选镜像，运行脚本时显式传入 `SBCTL_IMAGE=sbctl:canary-<提交短号>` 和 `SBCTL_LOCAL_ONLY=1`。此时脚本要求镜像在本机存在且不是 `latest`，初始化与启动均使用 `--pull never`。这个开关只管本次主控引导，不替代系统构建依赖或节点镜像准备。之后手动重建测试容器也要使用 `docker compose up -d --pull never`。

   首装前脚本会核对本机 Tailscale IPv4、实际 Compose 监听、镜像、配置与双库挂载，以及同名项目（包括已停容器）的所属目录。首装可通过 `SBCTL_AGENT_LISTEN=<本机 Tailscale IPv4>:<端口>` 指定其他 Agent 端口，写入 `.env`、`agent_control_url` 和启动探针。已有 `.env` 的镜像、项目名或监听与环境覆盖不一致时，先核对并修改持久配置；已有 `server.toml` 不自动改写，变更地址时同时核对 `agent_control_url` 与现有节点。不要用同机换目录的方式并行部署另一套主控。

   脚本自动完成 `flock` 互斥防重、目录及权限收紧（`.env` 与 `server.toml` 设 `0640` 属主 `0:10001`、`admin.initial` 设 `0600` 属主 `0:0`）、自动复制 `backup-docker.sh` 至 `/opt/sbctl/`，并通过临时初始化容器生成主密钥、SQLite 表与随机初始管理员密码，规避只读空文件挂载问题后拉起 `api` 与 `subscriptions` 两个容器，最后联合检查 `127.0.0.1:18100/readyz`、`127.0.0.1:18101/healthz` 与 Tailscale Agent 端口就绪。
2. 如需自定义主控参数，编辑 `/opt/sbctl/config/server.toml`（参考 [server.example.toml](server.example.toml)，可配置 `max_connection_rows`、`tls_auto_check_hours`、`alert_webhook_secret` 等）后重启主控服务。
3. 参考 [nginx-site.example.conf](nginx-site.example.conf) 或 [Caddyfile.example](Caddyfile.example) 配置公网 HTTPS 反向代理（显式对 `/api/v1/agent` 及 `/api/v1/agent/*`、`/metrics` 返回 `403`，开启 TLS 1.2/1.3 与 HSTS，为 `/api/v1/traffic/live/stream` 关闭 `gzip` 与缓冲并延长 `proxy_read_timeout`，将 `/s/` 转发到 `18101` 并配置限流与关闭访问日志）。

若初始化中断，先保留 `data/control/.init.*`、双库及对应 WAL、配置和密钥，不要删除暂存目录强制重试。脚本会在暂存目录未处理或现有部署缺文件时停止；先在隔离目录核对主密钥和数据库，必要时按[恢复指南](backup.md)恢复一整套。已有 `.env` 不会由脚本改写，升级需核对文件中的固定摘要及 shell 覆盖值。

订阅服务每 5 秒将请求数和审计队列丢弃数原子写入共享访问目录的 `.metrics.json`。主控只读采集，快照缺失、异常或超过 20 秒时，`sbctl_subscription_metrics_up` 为 0，省略对应计数。独立部署时两个进程应配置同一访问目录，订阅进程可写，主控只读。重启订阅服务会重置计数。

如需定期或应急离线轮换 `master.key`，可执行 `sbctl rotate-key --generate`（详见 [backup.md](backup.md)）。

## 安全与运维增强（v0.13.0 生产级加固）

- **控制台「系统与安全」中心**（`/settings`）：集中展示主控版本/运行时间、SQLite WAL 状态、Worker 心跳、Agent 在线统计、未处理告警与 Webhook 状态；支持**一键在线创建一致性备份**（`POST /api/v1/system/backup`，落盘至 `backup_dir`，默认 `/data/backups`），支持控制台**修改管理员密码**（自动注销其余会话）、**注销其他活动会话**，以及**标准 RFC 6238 TOTP 两步验证**（含 8 个一次性备用恢复码）。若 TOTP 验证器与恢复码全部遗失，可在宿主机/容器执行紧急维护命令清除：
  ```sh
  docker compose exec api /opt/sbctl/bin/sbctl reset-totp --login-name admin
  ```
- **零 SSH 多协议首启与 TLS 自动续期目录挂载**：新增节点“新 VPS 快速部署”支持开箱即用选择免证书协议（**VLESS + Reality** 自动生成 X25519 密钥对与 ShortID、**Shadowsocks 2022** 自动生成 PSK）及共享 TLS 协议（**TUIC v5**、**Hysteria2**、**Trojan**、**VMess**），还支持通过 `server.toml` 的 `allowed_agent_image_prefixes` 开放私有镜像仓库前缀；TLS 挂载新增**目录挂载（`mount_dir: true`）**以直接兼容 `/etc/letsencrypt/` 符号链接与 `acme.sh` 原子覆盖续期。
- **Web 确认账本换代、TLS 证书到期检测与批量建用户**：发生 `LEDGER_CHANGED` 断档时（例如节点重装/换卷）在节点详情展示「账本换代待确认」卡片，管理员点击即可确认并延续历史用量（不再强制登录宿主操作）；节点详情提供**「TLS 证书到期检测」**（<14 天预警、过期触发高危告警、QUIC/UDP 自动跳过）与用户页**「批量添加」**（单次 1–50 位用户聚合下发，仅触发一次容器配置变更）。

HTTPS 站点由用户部署。应用仍允许配置来源如 `https://sbctl.example.com`，会话 Cookie 带 Secure 属性，浏览器登录必须通过该 HTTPS 来源。主控本机可通过 HTTP 回环地址查看页面和健康状态，但不支持登录。**安全提醒**：公网反代仅应暴露管理界面与 `/s/` 订阅路径，务必屏蔽或拒绝转发 `/api/v1/agent` 及 `/metrics`——新版 Compose 采用 `network_mode: host` 并通过 `--agent-listen "${SBCTL_TAILSCALE_IP:?}:18100"` 将 Agent 控制通道独立绑定至 Tailscale 网卡，管理端口（`127.0.0.1:18100`）不再挂载 `/api/v1/agent/*`，同时 `AgentAPI` 强制直连源 IP 校验并拒绝任何 `X-Forwarded-For` / `X-Real-IP` / `Forwarded` 代理转发头。Compose 模板通过 `SBCTL_ROOT`、`SBCTL_TAILSCALE_IP`、`SBCTL_BACKUP_DIR`、`SBCTL_TRUSTED_PROXIES` 配置挂载与监听地址，内置原生 `sbctl healthcheck` 探针与 `stop_grace_period: 30s` 优雅关闭实时 SSE 流。

登录限流在 15 分钟窗口内按三层计数：同一来源对同一账号 10 次、同一来源 30 次、同一账号全部来源合计 100 次。单个来源耗尽的只是自己的额度，不会把管理员从其它地址锁在外面。API 默认以 TCP 对端作为来源；经反代访问时所有人都表现为反代地址，需要在 `server.toml` 设置 `trusted_proxies`，填写反代到达 API 时的地址或网段，并确认站点的根反代带有 `proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;`。当前 Compose 使用宿主机网络，本机反代经 `127.0.0.1:18100` 访问时，API 看到的对端是回环地址，不要额外信任整个 Docker 网段。只有对端属于该列表时才读取转发头，并且只采用反代追加的部分。该配置项随本次修复加入；回退到 0.10.4 及更早的程序前须先删除，否则旧程序会拒绝未知配置项。未配置时仍按对端地址计数。

2026-11-16 真实验收发现，现有站点仅将根路径转发到 18100，导致 `/s/` 返回“页面不存在”；内部订阅服务 18101 正常。用户明确选择继续自行管理站点。本仓库提供 [OpenResty 订阅反代配置](sbctl-subscriptions.nginx.conf)，可在受控站点目录中校验并热加载 OpenResty。`proxy_pass` 地址末尾不加 `/`，以保留完整的 `/s/令牌/文件名` 路径；页面与管理 API 仍使用已有根反代。公网订阅可读性待用户配置后验证。

## 文件与身份

主控与节点的宿主部署统一放在 `/opt/sbctl`：`bin/` 是程序与固定 helper，`config/` 是配置和密钥，`data/` 是持久数据，`backups/` 是隔离备份，`releases/` 保存发布材料。主控 Compose 位于根目录的 `compose.yaml`。systemd 与 sudoers 留在系统标准目录；`/usr/local/bin` 和 `/usr/local/sbin` 中的 sbctl 入口仅为指向 `bin/` 的软链接。

2026-11-15 目录迁移已完成，密码、主密钥、数据库和节点账本均核对一致。随后通过网页节点管理流程重新检查并接管 yxvmhk；用户修改的容器名 `sing-box`、镜像 `ghcr.io/domoxiaojun/sing-box:v1.12.9-v2ray-api-2` 和其它代理入口均保留，仅把启动守卫挂载从旧路径对齐到 `/opt/sbctl/data/safety`。

- 容器配置：`/opt/sbctl/config/server.toml`。
- 宿主维护配置：`/opt/sbctl/config/server.host.toml`，使用宿主数据路径。
- 数据：`/opt/sbctl/data/control`、`traffic`、`telemetry`、`inventory`、`publication`。
- 主密钥：`/opt/sbctl/config/master.key`，32 字节随机密钥的 Base64url 编码，凭据使用 AES-GCM。
- 管理员：`admin`，密码使用 Argon2id 保存。新随机初始密码只写入 root 可读的 `/opt/sbctl/config/admin.initial`。
- Go 程序：`/opt/sbctl/bin/sbctl`。`sbctl version` 显示应用和 Go 版本，`sbctl doctor` 显示实际 SQLite 版本和数据计数。

需要更换管理员密码时，在 ovhus 执行 `SBCTL_CONFIG=/opt/sbctl/config/server.host.toml sbctl reset-password --password-file /opt/sbctl/config/admin.reset`（生成新的随机密码并写入该文件，文件须不存在），或用 `--password-stdin` 从标准输入提供至少 12 个字符的密码。重置会结束该账号的全部会话并清空登录限流计数。

使用容器冷启动时不要求宿主机已安装 sbctl 或生成 `server.host.toml`。在主控宿主机的受控 root 终端读取 `config/admin.initial`，首次登录后改密并移除初始密码文件，勿写入操作日志。默认路径下检查：

```sh
cd /opt/sbctl
docker compose ps
docker compose exec -T api /opt/sbctl/bin/sbctl doctor
curl -fsS http://127.0.0.1:18100/readyz
curl -fsS http://127.0.0.1:18101/healthz
```

另从每台测试节点检查 `http://<主控 Tailscale IPv4>:<Agent 端口>/healthz`。只在主控本机检查不代表节点能直连。运行 `bash scripts/controller-preflight-test.sh` 可离线验证引导守卫；它不用真实 Docker 启动容器，不能替代首次实机冷启动和隔离恢复。

## 单容器节点（零 SSH）

每台 VPS 使用 Docker Compose 运行带内嵌 Agent 的定制 sing-box。添加节点时可选择以下流程。[Compose 模板](sing-box.compose.example.yaml)

1. **准备 VPS。** 在目标 Linux VPS 安装 Docker Compose，接入 Tailscale 并确认能直连主控的 Agent 专用地址。分离监听时，在主控配置 `agent_control_url` 或在高级设置中显式填写该地址，不能使用浏览器管理页面的公网来源。主控默认使用发行版配套的 `v1.14.4-sbctl.6` 镜像摘要；后续可在 `agent_image` 指定同一 GHCR 仓库的已验证 SHA-256 摘要。新设置用于此后新登记的 VPS，已有登记重签或重放时使用登记时保存的镜像。
2. **部署新节点。** 在“添加节点 → 新 VPS 快速部署”选择主机与节点组，复制生成的命令，在目标 VPS 的 root 终端粘贴一次。安装命令核对 Tailscale 地址，使用固定的双架构镜像摘要，在空目录创建初始配置和状态卷，并将 Compose 保存到 `/opt/sbctl/node-deployment/compose.yaml`。节点注册码 15 分钟有效；超时可从节点详情重签，并在同一 VPS 执行新命令。
3. **确认上线。** 主控分别显示 Agent 注册、自动只读检查和累计采样。如需首次部署时同时开通业务，可在「免 SSH 首启协议预设」中直接勾选 VLESS Reality、Shadowsocks 2022，或启用“部署首个 AnyTLS 入口 / 共享 TLS 证书”并填入公网域名、端口（仅使用共享 TLS 预设时 AnyTLS 端口可设 0）及证书/私钥绝对路径。推荐保持“目录挂载（`mount_dir`）”勾选以直接挂载 `/etc/letsencrypt` 或父目录，兼容 Certbot / acme.sh 自动续期。初始用户列表为空；授权或批量添加用户后即可交付订阅。仅管理模式的初始配置只包含 direct 出站。
4. **已有部署和升级。** 新机安装命令会保护原配置、持久卷和同名容器；已有定制容器使用原 Compose 加入主控地址、节点 ID、注册码与状态卷后选择“检查与接管在线容器”。换镜像或更名由目标 VPS 的 Compose 完成，随后核对节点身份、构建标识、账本连续性和采样。

GitHub 的 [Compose 接入验收](../../.github/workflows/compose-onboarding.yml) 先验证双模拟 Agent 和隔离恢复，再用当前主控源码分开监听管理与 Agent 地址，生成安装命令并启动一个固定的已发布节点镜像，验证 TLS、注册、自动检查、重复安装与容器重建后的身份及账本。runner 通过临时网卡模拟 Tailscale 私有地址；真实 tailnet 的节点连通性由部署环境验收。

### VPS 网卡计量

新机登记的高级设置可指定一个实际 Linux 公网接口名，例如 `ens3`。已有 VPS 由管理员在原 Compose 的节点环境变量中设置 `SBCTL_TRAFFIC_INTERFACE=ens3`，用原状态卷重建容器。留空关闭采集。此功能需要支持网卡采样的配套节点镜像；旧版 `v1.14.4-sbctl.2` 不上报该字段。节点详情按网卡显示 RX/TX、连续采样差分速率、重置日和当期覆盖，节点重启、接口更换或断档会留下缺口。代理入口配额仍独立统计；网卡读数包含该接口上其他服务的流量。

### 流量统计范围

“流量统计”默认显示协议入口，可切换到“节点本地用户”与“出站”。历史连接可按来源 IP 查看观测到的对端，但不会将 IP 关联到授权用户。授权用户用量在单独的管理员视图按节点和日期显示，新日期明细不进入既有导出；在配额统计层面，主控仍独立汇总 `managed_users` 与重置基线以支持用户配额告警、超额自动禁用与订阅 `Subscription-Userinfo`。yxvmhk 等受管节点的所有入站（如 AnyTLS、TUIC、VMess、VLESS、Hysteria2、Trojan、Shadowsocks 及 direct 转发）均纳入统计；direct 表示本机转发入口，不推断远端个人身份，可选网卡采样另见上文。

受控接管和后续授权发布会保留所有已有凭据、监听与路由，为无标签入口补充稳定 tag，为支持独立显示名的无名用户补充 name，并通过 sbctl 原生 Unix socket 读取全入口、节点本地命名用户和连接生命周期计数。系统探针不计入本地用户用量，但会计入入口总量。共享密码或无独立身份的连接只归属入口；节点本地用户不会因此获得 sbctl 管理授权。

入口与用户是两个统计角度，不能相加。新增统计项从首次采样建立基线，历史未采集流量不回填。已记录累计在重启、禁用和移除后保留；采样缺口继续显示，不能把它当成零流量。新字段通过原节点账本的增量表保存，升级不清空已有用户历史。

`GET /api/v1/traffic` 使用管理员会话，返回入口/本地用户累计、起点、新鲜度与质量。`GET /api/v1/traffic/connections` 返回最近 90 天的连接、域名、目标、规则、出站和字节明细，并提供聚合摘要。采集器经固定 root helper 获取不含凭据的统计清单，统计账号无须读取 sing-box 配置。连接增量按原生 socket 的生命周期序号读取，避免短连接只存在于一次采样之间时丢失。

0.7.0 增加节点、协议、关键词和记录状态筛选，以及 UTC+8 日期区间查询。主控在流量库内保存日期增量，并导出到 `/opt/sbctl/data/telemetry/history/` 供 API 只读查询；首次基线为 2026-11-16 13:55:46（UTC+8）。旧累计继续保留，升级前日期无明细，不能反推或按零判断。网页每 15 秒读取最新统计，也支持手动刷新。0.8.0 基于相同日期账本提供日趋势及分类排行、点击筛选，保留原日期基线。0.9.1 将这些统计统一集中在流量统计页；总览显示运行摘要，节点页集中 sing-box 管理、配置检查和当前协议清单。节点详情可以定位进入对应流量查询，0.10.4 移除原用户详情的统计跳转。

小时粒度：主控在流量库新增 `history_hours` 表，并在 `/opt/sbctl/data/telemetry/history/<节点>/<日期>.hours.json` 导出当天各小时的增量，供 `GET /api/v1/traffic?granularity=hour` 只读查询。小时明细从升级后的首次同步开始，保留约 62 天，过期的表记录和导出文件随新数据写入自动清理；日期明细不受影响、长期保留。新表由程序启动时自动创建，回退到旧程序时会被忽略。

## v0.11.x 节点运维记录（历史归档）

> 注：以下为 v0.11.x 宿主 helper、SSH 和启动守卫架构的历史运维记录，仅作历史排障对照。当前 v0.12.x 单容器 Agent 节点的部署与运维请以上文「单容器节点（零 SSH）」为准；对应历史宿主模拟代码已在仓内隔离至 `internal/sbctl/sim_*_test.go`。

```sh
# 以下在 yxvmhk 执行
systemctl status sbctl-node sbctl-collector
printf '{"action":"status"}' | /usr/local/sbin/sbctl-node-rpc
/usr/local/sbin/sbctl-runtime
# 维护排除错误后重试最新请求
sbctl-node retry
```

撤销预检失败沿用用户选择：保留旧服务，标记 `revoke_blocked` 并告警；启动清单保持阻塞。旧请求不能替代已接收的新版本，重启中断恢复会先核实运行周期，避免重复重启。

### 旧版构建、安装与验证

在开发机运行 `make check`、`make build-linux`；前端按 web/package.json 构建。将 Linux 程序、`web/dist` 和部署文件传到服务器，在服务器构建 Dockerfile。Compose 的现有宿主绑定和站点由部署者确认，不在本机运行 Docker。

Go 维护入口包括 `sbctl initialize --password-file PATH`、`register`、`import-user`、`create-user`、`disable-user`；节点准备使用 `sbctl-node prepare`，由标准输入接收明确节点设置。程序拒绝覆盖已有配置或账本；全新初始化由维护流程显式处理旧状态。

节点管理页面支持从主控的只读 Tailscale 快照选择候选主机，也支持手动填写 Tailscale 地址。发现在线只代表主机可见，不代表已经接管。首次接入按页面指引安装固定 helper、配置 `sbctl-publish`/`sbctl-stats` 的受限 SSH 公钥，并核对 SSH 主机公钥；主控不会通过 API 执行任意 root SSH 或 Docker 命令。

点击检查后，worker 只读取 Compose、运行容器、配置摘要、AnyTLS/TUIC 入口、镜像能力、统计工具和现有用户数量；检查结果 15 分钟内有效。确认步骤可保留当前容器名和镜像引用，或指定新的合法名称/镜像；新镜像必须先被拉取、按摘要固定，并通过 `sbctl 原生统计 socket` 与配置预检。接管会备份文件、保留非受管入口和固定用户、写入启动守卫，必要时短暂重建当前容器，并用真实协议探针与独立采集通道验证。节点重启后会通过固定 `config_snapshot` 动作记录配置事件序号；主控发现手工修改时加密保存原始快照，并按节点锁吸收入口、凭据和订阅变化。未知用户身份保留快照且不部分更新；受管入口缺失、重复或无法唯一匹配则撤销该节点授权并暂停新增分配。

节点详情可以编辑名称、地区和分组，或重新打开更新绑定；版本号和并发任务保护避免覆盖其他管理员的修改。任务 ID 会保存在当前浏览器会话中，刷新页面后仍可查看排队、运行或失败结果；私钥和密码不会写入浏览器存储。主控只自动发现 Tailscale 主机，不自动接管其它节点。

该历史升级说明（原针对 v0.11.x 配置同步增量）记录了旧宿主部署步骤：先备份，再安装新 guard，再启用新节点 worker；不要让旧 guard 读取新的格式 2 清单。节点 worker 启动时迁移旧三行清单并将 safety 目录设为 root:容器 GID 0750、文件 0640；业务容器仍以只读目录挂载。启动标记继续记录已加载文件摘要，但不拿它否决启动。主控仅增加配置快照表，不重建现有数据库；节点的接管日志与观察序号需随 node 状态一起备份。

### 新节点准备

支持 Linux、systemd、Docker Compose 的 `sing-box` 服务，使用 host 网络、明确的非 root 数字 UID:GID；配置目录只读挂载为 `/etc/sing-box`，数据目录可写挂载为 `/var/lib/sing-box`。客户端入口可以为零个、一个或多个。用户授权目前只支持通过当前探针验证的 AnyTLS/TUIC 入口，没有客户端入口的节点仍可纳管、检查、同步和统计，但不能作为用户授权目标。公网地址是客户端连接地址；证书域名不同则在页面填写 TLS 证书域名。

将对应架构的 `dist/linux-<架构>/sbctl-node` 安装到 `/opt/sbctl/bin/sbctl-node`，把 `ops/controller/node` 完整目录传至节点 `/opt/sbctl/install/node`。代理容器必须使用包含 sbctl 原生统计 socket 的 sing-box 1.14.x 镜像，然后以 root 执行：

```sh
bash /opt/sbctl/install/node/bootstrap.sh
```

脚本安装账号、固定 helper、systemd 服务与 guard，不启动或修改代理。两账号 home 可通过 `getent passwd sbctl-publish sbctl-stats` 查询。在各自 `.ssh/authorized_keys` 添加页面给出的对应公钥，使用下面的限制前缀；替换 `<公钥>`，不可写入私钥：

```sh
from="100.64.0.9",restrict,command="/usr/local/bin/sbctl-publish" <发布公钥>
from="100.64.0.9",restrict,command="/usr/local/bin/sbctl-stats" <统计公钥>
```

每行放入对应账号文件，确保 home/`.ssh`/`authorized_keys` 属于该账号，`.ssh` 为 0700，`authorized_keys` 为 0600。通过可信维护连接读取 `/etc/ssh/ssh_host_ed25519_key.pub`，填入网页高级设置。主控 worker 的统计密钥副本为 `worker_stats_ed25519`（10001:10001，0600），同步进程使用 `stats_ed25519`（10002:10002，0600）；轮换统计密钥时同时更新两份。

Tailscale 发现由宿主的 `sbctl-discovery.timer` 每 30 秒写入 `/opt/sbctl/data/discovery/tailscale.json`，API 只读该快照。手动填写地址不依赖发现服务。

实时验收命令在 ovhus 执行，会新增专用测试身份并在结束时禁用，验证登录、新增发布、采集同步、订阅下载、禁用与订阅失效；添加 `--lifecycle` 时继续验证重新启用、新旧链接、原请求恢复及再次禁用：

```sh
sbctl acceptance --base-url http://127.0.0.1:18100 \
  --public-url http://127.0.0.1:18101 --origin https://sbctl.example.com \
  --password-file /opt/sbctl/config/admin.initial --group grp_hk \
  --report /opt/sbctl/data/go-acceptance.json
```

真实代理认证和撤销探测由节点执行器执行；API 的 completed 需要匹配当前版本的 verified 回执。测试通过不代表用户端 Surge/Mihomo 已人工导入，也不替代多节点故障矩阵。

本次切换后受管业务用户为 0，验收身份已禁用；旧用户和历史流量未迁移。旧程序及状态隔离存档于 `/opt/sbctl/backups/go-transition-20261115`，不参与运行。旧初始密码已失效，读取新生成的密码文件。

## 告警和恢复通知

在运行 worker 的主控配置中设置 `alert_webhook_url` 并重启该服务，即可向自己的 HTTPS 接收端发送 JSON POST。默认关闭。启用时会先通知当前仍在持续的告警，此后首次发生、严重程度变化及恢复各投递一次。确认告警只改变面板状态。对启用前已发生的告警，持续时间从启用通知时开始计算。

接收端按 `Idempotency-Key` 或正文 `event_id` 去重，并在保存后返回 HTTP 2xx。正文含 `type`、`severity`、`state`（`open` 或 `resolved`）、`occurred_at`、`duration_seconds` 和适用的 `node_id`。请求超时为 5 秒，失败从 5 秒退避到最多 15 分钟，重启后接续，同一告警的恢复排在故障事件之后。`sbctl doctor` 的 `alert_webhook` 显示积压、重试及最早待发事件时间。停用或更换接收地址会清除旧地址的待发通知；新接收端从当时的活动告警开始。

主控的 `connection_retention_days` 可配置为 1 至 90，默认 90。连接列表、目的地排行和连接趋势遵循同一保留范围，按建立时间滚动计算。配置生效后，API 将结果限制在保留期内；主控在启动和之后每分钟分批清理到期连接，节点静默时也会执行，离线上报的过期明细会跳过。代理累计账本、按日用量和实时分钟曲线有独立的保留策略。已清理的连接行无法通过调长保留期恢复，应按自己的隐私需求另行管理旧备份。

### VPS 网卡观测

节点可用 `SBCTL_TRAFFIC_INTERFACE` 选取其主机网络命名空间的一张 Linux 网卡。主控按节点及接口名保存接收字节 RX、发送字节 TX 和日汇总；API 为 `GET /api/v1/traffic/interface?node=节点ID`，可用 `interface` 切换已观察过的网卡，并用成对的 `from`、`to` 查看日期明细。方向以网卡为准，账期沿用该节点的 UTC+8 重置日。单点只能建立基线；后续同一设备计数连续时才产生速率和用量。接口切换、系统重启、计数回退、接口索引更换或采样中断超过 180 秒会重新建立基线，累计字段仅代表已经观察到的字节。跨午夜的连续差值独立记录；当两侧同属当前账期时计入周期合计，跨账期则保留在累计里。网卡缺样和存储异常独立于代理遥测及订阅状态，服务商套餐结算应以供应商账单对照。
