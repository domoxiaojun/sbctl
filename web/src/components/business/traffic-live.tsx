import { useEffect, useRef, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Activity, Pause, Play, Radio } from 'lucide-react'
import { api, isDemo } from '@/api/client'
import type { Schema } from '@/api/types'
import { Button } from '@/components/ui/button'
import { FilterSelect } from './common'
import { downloadTrafficCsv, liveRankingCsv } from '@/lib/traffic'
import type { AnalysisSearch } from '@/lib/connection-analysis'
import { formatBytes, formatRate, formatTime } from '@/lib/format'

function Sparkline({ history, asOf, expected }: { history: Schema['LivePoint'][]; asOf: string; expected: number }) {
  const end = Math.max(Date.parse(asOf), Date.parse(history.at(-1)?.timestamp ?? asOf))
  const points = history.filter(p => Date.parse(p.timestamp) >= end - 300_000)
  if (!points.some(p => (p.rate_nodes ?? p.sampled_nodes) > 0)) return <div className="h-24 grid place-items-center text-xs text-muted-foreground rounded-lg bg-muted/30">最近五分钟暂无有效速率</div>
  const width = 600, height = 96, pad = 6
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
    <svg viewBox={`0 0 ${width} ${height}`} className="w-full h-24 overflow-visible" role="img" aria-label="实时上下行速率脉冲曲线">
      {segments.map(segment => <g key={segment[0].timestamp} opacity={(segment[0].rate_nodes ?? segment[0].sampled_nodes) < expected ? 0.65 : 1}>
        <title>速率覆盖 {segment[0].rate_nodes ?? segment[0].sampled_nodes}/{expected} 台</title>
        {(['download_bps', 'upload_bps'] as const).map(direction => segment.length === 1 ?
          <circle key={direction} cx={x(segment[0])} cy={y(segment[0][direction])} r="2" fill="currentColor" className={direction === 'download_bps' ? 'text-primary' : 'text-muted-foreground'} /> :
          <polyline key={direction} fill="none" stroke="currentColor" strokeWidth="2" strokeDasharray={direction === 'upload_bps' ? '4 3' : undefined} points={segment.map(p => `${x(p).toFixed(1)},${y(p[direction]).toFixed(1)}`).join(' ')} className={direction === 'download_bps' ? 'text-primary' : 'text-muted-foreground'} />)}
      </g>)}
    </svg>
  )
}

type LiveProps = { node?: string; search: AnalysisSearch; update: (next: AnalysisSearch) => void }

function drillIntoHistory(update: LiveProps['update'], dimension: 'domains' | 'destination_ips', name: string) {
  update({ [dimension === 'domains' ? 'conn_domain' : 'conn_ip']: name, conn_dimension: dimension, conn_page: undefined })
  document.getElementById('connection-analysis')?.scrollIntoView({ block: 'start' })
}

function LiveRanks({ live, search, update }: LiveProps & { live: Schema['LiveTraffic'] }) {
  const rank = live.rankings, dimension = search.live_dimension ?? 'domains', domain = dimension === 'domains'
  const count = domain ? rank?.domain_connections : rank?.ip_connections
  const truncated = domain ? rank?.domain_truncated_nodes : rank?.ip_truncated_nodes
  return <section className="min-w-0 border-t pt-3 space-y-2" aria-label="实时活跃目标排行"><div className="flex flex-wrap items-center justify-between gap-2"><h3 className="text-sm font-medium">实时活跃目标排行</h3><FilterSelect label="实时排行维度" value={dimension} onChange={v => update({ live_dimension: v === 'domains' ? undefined : 'destination_ips' })} options={[{ value: 'domains', label: '域名' }, { value: 'destination_ips', label: '目标 IP' }]} /></div>
    {!rank?.sampled_nodes ? <p className="text-xs text-muted-foreground">暂无支持目标排行的有效节点采样。</p> : <>
      <p className="text-xs text-muted-foreground">目标覆盖 {rank.sampled_nodes}/{live.expected_node_count} 台 · 速率覆盖 {rank.rate_nodes}/{live.expected_node_count} 台 · 可归属{domain ? '域名' : '路由目标 IP'}的活跃连接 {count} 条{truncated ? ` · ${truncated} 台仅上报部分候选` : ''}。排行按已上报候选的上下行合计速率排列，选择目标可查看历史连接。</p>
      {rank[dimension].length > 0 && <Button size="sm" variant="ghost" onClick={() => downloadTrafficCsv(liveRankingCsv(live, dimension), `sbctl-live-rank-${dimension}.csv`)}>导出实时排行前 {rank[dimension].length} 项</Button>}
      {rank[dimension].length ? <div className="max-h-56 overflow-auto"><table className="w-full text-left text-xs"><thead><tr className="border-b text-muted-foreground"><th>{domain ? '域名' : '路由目标 IP'}</th><th>上传 / 下载速率</th><th>活跃连接</th><th>活跃连接已传输</th></tr></thead><tbody>{rank[dimension].map(row => <tr className="border-b last:border-0" key={row.name}><td className="max-w-40 py-1 pr-2"><button className="block max-w-full truncate py-1.5 text-primary hover:underline" onClick={() => drillIntoHistory(update, dimension, row.name)} aria-label={`查看 ${row.name} 的历史连接`}>{row.name}</button></td><td className="pr-2">{rank.rate_nodes && (rank.rate_nodes === rank.sampled_nodes || row.upload_bps + row.download_bps > 0) ? `${formatRate(row.upload_bps)} / ${formatRate(row.download_bps)}` : '速率未知'}</td><td>{row.active_connections}</td><td>{formatBytes(String(BigInt(row.upload_bytes) + BigInt(row.download_bytes)))}</td></tr>)}</tbody></table></div> : <p className="text-xs text-muted-foreground">当前没有可归属的活跃目标。</p>}
    </>}
  </section>
}

