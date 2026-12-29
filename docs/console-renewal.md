# sbctl 运维控制台：信息架构与验收

这次改版只替换控制台前端。Go 同源静态资源、管理 API、订阅与 Agent 入口、SQLite 数据库及部署方式不变，不添加生产 Node 运行时。

## 入口与导航

| 一级入口 | 页内路径 |
| --- | --- |
| 总览 | 网络状态、可旋转地球、地区实时总况、待办告警与节点费用续费雷达 |
| 节点 | 列表 / 矩阵 / 分流规则模板 → 运行状态／配置与协议（含 6 配置段与可视化分流）／管理任务 |
| 用户 | 用户目录（多维筛选 + 表头全选）→ 用户概况／流量分析（曲线、协议/域名排行与全量连接审计）／访问与交付／审计记录 |
| 流量 | 实时／分钟／历史连接（17 维审计与一键封禁）／用量账本 |
| 告警、记录 | 告警中心、操作记录与全局审计日志 |
| 系统 | 运行状态（含升级、故障转移、离线 IP/ASN 库）／备份与恢复／通知与订阅（含 Telegram 机器人）／账号安全／界面偏好（含简/繁/英语言切换） |

页内工作区能被直接打开、刷新和通过浏览器前进/后退恢复。目录进入详情只携带当前目录筛选和分页；不将这些参数带到其他业务领域。无目录参数的外部深链接按默认列表返回。节点的流量入口直接进入选中该节点的用量账本。路由与子视图参数有明确默认值，未知值不生成新页面。

## Network Atlas 仪表台

- 首屏合并节点健康、地区地球、待办和吞吐，不用卡片墙。真实地区统计可点选，也可用键盘可操作的下拉和列表。无识别坐标的地区仍可查看，不随意定位服务器。
- 总览下方并列展示所有已登记地区的实时总况，不切换或过滤全局仪表台。各地区统计包含该地区全部节点，不受目录分页影响；分别显示节点状态、上下行速率及新鲜/有效采样覆盖。地区以登记代码为准，非标准代码按原配置显示，不依据 IP 猜城市。IP 双库的评估见 [城市级 IP 定位](ip-geolocation-evaluation.md)。
- 底图为 [Natural Earth 1:110m land](https://github.com/nvkelso/natural-earth-vector/blob/v5.1.2/geojson/ne_110m_land.geojson)，[公共领域](https://www.naturalearthdata.com/about/terms-of-use/)。按 2° 网格离线生成；不展示行政边界，点位是地区参考，不是实际服务器坐标。地球旁的刻度环并非传输链路。
- 数据源 SHA-256：`9e0729ee253ca7d7a5c4ae9395fb1902264c5377c52e224d13dd85010e2835d9`。重建：`python3 web/scripts/generate-atlas-land.py <ne_110m_land.geojson> web/src/components/atlas/land-mask.json`。
- Canvas 只在尺寸、数据、视角变化时重绘；视角切换动画约 380 ms，遵守减少动态效果的系统设置。没有外部瓦片、GPU 服务或新的生产运行时；切换列表不创建 Canvas。

## 视觉系统、导航与字体

- 桌面端采用全宽粘性液态玻璃顶栏（自定义几何 S Logo + 工作区胶囊导航 + `⌘K` 快捷搜索 + 简/繁/英语言切换 + 明暗主题切换），移动端自动收敛为可无障碍键盘退出的抽屉导航；所有工作区、登录、菜单和弹窗共享一套蓝灰日/夜色板（`web/src/styles/palette.json`，修改后运行 `pnpm --dir web theme:generate`）。
- 界面字体优先使用系统无衬线栈（`SF Pro Display` / `SF Pro Text` / `PingFang SC` / `Microsoft YaHei`），并保留同源加载的 [霞鹜 975 圆体 SC](https://github.com/lxgw/975Yuan/tree/37b753f408b25d3ab3d25cbddb5dd9dacca0289a/TTF) 与 [Nunito](https://github.com/google/fonts/tree/99c71a05dd6b9e1224bd42d3ecef52ad91f72f65/ofl/nunito) WOFF2 子集作为无系统 CJK 字体环境（如 Linux 浏览器）的回退；技术标识保留等宽字体。两份 OFL 随包放在 `web/public/licenses/`。
- 更新界面文案后可运行 `python3 web/scripts/subset-console-fonts.py <字体目录>` 重建静态字体。输入为上述两个版本的 `LXGW975YuanSC-400W.ttf`、`LXGW975YuanSC-500W.ttf` 和 `Nunito[wght].ttf`。脚本仅供维护使用，常规构建和部署不需要 Python 或下载字体。
- 主题偏好展示真实色板。明暗切换只改变显示，不修改数据、时区或运行配置。

## 实现边界

- React、TypeScript、Vite、TanStack Router / Query 继续使用。OpenAPI 类型、会话和防重放流程、SSE、请求幂等键、内核与 Agent 协议不改。
- Ant Design 6 提供导航抽屉、业务表格和主要展示组件。现有需要严格焦点或确认语义的低层交互组件按需保留，并使用同一套品牌、语义颜色与间距，不照搬后台模板。
- 浏览器宽度及内容区宽度共同决定列表展示；手机保留业务列中的状态、选择和关键操作，不把宽表格强塞进页面。
- 按服务端回执区分待处理、执行中、部分完成和已验证。缓存快照、采样中断、未采到数据不冒充正常或零用量。

## 上线前检查

```sh
pnpm --dir web api:check
pnpm --dir web lint
pnpm --dir web test
pnpm --dir web build
pnpm --dir web e2e
```

浏览器用例使用合成数据，重点检查 375px / 1440px 首屏、键盘导航、日夜主题、原筛选返回、直接链接、访问凭据默认遮罩、告警与回执状态以及生产包不含演示数据。浏览器通过不代表已在真实控制器容器或 VPS 上部署；生产验收仍需要验证当前候选镜像、真实备份恢复和双节点重连。
