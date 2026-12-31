import { useCallback, useEffect, useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Tag } from 'antd'
import { Activity, ArrowDownLeft, ArrowUpRight, Download, Pause, Play, Radio, Search } from 'lucide-react'
import { api, isDemo } from '@/api/client'
import type { Schema } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { FilterSelect } from './common'
import { IPGeoBadge } from './ip-geo-badge'
import { QuickBlockTrigger } from './traffic-audit-policy-modal'
import { normalizeIpLiteral, portServiceInfo } from '@/lib/ip-geo'
import { SortableTh } from './sortable-header'
import { sortRows, toggleSort, type SortDir, type SortState } from '@/lib/table-sort'
import { downloadTrafficCsv, liveRankingCsv } from '@/lib/traffic'
import type { AnalysisSearch } from '@/lib/connection-analysis'
import { formatBytes, formatRate, formatTime } from '@/lib/format'

function Sparkline({ history, asOf, expected }: { history: Schema['LivePoint'][]; asOf: string; expected: number }) {
  const end = Math.max(Date.parse(asOf), Date.parse(history.at(-1)?.timestamp ?? asOf))
  const points = history.filter(p => Date.parse(p.timestamp) >= end - 300_000)
  if (!points.some(p => (p.rate_nodes ?? p.sampled_nodes) > 0)) return <div className="h-24 grid place-items-center text-xs text-muted-foreground rounded-lg bg-muted/30">最近五分钟暂无有效速率</div>
  const width = 600, height = 140, pad = 6
  const start = Math.min(Date.parse(points[0].timestamp), end - 5_000)
  const maxRate = Math.max(1024, ...points.map(p => Math.max(p.download_bps, p.upload_bps)))
  const x = (p: Schema['LivePoint']) => pad + (Date.parse(p.timestamp) - start) / (end - start) * (width - 2 * pad)
  const y = (rate: number) => height - pad - rate / maxRate * (height - 2 * pad)
  const segments: Schema['LivePoint'][][] = []
  let segment: Schema['LivePoint'][] | undefined
  for (const point of points) {
    const rateNodes = point.rate_nodes ?? point.sampled_nodes
    if (rateNodes === 0) { segment = undefined; continue }
    const previous = segment?.at(-1)
    if (!segment || !previous || rateNodes !== (previous.rate_nodes ?? previous.sampled_nodes) || Date.parse(point.timestamp) - Date.parse(previous.timestamp) > 10_000) {
      segment = []
      segments.push(segment)
    }
    segment.push(point)
  }
  return (
    <svg viewBox={`0 0 ${width} ${height}`} preserveAspectRatio="none" className="h-36 w-full overflow-visible" role="img" aria-label="实时上下行速率脉冲曲线">
      {[0.25, 0.5, 0.75, 1].map(scale => <line key={scale} x1={pad} x2={width - pad} y1={y(maxRate * scale)} y2={y(maxRate * scale)} stroke="var(--border)" />)}
      {segments.map(segment => <g key={segment[0].timestamp} opacity={(segment[0].rate_nodes ?? segment[0].sampled_nodes) < expected ? 0.65 : 1}>
        <title>速率覆盖 {segment[0].rate_nodes ?? segment[0].sampled_nodes}/{expected} 台</title>
        {(['download_bps', 'upload_bps'] as const).map(direction => segment.length === 1 ?
          <circle key={direction} cx={x(segment[0])} cy={y(segment[0][direction])} r="2" fill="currentColor" className={direction === 'download_bps' ? 'text-primary' : 'text-muted-foreground'} /> :
          <polyline key={direction} fill="none" stroke="currentColor" strokeWidth="2" vectorEffect="non-scaling-stroke" strokeDasharray={direction === 'upload_bps' ? '4 3' : undefined} points={segment.map(p => `${x(p).toFixed(1)},${y(p[direction]).toFixed(1)}`).join(' ')} className={direction === 'download_bps' ? 'text-primary' : 'text-muted-foreground'} />)}
      </g>)}
    </svg>
  )
}

type LiveProps = {
  node?: string
  search: AnalysisSearch
  update: (next: AnalysisSearch) => void
  onDrill: (dimension: 'domains' | 'destination_ips' | 'source_ips', target: string) => void
}

type LiveRankSortKey = 'name' | 'bps' | 'connections' | 'bytes'
type ActiveConnSortKey = 'source' | 'inbound' | 'target' | 'outbound' | 'bps' | 'bytes' | 'started_at'

