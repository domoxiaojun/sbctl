# sbctl 项目管理、开发与更新迭代流程

本流程专为 `sbctl`（单人/小团队 + AI 编码助手协作 + 主控/节点双仓库协同）设计，目标是**低摩擦、单一事实源、自动化门禁、可安全回滚**。

---

## 1. 生命周期总览

```mermaid
flowchart LR
    A["1. 需求/缺陷录入<br/>(Issue / ROADMAP)"] --> B["2. 方案与契约评审<br/>(OpenAPI / 边界)"]
    B --> C["3. 分支开发与本地门禁<br/>(make check-all)"]
    C --> D["4. 合入 main & CI 验证<br/>(CI + Compose Onboarding)"]
    D --> E["5. 版本发布<br/>(make bump + git tag)"]
    E --> F["6. 金丝雀实机验收<br/>(备份 + digest 升级)"]
    F --> G["7. 提升稳定版<br/>(evidence + promote-stable)"]
```

---

## 2. 项目管理规范（需求与排期）

### 2.1 文档单一事实源（SSOT）

每次功能、修复、模块化拆分或层级变化都同步 [架构活地图](ARCHITECTURE.md)、[维护索引](../AGENTS.md) 和 [结构树](STRUCTURE.md) 所列的各受影响模块开发文档。原位修改入口、调用方、依赖与状态归属、失败语义和验证用例。跨模块移动同时核对两端。纯文档勘误无须触发代码变更流程。

单个代码文件最多 **300 个物理行**，包括空行、注释、测试、脚本、工作流、SQL、样式与生成声明。按职责提取模块，避免靠压缩排版过关。新增、删除、移动文件或修改归属后运行 `make map`，提交生成的索引。`make map-check` 检查全库行数、文档链接和变更范围。分支使用 `make map-check BASE=origin/main`。CI 从合并基点核对涉及的文档，评审逐项确认正文准确。详细边界见 [开发门禁](development/delivery.md)。

禁止在多个文档中重复维护版本号、任务清单或历史流水账，各文件职责严格分离：

| 文件 | 唯一职责 | 更新时机 |
| --- | --- | --- |
| [docs/ROADMAP.md](ROADMAP.md) | 跟踪「进行中 / 下个版本 / 待排期」事项 | 规划或开始/完成任务时 |
| [CHANGELOG.md](../CHANGELOG.md) | 记录每个版本面向用户与运维的实际变更 | 合并 PR 更新 `[Unreleased]`，发版时落版本号 |
| [docs/ARCHITECTURE.md](ARCHITECTURE.md) | 描述现行拓扑、数据流与安全边界 | 每次功能、模块或层级变更 |
| [docs/STRUCTURE.md](STRUCTURE.md) | 生成目录、归属与文件链接 | 文件集合或归属变化时 |
| [模块开发文档](development/) | 实现边界、失败处理、测试路径 | 每次对应模块变更 |
| [docs/management.md](management.md) / [ops/controller/README.md](../ops/controller/README.md) | 现行操作与部署手册 | 功能或部署参数变化时 |
| [CLAUDE.md](../CLAUDE.md) | AI 编码助手规范与命令入口 | 工程约定或命令变化时 |

> **历史追溯原则**：已完成任务的细节由 Git 提交历史与 GitHub Release 记录承担，不再往仓库提交大体积截图目录（如原 `docs/qa/`）或超长过程日志（如原 `plan.md`）。

### 2.2 工作项分级
使用 GitHub Issues（配套 `.github/ISSUE_TEMPLATE/`）或 `docs/ROADMAP.md` 跟踪工作项，按四类划分：
- **`feat`（功能迭代）**：新协议、新统计维度、新控制台能力。需先明确是否涉及 API 契约变更、数据库迁移或配套 `sing-box` Agent 镜像升级。
- **`fix`（缺陷修复）**：行为错误、并发竞态、回执异常。必须附带可复现的单测或 E2E 回归用例。
- **`security`（安全加固）**：鉴权、SSRF、限流、加密、依赖漏洞修复。优先合入并走补丁版本快速发布。
- **`chore`（工程维护）**：依赖升级、文档整理、CI/脚本优化、死代码清理。

---

## 3. 日常开发流程

### 3.1 分支与提交约定
- `main` 始终保持可发布状态；日常开发使用短生命周期分支：
  - `feat/<short-slug>`
  - `fix/<short-slug>`
  - `chore/<short-slug>`
  - `release/vX.Y.Z`（可选）
- 提交信息遵循英文 Conventional Commits：`feat:`、`fix:`、`docs:`、`refactor:`、`test:`、`chore:`、`ci:`、`release:`。

### 3.2 契约驱动开发顺序（涉及 API 变更时）
严格按以下顺序修改，避免前后端漂移：
1. **契约先行**：编辑 `contracts/openapi.json`。
2. **后端实现**：更新 `internal/sbctl/` 领域逻辑、`api.go` 和对应 `api_*.go` 路由与数据库迁移（如有表变更，在 `database_migrations.go` 的 `schemaMigrations` 中做向后兼容的增量迁移），补充 Go 单测并校验响应符合 JSON Schema。
3. **前端同步**：在 `web/` 执行 `pnpm api:generate` 更新 `src/api/generated/` 的入口和分域声明。
4. **演示后端与 UI**：同步更新 `web/src/demo/transport.ts` 和对应 `*-routes.ts`（确保 `pnpm dev` 与 E2E 可运行）及页面组件，补充 Vitest / Playwright 用例。
5. **变更记录**：在 `CHANGELOG.md` 的 `[Unreleased]` 节追加 1–2 行简明记录。

