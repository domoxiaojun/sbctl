# GHCR 版本发布

源码仓库为 `domoxiaojun/sbctl`，发行镜像为 `ghcr.io/domoxiaojun/sbctl`。镜像包含 Go 主控和 React 生产页面，分别在原生 Linux amd64/arm64 runner 构建验证。代理内核 `ghcr.io/domoxiaojun/sing-box` 单独发布，不随主控更新自动升级。

源码仓库与 sbctl GHCR 包自 2026-11-18 起均公开，`latest` 与已发布版本镜像支持匿名拉取，不需要配置 `read:packages` 凭据。

## 发行流程

1. 同步 `internal/sbctl/common.go` 和 OpenAPI 版本。候选提交进入 `main` 后，等该 SHA 的 CI 和 Compose onboarding 两个 push 工作流全部成功，再推送新的 `vX.Y.Z` 或 `vX.Y.Z-rc.N` 标签触发 [Release sbctl](../../.github/workflows/release.yml)。构建前和写入精确版本标签前都会核验标签指向、main 祖先关系和这两项结果。缺失、未完成或失败时应先修复并重新验证。不要复用指向不同提交的版本号。
2. 原有 Go 竞争检测、前端检查、amd64 浏览器流程及两架构容器冒烟通过后，流水线核对每个构建的提交与架构清单。先在该次运行专用索引上检查两种平台各自的镜像摘要，再给同一索引加精确版本标签。精确版本已存在却指向其他摘要时拒绝覆盖；服务认证/网络故障不视为标签不存在。
3. GitHub Release 提供 Linux amd64/arm64 静态程序包与各自 SHA-256、镜像 `manifest.json`、以及 `release.json`。其中 `runs.ci`、`runs.compose`、`runs.release` 分别记录实际运行 ID。`commit` 是实际构建提交，`image` 是可直接部署的主控 OCI 摘要；`agent_image` 指向该主控源码内置的配套节点摘要，`platform_manifests` 是两份经过构建校验的实际平台清单。RC 继续标记为预发行，正式版本可按标签安装。**两种标签都不自动改变 GHCR 的 `:latest` 或 GitHub Release 的 Latest。**

工作流只在 `domoxiaojun/sbctl` 的版本标签运行；所有 Actions 固定提交，发布权限限制在相应 job。构建上下文仅包含指定程序和 `web/dist`，不包含配置、密钥、数据库或运行记录。若已写精确 OCI 标签但 GitHub Release 创建失败，先核对实际摘要；本工作流不会尝试移动标签，构建摘要不同则使用新补丁版本。

## 稳定标签提升

1. 在隔离环境对**相同的提交、主控镜像和配套节点镜像**完成 amd64 与 arm64 主控 Compose 冷启动、原生配对、隔离恢复/回退与双节点试点。Compose 接入 CI 使用原生主控加容器节点，另用新建主控镜像恢复 v0.13.5 的合成备份，再用旧镜像从同一备份恢复到独立目录。双架构发布构建也分别对待发镜像执行该演练。仍需人工确认完整主控 Compose 冷启动与真实金丝雀；本机脚本预检、合成流程和未执行的检查不能作为实机回执。
2. 从 [审批证据模板](evidence/stable.example.json) 复制一份到 `ops/controller/evidence/stable/vX.Y.Z.json`，记录核对过的精确版本、完整提交 SHA、两项固定镜像引用、核对时间和原 GHCR `:latest` 摘要（第一次且确实没有该标签才填 `absent`）。只给实做通过项填 `passed`，未执行保留 `not_run`，结果不明或失败一律不提升。不要放密码、令牌、真实用户、地址、备份内容或完整日志。按仓库评审流程确认后再设 `approved_for_latest: true` 并合并到 `main`。
3. 有发布权限的操作者从 `main` 手动运行 [Promote audited sbctl stable release](../../.github/workflows/promote-stable.yml)，填同一版本、完整 SHA、候选 `sha256:` 摘要及审批对应的旧 `latest`，勾选确认。工作流只接收已发布的非 RC，核对 Git 标签、审批记录、发行清单、配套节点摘要以及仓库中实际镜像，旧指针已变化或版本比 GitHub Latest 旧时拒绝执行。
4. GHCR 与 GitHub Release 是两个系统，不保证一次原子更新。只有两个指针都指向目标才报告成功。如果 GHCR 已提升但 GitHub 未确认，先对照本次运行记录和实际指针；在候选和原批准未变化时可使用**相同输入**重新运行补齐，不自动回滚。应急回退只在目标部署中选用记录的旧镜像摘要和配套恢复点；不要挪动已发布精确标签或用普通提升流程倒退 Latest。

