# 构建、部署与验证

## 活地图的维护闭环

1. 从 [结构树](../STRUCTURE.md) 查文件归属。每次功能、层级、拆分、移动或删除，同批修改 [架构](../ARCHITECTURE.md)、[维护索引](../../AGENTS.md) 和涉及的模块开发文档。写清入口、上下游、持久状态、失败或恢复方式及验证。用户可见变化同步管理手册。
2. [project-map.mjs](../../scripts/project-map.mjs) 按目录和业务文件名分配模块。新增业务域时增加规则、文档和 [归属用例](../../scripts/project-map.test.mjs)。跨域移动同时更新原域和目标域。用 `make map` 重新生成结构树，人工维护的文档不会被覆盖。
3. [check-map.mjs](../../scripts/check-map.mjs) 比较整个工作区与 HEAD，包含暂存、未暂存、删除和 Git 未忽略的新文件。指定 BASE 时从共同祖先比较。没有 Git 的源码归档仍校验行数、索引和链接。检查不能判断文字是否完整描述了每个子功能，评审需逐项核实。
4. `make line-check` 逐文件计物理行，包含注释、空行、末行没有换行的情况。单文件上限 300 行，覆盖生产代码、测试、脚本、工作流、SQL、样式和生成声明。JSON 数据、锁文件、校验和、文档、许可与二进制资源仍在索引中。不可用压缩排版、删除注释或手改生成文件规避限制。

## 交付路径

| 场景 | 入口与失败定位 |
|---|---|
| 日常检查 | [Makefile](../../Makefile) 的 check-all 执行脚本、Go 竞态、前端契约、单测、Lint、类型和生产构建。CI 用 [ci.yml](../../.github/workflows/ci.yml) 另外检查浏览器和真实 HTTP 生命周期 |
| 模拟节点 | 构建临时主控后运行 [http-lifecycle-smoke.mjs](../../scripts/http-lifecycle-smoke.mjs)。http-services 管理子进程，synthetic-agent 实现节点回执。可选 `--browser` 验证生产 UI，`SBCTL_E2E_CHROME=1` 使用已安装的 Chrome |
| 真实进程 | 相邻 sing-box 工作树可用时运行 [native-fleet-smoke.mjs](../../scripts/native-fleet-smoke.mjs)。fleet-runtime 管理本地端口、转发与进程，[入口发现用例](../../scripts/verify-inbound-discovery.mjs) 核对授权边界，后续场景检查重启、断连、回填和撤销 |
| 版本与镜像 | [版本脚本](../../scripts/bump-version.sh) 读 [common.go](../../internal/sbctl/common.go)，校验演示版本与系统契约。候选镜像由 [发布工作流](../../.github/workflows/release.yml) 调用 [运行时检查](../../scripts/candidate-smoke.sh)。任一验收失败停止发布，稳定版提升单独审批 |

部署参数、备份与恢复操作以 [运维入口](../../ops/controller/README.md) 和 [发布说明](../../ops/controller/release.md) 为准。

[结构树](../STRUCTURE.md) · [系统架构](../ARCHITECTURE.md) · [修改与验收](../WORKFLOW.md)
