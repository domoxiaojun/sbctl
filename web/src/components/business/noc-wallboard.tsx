import { useEffect, useId, useMemo, useRef, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Activity, ArrowDownLeft, ArrowUpRight, Globe as GlobeIcon, Laptop, Minimize2, Radio, Server, Sparkles } from 'lucide-react'
import { Area, AreaChart, ResponsiveContainer, YAxis } from 'recharts'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { Globe } from '@/components/atlas/globe'
import { buildLiveGlobeArcs } from '@/components/atlas/globe-arcs'
import { defaultView, regionView, type Region, type View } from '@/components/atlas/regions'
import { formatBytes, formatFullClockDateTime, formatRate } from '@/lib/format'
import { formatGeoLocation, formatGeoNetwork, normalizeIpLiteral } from '@/lib/ip-geo'
import { buildLiveChartSeries, formatCompactAxisRate } from '@/lib/live-chart'
import { identifyService, serviceToneClass } from '@/lib/service-intel'
import { useTimezone } from '@/lib/timezone'

function parseBytesSafe(raw?: string): bigint {
  try {
    return BigInt(raw || '0')
  } catch {
    return 0n
  }
}

export function NocWallboard({
  open,
  onClose,
  regions = [],
  nodeRegions,
  nodeNames,
  externalLive,
  externalConnected,
  initialLive,
  scopeLabel,
}: {
  open: boolean
  onClose: () => void
  regions?: Region[]
  nodeRegions: Map<string, string>
  nodeNames: Map<string, string>
  /** When supplied (e.g. from TrafficLivePanel), reuse its SSE stream instead of opening a second EventSource. */
  externalLive?: Schema['LiveTraffic']
  externalConnected?: boolean
  /** Instant first-frame snapshot while dedicated SSE is connecting. */
  initialLive?: Schema['LiveTraffic']
  /** Optional scope label when opened from a filtered view (e.g. single node or user). */
  scopeLabel?: string
}) {
  const gradId = useId().replace(/:/g, '')
  const { timeZone, label: tzLabel } = useTimezone()
  const [clock, setClock] = useState(() => new Date())
  const [view, setView] = useState<View>(defaultView)
  const [selectedRegion, setSelectedRegion] = useState<string>(() => regions[0]?.id ?? 'hk')
  const [streamData, setStreamData] = useState<Schema['LiveTraffic'] | null>(null)
  const [connected, setConnected] = useState(false)
  const onCloseRef = useRef(onClose)
  useEffect(() => {
    onCloseRef.current = onClose
  }, [onClose])

  const effectiveSelectedRegion = regions.some(r => r.id === selectedRegion)
    ? selectedRegion
    : (regions[0]?.id ?? selectedRegion)

  const useExternalStream = externalLive !== undefined || externalConnected !== undefined

  // Lock background page scroll while the wallboard overlay is open.
  useEffect(() => {
    if (!open) return
    const prevOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    return () => {
      document.body.style.overflow = prevOverflow
    }
  }, [open])

  // Request browser native fullscreen when opened, decoupled from `onClose` identity so parent polling
  // never exits fullscreen unexpectedly. Also sync when the user leaves fullscreen via browser chrome / Esc.
  useEffect(() => {
    if (!open) return
    let enteredFullscreen = false
    const el = document.documentElement
    if (typeof el.requestFullscreen === 'function' && !document.fullscreenElement) {
      el.requestFullscreen().then(() => { enteredFullscreen = true }).catch(() => { /* fallback to fixed overlay */ })
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onCloseRef.current()
    }
    const onFullscreenChange = () => {
      if (document.fullscreenElement) {
        enteredFullscreen = true
      } else if (enteredFullscreen) {
        enteredFullscreen = false
        onCloseRef.current()
      }
    }
    window.addEventListener('keydown', onKey)
    document.addEventListener('fullscreenchange', onFullscreenChange)
    return () => {
      window.removeEventListener('keydown', onKey)
      document.removeEventListener('fullscreenchange', onFullscreenChange)
      if (document.fullscreenElement && typeof document.exitFullscreen === 'function') {
        document.exitFullscreen().catch(() => {})
      }
    }
  }, [open])

  // Live 1s electronic clock.
  useEffect(() => {
    if (!open) return
    const timer = window.setInterval(() => setClock(new Date()), 1000)
    return () => window.clearInterval(timer)
  }, [open])

  // Live SSE feed dedicated to the wallboard while open (skipped when parent already owns an active SSE feed).
  useEffect(() => {
    if (!open || useExternalStream || typeof EventSource === 'undefined') return
    let closed = false
    const es = new EventSource('/api/v1/traffic/live/stream', { withCredentials: true })
    es.onmessage = event => {
      if (closed) return
      try {
        const parsed = JSON.parse(event.data) as Schema['LiveTraffic']
        if (parsed && Array.isArray(parsed.history)) {
          setStreamData(parsed)
          setConnected(true)
        }
      } catch {
        // ignore
      }
    }
    es.onerror = () => {
      if (!closed) setConnected(false)
    }
    return () => {
      closed = true
      es.close()
      setStreamData(null)
      setConnected(false)
    }
  }, [open, useExternalStream])

  const fallbackQuery = useQuery({
    queryKey: ['noc-wallboard-live-fallback'],
    queryFn: ({ signal }) => api.trafficLive(undefined, signal),
    enabled: open && !useExternalStream && !connected,
    refetchInterval: 2_500,
  })

  const live = useExternalStream ? externalLive : ((open ? streamData : null) ?? fallbackQuery.data ?? initialLive)
  const isStreamLive = useExternalStream ? !!externalConnected : (open && connected)

  const arcs = useMemo(() => buildLiveGlobeArcs(live, nodeRegions, 18), [live, nodeRegions])

  const series = useMemo(
    () =>
      buildLiveChartSeries(
        live?.history ?? [],
        live?.as_of ?? new Date().toISOString(),
        180,
        live && (live.rate_node_count ?? live.fresh_node_count) > 0
          ? {
              timestamp: live.sampled_at || live.as_of,
              downloadBps: live.download_bps,
              uploadBps: live.upload_bps,
              activeConnections: live.active_connections,
              sampledNodes: live.fresh_node_count,
              rateNodes: live.rate_node_count ?? live.fresh_node_count,
            }
          : undefined,
        timeZone,
      ),
    [live, timeZone],
  )

  const topSources = useMemo(() => {
    const map = new Map<string, { ip: string; bps: number; bytes: bigint; conns: number; geo?: Schema['IPGeolocation'] }>()
    for (const item of live?.active_items ?? []) {
      const ip = item.source_ip || normalizeIpLiteral(item.source)
      if (!ip) continue
      const bps = Math.max(0, item.upload_bps ?? 0) + Math.max(0, item.download_bps ?? 0)
      const bytes = parseBytesSafe(item.upload_bytes) + parseBytesSafe(item.download_bytes)
      const cur = map.get(ip)
      if (cur) {
        cur.bps += bps
        cur.bytes += bytes
        cur.conns++
        if (!cur.geo && item.source_geo) cur.geo = item.source_geo
      } else {
        map.set(ip, { ip, bps, bytes, conns: 1, geo: item.source_geo })
      }
    }
    return {
      total: map.size,
      rows: [...map.values()]
        .sort((a, b) => (b.bps - a.bps) || (b.bytes > a.bytes ? 1 : b.bytes < a.bytes ? -1 : a.ip.localeCompare(b.ip)))
        .slice(0, 6),
    }
  }, [live?.active_items])

  const topDomains = useMemo(() => {
    return [...(live?.rankings?.domains ?? [])]
      .sort((a, b) => (b.upload_bps + b.download_bps) - (a.upload_bps + a.download_bps) || b.active_connections - a.active_connections)
      .slice(0, 6)
  }, [live?.rankings?.domains])

  const nodePulse = useMemo(() => {
    const freshList = [...(live?.nodes ?? [])]
      .filter(n => n.fresh)
      .sort((a, b) => (b.upload_bps + b.download_bps) - (a.upload_bps + a.download_bps) || b.active_connections - a.active_connections)
    return {
      total: freshList.length,
      rows: freshList.slice(0, 8),
    }
  }, [live?.nodes])
  const topNodes = nodePulse.rows

  if (!open) return null

  const totalBps = (live?.download_bps ?? 0) + (live?.upload_bps ?? 0)
  const displayClock = formatFullClockDateTime(clock, timeZone)
  const maxNodeBps = topNodes[0] ? Math.max(1, topNodes[0].upload_bps + topNodes[0].download_bps) : 1

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-label="全屏 NOC 实时态势大屏"
      className="fixed inset-0 z-[1000] flex flex-col overflow-hidden bg-[#050b18] text-slate-100"
    >
      {/* Top Command Masthead */}
      <header className="flex flex-wrap items-center justify-between gap-2.5 border-b border-cyan-500/20 bg-[#071124]/90 px-3.5 pb-2.5 pt-[max(0.625rem,env(safe-area-inset-top))] backdrop-blur-xl sm:gap-3 sm:px-5 sm:py-3">
        <div className="flex min-w-0 items-center gap-2.5 sm:gap-3">
          <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-cyan-400/35 bg-cyan-500/15 text-cyan-300">
            <GlobeIcon size={17} />
          </div>
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <span className="truncate text-xs font-semibold tracking-wider text-white sm:text-sm">SBCTL · NOC</span>
              <span className="inline-flex shrink-0 items-center gap-1.5 rounded-full border border-emerald-400/40 bg-emerald-500/15 px-2 py-0.5 text-[10px] font-medium text-emerald-300 sm:text-[10.5px]">
                <span className="h-1.5 w-1.5 animate-pulse rounded-full bg-emerald-400" />
                {isStreamLive ? 'LIVE' : 'POLL'}
              </span>
            </div>
            <div className="hidden text-[11px] text-slate-400 sm:block">
              {scopeLabel ? `实时流量态势 · ${scopeLabel}` : '全网实时流量态势与 3D 地理脉冲大屏'}
            </div>
          </div>
        </div>

        <div className="flex shrink-0 items-center gap-3 tabular-nums sm:gap-5">
          <div className="text-right">
            <div className="text-[10px] uppercase tracking-wider text-slate-400 sm:text-[10.5px]">实时吞吐</div>
            <div className="font-mono text-base font-bold text-cyan-300 sm:text-xl">{formatRate(totalBps)}</div>
          </div>
          <div className="hidden h-7 w-px bg-slate-800 sm:block" />
          <div className="hidden text-xs sm:block">
            <div className="flex items-center gap-1 text-cyan-300"><ArrowDownLeft size={12} />↓ {formatRate(live?.download_bps ?? 0)}</div>
            <div className="flex items-center gap-1 text-emerald-300"><ArrowUpRight size={12} />↑ {formatRate(live?.upload_bps ?? 0)}</div>
          </div>
          <div className="hidden h-7 w-px bg-slate-800 md:block" />
          <div className="hidden text-right md:block">
            <div className="text-[10.5px] text-slate-400">活跃连接 / 在线节点</div>
            <div className="font-mono text-sm font-semibold text-white">
              {(live?.active_connections ?? 0).toLocaleString()} <span className="text-slate-500">/</span> {live?.fresh_node_count ?? 0}/{live?.expected_node_count ?? 0} 台
            </div>
          </div>
          <div className="hidden h-7 w-px bg-slate-800 lg:block" />
          <div className="hidden text-right lg:block">
            <div className="text-[10.5px] text-slate-400">{tzLabel}</div>
            <div className="font-mono text-sm font-medium text-slate-200">{displayClock}</div>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-slate-700 bg-slate-800/80 px-2.5 text-xs font-medium text-slate-200 transition-colors hover:border-cyan-400/50 hover:text-white sm:px-3"
          >
            <Minimize2 size={13} />
            <span className="sm:hidden">退出</span>
            <span className="hidden sm:inline">退出大屏 (Esc)</span>
          </button>
        </div>
      </header>

      {/* Main 2-Column Command Stage */}
      <div className="grid min-h-0 flex-1 gap-3 overflow-y-auto p-3 pb-[max(1.25rem,env(safe-area-inset-bottom))] sm:gap-4 sm:p-4 lg:grid-cols-[minmax(0,1.55fr)_minmax(340px,1fr)] lg:overflow-hidden">
        {/* Compact KPI strip for phones & narrow tablets (<768px) to match header md:block */}
        <div className="grid grid-cols-3 gap-2 md:hidden tabular-nums">
          <div className="rounded-xl border border-cyan-500/20 bg-[#081326]/90 px-2.5 py-2">
            <div className="text-[10px] text-slate-400">下载</div>
            <div className="mt-0.5 font-mono text-xs font-semibold text-cyan-300">{formatRate(live?.download_bps ?? 0)}</div>
          </div>
          <div className="rounded-xl border border-cyan-500/20 bg-[#081326]/90 px-2.5 py-2">
            <div className="text-[10px] text-slate-400">上传</div>
            <div className="mt-0.5 font-mono text-xs font-semibold text-emerald-300">{formatRate(live?.upload_bps ?? 0)}</div>
          </div>
          <div className="rounded-xl border border-cyan-500/20 bg-[#081326]/90 px-2.5 py-2">
            <div className="text-[10px] text-slate-400">连接 / 节点</div>
            <div className="mt-0.5 font-mono text-xs font-semibold text-white">{(live?.active_connections ?? 0).toLocaleString()} / {live?.fresh_node_count ?? 0}</div>
          </div>
        </div>

        {/* Left: Giant 3D Live Arcs Globe + Live Waveform */}
        <div className="flex min-h-0 flex-col gap-3 sm:gap-4">
          <div className="relative flex min-h-[260px] flex-1 flex-col overflow-hidden rounded-2xl border border-cyan-500/20 bg-[radial-gradient(ellipse_at_center,rgba(14,42,84,0.45),rgba(5,11,24,0.92))] sm:min-h-[340px]">
            <div className="pointer-events-none absolute top-3.5 left-4 z-10 flex flex-wrap items-center gap-2 text-[11px]">
              <span className="inline-flex items-center gap-1.5 rounded-full border border-cyan-400/30 bg-[#071124]/80 px-2.5 py-1 text-cyan-200 backdrop-blur-md">
                <Radio size={11} className="text-cyan-400" />
                {`实时地理飞线 · ${arcs.length} 条活跃路径`}
              </span>
              <span className="inline-flex items-center gap-1.5 rounded-full border border-slate-700/80 bg-[#071124]/75 px-2.5 py-1 text-slate-300 backdrop-blur-md">
                <span className="h-2 w-2 rounded-full bg-cyan-400" />来源→节点
                <span className="ml-1.5 h-2 w-2 rounded-full bg-emerald-400" />节点→目标
              </span>
            </div>
            <div className="relative min-h-0 flex-1">
              <button
                type="button"
                onClick={() => setView(defaultView)}
                className="absolute bottom-3 right-3 z-10 rounded-lg border border-slate-700/80 bg-[#071124]/85 px-2.5 py-1 text-[11px] text-slate-300 backdrop-blur-md hover:border-cyan-400/50 hover:text-white"
              >
                重置视角
              </button>
              <Globe
                regions={regions}
                selectedId={effectiveSelectedRegion}
                view={view}
                arcs={arcs}
                forceTheme="dark"
                onSpin={(dx, dy) => setView(prev => ({
                  lon: ((prev.lon + dx + 540) % 360) - 180,
                  lat: Math.max(-75, Math.min(75, prev.lat + dy)),
                }))}
                onSelect={id => {
                  setSelectedRegion(id)
                  const target = regionView(id)
                  if (target) {
                    setView({ lon: target.lon, lat: Math.max(-60, Math.min(60, target.lat)) })
                  }
                }}
              />
            </div>
          </div>

          <div className="h-44 shrink-0 rounded-2xl border border-cyan-500/20 bg-[#081326]/85 px-4 py-3">
            <div className="mb-1.5 flex items-center justify-between text-xs">
              <span className="inline-flex items-center gap-1.5 font-semibold text-slate-200">
                <Activity size={13} className="text-cyan-400" />
                近 3 分钟实时吞吐波形
              </span>
              <span className="font-mono text-[11px] text-slate-400 tabular-nums">
                峰值 ↓ {formatRate(series.peakDown)} · ↑ {formatRate(series.peakUp)}
              </span>
            </div>
            <div className="h-28 w-full">
              <ResponsiveContainer width="100%" height="100%">
                <AreaChart data={series.points} margin={{ top: 6, right: 8, left: -12, bottom: 0 }}>
                  <defs>
                    <linearGradient id={`noc-d-${gradId}`} x1="0" y1="0" x2="0" y2="1">
                      <stop offset="0%" stopColor="#22d3ee" stopOpacity={0.38} />
                      <stop offset="100%" stopColor="#22d3ee" stopOpacity={0} />
                    </linearGradient>
                    <linearGradient id={`noc-u-${gradId}`} x1="0" y1="0" x2="0" y2="1">
                      <stop offset="0%" stopColor="#34d399" stopOpacity={0.3} />
                      <stop offset="100%" stopColor="#34d399" stopOpacity={0} />
                    </linearGradient>
                  </defs>
                  <YAxis
                    domain={[0, series.maxRate]}
                    tickFormatter={v => formatCompactAxisRate(Number(v))}
                    tick={{ fontSize: 10, fill: '#64748b' }}
                    axisLine={false}
                    tickLine={false}
                    width={54}
                    tickCount={3}
                  />
                  <Area type="monotone" dataKey="downloadBps" stroke="#22d3ee" strokeWidth={2.2} fill={`url(#noc-d-${gradId})`} isAnimationActive={false} />
                  <Area type="monotone" dataKey="uploadBps" stroke="#34d399" strokeWidth={1.8} fill={`url(#noc-u-${gradId})`} isAnimationActive={false} />
                </AreaChart>
              </ResponsiveContainer>
            </div>
          </div>
        </div>

        {/* Right: 3 Live Intelligence Cards */}
        <div className="flex min-h-0 flex-col gap-3 sm:gap-3.5 lg:overflow-y-auto lg:pr-0.5">
          {/* Card 1: Top Live Source Clients */}
          <section className="rounded-2xl border border-cyan-500/20 bg-[#081326]/85 p-3.5">
            <div className="mb-2 flex items-center justify-between text-xs">
              <span className="inline-flex items-center gap-1.5 font-semibold text-cyan-200">
                <Laptop size={13} className="text-cyan-400" />
                实时活跃发起端 Top
              </span>
              <span className="text-[10.5px] text-slate-400 tabular-nums">
                {topSources.total > topSources.rows.length
                  ? `共 ${topSources.total} 个 · Top ${topSources.rows.length}`
                  : `${topSources.total} 个终端`}
              </span>
            </div>
            <ol className="space-y-2">
              {topSources.rows.length > 0 ? topSources.rows.map((row, idx) => {
                const geoLine = row.geo ? [formatGeoLocation(row.geo), formatGeoNetwork(row.geo, true)].filter(Boolean).join(' · ') : '离线库未命中'
                return (
                  <li key={row.ip} className="rounded-xl border border-slate-800/80 bg-slate-900/50 px-2.5 py-2 text-xs">
                    <div className="flex items-center justify-between gap-2">
                      <div className="flex min-w-0 items-center gap-1.5">
                        <span className="font-mono text-[10.5px] font-semibold text-cyan-400">{String(idx + 1).padStart(2, '0')}</span>
                        <code className="truncate font-mono font-medium text-slate-100">{row.ip}</code>
                      </div>
                      <span className="shrink-0 font-mono font-semibold text-cyan-300 tabular-nums">
                        {row.bps > 0 ? formatRate(row.bps) : formatBytes(row.bytes.toString())}
                      </span>
                    </div>
                    <div className="mt-1 flex items-center justify-between gap-2 text-[10.5px] text-slate-400">
                      <span className="truncate">{geoLine}</span>
                      <span className="shrink-0 tabular-nums">{row.conns} 活跃</span>
                    </div>
                  </li>
                )
              }) : <li className="py-4 text-center text-xs text-slate-500">等待活跃连接数据…</li>}
            </ol>
          </section>

          {/* Card 2: Top Live Apps & Domains */}
          <section className="rounded-2xl border border-cyan-500/20 bg-[#081326]/85 p-3.5">
            <div className="mb-2 flex items-center justify-between text-xs">
              <span className="inline-flex items-center gap-1.5 font-semibold text-emerald-200">
                <Sparkles size={13} className="text-emerald-400" />
                实时热点应用 / 域名
              </span>
              <span className="text-[10.5px] text-slate-400">按瞬时吞吐</span>
            </div>
            <ol className="space-y-1.5">
              {topDomains.length > 0 ? topDomains.map((row, idx) => {
                const svc = identifyService({ domain: row.name })
                const rate = row.upload_bps + row.download_bps
                return (
                  <li key={row.name} className="flex items-center justify-between gap-2 rounded-lg border border-slate-800/70 bg-slate-900/45 px-2.5 py-1.5 text-xs">
                    <div className="flex min-w-0 items-center gap-1.5">
                      <span className="font-mono text-[10.5px] text-slate-500">{String(idx + 1).padStart(2, '0')}</span>
                      <span className="truncate font-medium text-slate-100">{row.name}</span>
                      {svc && (
                        <span className={`shrink-0 rounded-full border px-1.5 py-0 text-[9.5px] font-medium ${serviceToneClass(svc.tone, true)}`}>
                          {svc.name}
                        </span>
                      )}
                    </div>
                    <span className="shrink-0 font-mono font-semibold text-emerald-300 tabular-nums">
                      {rate > 0 ? formatRate(rate) : `${row.active_connections} 条`}
                    </span>
                  </li>
                )
              }) : <li className="py-4 text-center text-xs text-slate-500">暂无实时域名排行</li>}
            </ol>
          </section>

          {/* Card 3: Cluster Node Pulse */}
          <section className="rounded-2xl border border-cyan-500/20 bg-[#081326]/85 p-3.5">
            <div className="mb-2 flex items-center justify-between text-xs">
              <span className="inline-flex items-center gap-1.5 font-semibold text-slate-200">
                <Server size={13} className="text-indigo-400" />
                节点实时脉搏
              </span>
              <span className="text-[10.5px] text-slate-400 tabular-nums">
                {nodePulse.total > topNodes.length
                  ? `共 ${nodePulse.total} 台在线 · Top ${topNodes.length}`
                  : `${nodePulse.total} 台在线`}
              </span>
            </div>
            <ul className="space-y-2">
              {topNodes.length > 0 ? topNodes.map(n => {
                const rate = n.upload_bps + n.download_bps
                const pct = Math.max(4, Math.min(100, Math.round((rate / maxNodeBps) * 100)))
                return (
                  <li key={n.node_id} className="space-y-1 text-xs">
                    <div className="flex items-center justify-between gap-2">
                      <span className="truncate font-medium text-slate-200">{nodeNames.get(n.node_id) ?? n.node_id}</span>
                      <span className="shrink-0 font-mono text-[11px] text-slate-300 tabular-nums">
                        {formatRate(rate)} <span className="text-slate-500">· {n.active_connections}</span>
                      </span>
                    </div>
                    <div className="h-1.5 overflow-hidden rounded-full bg-slate-800">
                      <div className="h-full rounded-full bg-gradient-to-r from-cyan-400 to-indigo-400" style={{ width: `${pct}%` }} />
                    </div>
                  </li>
                )
              }) : <li className="py-4 text-center text-xs text-slate-500">暂无在线上报节点</li>}
            </ul>
          </section>
        </div>
      </div>
    </div>
  )
}