function LiveRanks({ live, search, update, onDrill }: LiveProps & { live: Schema['LiveTraffic'] }) {
  const [sort, setSort] = useState<SortState<LiveRankSortKey>>({ key: 'bps', dir: 'desc' })
  const handleSort = (column: LiveRankSortKey, defaultDir: SortDir) => setSort(prev => toggleSort(prev, column, defaultDir))
  const rank = live.rankings, dimension = search.live_dimension ?? 'domains', domain = dimension === 'domains'
  const count = domain ? rank?.domain_connections : rank?.ip_connections
  const truncated = domain ? rank?.domain_truncated_nodes : rank?.ip_truncated_nodes
  const items = useMemo(() => rank ? sortRows(rank[dimension], sort, {
    name: r => r.name,
    bps: r => r.upload_bps + r.download_bps,
    connections: r => r.active_connections,
    bytes: r => BigInt(r.upload_bytes) + BigInt(r.download_bytes),
  }, r => r.name) : [], [rank, dimension, sort])
  return <section className="min-w-0 space-y-3 border-t p-4 sm:p-5 xl:border-l xl:border-t-0" aria-label="实时活跃目标排行">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <h3 className="text-sm font-semibold">活跃目标排行</h3>
      <div className="flex items-center gap-2">
        {items.length > 0 && <Button size="sm" variant="outline" className="h-9" onClick={() => downloadTrafficCsv(liveRankingCsv(live, dimension), `sbctl-live-rank-${dimension}.csv`)}><Download size={13} />{`导出实时排行前 ${items.length} 项`}</Button>}
        <FilterSelect label="实时排行维度" triggerClassName="text-xs" value={dimension} onChange={v => update({ live_dimension: v === 'domains' ? undefined : 'destination_ips' })} options={[{ value: 'domains', label: '域名' }, { value: 'destination_ips', label: '目标 IP' }]} />
      </div>
    </div>
    {!rank?.sampled_nodes ? <p className="text-xs text-muted-foreground">暂无支持目标排行的有效节点采样。</p> : <>
      <p className="text-xs leading-relaxed text-muted-foreground">{`已统计 ${rank.sampled_nodes}/${live.expected_node_count} 台节点，共 ${count} 条${domain ? '域名' : '目标 IP'}活跃连接${truncated ? `（${truncated} 台为部分上报）` : ''}。点击目标可查看历史连接。`}</p>
      {items.length ? <div className="max-h-64 overflow-auto"><table className="w-full text-left text-xs"><thead className="sticky top-0 bg-card"><tr className="border-b text-muted-foreground">
        <SortableTh column="name" label={domain ? '域名' : '路由目标 IP'} sort={sort} onSort={handleSort} defaultDir="asc" className="py-2 pr-2" />
        <SortableTh column="bps" label="上传 / 下载速率" sort={sort} onSort={handleSort} className="py-2 pr-2" />
        <SortableTh column="connections" label="活跃连接" sort={sort} onSort={handleSort} className="py-2 pr-2" />
        <SortableTh column="bytes" label="已传输" sort={sort} onSort={handleSort} className="hidden py-2 sm:table-cell" />
      </tr></thead><tbody>{items.map(row => <tr className="border-b last:border-0" key={row.name}><td className="max-w-36 pr-2 py-1.5 sm:max-w-48"><button type="button" className={`block min-h-8 max-w-full truncate text-primary hover:underline ${domain ? '' : 'font-mono'}`} title={row.name} onClick={() => onDrill(dimension, row.name)} aria-label={`查看 ${row.name} 的历史连接`}>{row.name}</button>{!domain && <div className="mt-0.5"><IPGeoBadge ip={row.name} geo={row.geo} label="目标 IP" /></div>}<small className="block pb-1 text-muted-foreground sm:hidden">{formatBytes(String(BigInt(row.upload_bytes) + BigInt(row.download_bytes)))}</small></td><td className="pr-2 tabular-nums">{rank.rate_nodes && (rank.rate_nodes === rank.sampled_nodes || row.upload_bps + row.download_bps > 0) ? `${formatRate(row.upload_bps)} / ${formatRate(row.download_bps)}` : '速率未知'}</td><td className="tabular-nums">{row.active_connections}</td><td className="hidden tabular-nums sm:table-cell">{formatBytes(String(BigInt(row.upload_bytes) + BigInt(row.download_bytes)))}</td></tr>)}</tbody></table></div> : <p className="text-xs text-muted-foreground">当前没有可归属的活跃目标。</p>}
    </>}
  </section>
}

