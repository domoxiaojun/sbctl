# 发布、升级与回退手册

源码仓库为 `domoxiaojun/sbctl`，主控镜像为 `ghcr.io/domoxiaojun/sbctl`（双架构 `linux/amd64`、`linux/arm64`，公开匿名拉取）。代理内核 `ghcr.io/domoxiaojun/sing-box` 单独发布，不随主控升级自动变更。历史版本变更记录统一见 [CHANGELOG.md](../../CHANGELOG.md)。

## 1. 发行候选版（精确版本标签）

1. **同步版本号与变更日志**：使用 `make bump VERSION=vX.Y.Z` 同步全仓版本并更新 `CHANGELOG.md`，运行 `make check-all` 通过后合并至 `main`。
2. **等待主干门禁全绿**：确认目标提交 SHA 在 `main` 上的 `CI` 与 `Compose onboarding` 两个工作流全部成功。
3. **推送不可变标签**：推送 `vX.Y.Z`（或预发行 `vX.Y.Z-rc.N`）触发 [Release sbctl](../../.github/workflows/release.yml)：
   - 在原生 amd64 / arm64 runner 上执行 `make check`、前端全检、amd64 Playwright E2E、双架构容器冒烟与 v0.13.5 备份升级/回退演练。
   - 核对双平台摘要并发布多架构精确标签镜像（`ghcr.io/domoxiaojun/sbctl:vX.Y.Z`），同时创建 GitHub Release，产出双架构静态程序包、`.sha256`、`manifest.json` 与 `release.json`（含 `commit`、`image`、`agent_image` 与 `runs` 追溯 ID）。
   - **Latest 指针策略**：正式版标签（`vX.Y.Z`，非 `*-rc.*`）在完成前向版本校验后，自动同步更新 GHCR `:latest` 与 GitHub Release `Latest`；预发行版（`vX.Y.Z-rc.N`）标记为 pre-release 且不改动 `:latest`。已发布标签永不移动；构建失败或摘要不符时必须递增补丁号重发。

本地可运行 `bash scripts/release-gate-test.sh` 离线验证发布守卫逻辑。

## 2. 稳定标签提升（人工审批）

仅在隔离环境与金丝雀节点针对**同一提交、同一主控镜像与配套节点镜像**完成验证后，才将正式版（非 RC）提升为 `latest`：

1. **准备审批证据**：复制 [stable.example.json](evidence/stable.example.json) 为 `ops/controller/evidence/stable/vX.Y.Z.json`，填入核对过的 `version`、`commit`、`image`、`agent_image`、`previous_latest`（旧 `:latest` 摘要）与实测项（仅实测通过项填 `passed`，禁止伪造，严禁包含密钥、真实域名或日志）。评审通过后将 `approved_for_latest` 设为 `true` 并合并到 `main`。
2. **触发提升工作流**：从 `main` 手动运行 [Promote audited sbctl stable release](../../.github/workflows/promote-stable.yml)，输入与证据一致的版本、提交 SHA、候选摘要与旧 `latest` 并勾选确认。工作流会交叉校验 Git tag、证据文件、Release 清单、配套节点摘要与仓库实际索引，旧指针发生偏移或版本倒退时自动拒绝。
3. **部分成功处理**：GHCR 与 GitHub Release 非原子更新；若 GHCR 已提升而 GitHub 未确认，在输入与证据不变时使用**相同输入**重新运行补齐，不自动回滚。

## 3. 生产单主控升级与回退

1. **核对发行资产**：下载目标版本 `release.json`，核对 `version`、`commit`、`image` 与配套 `agent_image`；主控与节点分开升级，`latest` 不作为回退点。
2. **备份与恢复演练**：在维护窗口前运行 [`sudo bash /opt/sbctl/backup-docker.sh --verify`](backup.md)，独立保管主密钥、旧版 `.env`、`compose.yaml`、配置与旧镜像摘要。**演练未通过则中止升级。**
3. **切换精确摘要**：
   - 将 `/opt/sbctl/.env` 中 `SBCTL_IMAGE` 更新为 `release.json` 的 `ghcr.io/domoxiaojun/sbctl@sha256:...`（清除 shell 中的同名临时覆盖）。
   - 执行 `docker compose config --images` 核对两个服务均指向目标摘要，再执行 `docker compose pull`。
   - 停止原服务后启动新容器（`docker compose down && docker compose up -d`），避免新旧进程并行挂载可写 SQLite 库。
4. **上线核验**：
   - 检查 `/readyz`、`/healthz`、`docker compose exec -T api /opt/sbctl/bin/sbctl doctor` 与版本号。
   - 核对所有在线节点 Agent 状态、新采样时间戳、只读检查回执与账本连续性。
   - 如需执行自动化闭环校验，在专用测试组运行 `sbctl acceptance --lifecycle`（读法见 [运维速查](../../docs/operator-quick-reference.md)）。
5. **应急回退**：
   - 先停止候选主控容器，**不要直接用旧镜像打开已执行过 schema 迁移的数据库**。
   - 按 [主控备份与隔离恢复](backup.md) 使用升级前已验证的恢复点与旧镜像摘要恢复状态；对外放量前必须核对恢复点之后发生过的禁用、撤销与订阅变更。

## 4. 离线镜像导出

无公网拉取环境可手动运行 [Export verified deployment image](../../.github/workflows/export-image.yml)，传入已发布 `version` 导出经过 `release.json` 摘要核验的 `amd64` 镜像归档；传至目标主机执行 `docker load` 后以 `docker compose up -d --pull never` 启动。
