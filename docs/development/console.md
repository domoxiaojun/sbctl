# 控制台框架与交互

## 分层入口

| 层 | 维护范围 |
|---|---|
| 启动与路由 | [main.tsx](../../web/src/main.tsx) 和 [router.tsx](../../web/src/router.tsx) 组装应用、懒加载和搜索参数校验。[routes/shell.tsx](../../web/src/routes/shell.tsx) 处理登录状态、退出和工作区清理 |
| 导航 | [components/business/console-navigation.tsx](../../web/src/components/business/console-navigation.tsx) 共用品牌、面包屑及桌面与抽屉导航。[hooks/use-command-search.ts](../../web/src/hooks/use-command-search.ts) 合并首页和远程结果，[components/business/command-palette.tsx](../../web/src/components/business/command-palette.tsx) 处理键盘和动作 |
| 页面 | routes 选择数据与 URL 状态，components/business 负责交互。节点、授权、流量分别查 [节点](nodes.md)、[用户](access.md)、[流量](traffic.md) |
| 共享交互 | [components/business/data-table.tsx](../../web/src/components/business/data-table.tsx) 过滤交互控件和 Portal 事件，[components/business/data-state.tsx](../../web/src/components/business/data-state.tsx) 区分加载、失败和空结果。组件库优先使用现有 Ant Design 与项目组件 |
| 主题和地图 | [首屏主题](../../web/public/theme-init.js) 与 [lib/theme.tsx](../../web/src/lib/theme.tsx) 保持一致。修改 [调色板](../../web/src/styles/palette.json) 后执行 pnpm theme:generate。地图占位不能当作真实画布 |

## 修改检查

- 刷新、深链接及浏览器后退后，查询条件和选中对象应相符。新的页面筛选同时检查移动端、键盘焦点、空态和错误重试。
- 登录失效经 [统一客户端](api.md) 通知工作区。切换用户或节点后不得沿用上一对象的草稿。异步动作核对请求编号，回执不明时保留恢复入口。
- 图表、表格、快速抽屉使用同一统计口径。IP 地址注明归属、私网或无法定位。未测量的速率与延迟不能渲染成零。

## 验证

执行 `make web-check`，浏览器检查 console、console-navigation、console-theme-system、console-viewport、console-recovery、managed-workspace。只在显式设置 SBCTL_CAPTURE_CONSOLE=1 时保存截图。

[结构树](../STRUCTURE.md) · [系统架构](../ARCHITECTURE.md) · [修改与验收](../WORKFLOW.md)
