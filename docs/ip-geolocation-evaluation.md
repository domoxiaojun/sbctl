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
ip_geo_asn_mmdb = "/data/ip-geo/GeoLite2-ASN.mmdb"
ip_geo_china_ipv4_ipdb = "/data/ip-geo/city.ipv4.ipdb"
ip_geo_china_ipv6_ipdb = "/data/ip-geo/city.ipv6.ipdb"
```

- **四槽高精度离线引擎**：
  - **全球高精度城市/企业库 (`world`)**：优先使用 **MaxMind GeoIP2-Enterprise / GeoIP2-City / GeoLite2-City**、**DB-IP City / Location-ISP** 或 **IPinfo Core / City** 双栈 MMDB（输出国家、省州、城市，企业版与 IPinfo 同时输出 ASN/ISP；DB-IP 城市库无 `accuracy_radius` 字段时直接保留城市；MaxMind 仍坚守参考半径 ≤100 km 才展示城市）。虽仍兼容社区 `Country.mmdb`，但界面会明确标记「仅国家·非高精」并提醒升级高精度城市库。
  - **全球双栈 ASN / 运营商 / 机房库 (`asn`)**：支持 **MaxMind GeoLite2-ASN / GeoIP2-ISP / GeoIP2-Enterprise**、**DB-IP ASN / ISP** 与 **IPinfo ASN / Core / Lite** 双栈 MMDB，为境内外所有公网 IPv4/IPv6 统一标注 `AS 号`、`组织/云厂商/CDN` 与 `ISP`。
  - **国内高精度 IPv4 / IPv6 IPDB (`china_ipv4` / `china_ipv6`)**：提取国家、省、地级市、**区县 (`district`)** 与 **运营商 (`isp`)**，支持双栈单库同时复用（内存中只加载一次）。
- **免 SSH 控制台一键拉取与定时更新**：可在「系统与安全 → 运行状态 → 高精度离线 IP 归属地与 ASN 情报库」直接选择「免 Key 高精全套」「官方 DB-IP 海外高细度全套」「MaxMind 官方商业/免费 Key」或「IPinfo / DB-IP / IPIP 商业直链」，一键下载至控制器持久化目录（支持 `.mmdb` / `.gz` / `.tar.gz` / `.ipdb` 自动解压、256 MiB 上限防炸弹、先解析校验再原子替换、失败不覆盖旧库），并可开启每 1–30 天自动巡检更新；**运行期仍 100% 本地内存查询，绝不外发连接 IP**。
- **手动挂载（可选）**：如偏好只读卷手动管理，可将授权文件放入 `$SBCTL_ROOT/data/ip-geo` 并追加 `-f ops/controller/compose.ip-geolocation.yaml`，更新文件后点击控制台「热重载」免重启生效。
- 已确认的非中国大陆归属不会交给国内库覆盖；确认为中国大陆或全球库查无归属时，允许有效的大陆 IPDB 记录补充；ASN/运营商与地理位置正交融合，绝不把两库城市拼凑成一处地址。MaxMind/IPinfo 的 Anycast 或仅含 `RegisteredCountry` 记录严格只展示国家/地区与 ASN 组织、绝不编造城市。

本轮未部署商业库、开账号、购买许可证或提交任何 IP 样本给供应商。测试库仅用于确认解析和优先级，不是实际准确率证明。
