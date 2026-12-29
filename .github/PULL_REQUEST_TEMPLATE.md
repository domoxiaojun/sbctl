## 变更概述

<!-- 简述本次改动的目的、背景和核心变化 -->

## 变更类型

- [ ] `feat` 新功能
- [ ] `fix` 缺陷修复
- [ ] `security` 安全加固
- [ ] `refactor` / `chore` 重构或工程维护
- [ ] `docs` 文档更新
- [ ] `release` 版本准备

## 影响面核对

- [ ] 每个代码文件不超过 300 行。功能、层级或模块变更已同步 `docs/ARCHITECTURE.md`、`AGENTS.md` 及 `docs/development/` 中对应文档，明确调用链、失败语义和验证方法。
- [ ] 文件增删、移动或归属变化后已运行 `make map` 并提交 `docs/STRUCTURE.md`，`make map-check` 通过。

- [ ] 是否修改 `contracts/openapi.json`？（若是，已同步 Go handler、`pnpm api:generate` 与 `web/src/demo/` 对应路由和夹具）
- [ ] 是否涉及 SQLite schema 变更？（若是，已在 `database_migrations.go` 编写向后兼容的增量迁移并补充回归测试）
- [ ] 是否需要升级配套 `sing-box` Agent 镜像？（若是，说明旧版 Agent 降级行为与配套版本）
- [ ] 是否更新了 `CHANGELOG.md` 的 `[Unreleased]` 及相关使用文档？
- [ ] 确认未在公开代码/文档/测试夹具中写入真实服务器主机名、域名、IP、密码或令牌。

## 本地验证

- [ ] `make check-all`（Go + Web + 脚本 + 版本一致性）通过
- [ ] 涉及前端页面或交互时，已运行 `cd web && pnpm e2e` 通过
