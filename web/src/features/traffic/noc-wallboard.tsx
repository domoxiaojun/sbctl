import { useEffect, useId, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { useQuery } from '@tanstack/react-query'
import { Activity, ArrowDown, ArrowUp, Globe as GlobeIcon, Laptop, Minimize2, Server } from '@/shared/ui/icons'
import { Area, AreaChart, ResponsiveContainer, YAxis } from 'recharts'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { Globe } from '@/features/overview'
import { buildLiveGlobeArcs } from '@/features/overview'
import { defaultView, regionView, type Region, type View } from '@/shared/lib/regions'
import { formatBytes, formatFullClockDateTime, formatRate } from '@/shared/lib/format'
import { formatGeoLocation, formatGeoNetwork, normalizeIpLiteral } from '@/shared/lib/ip-geo'
import { buildLiveChartSeries, formatCompactAxisRate } from '@/shared/lib/live-chart'
import { identifyService, serviceToneClass } from '@/shared/lib/service-intel'
import { useTimezone } from '@/shared/lib/timezone'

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

  useEffect(() => {
    if (!open) return
    const prevOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    return () => {
      document.body.style.overflow = prevOverflow
    }
  }, [open])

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

  useEffect(() => {
    if (!open) return
    const timer = window.setInterval(() => setClock(new Date()), 1000)
    return () => window.clearInterval(timer)
  }, [open])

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

  if (!open || typeof document === 'undefined') return null

  const totalBps = (live?.download_bps ?? 0) + (live?.upload_bps ?? 0)
  const displayClock = formatFullClockDateTime(clock, timeZone)
  const maxNodeBps = topNodes[0] ? Math.max(1, topNodes[0].upload_bps + topNodes[0].download_bps) : 1

  const wallboard = (
    <div
      role="dialog"
      aria-modal="true"
      aria-label="全屏监控大屏"
      className="fixed inset-0 z-[1000] flex h-dvh w-screen flex-col overflow-hidden bg-[#090b10] text-zinc-100"
    >
      {/* Clean Command Masthead */}
      <header className="flex h-14 shrink-0 items-center justify-between gap-2 border-b border-white/[0.08] bg-[#0d1017] px-3 sm:gap-4 sm:px-6">
        <div className="flex min-w-0 items-center gap-2 sm:gap-3">
          <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-blue-600 text-white">
            <GlobeIcon size={16} />
          </div>
          <div className="min-w-0">
            <div className="flex items-center gap-1.5 sm:gap-2">
              <span className="truncate text-sm font-semibold tracking-tight text-white">
                <span className="hidden sm:inline">SBCTL </span>监控大屏
              </span>
              <span className="inline-flex shrink-0 items-center gap-1.5 rounded-md border border-emerald-500/25 bg-emerald-500/10 px-1.5 py-0.5 text-[10.5px] font-medium text-emerald-400">
                <span className="h-1.5 w-1.5 rounded-full bg-emerald-400" />
                {isStreamLive ? '实时推送' : '定时刷新'}
              </span>
              {scopeLabel && (
                <span className="hidden truncate rounded-md border border-white/[0.08] bg-white/[0.04] px-2 py-0.5 text-[11px] text-zinc-400 md:inline">
                  {scopeLabel}
                </span>
              )}
            </div>
          </div>
        </div>

        {/* 4 Aligned KPI Columns */}
        <div className="flex shrink-0 items-center gap-2.5 tabular-nums sm:gap-6">
          <div className="text-right">
            <div className="text-[10.5px] text-zinc-400">实时总速率</div>
            <div className="font-mono text-base font-semibold text-white sm:text-lg">{formatRate(totalBps)}</div>
          </div>
          <div className="hidden h-7 w-px bg-white/[0.08] sm:block" />
          <div className="hidden text-xs sm:grid sm:gap-0.5">
            <div className="flex items-center justify-end gap-1.5 text-blue-400">
              <ArrowDown size={11} />
              <span className="font-mono font-medium">{formatRate(live?.download_bps ?? 0)}</span>
            </div>
            <div className="flex items-center justify-end gap-1.5 text-teal-400">
              <ArrowUp size={11} />
              <span className="font-mono font-medium">{formatRate(live?.upload_bps ?? 0)}</span>
            </div>
          </div>
          <div className="hidden h-7 w-px bg-white/[0.08] md:block" />
          <div className="hidden text-right md:block">
            <div className="text-[10.5px] text-zinc-400">活跃连接</div>
            <div className="font-mono text-sm font-semibold text-zinc-100">{(live?.active_connections ?? 0).toLocaleString()}</div>
          </div>
          <div className="hidden h-7 w-px bg-white/[0.08] md:block" />
          <div className="hidden text-right md:block">
            <div className="text-[10.5px] text-zinc-400">在线节点</div>
            <div className="font-mono text-sm font-semibold text-zinc-100">
              {live?.fresh_node_count ?? 0}
              <span className="text-zinc-500"> / {live?.expected_node_count ?? 0} 台</span>
            </div>
          </div>
          <div className="hidden h-7 w-px bg-white/[0.08] lg:block" />
          <div className="hidden text-right lg:block">
            <div className="text-[10.5px] text-zinc-400">{tzLabel}</div>
            <div className="font-mono text-xs font-medium text-zinc-300">{displayClock}</div>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-white/[0.12] bg-white/[0.05] px-2.5 text-xs font-medium text-zinc-200 transition-colors hover:bg-white/[0.10] hover:text-white sm:px-3"
          >
            <Minimize2 size={13} />
            <span className="sm:hidden">退出</span>
            <span className="hidden sm:inline">退出全屏 (Esc)</span>
          </button>
        </div>
      </header>

      {/* Main 2-Column Stage — stacked scroll on mobile/tablet, pixel-aligned 2-column on desktop */}
      <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto p-3 pb-[max(1.25rem,env(safe-area-inset-bottom))] sm:gap-4 sm:p-4 lg:grid lg:grid-cols-[minmax(0,1.5fr)_minmax(380px,1fr)] lg:overflow-hidden">
        {/* Compact KPI strip for phones & narrow tablets (<768px) */}
        <div className="grid shrink-0 grid-cols-3 gap-2 md:hidden tabular-nums">
          <div className="rounded-xl border border-white/[0.08] bg-[#11151d] px-3 py-2">
            <div className="text-[10px] text-zinc-400">下载</div>
            <div className="mt-0.5 font-mono text-xs font-semibold text-blue-400">{formatRate(live?.download_bps ?? 0)}</div>
          </div>
          <div className="rounded-xl border border-white/[0.08] bg-[#11151d] px-3 py-2">
            <div className="text-[10px] text-zinc-400">上传</div>
            <div className="mt-0.5 font-mono text-xs font-semibold text-teal-400">{formatRate(live?.upload_bps ?? 0)}</div>
          </div>
          <div className="rounded-xl border border-white/[0.08] bg-[#11151d] px-3 py-2">
            <div className="text-[10px] text-zinc-400">连接 · 节点</div>
            <div className="mt-0.5 font-mono text-xs font-semibold text-zinc-100">{(live?.active_connections ?? 0).toLocaleString()} · {live?.fresh_node_count ?? 0}</div>
          </div>
        </div>

        {/* Left: 3D Globe + 3-Minute Throughput Waveform */}
        <div className="flex shrink-0 flex-col gap-3 sm:gap-4 lg:min-h-0 lg:shrink">
          <div data-wallboard-panel="globe" className="relative flex h-[300px] shrink-0 flex-col overflow-hidden rounded-xl border border-white/[0.08] bg-[#0e121a] sm:h-[360px] lg:h-auto lg:min-h-[340px] lg:flex-1 lg:shrink">
            <div className="flex shrink-0 flex-wrap items-center justify-between gap-x-3 gap-y-1 border-b border-white/[0.06] bg-[#0d1119]/90 px-4 py-2.5 text-[11.5px] text-zinc-400">
              <span className="font-medium text-zinc-200">{`实时连接路径 · ${arcs.length} 条`}</span>
              <div className="flex flex-wrap items-center gap-3">
                <span className="inline-flex items-center gap-1.5">
                  <span className="h-1.5 w-1.5 rounded-full bg-blue-400" />来源 → 节点
                </span>
                <span className="inline-flex items-center gap-1.5">
                  <span className="h-1.5 w-1.5 rounded-full bg-teal-400" />节点 → 目标
                </span>
              </div>
            </div>
            <div className="relative min-h-0 flex-1 overflow-hidden">
              <button
                type="button"
                onClick={() => setView(defaultView)}
                className="absolute bottom-3.5 right-3.5 z-10 rounded-lg border border-white/[0.10] bg-[#11151d]/90 px-2.5 py-1 text-[11px] text-zinc-300 transition-colors hover:border-white/[0.20] hover:text-white"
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

          <section data-wallboard-panel="chart" className="flex h-44 shrink-0 flex-col overflow-hidden rounded-xl border border-white/[0.08] bg-[#11151d] lg:h-40">
            <header className="flex shrink-0 items-center justify-between gap-2 border-b border-white/[0.06] px-3 py-2.5 text-xs sm:px-4">
              <span className="inline-flex shrink-0 items-center gap-1.5 font-medium text-zinc-200 sm:gap-2">
                <Activity size={13} className="text-blue-400" />
                近 3 分钟实时速率
              </span>
              <span className="truncate font-mono text-[11px] text-zinc-400 tabular-nums">
                <span className="hidden sm:inline">峰值 </span>↓ {formatRate(series.peakDown)} · ↑ {formatRate(series.peakUp)}
              </span>
            </header>
            <div className="min-h-0 flex-1 overflow-hidden px-3 py-2">
              <ResponsiveContainer width="100%" height="100%">
                <AreaChart data={series.points} margin={{ top: 4, right: 8, left: -12, bottom: 0 }}>
                  <defs>
                    <linearGradient id={`noc-d-${gradId}`} x1="0" y1="0" x2="0" y2="1">
                      <stop offset="0%" stopColor="#3b82f6" stopOpacity={0.28} />
                      <stop offset="100%" stopColor="#3b82f6" stopOpacity={0} />
                    </linearGradient>
                    <linearGradient id={`noc-u-${gradId}`} x1="0" y1="0" x2="0" y2="1">
                      <stop offset="0%" stopColor="#14b8a6" stopOpacity={0.22} />
                      <stop offset="100%" stopColor="#14b8a6" stopOpacity={0} />
                    </linearGradient>
                  </defs>
                  <YAxis
                    domain={[0, series.maxRate]}
                    tickFormatter={v => formatCompactAxisRate(Number(v))}
                    tick={{ fontSize: 10, fill: '#71717a' }}
                    axisLine={false}
                    tickLine={false}
                    width={54}
                    tickCount={3}
                  />
                  <Area type="monotone" dataKey="downloadBps" stroke="#3b82f6" strokeWidth={1.8} fill={`url(#noc-d-${gradId})`} isAnimationActive={false} />
                  <Area type="monotone" dataKey="uploadBps" stroke="#14b8a6" strokeWidth={1.6} fill={`url(#noc-u-${gradId})`} isAnimationActive={false} />
                </AreaChart>
              </ResponsiveContainer>
            </div>
          </section>
        </div>

        {/* Right: 3 Flat, Tabular-Aligned Panels (no box-in-box) */}
        <div className="flex shrink-0 flex-col gap-3 sm:gap-4 lg:min-h-0 lg:shrink lg:overflow-y-auto">
          {/* Panel 1: Active Source IPs */}
          <section data-wallboard-panel="sources" className="shrink-0 overflow-hidden rounded-xl border border-white/[0.08] bg-[#11151d]">
            <header className="flex items-center justify-between border-b border-white/[0.06] px-4 py-2.5 text-xs">
              <span className="inline-flex items-center gap-2 font-medium text-zinc-200">
                <Laptop size={13} className="text-zinc-400" />
                活跃来源 IP
              </span>
              <span className="text-[11px] text-zinc-400 tabular-nums">
                {topSources.total > topSources.rows.length
                  ? `共 ${topSources.total} 个 · 前 ${topSources.rows.length}`
                  : `${topSources.total} 个来源 IP`}
              </span>
            </header>
            <ol className="divide-y divide-white/[0.06]">
              {topSources.rows.length > 0 ? topSources.rows.map((row, idx) => {
                const geoLine = row.geo ? [formatGeoLocation(row.geo), formatGeoNetwork(row.geo, true)].filter(Boolean).join(' · ') : '未知归属地'
                return (
                  <li key={row.ip} className="grid grid-cols-[20px_minmax(0,1fr)_88px] items-center gap-x-2.5 px-4 py-2 text-xs transition-colors hover:bg-white/[0.025]">
                    <span className="font-mono text-[11px] text-zinc-500 tabular-nums">{String(idx + 1).padStart(2, '0')}</span>
                    <div className="min-w-0">
                      <code className="block truncate font-mono text-[12px] font-medium text-zinc-100">{row.ip}</code>
                      <div className="mt-0.5 truncate text-[11px] text-zinc-400">{geoLine}</div>
                    </div>
                    <div className="text-right tabular-nums">
                      <div className="font-mono text-[12px] font-medium text-blue-400">
                        {row.bps > 0 ? formatRate(row.bps) : formatBytes(row.bytes.toString())}
                      </div>
                      <div className="mt-0.5 text-[11px] text-zinc-500">{row.conns} 条活跃</div>
                    </div>
                  </li>
                )
              }) : <li className="px-4 py-5 text-center text-xs text-zinc-500">等待活跃连接数据…</li>}
            </ol>
          </section>

          {/* Panel 2: Active Domains */}
          <section data-wallboard-panel="domains" className="shrink-0 overflow-hidden rounded-xl border border-white/[0.08] bg-[#11151d]">
            <header className="flex items-center justify-between border-b border-white/[0.06] px-4 py-2.5 text-xs">
              <span className="inline-flex items-center gap-2 font-medium text-zinc-200">
                <GlobeIcon size={13} className="text-zinc-400" />
                热门访问域名
              </span>
              <span className="text-[11px] text-zinc-400">按实时速率</span>
            </header>
            <ol className="divide-y divide-white/[0.06]">
              {topDomains.length > 0 ? topDomains.map((row, idx) => {
                const svc = identifyService({ domain: row.name })
                const rate = row.upload_bps + row.download_bps
                return (
                  <li key={row.name} className="grid grid-cols-[20px_minmax(0,1fr)_88px] items-center gap-x-2.5 px-4 py-2 text-xs transition-colors hover:bg-white/[0.025]">
                    <span className="font-mono text-[11px] text-zinc-500 tabular-nums">{String(idx + 1).padStart(2, '0')}</span>
                    <div className="flex min-w-0 items-center gap-1.5">
                      <span className="truncate font-medium text-zinc-200">{row.name}</span>
                      {svc && (
                        <span className={`shrink-0 rounded border px-1.5 py-0 text-[10px] font-medium ${serviceToneClass(svc.tone, true)}`}>
                          {svc.name}
                        </span>
                      )}
                    </div>
                    <span className="text-right font-mono text-[12px] font-medium text-teal-400 tabular-nums">
                      {rate > 0 ? formatRate(rate) : `${row.active_connections} 条`}
                    </span>
                  </li>
                )
              }) : <li className="px-4 py-5 text-center text-xs text-zinc-500">暂无实时域名数据</li>}
            </ol>
          </section>

          {/* Panel 3: Node Live Rates */}
          <section data-wallboard-panel="nodes" className="shrink-0 overflow-hidden rounded-xl border border-white/[0.08] bg-[#11151d]">
            <header className="flex items-center justify-between border-b border-white/[0.06] px-4 py-2.5 text-xs">
              <span className="inline-flex items-center gap-2 font-medium text-zinc-200">
                <Server size={13} className="text-zinc-400" />
                节点实时速率
              </span>
              <span className="text-[11px] text-zinc-400 tabular-nums">
                {nodePulse.total > topNodes.length
                  ? `共 ${nodePulse.total} 台在线 · 前 ${topNodes.length}`
                  : `${nodePulse.total} 台在线`}
              </span>
            </header>
            <ul className="divide-y divide-white/[0.06]">
              {topNodes.length > 0 ? topNodes.map(n => {
                const rate = n.upload_bps + n.download_bps
                const pct = Math.max(3, Math.min(100, Math.round((rate / maxNodeBps) * 100)))
                return (
                  <li key={n.node_id} className="grid grid-cols-[minmax(72px,1fr)_minmax(44px,1fr)_76px_34px] items-center gap-x-2 px-3 py-2 text-xs transition-colors hover:bg-white/[0.025] sm:grid-cols-[minmax(88px,1fr)_minmax(64px,1.1fr)_84px_46px] sm:gap-x-3 sm:px-4">
                    <span className="min-w-0 truncate font-medium text-zinc-200">{nodeNames.get(n.node_id) ?? n.node_id}</span>
                    <div className="h-1.5 overflow-hidden rounded-full bg-white/[0.08]">
                      <div className="h-full rounded-full bg-blue-500" style={{ width: `${pct}%` }} />
                    </div>
                    <span className="whitespace-nowrap text-right font-mono text-[11.5px] font-medium text-zinc-200 tabular-nums">
                      {formatRate(rate)}
                    </span>
                    <span className="whitespace-nowrap text-right font-mono text-[11px] text-zinc-500 tabular-nums">
                      {n.active_connections}
                    </span>
                  </li>
                )
              }) : <li className="px-4 py-5 text-center text-xs text-zinc-500">暂无在线上报节点</li>}
            </ul>
          </section>
        </div>
      </div>
    </div>
  )

  return createPortal(wallboard, document.body)
}
