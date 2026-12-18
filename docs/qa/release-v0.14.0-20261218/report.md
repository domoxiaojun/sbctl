# sbctl v0.14.0 发布与三机部署记录

2026-12-18。发布提交 `8cf377d72ae47429acd2b9b6ff7a9c1b5a99a16c`，版本 `v0.14.0`。

## 发布回执

- CI：run `50252475453` success
- Compose onboarding：run `50252475452` success
- Release sbctl：run `50257084768` success
- 主控镜像：`ghcr.io/domoxiaojun/sbctl@sha256:6374266e7cdfb735ecc3bece846741f3bf5b78791d9fbce677b00f41e6085268`
- 配套节点镜像：`ghcr.io/domoxiaojun/sing-box@sha256:447a2cd35383a146e827c9351e7ced06ec60679cca030e5d609c7966da0a9508`（`v1.14.4-sbctl.6`）

## 本地校验

`make test`、`make check`（`go vet` + `go test -race`）、`pnpm test`（11 文件 65 项）、`pnpm typecheck`、`pnpm lint`（0 error）、`pnpm build` 与 `pnpm api:check` 全部通过；构建保留 4 条既有 Fast Refresh 警告。

## 部署与验收

- **ovhus 主控**：升级前 `backup-docker.sh --verify` 通过，备份 `sbctl-20261218T075949Z-2448625935` 通过隔离 restore + doctor 演练；`.env` 固定新镜像摘要后重建 api/subscriptions。`/readyz` 返回 ready、`/healthz` 返回 ok、`sbctl doctor` 与 `sbctl version` 均为 `0.14.0`；站点 `https://sbctl.domob.org/` 返回 200，`/s/not-a-token/surge.conf` 返回 404。
- **yxvmhk 节点**：保持 `v1.14.4-sbctl.6`，容器运行正常。
- **stonehk 节点**：按用户确认更新 known_hosts 指纹后，备份 `/etc/sing-box`、配置和 `/var/lib/sing-box` 状态卷，由 `v1.14.4-sbctl.2` 升级到 `v1.14.4-sbctl.6`；容器运行正常。
- **Agent 对账**：控制库 `agents` 表显示 `yxvmhk` 与 `stonehk` 均为 `online`、版本 `1.14.4-sbctl.6`；遥测文件持续刷新，主控节点数为 2。
