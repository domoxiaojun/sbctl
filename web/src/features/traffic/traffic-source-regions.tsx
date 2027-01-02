import { useMemo, useState } from 'react'
import { Segmented, Tag } from 'antd'
import {
  ChevronDown, ChevronRight, Download, Filter, Globe, MapPin, Radar, Search, User, X,
} from '@/shared/ui/icons'
import { Input } from '@/shared/ui/input'
import { formatBytes } from '@/shared/lib/format'
import { formatUserRefsCompact, formatUserRefsFull, resolveUserDisplay } from '@/shared/lib/connection-analysis'
import { downloadTrafficCsv, type TrafficFilters } from '@/shared/lib/traffic'
import {
  aggregateRegionsByCountry,
  regionTotalBytes,
  sourceIpRegionsCsv,
  type SourceRegionStat,
} from '@/shared/lib/source-ip-regions'

type GroupMode = 'province' | 'country'
type SortMode = 'unique_ips' | 'bytes' | 'connections'

export function TrafficSourceRegionsPanel({
  regions = [],
  rangeFrom,
  rangeTo,
  activeSourceCountry,
  userNames,
  onFilter,
  onInspectSourceIp,
}: {
  regions?: SourceRegionStat[]
  rangeFrom?: string
  rangeTo?: string
  activeSourceCountry?: string
  userNames?: ReadonlyMap<string, string>
  onFilter: (patch: TrafficFilters) => void
  onInspectSourceIp: (ip: string) => void
}) {
  const [groupMode, setGroupMode] = useState<GroupMode>('province')
  const [sortMode, setSortMode] = useState<SortMode>('unique_ips')
  const [keyword, setKeyword] = useState('')
  const [expandedKeys, setExpandedKeys] = useState<Record<string, boolean>>({})

  const grouped = useMemo(
    () => (groupMode === 'country' ? aggregateRegionsByCountry(regions) : regions),
    [groupMode, regions],
  )

  const summary = useMemo(() => {
    let totalUniqueIps = 0
    let totalIpv4 = 0
    let totalIpv6 = 0
    let totalCities = 0
    let totalConns = 0
    let totalBytes = 0n
    for (const r of grouped) {
      totalUniqueIps += r.unique_ips
      totalIpv4 += r.ipv4_ips
      totalIpv6 += r.ipv6_ips
      totalCities += r.cities.length
      totalConns += r.connections
      totalBytes += regionTotalBytes(r)
    }
    const topByIps = grouped.reduce<SourceRegionStat | null>(
      (best, cur) => (!best || cur.unique_ips > best.unique_ips ? cur : best),
      null,
    )
    return { totalUniqueIps, totalIpv4, totalIpv6, totalCities, totalConns, totalBytes, topByIps }
  }, [grouped])

  const visible = useMemo(() => {
    const q = keyword.trim().toLowerCase()
    const list = q
      ? grouped.filter(r =>
        r.label.toLowerCase().includes(q) ||
        r.country_code.toLowerCase().includes(q) ||
        (r.subdivision ?? '').toLowerCase().includes(q) ||
        r.cities.some(c => c.label.toLowerCase().includes(q)) ||
        r.top_ips.some(it => {
          const uText = formatUserRefsFull(it.users, it.user_count, userNames)
          const uIds = it.users?.map(u => u.id).join(' ') ?? ''
          return it.ip.toLowerCase().includes(q) ||
            (it.location ?? '').toLowerCase().includes(q) ||
            uText.toLowerCase().includes(q) ||
            uIds.toLowerCase().includes(q)
        }),
      )
      : [...grouped]

    list.sort((a, b) => {
      if (sortMode === 'bytes') {
        const ba = regionTotalBytes(a)
        const bb = regionTotalBytes(b)
        if (bb !== ba) return bb > ba ? 1 : -1
      } else if (sortMode === 'connections') {
        if (b.connections !== a.connections) return b.connections - a.connections
      }
      if (b.unique_ips !== a.unique_ips) return b.unique_ips - a.unique_ips
      const ba = regionTotalBytes(a)
      const bb = regionTotalBytes(b)
      if (bb !== ba) return bb > ba ? 1 : -1
      return b.connections - a.connections
    })
    return list
  }, [grouped, keyword, sortMode, userNames])

  const maxMetricValue = useMemo(() => {
    if (!visible.length) return 1
    if (sortMode === 'bytes') {
      const top = visible.reduce((m, r) => {
        const v = regionTotalBytes(r)
        return v > m ? v : m
      }, 0n)
      return top > 0n ? Number(top) : 1
    }
    if (sortMode === 'connections') {
      return Math.max(1, ...visible.map(r => r.connections))
    }
    return Math.max(1, ...visible.map(r => r.unique_ips))
  }, [visible, sortMode])

  const toggleExpand = (key: string) => {
    setExpandedKeys(prev => ({ ...prev, [key]: !prev[key] }))
  }

  if (!regions.length) {
    return (
      <div className="flex flex-col items-center justify-center gap-2 py-10 text-center">
        <MapPin size={20} className="text-muted-foreground/60" />
        <p className="text-sm font-medium text-foreground">当前时段暂无来源地区统计</p>
        <p className="max-w-md text-xs text-muted-foreground">
          请确认已产生带来源 IP 的历史连接，并在「系统设置 → 运行状态 → 离线 IP 归属地库」完成数据库加载以获得省 / 市 / 区县级统计。
        </p>
      </div>
    )
  }

  const topShare = summary.totalUniqueIps > 0 && summary.topByIps
    ? ((summary.topByIps.unique_ips / summary.totalUniqueIps) * 100).toFixed(1)
    : '0.0'

  return (
    <div className="space-y-3.5" aria-label="来源地区分布统计">
      {/* Compact 4-card regional overview */}
      <div className="grid grid-cols-2 gap-2.5 lg:grid-cols-4">
        <div className="kpi-tile px-3 py-2.5 sm:px-3.5" data-accent="primary">
          <div className="text-[11px] text-muted-foreground">独立来源 IP 总数</div>
          <div className="mt-1 flex flex-wrap items-baseline gap-x-2 gap-y-0.5 tabular-nums">
            <span className="text-lg font-bold text-foreground">{summary.totalUniqueIps.toLocaleString()}</span>
            <span className="text-[11px] text-muted-foreground">
              IPv4 {summary.totalIpv4.toLocaleString()} · IPv6 {summary.totalIpv6.toLocaleString()}
            </span>
          </div>
        </div>

        <div className="kpi-tile px-3 py-2.5 sm:px-3.5" data-accent="cyan">
          <div className="text-[11px] text-muted-foreground">
            {groupMode === 'province' ? '覆盖地区（省 / 国家）' : '覆盖国家 / 地区'}
          </div>
          <div className="mt-1 flex flex-wrap items-baseline gap-x-2 gap-y-0.5 tabular-nums">
            <span className="text-lg font-bold text-foreground">{grouped.length.toLocaleString()}</span>
            <span className="text-[11px] text-muted-foreground">
              {groupMode === 'province' ? `细分 ${summary.totalCities.toLocaleString()} 个城市/区县` : `细分 ${summary.totalCities.toLocaleString()} 个下级区域`}
            </span>
          </div>
        </div>

        <div className="kpi-tile px-3 py-2.5 sm:px-3.5" data-accent="emerald">
          <div className="text-[11px] text-muted-foreground">独立 IP 最集中地区</div>
          <div className="mt-1 space-y-0.5">
            <div className="truncate text-sm font-bold text-foreground" title={summary.topByIps?.label}>
              {summary.topByIps?.label ?? '—'}
            </div>
            {summary.topByIps && (
              <div className="text-xs font-semibold text-primary tabular-nums">
                {summary.topByIps.unique_ips.toLocaleString()} IP ({topShare}%)
              </div>
            )}
          </div>
        </div>

        <div className="kpi-tile px-3 py-2.5 sm:px-3.5" data-accent="slate">
          <div className="text-[11px] text-muted-foreground">已归属总流量 / 连接</div>
          <div className="mt-1 flex flex-wrap items-baseline gap-x-2 gap-y-0.5 tabular-nums">
            <span className="text-base font-bold text-foreground">{formatBytes(summary.totalBytes.toString())}</span>
            <span className="text-[11px] text-muted-foreground">{summary.totalConns.toLocaleString()} 条</span>
          </div>
        </div>
      </div>

      {/* Controls */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <Segmented
            size="small"
            aria-label="地区汇总粒度"
            value={groupMode}
            onChange={v => {
              setGroupMode(v as GroupMode)
              setExpandedKeys({})
            }}
            options={[
              { value: 'province', label: '国内按省细分' },
              { value: 'country', label: '按国家汇总' },
            ]}
          />
          <Segmented
            size="small"
            aria-label="地区排序指标"
            value={sortMode}
            onChange={v => setSortMode(v as SortMode)}
            options={[
              { value: 'unique_ips', label: '按独立 IP 数' },
              { value: 'bytes', label: '按总流量' },
              { value: 'connections', label: '按连接数' },
            ]}
          />
        </div>

        <div className="flex w-full items-center gap-2 sm:w-auto">
          <div className="relative min-w-0 flex-1 sm:flex-none">
            <Search size={12} className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-muted-foreground" aria-hidden />
            <Input
              className="h-9 w-full pl-7 pr-6 text-xs sm:h-7 sm:w-52"
              aria-label="搜索来源地区、城市或用户"
              placeholder="搜省份 / 城市 / IP / 用户…"
              value={keyword}
              onChange={e => setKeyword(e.target.value)}
            />
            {keyword && (
              <button
                type="button"
                aria-label="清空地区搜索"
                onClick={() => setKeyword('')}
                className="absolute right-2 top-1/2 -translate-y-1/2 text-muted-foreground hover:text-foreground"
              >
                <X size={12} />
              </button>
            )}
          </div>

          <button
            type="button"
            onClick={() => downloadTrafficCsv(
              sourceIpRegionsCsv(visible, { from: rangeFrom, to: rangeTo, mode: groupMode }),
              `sbctl-source-ip-regions-${groupMode}.csv`,
            )}
            className="inline-flex h-9 shrink-0 items-center gap-1 rounded-md border border-border/80 bg-background px-2.5 text-xs text-muted-foreground transition-colors hover:border-primary/40 hover:text-primary sm:h-7"
          >
            <Download size={12} />
            <span>导出 CSV</span>
          </button>
        </div>
      </div>

      {/* Region ranking list with drill-down */}
      {visible.length === 0 ? (
        <p className="py-8 text-center text-xs text-muted-foreground">没有匹配「{keyword}」的地区或 IP。</p>
      ) : (
        <div className="max-h-[460px] divide-y divide-border/60 overflow-y-auto rounded-xl border border-border/75 bg-card/60">
          {visible.map((reg, index) => {
            const expanded = Boolean(expandedKeys[reg.key])
            const regBytes = regionTotalBytes(reg)
            const ipShare = summary.totalUniqueIps > 0 ? Number(((reg.unique_ips / summary.totalUniqueIps) * 100).toFixed(1)) : 0
            const barRatio = sortMode === 'bytes'
              ? Math.max(3, Math.min(100, Math.round((Number(regBytes) / maxMetricValue) * 100)))
              : sortMode === 'connections'
                ? Math.max(3, Math.min(100, Math.round((reg.connections / maxMetricValue) * 100)))
                : Math.max(3, Math.min(100, Math.round((reg.unique_ips / maxMetricValue) * 100)))
            const canFilterCountry = reg.country_code !== 'UNKNOWN' && reg.country_code.length > 0
            const isCountryActive = activeSourceCountry === reg.country_code

            return (
              <div key={reg.key} className="min-w-0">
                <div className="flex items-center gap-1 px-3 py-2.5 transition-colors hover:bg-muted/30">
                  <button
                    type="button"
                    aria-expanded={expanded}
                    onClick={() => toggleExpand(reg.key)}
                    className="group min-w-0 flex-1 text-left"
                  >
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex min-w-0 items-center gap-2">
                        <span className="inline-flex h-4 w-4 shrink-0 items-center justify-center text-muted-foreground group-hover:text-primary">
                          {expanded ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
                        </span>
                        <span className={`w-5 shrink-0 text-[11px] tabular-nums ${index < 3 ? 'font-semibold text-primary' : 'text-muted-foreground'}`}>
                          {String(index + 1).padStart(2, '0')}
                        </span>
                        <span className="truncate text-xs font-semibold text-foreground group-hover:text-primary">
                          {reg.label}
                        </span>
                        <Tag className="!m-0 shrink-0 text-[10px] leading-4" color={reg.country_code === 'CN' ? 'cyan' : reg.country_code === 'PRIVATE' ? 'default' : reg.country_code === 'UNKNOWN' ? 'warning' : 'blue'}>
                          {reg.country_code}
                        </Tag>
                        {reg.cities.length > 0 && (
                          <span className="hidden shrink-0 text-[11px] text-muted-foreground sm:inline">
                            {reg.cities.length} {groupMode === 'country' ? '个子区域' : '个城市/区县'}
                          </span>
                        )}
                      </div>

                      <div className="flex shrink-0 items-center gap-2 tabular-nums sm:gap-3">
                        <span className="inline-flex items-baseline gap-1 rounded-full border border-primary/30 bg-primary/10 px-2 py-0.5 text-xs font-semibold text-primary sm:px-2.5">
                          <span>{reg.unique_ips.toLocaleString()}</span>
                          <span className="text-[10px] font-medium">IP</span>
                          <span className="ml-0.5 text-[10px] font-normal text-primary/80">{ipShare}%</span>
                        </span>
                        <span className="hidden text-[11px] text-muted-foreground md:inline">
                          {`v4 ${reg.ipv4_ips} / v6 ${reg.ipv6_ips}`}
                        </span>
                        <span className="w-auto text-right text-xs font-medium text-foreground sm:w-20">
                          {formatBytes(regBytes.toString())}
                        </span>
                        <span className="hidden w-16 text-right text-[11px] text-muted-foreground sm:inline">
                          {reg.connections.toLocaleString()} 条
                        </span>
                      </div>
                    </div>

                    <div className="ml-6 mt-1.5 flex items-center gap-2 sm:ml-11">
                      <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-muted/75" aria-hidden>
                        <div
                          className="h-full rounded-full transition-all duration-300"
                          style={{
                            width: `${barRatio}%`,
                            background: index === 0
                              ? 'linear-gradient(90deg, var(--primary), var(--chart-1))'
                              : 'var(--chart-1)',
                          }}
                        />
                      </div>
                    </div>
                  </button>

                  {canFilterCountry && (
                    <button
                      type="button"
                      title={isCountryActive ? `取消按来源国家 ${reg.country_code} 筛选` : `按来源国家 ${reg.country_code} 筛选历史连接`}
                      aria-label={`筛选来源国家 ${reg.country_code}`}
                      onClick={() => onFilter({ conn_source_country: isCountryActive ? undefined : reg.country_code })}
                      className={`inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-lg transition-colors ${
                        isCountryActive
                          ? 'bg-primary/15 text-primary'
                          : 'text-muted-foreground hover:bg-primary/10 hover:text-primary'
                      }`}
                    >
                      <Filter size={12} />
                    </button>
                  )}
                </div>

                {expanded && (
                  <div className="space-y-3 border-t border-border/50 bg-muted/20 px-3 py-3 text-xs sm:px-4 sm:pl-10">
                    {reg.cities.length > 0 && (
                      <div className="space-y-1.5">
                        <div className="flex items-center gap-1.5 text-[11px] font-medium text-muted-foreground">
                          <Globe size={12} className="text-primary" />
                          <span>{groupMode === 'country' ? '下级省 / 城市独立 IP 分布' : '城市 / 区县独立 IP 分布'}</span>
                        </div>
                        <div className="flex flex-wrap gap-1.5">
                          {reg.cities.map(city => {
                            const cBytes = regionTotalBytes(city)
                            return (
                              <button
                                key={city.label}
                                type="button"
                                title={`点击筛选代表 IP ${city.sample_ips[0] ?? ''} · 共 ${city.unique_ips} 个 IP · ${formatBytes(cBytes.toString())} · ${city.connections} 条连接`}
                                onClick={() => {
                                  if (city.sample_ips[0]) onFilter({ conn_source_ip: city.sample_ips[0] })
                                }}
                                className="inline-flex items-center gap-1.5 rounded-lg border border-border/75 bg-background px-2.5 py-1 text-xs transition-colors hover:border-primary/45 hover:text-primary"
                              >
                                <span className="font-medium text-foreground">{city.label}</span>
                                <span className="rounded bg-primary/12 px-1.5 py-0 text-[10px] font-semibold text-primary tabular-nums">
                                  {city.unique_ips} IP
                                </span>
                                <span className="text-[10px] text-muted-foreground tabular-nums">
                                  {formatBytes(cBytes.toString())}
                                </span>
                              </button>
                            )
                          })}
                        </div>
                      </div>
                    )}

                    {reg.top_ips.length > 0 && (
                      <div className="space-y-1.5">
                        <div className="flex items-center justify-between gap-2 text-[11px] font-medium text-muted-foreground">
                          <span>该地区主要来源 IP（按流量前 {reg.top_ips.length} / 共 {reg.unique_ips} 个）</span>
                          <span className="text-[10px]">点击 IP 筛选明细，点击右侧图标查看详情</span>
                        </div>
                        <div className="divide-y divide-border/50 overflow-hidden rounded-lg border border-border/70 bg-background">
                          {reg.top_ips.map(entry => {
                            const eBytes = regionTotalBytes(entry)
                            const uCompact = formatUserRefsCompact(entry.users, entry.user_count, userNames)
                            const uFull = formatUserRefsFull(entry.users, entry.user_count, userNames)
                            const firstUser = entry.users?.[0]
                            return (
                              <div key={entry.ip} className="flex items-center justify-between gap-2 px-2.5 py-1.5 hover:bg-muted/30">
                                <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
                                  <button
                                    type="button"
                                    onClick={() => onFilter({ conn_source_ip: entry.ip })}
                                    className="inline-flex min-w-0 items-center gap-1.5 text-left hover:text-primary"
                                  >
                                    <code className="font-mono text-xs font-medium text-foreground">{entry.ip}</code>
                                    <span className="rounded bg-muted px-1 py-0 text-[10px] uppercase text-muted-foreground">
                                      {entry.family}
                                    </span>
                                  </button>
                                  {uCompact && firstUser && (
                                    <button
                                      type="button"
                                      title={`对应用户：${uFull}（点击按用户「${resolveUserDisplay(firstUser.id, firstUser.name, userNames)}」筛选）`}
                                      onClick={() => onFilter({ user_id: firstUser.id })}
                                      className="inline-flex max-w-36 shrink-0 items-center gap-0.5 truncate rounded bg-primary/10 px-1.5 py-0 text-[10px] font-medium text-primary hover:bg-primary/20"
                                    >
                                      <User size={9} className="shrink-0" aria-hidden />
                                      <span className="truncate">{uCompact}</span>
                                    </button>
                                  )}
                                  {entry.location && (
                                    <span className="truncate text-[11px] text-muted-foreground">{entry.location}</span>
                                  )}
                                  {entry.network && (
                                    <span className="truncate text-[11px] text-muted-foreground/80">· {entry.network}</span>
                                  )}
                                </div>
                                <div className="flex shrink-0 items-center gap-2 tabular-nums">
                                  <span className="text-xs font-medium text-foreground">{formatBytes(eBytes.toString())}</span>
                                  <span className="hidden text-[11px] text-muted-foreground sm:inline">{entry.connections.toLocaleString()} 条</span>
                                  <button
                                    type="button"
                                    title={`查看 ${entry.ip} 来源 IP 详情`}
                                    aria-label={`查看 ${entry.ip} 来源 IP 详情`}
                                    onClick={() => onInspectSourceIp(entry.ip)}
                                    className="inline-flex h-6 w-6 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-primary/12 hover:text-primary"
                                  >
                                    <Radar size={12} />
                                  </button>
                                </div>
                              </div>
                            )
                          })}
                        </div>
                      </div>
                    )}
                  </div>
                )}
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}
