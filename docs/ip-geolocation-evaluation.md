# sbctl 城市级 IP 定位：建议边界与验收

## 先分清两种位置

- **节点位置**：以管理员登记地区和 VPS 机房信息为准。IP 库可以给安装表单提示，但不自动覆盖登记城市、不改变节点分组或告警归属。代理、Anycast、CDN 或路由出口可能指向其他城市。
- **连接 IP 归属**：适合离线查询后显示国家、省州、城市（有足够精度时）。它描述公网 IP 的可能归属，不是用户住址；不拿它做访问控制、审计事实或自动改路由。

## 数据候选

| 用途 | 优先候选 | 使用前确认 |
| --- | --- | --- |
| 中国大陆 | [IPIP IPDB 地级市版本](https://www.ipip.net/product/ip.html) | IPIP 分别提供 [IPv4](https://www.ipip.net/product/ip.html) 和 [IPv6](https://www.ipip.net/product/ipv6.html) 离线地级市版；也可在购买两种授权后用合并 IPDB。实测命中率、更新频率和授权范围需单独核对。 |
| 国际及海外出口 | [MaxMind GeoIP City](https://www.maxmind.com/en/geoip-databases) | 可在服务器读本地 MMDB，支持 IPv4/IPv6；有城市、近似坐标与精度半径。若先免费验证，可用 [GeoLite City](https://www.maxmind.com/en/geolite-free-ip-geolocation-data)，不要视为同等准确。 |
| 国内免费试跑 | [ip2region](https://github.com/lionsoul2014/ip2region) | 有 IPv4/IPv6 xdb。项目建议高准确性、频繁更新的场景考虑商业数据；用已知地址抽样，不把“给出一个城市”等同于“命中”。 |

[MaxMind 的实际命中比较工具](https://www.maxmind.com/en/geoip-accuracy-comparison)按国家、网络类型、地址族和半径显示结果。手机漫游、代理、VPN、动态地址和机房调拨都可能让城市信息偏离；没有足够精度时只显示省州、国家或“未知”。

## 真正接入时

1. 控制器只读打开各自有授权的本地数据库，运行查询时不把连接 IP 传给第三方。部署者挂载数据文件；不将数据和密钥打进公开镜像或源码。分别核对服务内展示与对外再分发的授权，例如 [MaxMind 展示许可说明](https://support.maxmind.com/knowledge-base/articles/sell-and-display-data-from-geoip-databases)。
2. 由全球库或可信网络记录先定国家/地区，确定中国大陆的公网地址才优先查国内库；国外遵循全球库。两库冲突时不拼凑城市。私有地址、网状组网地址、文档测试地址及其他非公网目的不得显示城市。
3. 保存数据来源、版本日期和可用精度。用已确认机房/运营商城市的样本分别测 IPv4/IPv6，记录城市命中、只有省州及未知比例；不能只测地址库自己返回的城市。运营商、机房、移动网络和 VPN 分开统计。
4. 更新流程先校验新库、抽样通过后替换；失败继续使用旧库并标记日期。城市查看和手填位置分开，缺库不影响控制器、订阅和节点通信。

## sbctl 接入与部署

连接明细已支持服务器本地读取，可独立配置以下路径；不传输 IP、不中途做 DNS 查询，不参与路由、节点地区或历史计量：

```toml
ip_geo_world_mmdb = "/data/ip-geo/GeoIP2-City.mmdb"
ip_geo_china_ipv4_ipdb = "/data/ip-geo/city.ipv4.ipdb"
ip_geo_china_ipv6_ipdb = "/data/ip-geo/city.ipv6.ipdb"
```

- 全球使用 **MaxMind GeoIP2-City / GeoLite2-City / GeoIP2-Country / GeoLite2-Country / GeoIP2-Enterprise 或 DB-IP City/Country Lite 的双栈 MMDB**（同时兼容社区常见的 `Country.mmdb`）。国内使用 **IPIP IPDB**，可以分成 IPv4 和 IPv6 两份，也可以将两个配置指向同一份已授权的双栈 IPDB（内存中只加载一次）。分别列出三个加载状态；IPv4 文件挂到 IPv6 配置会被识别为不符。没有库、打不开或格式不符，不阻断连接列表。
- 单机 Compose 将授权文件放在 `$SBCTL_ROOT/data/ip-geo`（可改用 `SBCTL_IP_GEO_DIR`），容器内配置写上述路径。追加 `-f ops/controller/compose.ip-geolocation.yaml` 到现有 `docker compose -f ops/controller/compose.yaml` 命令，并沿用现有部署参数。覆盖文件只给 API 挂载只读目录；不要把授权文件存入仓库、镜像或公开附件。先检查 `docker compose … config`，再重建 API 容器，不必重启订阅容器或节点。
- 更新用供应商的授权渠道下载到同目录临时文件，留一份上版，校验后以原子重命名替换，不要原地覆盖运行中的 MMDB；随后点击控制台「热重载 IP 库」即可免重启生效，并在设置页查看加载状态与即时查询结果。错误时回退文件再重载。订阅、流量账本、Agent 协议和备份数据不依赖这些文件；恢复后的库文件仍需单独挂载。
- 已确认的非中国大陆归属不会交给国内库覆盖；确认为中国大陆或全球库查无归属时，允许有效的大陆 IPDB 记录补充。不会把两份记录拼接成一处地址。MaxMind Anycast 或仅含 `RegisteredCountry` 的记录只展示国家/地区而不编造城市；参考半径大于 100 km 或未知时不显示城市；IPIP 给出的城市显示为估计和来源，不暗示它有 MaxMind 的半径字段。缺少城市则只显示已有上级区域。仅查已返回的连接明细页，且同页相同 IP 只查一次。

本轮未部署商业库、开账号、购买许可证或提交任何 IP 样本给供应商。测试库仅用于确认解析和优先级，不是实际准确率证明。