本地可运行 `bash scripts/release-gate-test.sh` 检查守卫与格式。它不调用仓库、镜像仓库、Docker 或真实节点。

## 当前单主控升级与回退

1. 先验证选定版本的 `release.json` 中 `version`、`commit` 和 `image`。测试环境按[双节点验收](README.md#单主控多节点上线验收)通过后再安排维护。主控与节点分开升级；`latest` 不是回退点。
2. 升级前运行 [`backup-docker.sh --verify`](backup.md)，独立保管配套主密钥和节点卷，另存旧版 Compose、`.env`、配置和精确镜像摘要。演练失败或回退材料不全则中止。
3. 在 `.env` 设置 `SBCTL_IMAGE=<release.json 中的 image>`，清除同名 shell 覆盖。进入部署目录，用 `docker compose config --images` 核对两个服务后再拉取镜像。维护窗口内暂停业务写入和定时作业，停止原服务再启动候选版本，不并行挂载可写数据库。
4. 核对 `/readyz`、独立 Agent 地址的 `/healthz`、订阅端口及两台节点的新采样、检查回执和账本连续性。失败则先隔离候选服务，不要直接用旧镜像打开已迁移的库。按[隔离恢复](backup.md)恢复旧版配套状态，核对恢复点之后的授权、撤销与订阅变更再放量。

## v0.13.0 正式版与迁移

`v0.13.0` 为生产就绪与安全/性能加固正式版，在保留单主控二进制 + 单容器零 SSH 轻量化架构的前提下，落地运维闭环、网络隔离、安全防线与多节点 SQLite 性能优化：

- **网络与部署隔离（`--agent-listen` + `network_mode: host`）**：新增 `--agent-listen` / `agent_listen` / `SBCTL_AGENT_LISTEN` 支持；启用后管理端口（`127.0.0.1:18100`）切换为 `AdminOnlyAPI`（对 `/api/v1/agent/*` 全方法返回 `404`），专用 Agent 端口（`${SBCTL_TAILSCALE_IP}:18100`）运行 `AgentAPI` 强制直连源 IP 校验并拒绝任何转发头。同步更新 [compose.yaml](compose.yaml)、[bootstrap-controller.sh](bootstrap-controller.sh)、[backup-docker.sh](backup-docker.sh)、[nginx-site.example.conf](nginx-site.example.conf) 与 [Caddyfile.example](Caddyfile.example)（对 `/s/*` 关闭访问日志）。
  - **存量主控升级提示**：切换至新版 [compose.yaml](compose.yaml) 前，请在 `/opt/sbctl/.env` 中配置 `SBCTL_TAILSCALE_IP=<主控 Tailscale IPv4>`，将 `trusted_proxies` 收敛为本机回环 `["127.0.0.1", "::1"]`，并确认宿主机防火墙仅允许 `tailscale0` 访问 `18100`、公网仅开放 `443`。
- **生产运维与账号安全闭环**：新增 `/readyz` 与 `/api/v1/system/{health,backup}`、Web 确认 `LEDGER_CHANGED` 账本换代与 TLS 证书到期检测（带 `net.Dialer.Control` 防 SSRF 阻断内网/本机/CGNAT/未指定地址与并发超时）、批量创建用户（`POST /api/v1/users/batch`）、管理员改密/注销其他会话与 RFC 6238 TOTP 两步验证（含 `sbctl reset-totp`、严格单调 `last_step` 防重放、60 秒有界内存短期幂等且不落库敏感秘密、敏感认证接口限流），以及并发同键 `Idempotency-Key` 串行锁与公开订阅防爬虫落盘/日志清洗。
- **多节点性能与数据卫生**：`Worker.Claim`、`ClaimNodeJob` 与 `alertWebhook.step` 改用只读预检 + `AgentHub.WorkSignal` 内存唤醒以消除空闲 SQLite `BEGIN IMMEDIATE` 写锁风暴；`Worker.Reconcile` 增加完整只读发布指纹跳过与磁盘发布目录缺失自愈；`SyncConfigSnapshots` 跳过离线 Agent；`DeleteNode` 清除 `control.db` 残留元数据及 `traffic.db` 运行时临时表并保留历史账本以维持用户累计配额准确；后台自动清理过期 `sessions`、`login_failures`、`idempotency`、`agent_registrations` 与终态 `agent_commands`。
- 配套节点镜像继续使用已验证的 `v1.14.4-sbctl.3`（`ghcr.io/domoxiaojun/sing-box@sha256:08665846f88a6a63dc085ade8e13a420eb1da287b804a9e7292b88f2118082d8`）。

## v0.12.3 正式版与迁移

`v0.12.3` 为核心缺陷与规模化稳定性补丁版，重点解决订阅端 `:ro` 审计写入故障、Agent 并发锁与长写事务竞争、节点同步/停机状态保护、控制历史有界裁剪及管理控制台状态一致性问题；原 `v0.12.2` 标签（Run `47083316530`）因 `Smoke-test candidate runtime` 对宿主机 `docker-proxy` 容器初始化窗口期内的空响应未做轮询重试而提前退出且未执行 `publish`，按不可变标签规则由 `v0.12.3` 补丁版正式发布：

- **订阅审计独立目录与受信任代理还原（P0）**：保留订阅发布目录 `/data/subscriptions` `:ro` 挂载，在 [compose.yaml](compose.yaml) 新增 `/opt/sbctl/data/subscription-access`（`subscriptions` 容器 `10003:10003` 挂载并注入 `SBCTL_ACCESS_DIR=/data/subscription-access` 与 `SBCTL_TRUSTED_PROXIES`，`api` 容器以 `:ro` 无锁读取），`RecordAccess` 异常降级不阻塞 `200` 订阅分发；[sbctl-subscriptions.nginx.conf](sbctl-subscriptions.nginx.conf) 关闭包含原始 token 路径的 Nginx 访问日志并透传 `X-Forwarded-For`。升级现有 Compose 主机时需提前创建宿主机 `/opt/sbctl/data/subscription-access` 并授权属主 `10003:10003`（`chown 10003:10003`）。
- **后端并发与稳定性加固**：`AgentHub` 单节点活跃长轮询取消旧会话、代理鉴权 `authGen` CAS 防脏写与断连释放认领命令、放行超时后延迟回执并限制 `liveSubs`（64）；`Worker` 停机等待 `WaitGroup`、`Reconcile` 拆分为短事务、`syncNodeConfig` 保留已禁用或自动排空节点状态、定期裁剪过期操作/工单/`revocations`/审计；支持超过 `2 MiB` 的 `telemetry.json`（上限 64 MiB）并缓存、主机网卡统计剔除历史全局 `gaps` 污染并与计费时区对齐。
- **前端状态一致性与 CI 升级**：统一处理任意 4xx 释放挂起锁、Live SSE 后台暂停与指数退避重连、共享 `node_jobs` 状态与 401/登出自动清理、兼容数字/布尔 URL 查询参数与超 50 节点分组完整分页；CI 发布流水线启用全量 8 个 Playwright E2E 与 `--read-only` 双模式容器冒烟验证。

- 主控固定镜像引用（`v0.12.3` / `latest`）：`ghcr.io/domoxiaojun/sbctl@sha256:6d2e85239829af9a4f5ec223ccc1d94b07afb54ad290423ce37f3ba59dcba2ac`（GitHub Actions `Release sbctl` Run `47085284830`、`CI` Run `47085283865`、`Compose onboarding` Run `47085283944` 全部通过；匿名 GHCR OCI index 核验含 `linux/amd64` 与 `linux/arm64`）。

## v0.12.1 正式版与迁移

`v0.12.1` 发布主控正式版（同步更新 `v0.12.1` 与 `latest` 双架构 GHCR 镜像、Linux amd64/arm64 静态程序包与 GitHub Release），内置七协议核心矩阵（AnyTLS、TUIC v5、VLESS TLS/Reality+Vision、VMess、Trojan、Hysteria2、Shadowsocks）、五格式纯节点列表订阅、以及授权用户配额闭环（跨节点与替换账本累计、80% 预警、100% 自动禁用与吊销、`quota-reset` 重置）。原 `v0.12.0` 标签因 amd64 浏览器回归测试 `e2e/management.spec.ts` 偶发时序竞态未执行 publish，按不可变标签规则由 `v0.12.1` 补丁版正式发布。

- 主控固定镜像引用（`v0.12.1` / `latest`）：`ghcr.io/domoxiaojun/sbctl@sha256:45f442b9ac3bad76ee47e4ef45e6c7601e8265218fdae87b1dbd90c8b8ff64e2`（GitHub Actions `Release sbctl` Run `47069253500`、`CI` Run `47069252626`、`Compose onboarding` Run `47069252332` 全部通过；匿名 GHCR OCI index 核验含 `linux/amd64` 与 `linux/arm64`）。

1. 确认每个试点节点使用支持七协议统计与受管用户计量的内嵌 Agent 镜像 `v1.14.4-sbctl.3`，固定引用为 `ghcr.io/domoxiaojun/sing-box@sha256:08665846f88a6a63dc085ade8e13a420eb1da287b804a9e7292b88f2118082d8`（GitHub Actions `47064968878` 已验证 linux/amd64 与 linux/arm64）。使用 `v1.14.4-sbctl.2` 的节点缺少受管用户配额统计与七协议扩展字段；仍使用 `v1.14.4-sbctl.1` 的节点继续使用 v0.11.1 主控。

## v0.12.0-rc.2 候选版与迁移

本版单独发布主控。`-rc.N` 标签生成对应版本的双架构镜像、程序包和 GitHub 预发行版。稳定镜像 `latest` 继续指向稳定发行版。

rc.2 修正节点健康状态判定。已登记节点以 60 秒内的 Agent 心跳判断管理通道是否失联，统计过期则显示「需关注」。节点列表和详情分别显示管理通道、统计采样及实时遥测。节点镜像继续使用下方已验证版本。

1. 确认每个试点节点有支持注册、长轮询、回执和遥测的内嵌 Agent 镜像，并将该镜像的固定引用设为 `SING_BOX_IMAGE`。已验证的配套节点版本是 `v1.14.4-sbctl.2`，其固定引用为 `ghcr.io/domoxiaojun/sing-box@sha256:978499b3ac9e0feddc5ca15ef7a665c38a83a918c6c2509cfff7c22ce8276157`。GitHub Actions 已在 amd64 和 arm64 上用该节点镜像验证注册、遥测和检查回执。仍使用 `v1.14.4-sbctl.1` 的节点只有旧统计接口，迁移前继续使用 v0.11.1 主控。
2. 在维护窗口停止旧 API、worker 和 sync 写入，备份主控控制库、流量库、完整数据目录、配置、节点账本和镜像摘要。WAL 数据库须在进程停止后连同已有 `-wal`、`-shm` 文件一并备份，或使用 SQLite 一致性备份。
3. 新 Compose 由 UID 10001 的 API 写入控制、流量、遥测、清单和发布目录。旧流量目录及其文件属 UID 10002，升级前须将流量和遥测目录及现有内容的所有权交给 UID 10001，保留订阅服务 UID 10003 的只读访问。替换 Compose 并停用旧独立 worker 和 sync 服务。通过 `SBCTL_IMAGE` 选择候选版的固定镜像。
4. 为已有节点从详情生成注册码，新节点使用快速登记。核验 Agent 在线、当前配置、流量采样和连接明细后再迁移下一台。新内核生成新账本时，用 `sbctl register-replacement-ledger NODE_ID OLD_LEDGER_ID NEW_LEDGER_ID` 明确关联旧账本，并用 `ledger-history` 核对。生产数据和代理流量的验收须在目标节点进行。

## 旧版主控升级记录（v0.11.x 及更早）

以下操作仅在 Linux 主控执行，本机不运行 Docker。

默认使用 `ghcr.io/domoxiaojun/sbctl:latest`。升级时核对发行回执及 SHA-256，拉取 latest 并记录实际 digest，停止相关写入服务后备份 Compose、现有程序、配置和数据，保留原镜像；无需重新初始化管理员或数据库。若 `/opt/sbctl/.env` 已有旧版本的 `SBCTL_IMAGE`，需要移除该项或改为 `ghcr.io/domoxiaojun/sbctl:latest`，否则它会覆盖 Compose 默认值。需要回退时仍可通过该变量选择指定版本或已记录的 digest。修改标签不会自动更新已运行的容器。

sing-box 的 Compose 默认使用 `ghcr.io/domoxiaojun/sing-box:latest`，可用 `SING_BOX_IMAGE` 覆盖。该标签由 sing-box 独立 CI 在双架构协议和统计检查通过后发布，保留 `sbctl 原生统计 socket`。sbctl 的 guard 和节点 helper 属于宿主工具更新，不在 sing-box 镜像内；内核升级后需重新检查并确认节点绑定的实际镜像 ID，不会通过标签变化自动更新绑定。原始试点的固定 digest、探针脚本和运行快照保留用于历史复现。

从 v0.10.5 升至 v0.10.6 时，先停止 sbctl 节点 worker 并备份节点状态和守卫，再用发行包中的 `guard.sh` 替换节点原 guard，最后替换 `/opt/sbctl/bin/sbctl-node` 并启用新版发布/采集服务。新版 helper 会把旧三行 manifest 迁移为格式 2；旧 guard 无法读取新清单，必须遵守先 guard、后 worker 的顺序。主控也须配套升级，才能读取新配置快照 RPC。保留代理 Compose、模板、探针凭据、节点安全版本、配置观察序号、接管日志和累计账本；单独通过节点管理检查/确认验证绑定。程序升级不直接重建 sing-box。本版本发行不代表已完成真实服务器升级和配置同步验收。

程序故障可以恢复旧程序和旧镜像。若已经执行了授权或撤销，不能用旧数据库/节点安全状态覆盖新记录；安全状态、撤销意图与配置须保持一致后再恢复。

离线部署或需要传输镜像归档时，可手动运行 `export-image.yml`，传入已发布版本。该流程使用 CI 的仓库包权限读取发行回执中的精确 digest，导出 amd64 镜像及 config ID/SHA-256。下载 `deployment-image` 后传至 Linux 主控，核验归档摘要，使用 `docker load` 导入。导入后再次 `docker save`，核对其中配置 JSON 的 SHA-256 与回执中的 config ID 一致；Docker 29 的 containerd 后端可能将本地 OCI manifest digest 作为 image ID，不能直接用该值和 CI 的配置摘要比较。此时 Compose 使用该已验证版本标签，启动指定 `--pull never`；镜像内容与 GHCR 相同。

## 单节点验收

现有验收命令加 `--lifecycle`，使用同一测试身份完成新增、真实代理流量、禁用、重新启用及再次禁用。包含幂等重试、原请求恢复、身份/历史保留、新旧订阅状态和当前授权组预览。测试结束后测试用户禁用，订阅不可读取。

```sh
sbctl acceptance --base-url http://127.0.0.1:18100 \
  --public-url http://127.0.0.1:18101 --origin https://sbctl.example.com \
  --password-file /opt/sbctl/config/admin.initial --group grp_hk \
  --lifecycle --report /opt/sbctl/data/release-acceptance.json
```

节点 verified 回执包含新凭据的 TCP/UDP 实际认证、移除凭据的失败探测与有效凭据对照。只有一台受管节点时，授权预览验证当前组与节点一致；不声称已完成跨节点增减或失联恢复验收。

## v0.11.1 升级

本版使用捆绑自研统计的 sing-box 1.14.4-sbctl.1。生产升级时，从验证回执选择主控和内核的固定镜像摘要。旧试点的回退镜像和工具在对应试点目录保留。

1. 在维护窗口备份主控与节点的 SQLite、配置、Compose、启动守卫和密钥，保留旧镜像摘要。数据库迁移后回退旧程序需使用对应版本的备份，并先核对备份后的授权与撤销记录。
2. 将主控流量目录设为 `10002:10002`、`0750`。新版 Compose 让 API 以补充组 10002 只读挂载该目录，统计同步独占写入。同步进程启动后会将数据库设为 `0640`。
3. 配套更新主控和节点工具。先替换节点 guard，再启动新版 worker。通过「更新绑定」指定新内核固定 digest。接管在受控目录建立专用 Unix socket 挂载，并用实际采集身份检查读取权限。
4. 检查采样和中心同步，确认累计与历史仍可查。验证新建短连接出现在明细中，再验收 AnyTLS／TUIC、订阅和入口退役。节点滚动升级期间旧统计工具仍可提供累计快照。

本版连接明细保存已结束连接，正常采集下按 90 天保留。节点先写本地账本，主控通过 Tailscale 上的受限 SSH 分页补拉。内核缓冲被覆盖时标记连接历史缺口，累计统计独立继续。

主控支持在线创建双库恢复点、离线校验与隔离恢复，运维步骤见[主控备份与隔离恢复](backup.md)。