### 3.3 提交前本地门禁
合并或提 PR 前，在仓库根目录执行一键自检：

```sh
make check-all
```

该命令依次执行：
1. `make version-check`、`make map-check` 和 `make map-test`
2. `shellcheck`（若本机已安装）+ `scripts/controller-preflight-test.sh` + `scripts/release-gate-test.sh`
3. `make check`（`go vet ./...` + `go test -race ./...`）
4. 前端 `api:check`、`theme:check`、`test`、`lint`、`typecheck`、`build`（含生产包演示代码隔离检查）

涉及前端交互或路由改动时，额外运行浏览器 E2E：

```sh
cd web && pnpm e2e
```

---

## 4. 版本发布与迭代流程

版本号遵循 SemVer：
- `v0.X.0`（Minor）：新增用户可见功能或架构增强
- `v0.X.Y`（Patch）：缺陷修复、安全补丁或构建修复（**已发布 tag 永不移动，发布失败一律发新补丁号**）
- `v0.X.0-rc.N`（Pre-release）：涉及协议变更、大改版或新节点镜像配套时的候选版

### 阶段 A：发版准备（在 `main` 上完成）
1. 同步更新全仓版本号：
   ```sh
   make bump VERSION=v0.15.1
   ```
2. 整理 `CHANGELOG.md`：将 `[Unreleased]` 下的条目归档到 `## [0.15.1] - YYYY-MM-DD`，保留空的 `[Unreleased]`。
3. 更新 `docs/ROADMAP.md`：移除已完成项。
4. 运行 `make check-all` 与 `cd web && pnpm e2e` 全部通过。
5. 提交并推送 `main`（提交信息示例：`release: prepare v0.15.1`）。
6. 在 GitHub Actions 等待该提交 SHA 的 **`CI`** 与 **`Compose onboarding`** 两个工作流全部变绿。

### 阶段 B：构建精确候选版（自动 CI）
确认 `main` 门禁全绿且用户明确确认后，打标签并推送：

```sh
git tag v0.15.1
git push origin v0.15.1
```

推送后自动触发 `.github/workflows/release.yml`：
- 校验 tag 指向的精确 SHA 已通过 `main` 上的 `CI` 与 `Compose onboarding`。
- 在原生 `amd64` / `arm64` runner 上跑测试、构建双架构镜像、执行容器冒烟与旧版备份升级/回退演练。
- 产出精确标签镜像（`ghcr.io/domoxiaojun/sbctl:v0.15.1`）与 GitHub Release（含 `release.json`、`manifest.json`、二进制包与 `.sha256`）。
- **此阶段不会变动 `:latest` 与 GitHub Latest**。

### 阶段 C：实机金丝雀验证（人工确认执行）
1. 从 GitHub Release 下载 `release.json`，记录精确 `image`（`@sha256:...`）与 `agent_image`。
2. 在主控宿主机执行升级前备份演练：
   ```sh
   sudo bash /opt/sbctl/backup-docker.sh --verify
   ```
3. 按 [ops/controller/release.md](../ops/controller/release.md) 将 `.env` 中 `SBCTL_IMAGE` 切换为新 digest 并重启服务。
4. 核验 `/readyz`、`sbctl doctor`、所有受管节点 Agent 在线、采样持续刷新与核心业务（用户订阅/流量分析）正常。放量标准与停机红线见 [docs/operator-quick-reference.md](operator-quick-reference.md)。

### 阶段 D：提升稳定版（人工审批）
1. 复制 `ops/controller/evidence/stable.example.json` 为 `ops/controller/evidence/stable/v0.15.1.json`，如实填写实测项并将 `approved_for_latest` 设为 `true`，合入 `main`。
2. 在 GitHub Actions 手动运行 **`Promote audited sbctl stable release`**（`promote-stable.yml`），同步提升 GHCR `:latest` 与 GitHub Release Latest。

---

## 5. 主控与节点（`sing-box`）双仓库协同规则

`sbctl` 主控与定制 `sing-box` 内嵌 Agent（`domoxiaojun/sing-box`）解耦发布，遵循**主控向后兼容、节点按需灰度**原则：

1. **只升级主控（常规迭代）**：若未变更 Agent 协议或新增内核采集字段，主控可独立发版，无需重启或升级任何节点容器。
2. **联动升级内核（协议/统计扩展）**：
   - 先在 `domoxiaojun/sing-box` 合入改动并发布固定 digest 镜像（如 `v1.14.4-sbctl.7`）。
   - 在本仓库运行 `.github/workflows/fleet-native.yml`（传入节点源码完整 40 位 SHA）完成双端原生联调验收。
   - 更新 `internal/sbctl/node_bootstrap.go` 中的默认配套镜像摘要，确保主控对旧版 Agent 保持优雅降级（不崩溃、不误报零流量）。
   - 生产升级坚持**先主控、后逐台金丝雀节点**，每次只升级一台节点并核对账本连续性。

---

## 6. 定期维护节奏

| 周期 | 检查项 | 执行方式 |
| --- | --- | --- |
| 每次发版前 | 版本号一致、本地全量自检、Changelog 完整 | `make check-all` |
| 每月 / 依赖安全告警 | Go 与前端依赖安全审计与补丁更新 | CI 内建 `govulncheck` + `pnpm audit`，本地按需更新锁文件 |
| 每季度 | 离线恢复演练与主密钥轮换评估、清理长期滞留的死代码/过期文档 | `backup-docker.sh --verify` + 审查 `docs/ROADMAP.md` |