export function TrafficLivePanel({ node, search, update }: LiveProps) {
  const [stream, setStream] = useState<{ node?: string; data: Schema['LiveTraffic'] } | null>(null)
  const streamData = stream?.node === node ? stream?.data : undefined
  const [showActive, setShowActive] = useState(false)
  const [frozen, setFrozen] = useState<{ node?: string; data: Schema['LiveTraffic'] } | null>(null)
  const [visible, setVisible] = useState(() => typeof document === 'undefined' ? true : document.visibilityState !== 'hidden')
  const [online, setOnline] = useState(() => typeof navigator === 'undefined' ? true : navigator.onLine !== false)
  const frozenData = frozen && frozen.node === node ? frozen.data : undefined
  const frozenRef = useRef(false)

  useEffect(() => {
    frozenRef.current = Boolean(frozenData)
  }, [frozenData])

  useEffect(() => {
    if (typeof document === 'undefined') return
    const onVisibility = () => {
      setVisible(document.visibilityState !== 'hidden')
    }
    document.addEventListener('visibilitychange', onVisibility)
    return () => document.removeEventListener('visibilitychange', onVisibility)
  }, [])

  useEffect(() => {
    if (typeof window === 'undefined') return
    const onOnline = () => setOnline(true)
    const onOffline = () => setOnline(false)
    window.addEventListener('online', onOnline)
    window.addEventListener('offline', onOffline)
    return () => {
      window.removeEventListener('online', onOnline)
      window.removeEventListener('offline', onOffline)
    }
  }, [])

  useEffect(() => {
    if (!visible || !online || isDemo || typeof EventSource === 'undefined') return
    const url = `/api/v1/traffic/live/stream${node ? `?node=${encodeURIComponent(node)}` : ''}`
    let closed = false
    let attempt = 0
    let es: EventSource | null = null
    let heartbeatTimeout: number | undefined
    let reconnectTimeout: number | undefined

    const closeStream = () => {
      window.clearTimeout(heartbeatTimeout)
      if (es) {
        es.close()
        es = null
      }
    }

    const scheduleReconnect = () => {
      if (closed) return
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
          attempt = 0
          armTimeout(current)
          if (!frozenRef.current) {
            setStream({ node, data: parsed })
          }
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
      window.clearTimeout(reconnectTimeout)
      closeStream()
    }
  }, [node, visible, online])

  const fallback = useQuery({
    queryKey: ['traffic-live', node ?? ''],
    queryFn: ({ signal }) => api.trafficLive(node, signal),
    enabled: visible && online && (isDemo || !streamData),
    refetchInterval: 2_500,
  })

  const latest = streamData ?? (fallback.isError ? undefined : fallback.data)
  const live = frozenData ?? latest
  if (!live) return <section className="panel p-4 text-sm text-muted-foreground" aria-live="polite">{fallback.isError ? '实时遥测暂时无法连接' : '正在读取实时遥测…'}</section>
  const hasSamples = live.fresh_node_count > 0
  const rateNodes = live.rate_node_count ?? live.fresh_node_count

  return (
    <section className="panel p-4 sm:p-5 space-y-4" aria-label="实时速率与活跃连接">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2">
          <Radio size={16} className={frozenData ? 'text-amber-500' : 'text-primary animate-pulse motion-reduce:animate-none'} />
          <h2 className="text-sm font-semibold">实时速率脉冲</h2>
          <span className="text-xs text-muted-foreground">{frozenData ? '已冻结快照' : streamData ? '实时流' : '轮询同步'} · 采样覆盖 {live.fresh_node_count}/{live.expected_node_count} 台{rateNodes !== live.fresh_node_count && ` · 速率覆盖 ${rateNodes}/${live.expected_node_count} 台`}{live.sampled_at && ` · 最近采样 ${formatTime(live.sampled_at, true)}`}</span>
        </div>
        <div className="flex flex-wrap items-center gap-3 text-sm tabular-nums">
          {rateNodes > 0 ? <><span>下载 <strong className="text-primary">{formatRate(live.download_bps)}</strong></span>
          <span>上传 <strong>{formatRate(live.upload_bps)}</strong></span></> : <span>{hasSamples ? '等待下一次速率采样' : '暂无实时采样'}</span>}
          {hasSamples && <Button type="button" variant={frozenData ? 'secondary' : 'outline'} size="sm" onClick={() => setFrozen(frozenData ? null : latest ? { node, data: latest } : null)}>
            {frozenData ? <><Play size={14} />恢复实时</> : <><Pause size={14} />冻结刷新</>}
          </Button>}
          {hasSamples && <Button type="button" variant={showActive ? 'secondary' : 'outline'} size="sm" onClick={() => setShowActive(v => !v)}>
            <Activity size={14} />{live.active_connections} 活跃连接
          </Button>}
        </div>
      </div>

      <Sparkline history={live.history} asOf={live.as_of} expected={live.expected_node_count} />

      <LiveRanks live={live} search={search} update={update} />

      {hasSamples && showActive && (
        <div className="border-t pt-3 space-y-2">
          <p className="text-xs text-muted-foreground">当前实时进行中的连接（按实时速率与流量排序，最多显示前 100 条）：</p>
          <div className="overflow-x-auto">
            <table className="w-full text-xs">
              <thead>
                <tr className="border-b text-left text-muted-foreground">
                  <th className="py-2 pr-3">节点 / 入口</th>
                  <th className="py-2 pr-3">目标域名或地址</th>
                  <th className="py-2 pr-3">出站 / 规则</th>
                  <th className="py-2 pr-3">实时速率</th>
                  <th className="py-2 pr-3">已传输流量</th>
                  <th className="py-2">建立时间</th>
                </tr>
              </thead>
              <tbody>
                {live.active_items.map(item => (
                  <tr className="border-b last:border-0" key={`${item.node_id}/${item.connection_id}`}>
                    <td className="py-2 pr-3"><span className="text-muted-foreground">{item.node_id}</span> · <strong>{item.inbound || '—'}</strong></td>
                    <td className="py-2 pr-3 max-w-60 break-all">{item.domain ? <button className="text-primary hover:underline" onClick={() => drillIntoHistory(update, 'domains', item.domain)}>{item.domain}</button> : '域名未知'}<small className="block text-muted-foreground">目标 IP {item.destination_ip ? <button className="text-primary hover:underline" onClick={() => drillIntoHistory(update, 'destination_ips', item.destination_ip!)}>{item.destination_ip}</button> : '未知'} · 端口 {item.destination_port ?? '未知'}</small></td>
                    <td className="py-2 pr-3">{item.outbound || '—'} <span className="text-muted-foreground">({item.rule || '规则未知'})</span></td>
                    <td className="py-2 pr-3 tabular-nums whitespace-nowrap">{item.upload_bps !== undefined || item.download_bps !== undefined ? <>↓ {formatRate(item.download_bps ?? 0)} · ↑ {formatRate(item.upload_bps ?? 0)}</> : '等待采样'}</td>
                    <td className="py-2 pr-3 tabular-nums whitespace-nowrap">↑ {formatBytes(item.upload_bytes)} · ↓ {formatBytes(item.download_bytes)}</td>
                    <td className="py-2 whitespace-nowrap text-muted-foreground">{formatTime(item.started_at, true)}</td>
                  </tr>
                ))}
                {!live.active_items.length && (
                  <tr><td colSpan={6} className="py-4 text-center text-muted-foreground">当前没有活跃传输连接。</td></tr>
                )}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </section>
  )
}