export function TrafficLivePanel({ node, search, update, onDrill }: LiveProps) {
  const [stream, setStream] = useState<{ node?: string; data: Schema['LiveTraffic']; connected: boolean } | null>(null)
  const streamData = stream?.node === node ? stream?.data : undefined
  const streamConnected = Boolean(streamData && stream?.connected)
  const [showActive, setShowActive] = useState(false)
  const [activeFilter, setActiveFilter] = useState('')
  const [activeNet, setActiveNet] = useState<'all' | 'tcp' | 'udp'>('all')
  const [hideDirect, setHideDirect] = useState(false)
  const [activeSort, setActiveSort] = useState<SortState<ActiveConnSortKey>>({ key: 'bps', dir: 'desc' })
  const handleActiveSort = (column: ActiveConnSortKey, defaultDir: SortDir) => setActiveSort(prev => toggleSort(prev, column, defaultDir))
  const [frozen, setFrozen] = useState<{ node?: string; data: Schema['LiveTraffic'] } | null>(null)
  const [visible, setVisible] = useState(() => typeof document === 'undefined' ? true : document.visibilityState !== 'hidden')
  const [online, setOnline] = useState(() => typeof navigator === 'undefined' ? true : navigator.onLine !== false)
  const [fallbackArmedFor, setFallbackArmedFor] = useState<{ node?: string; armed: boolean }>(() => ({
    node,
    armed: isDemo || typeof EventSource === 'undefined',
  }))
  const fallbackArmed = isDemo || typeof EventSource === 'undefined' || (fallbackArmedFor.node === node && fallbackArmedFor.armed)
  const frozenData = frozen && frozen.node === node ? frozen.data : undefined
  const isFrozen = Boolean(frozenData)
  const markDisconnected = useCallback(() => setStream(previous => previous?.connected ? { ...previous, connected: false } : previous), [])

  useEffect(() => {
    if (typeof document === 'undefined') return
    const onVisibility = () => {
      setVisible(document.visibilityState !== 'hidden')
      if (document.visibilityState === 'hidden') markDisconnected()
    }
    document.addEventListener('visibilitychange', onVisibility)
    return () => document.removeEventListener('visibilitychange', onVisibility)
  }, [markDisconnected])

  useEffect(() => {
    if (typeof window === 'undefined') return
    const onOnline = () => setOnline(true)
    const onOffline = () => { setOnline(false); markDisconnected() }
    window.addEventListener('online', onOnline)
    window.addEventListener('offline', onOffline)
    return () => {
      window.removeEventListener('online', onOnline)
      window.removeEventListener('offline', onOffline)
    }
  }, [markDisconnected])

  useEffect(() => {
    if (!visible || !online || isFrozen || isDemo || typeof EventSource === 'undefined') return
    const url = `/api/v1/traffic/live/stream${node ? `?node=${encodeURIComponent(node)}` : ''}`
    let closed = false
    let attempt = 0
    let es: EventSource | null = null
    let heartbeatTimeout: number | undefined
    let reconnectTimeout: number | undefined
    const fallbackTimer = window.setTimeout(() => { if (!closed) setFallbackArmedFor({ node, armed: true }) }, 1_500)

    const closeStream = () => {
      window.clearTimeout(heartbeatTimeout)
      if (es) {
        es.close()
        es = null
      }
    }

    const scheduleReconnect = () => {
      if (closed) return
      markDisconnected()
      setFallbackArmedFor({ node, armed: true })
      const base = Math.min(30_000, 3_000 * 2 ** Math.min(attempt, 4))
      const delay = Math.round(base * (0.8 + Math.random() * 0.4))
      attempt++
      window.clearTimeout(reconnectTimeout)
      reconnectTimeout = window.setTimeout(connect, delay)
    }

    const armTimeout = (current: EventSource) => {
      window.clearTimeout(heartbeatTimeout)
      heartbeatTimeout = window.setTimeout(() => {
        if (es === current) {
          closeStream()
          scheduleReconnect()
        }
      }, 15_000)
    }

    function connect() {
      if (closed) return
      closeStream()
      const current = new EventSource(url, { withCredentials: true })
      es = current
      armTimeout(current)
      current.onmessage = event => {
        if (closed || es !== current) return
        try {
          const parsed = JSON.parse(event.data) as Schema['LiveTraffic']
          if (!parsed || !Array.isArray(parsed.history) || !Array.isArray(parsed.active_items)) return
          attempt = 0
          window.clearTimeout(fallbackTimer)
          armTimeout(current)
          setFallbackArmedFor({ node, armed: false })
          setStream({ node, data: parsed, connected: true })
        } catch {
          // ignore malformed frame
        }
      }
      current.onerror = () => {
        if (es !== current) return
        closeStream()
        scheduleReconnect()
      }
    }

    connect()
    return () => {
      closed = true
      window.clearTimeout(fallbackTimer)
      window.clearTimeout(reconnectTimeout)
      closeStream()
    }
  }, [node, visible, online, isFrozen, markDisconnected])

  const fallback = useQuery({
    queryKey: ['traffic-live', node ?? ''],
    queryFn: ({ signal }) => api.trafficLive(node, signal),
    enabled: visible && online && !isFrozen && (isDemo || (fallbackArmed && !streamConnected)),
    refetchInterval: 2_500,
  })

  const latest = streamConnected ? streamData : [streamData, fallback.data].reduce<Schema['LiveTraffic'] | undefined>((newest, candidate) =>
    candidate && (!newest || Date.parse(candidate.as_of) > Date.parse(newest.as_of)) ? candidate : newest, undefined)
  const live = frozenData ?? latest

  const filteredActive = useMemo(() => {
    const raw = live?.active_items ?? []
    const q = activeFilter.trim().toLowerCase()
    const filtered = raw.filter(item => {
      if (hideDirect && (item.inbound_type || '').toLowerCase() === 'direct') return false
      if (activeNet !== 'all' && (item.network || '').toLowerCase() !== activeNet) return false
      if (!q) return true
      const srcIp = item.source_ip || normalizeIpLiteral(item.source)
      return [
        item.node_id, item.inbound, item.inbound_type, item.domain, item.destination_ip,
        item.destination, srcIp, item.outbound, item.rule,
        item.source_geo?.country, item.source_geo?.city, item.destination_geo?.country, item.destination_geo?.city,
      ].filter(Boolean).join(' ').toLowerCase().includes(q)
    })
    return sortRows(filtered, activeSort, {
      source: item => item.source_ip || normalizeIpLiteral(item.source) || '',
      inbound: item => `${item.node_id} ${item.inbound || ''}`,
      target: item => item.domain || item.destination_ip || '',
      outbound: item => item.outbound || '',
      bps: item => (item.upload_bps ?? -1) + (item.download_bps ?? -1),
      bytes: item => BigInt(item.upload_bytes) + BigInt(item.download_bytes),
      started_at: item => Date.parse(item.started_at || '') || 0,
    }, item => item.connection_id)
  }, [live?.active_items, activeFilter, activeNet, hideDirect, activeSort])

  if (!live) {
    return (
      <section className="flex flex-wrap items-center justify-between gap-3 rounded-lg border bg-card p-4 text-sm text-muted-foreground" aria-live="polite">
        <span>{!online ? '网络已断开，无法获取实时数据' : fallback.isError ? `实时数据暂时无法连接${fallback.error?.message ? `（${fallback.error.message}）` : ''}` : '正在连接实时数据…'}</span>
        {online && fallback.isError && (
          <Button type="button" size="sm" variant="outline" onClick={() => { void fallback.refetch() }}>重试连接</Button>
        )}
      </section>
    )
  }
  const hasSamples = live.fresh_node_count > 0
  const rateNodes = live.rate_node_count ?? live.fresh_node_count
  const mode = frozenData ? '已暂停刷新' : !online ? '网络离线' : !visible ? '后台暂停' : streamConnected ? '实时推送' : fallback.isError ? '连接异常' : latest === streamData ? '重连中' : '定时刷新'

  return (
    <section className="min-w-0 overflow-hidden rounded-lg border bg-card" aria-label="实时速率与活跃连接">
      <header className="flex flex-wrap items-start justify-between gap-2 border-b px-3 py-3 sm:px-4">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2"><Radio size={16} className={streamConnected && !frozenData ? 'text-primary' : 'text-muted-foreground'} aria-hidden />
            <h2>实时速率</h2><span className="rounded bg-muted px-2 py-1 text-xs text-muted-foreground">{mode}</span></div>
          <p className="mt-1 text-xs text-muted-foreground">{`在线上报 ${live.fresh_node_count}/${live.expected_node_count} 台${live.sampled_at ? ` · 更新于 ${formatTime(live.sampled_at, true)}` : ''}`}</p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {(hasSamples || frozenData) && <Button type="button" variant={frozenData ? 'secondary' : 'outline'} className="min-h-10" size="sm" onClick={() => setFrozen(frozenData ? null : latest ? { node, data: latest } : null)}>
            {frozenData ? <><Play size={14} />恢复刷新</> : <><Pause size={14} />暂停刷新</>}
          </Button>}
          {hasSamples && <Button type="button" variant={showActive ? 'secondary' : 'outline'} size="sm" className="min-h-10" aria-expanded={showActive} aria-controls="traffic-live-connections" onClick={() => setShowActive(v => !v)}>
            <Activity size={14} />{live.active_connections} 活跃连接
          </Button>}
        </div>
      </header>
      <div className="grid min-w-0 xl:grid-cols-[minmax(0,1.25fr)_minmax(0,1fr)]">
        <div className="min-w-0 px-3 py-3 sm:p-4">
          {rateNodes > 0 ? <dl className="mb-3 grid grid-cols-2 divide-x rounded-md border bg-muted/35">
            {([[ArrowDownLeft, '下载', live.download_bps], [ArrowUpRight, '上传', live.upload_bps]] as const).map(([Icon, label, value]) =>
              <div className="min-w-0 px-3 py-2.5" key={label}><dt className="flex items-center gap-1.5 text-xs text-muted-foreground"><Icon size={13} aria-hidden />{label}</dt><dd className="numeric mt-1 break-words text-lg font-semibold sm:text-2xl">{formatRate(value)}</dd></div>)}
          </dl> : <p className="pb-2 text-sm text-muted-foreground">{hasSamples ? '等待下一次速率采样' : '暂无实时采样'}</p>}
          <Sparkline history={live.history} asOf={live.as_of} expected={live.expected_node_count} />
          {rateNodes > 0 && <p className="mt-2 text-xs text-muted-foreground">下载（实线） · 上传（虚线） · 无数据时断开</p>}
        </div>
        <LiveRanks live={live} search={search} update={update} onDrill={onDrill} />
      </div>

      {hasSamples && showActive && (
        <div id="traffic-live-connections" className="space-y-3 border-t p-3 sm:p-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <p className="text-xs text-muted-foreground">当前实时进行中的连接（点击列头排序，点击来源/目标一键下钻历史审查，最多 100 条）：</p>
            <div className="flex flex-wrap items-center gap-2">
              <div className="relative">
                <Search size={13} className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-muted-foreground" aria-hidden />
                <Input
                  className="h-8 w-56 pl-8 text-xs"
                  aria-label="筛选实时活跃连接"
                  placeholder="搜索域名 / IP / 归属地 / 出站…"
                  value={activeFilter}
                  onChange={e => setActiveFilter(e.target.value)}
                />
              </div>
              <FilterSelect
                label="实时传输层过滤"
                triggerClassName="!h-8 !min-h-8 text-xs"
                value={activeNet}
                onChange={v => setActiveNet(v as 'all' | 'tcp' | 'udp')}
                options={[{ value: 'all', label: '全部协议' }, { value: 'tcp', label: 'TCP' }, { value: 'udp', label: 'UDP' }]}
              />
              <Button
                type="button"
                size="sm"
                variant={hideDirect ? 'default' : 'outline'}
                aria-pressed={hideDirect}
                className="h-8 px-2.5 text-xs"
                onClick={() => setHideDirect(v => !v)}
              >
                隐藏 L4 转发
              </Button>
            </div>
          </div>
          <div className="overflow-x-auto">
            <table className="w-full text-xs">
              <thead>
                <tr className="border-b text-left text-muted-foreground">
                  <SortableTh column="source" label="来源 IP / 归属地" sort={activeSort} onSort={handleActiveSort} defaultDir="asc" className="py-2 pr-3" />
                  <SortableTh column="inbound" label="节点 / 入口" sort={activeSort} onSort={handleActiveSort} defaultDir="asc" className="py-2 pr-3" />
                  <SortableTh column="target" label="目标域名 / IP / 归属地" sort={activeSort} onSort={handleActiveSort} defaultDir="asc" className="py-2 pr-3" />
                  <SortableTh column="outbound" label="出站 / 规则" sort={activeSort} onSort={handleActiveSort} defaultDir="asc" className="py-2 pr-3" />
                  <SortableTh column="bps" label="实时速率" sort={activeSort} onSort={handleActiveSort} className="py-2 pr-3" />
                  <SortableTh column="bytes" label="已传输流量" sort={activeSort} onSort={handleActiveSort} className="py-2 pr-3" />
                  <SortableTh column="started_at" label="建立时间" sort={activeSort} onSort={handleActiveSort} className="py-2" />
                </tr>
              </thead>
              <tbody>
                {filteredActive.map(item => {
                  const srcIp = item.source_ip || normalizeIpLiteral(item.source)
                  const dstIp = item.destination_ip || normalizeIpLiteral(item.destination)
                  const svc = portServiceInfo(item.destination_port)
                  const isL4Forward = (item.inbound_type || '').toLowerCase() === 'direct'
                  return (
                    <tr className="border-b align-top last:border-0 hover:bg-muted/25" key={`${item.node_id}/${item.connection_id}`}>
                      <td className="py-2 pr-3 max-w-44">
                        {srcIp ? (
                          <button type="button" className="block break-all font-mono text-primary hover:underline text-left" onClick={() => onDrill('source_ips', srcIp)}>
                            {srcIp}
                          </button>
                        ) : <span className="text-muted-foreground">未记录</span>}
                        <div className="mt-0.5"><IPGeoBadge ip={srcIp} geo={item.source_geo} label="来源 IP" /></div>
                      </td>
                      <td className="py-2 pr-3">
                        <span className="text-muted-foreground">{item.node_id}</span> · <strong>{item.inbound || '—'}</strong>
                        <div className="mt-0.5 text-[11px] text-muted-foreground">{item.inbound_type || ''}{item.network ? ` · ${item.network.toUpperCase()}` : ''}</div>
                      </td>
                      <td className="py-2 pr-3 max-w-64 break-all">
                        <div className="flex flex-wrap items-center gap-1.5">
                          {item.domain ? <button type="button" className="text-primary hover:underline font-medium text-left" onClick={() => onDrill('domains', item.domain)}>{item.domain}</button> : <span>域名未知</span>}
                          {isL4Forward && (
                            <Tag
                              color="orange"
                              title="L4 端口转发（direct 入站）无法解密隧道内部载荷，此处仅可见下一跳 / 落地服务器地址"
                              className="!m-0 text-[10px] leading-4"
                            >
                              L4 转发
                            </Tag>
                          )}
                          <QuickBlockTrigger domain={item.domain} destinationIp={dstIp} destinationPort={item.destination_port} nodeId={item.node_id} />
                        </div>
                        <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-muted-foreground">
                          <span>目标 IP {dstIp ? <button type="button" className="font-mono text-primary hover:underline" onClick={() => onDrill('destination_ips', dstIp)}>{dstIp}</button> : '未知'}</span>
                          <span>:{item.destination_port ?? '?'}</span>
                          {svc && <Tag color={svc.sensitive ? 'error' : 'default'} className="!m-0 text-[10px] leading-4">{svc.name}</Tag>}
                        </div>
                        {dstIp && <div className="mt-0.5"><IPGeoBadge ip={dstIp} geo={item.destination_geo} label="目标 IP" /></div>}
                      </td>
                      <td className="py-2 pr-3">{item.outbound || '—'} <span className="text-muted-foreground">({item.rule || '规则未知'})</span></td>
                      <td className="py-2 pr-3 tabular-nums whitespace-nowrap">{item.upload_bps !== undefined || item.download_bps !== undefined ? <>↓ {item.download_bps === undefined ? '未知' : formatRate(item.download_bps)} · ↑ {item.upload_bps === undefined ? '未知' : formatRate(item.upload_bps)}</> : '等待采样'}</td>
                      <td className="py-2 pr-3 tabular-nums whitespace-nowrap">
                        <div className="font-semibold text-foreground">{formatBytes(String(BigInt(item.upload_bytes || '0') + BigInt(item.download_bytes || '0')))}</div>
                        <div className="text-[11px] text-muted-foreground">↑ {formatBytes(item.upload_bytes)} · ↓ {formatBytes(item.download_bytes)}</div>
                      </td>
                      <td className="py-2 whitespace-nowrap text-muted-foreground">{formatTime(item.started_at, true)}</td>
                    </tr>
                  )
                })}
                {!filteredActive.length && (
                  <tr><td colSpan={7} className="py-4 text-center text-muted-foreground">{activeFilter || activeNet !== 'all' || hideDirect ? '没有匹配筛选条件的活跃连接。' : '当前没有活跃传输连接。'}</td></tr>
                )}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </section>
  )
}
