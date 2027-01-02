import { lazy, Suspense, useCallback, useEffect, useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Button as AntButton, Segmented, Select, Tag } from 'antd'
import {
  Activity, ChevronDown, ChevronRight,
  Laptop, Maximize2, Pause, Play, Radio, Search, User, X,
} from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { Button } from '@/shared/ui/button'
import { FilterSelect } from '@/shared/ui/common'
import { Input } from '@/shared/ui/input'
import { IPGeoBadge } from '@/shared/ui/ip-geo-badge'
import { SortableTh } from '@/shared/ui/sortable-header'
import { useIsMobile } from '@/shared/hooks/use-mobile'
import { explainBlockedConnection } from '@/shared/lib/block-reason'
import { resolveUserDisplay, type LiveRankDimension } from '@/shared/lib/connection-analysis'
import { formatBytes, formatClockTime, formatRate, formatTime } from '@/shared/lib/format'
import { formatGeoLocation, formatGeoNetwork, normalizeIpLiteral, portServiceInfo } from '@/shared/lib/ip-geo'
import type { Region } from '@/shared/lib/regions'
import { identifyService, serviceToneClass, type ServiceMatch } from '@/shared/lib/service-intel'
import { sortRows, toggleSort, type SortDir, type SortState } from '@/shared/lib/table-sort'
import type { TrafficFilters } from '@/shared/lib/traffic'
import { LiveRanksPanel } from './live-ranks-panel'
import { LiveThroughputPanel } from './live-throughput-panel'
import type { UserRef } from './traffic-context'
import { QuickBlockTrigger } from './traffic-quick-block'

const LazyConnectionDetailDrawer = lazy(() => import('./connection-detail-drawer').then(m => ({ default: m.ConnectionDetailDrawer })))
const LazyClientIPProfileDrawer = lazy(() => import('./client-ip-profile-drawer').then(m => ({ default: m.ClientIPProfileDrawer })))
const LazyNocWallboard = lazy(() => import('./noc-wallboard').then(m => ({ default: m.NocWallboard })))

function parseBytesSafe(raw?: string): bigint {
  try {
    return BigInt(raw || '0')
  } catch {
    return 0n
  }
}

type LiveNodeRef = { id: string; name: string; region?: string; enabled?: boolean }
type LiveProps = {
  node?: string
  userId?: string
  nodes?: LiveNodeRef[]
  users?: UserRef[]
  search: TrafficFilters
  update: (next: TrafficFilters) => void
  onDrill: (dimension: 'domains' | 'destination_ips' | 'source_ips', target: string) => void
}

type ActiveConnSortKey = 'source' | 'user' | 'inbound' | 'target' | 'outbound' | 'bps' | 'bytes' | 'started_at'

export function TrafficLivePanel({ node, userId, nodes = [], users = [], search, update, onDrill }: LiveProps) {
  const isMobile = useIsMobile()
  const scopeKey = `${node ?? ''}|${userId ?? ''}`
  const [stream, setStream] = useState<{ scopeKey: string; data: Schema['LiveTraffic']; connected: boolean } | null>(null)
  const streamData = stream?.scopeKey === scopeKey ? stream?.data : undefined
  const streamConnected = Boolean(streamData && stream?.connected)
  const [showActive, setShowActive] = useState(true)
  const [liveViewMode, setLiveViewMode] = useState<'table' | 'by_source'>('table')
  const [expandedGroups, setExpandedGroups] = useState<Record<string, boolean>>({})
  const [selectedConnKey, setSelectedConnKey] = useState<string | null>(null)
  const [externalDetailRow, setExternalDetailRow] = useState<Schema['TrafficConnection'] | null>(null)
  const [inspectedSourceIp, setInspectedSourceIp] = useState<string | null>(null)
  const [wallboardOpen, setWallboardOpen] = useState(false)
  const [activeFilter, setActiveFilter] = useState('')
  const [activeSourceIp, setActiveSourceIp] = useState<string | undefined>(undefined)
  const [activeNet, setActiveNet] = useState<'all' | 'tcp' | 'udp'>('all')
  const [hideDirect, setHideDirect] = useState(false)
  const [activeSort, setActiveSort] = useState<SortState<ActiveConnSortKey>>({ key: 'bps', dir: 'desc' })
  const handleActiveSort = (column: ActiveConnSortKey, defaultDir: SortDir) => setActiveSort(prev => toggleSort(prev, column, defaultDir))
  const [frozen, setFrozen] = useState<{ scopeKey: string; data: Schema['LiveTraffic'] } | null>(null)
  const [visible, setVisible] = useState(() => typeof document === 'undefined' ? true : document.visibilityState !== 'hidden')
  const [online, setOnline] = useState(() => typeof navigator === 'undefined' ? true : navigator.onLine !== false)
  const [fallbackArmedFor, setFallbackArmedFor] = useState<{ scopeKey: string; armed: boolean }>(() => ({
    scopeKey,
    armed: typeof EventSource === 'undefined',
  }))
  const fallbackArmed = typeof EventSource === 'undefined' || (fallbackArmedFor.scopeKey === scopeKey && fallbackArmedFor.armed)
  const frozenData = frozen && frozen.scopeKey === scopeKey ? frozen.data : undefined
  const isFrozen = Boolean(frozenData)
  const markDisconnected = useCallback(() => setStream(previous => previous?.connected ? { ...previous, connected: false } : previous), [])

  const nodeNames = useMemo(() => new Map(nodes.map(n => [n.id, n.name])), [nodes])
  const nodeRegions = useMemo(() => {
    const map = new Map<string, string>()
    for (const n of nodes) if (n.region) map.set(n.id, n.region)
    return map
  }, [nodes])
  const activeUserName = userId ? (users.find(u => u.id === userId)?.display_name || userId) : undefined
  const rankDimension: LiveRankDimension = search.live_dimension ?? 'source_ips'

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
    if (!visible || !online || isFrozen || typeof EventSource === 'undefined') return
    const qs = new URLSearchParams()
    if (node) qs.set('node', node)
    if (userId) qs.set('user_id', userId)
    const url = `/api/v1/traffic/live/stream${qs.toString() ? `?${qs.toString()}` : ''}`
    let closed = false
    let attempt = 0
    let es: EventSource | null = null
    let heartbeatTimeout: number | undefined
    let reconnectTimeout: number | undefined
    const fallbackTimer = window.setTimeout(() => { if (!closed) setFallbackArmedFor({ scopeKey, armed: true }) }, 1_500)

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
      setFallbackArmedFor({ scopeKey, armed: true })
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
          setFallbackArmedFor({ scopeKey, armed: false })
          setStream({ scopeKey, data: parsed, connected: true })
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
  }, [node, userId, scopeKey, visible, online, isFrozen, markDisconnected])

  const fallback = useQuery({
    queryKey: ['traffic-live', node ?? '', userId ?? ''],
    queryFn: ({ signal }) => api.trafficLive(node, signal, userId),
    enabled: visible && online && !isFrozen && fallbackArmed && !streamConnected,
    refetchInterval: 2_500,
  })

  const latest = streamConnected ? streamData : [streamData, fallback.data].reduce<Schema['LiveTraffic'] | undefined>((newest, candidate) =>
    candidate && (!newest || Date.parse(candidate.as_of) > Date.parse(newest.as_of)) ? candidate : newest, undefined)
  const live = frozenData ?? latest

  const userNames = useMemo(() => {
    const map = new Map<string, string>()
    for (const u of users) {
      if (u.id && u.display_name) map.set(u.id, u.display_name)
    }
    for (const item of live?.active_items ?? []) {
      if (item.user_id && item.user_name && !map.has(item.user_id)) {
        map.set(item.user_id, item.user_name)
      }
    }
    return map
  }, [users, live?.active_items])

  const wallboardRegions = useMemo<Region[]>(() => {
    const freshByNode = new Map((live?.nodes ?? []).map(n => [n.node_id, n.fresh]))
    const hasLiveNodes = freshByNode.size > 0
    const selectedSet = node ? new Set(node.split(',').map(s => s.trim()).filter(Boolean)) : null
    const map = new Map<string, Region>()
    for (const n of nodes) {
      if (n.enabled === false) continue
      if (selectedSet && !selectedSet.has(n.id)) continue
      const code = (n.region || 'zz').trim().toLowerCase()
      const isOnline = hasLiveNodes ? Boolean(freshByNode.get(n.id)) : false
      const cur = map.get(code)
      if (cur) {
        cur.node_count++
        if (isOnline) cur.online_count++
      } else {
        map.set(code, { id: code, name: code.toUpperCase(), node_count: 1, online_count: isOnline ? 1 : 0 })
      }
    }
    return [...map.values()]
  }, [nodes, node, live?.nodes])

  const wallboardScopeLabel = useMemo(() => {
    const parts: string[] = []
    if (node) {
      const ids = node.split(',').map(s => s.trim()).filter(Boolean)
      if (ids.length === 1) parts.push(`节点：${nodeNames.get(ids[0]) ?? ids[0]}`)
      else if (ids.length > 1) parts.push(`已选 ${ids.length} 台节点`)
    }
    if (activeUserName) parts.push(`用户：${activeUserName}`)
    return parts.length ? parts.join(' · ') : undefined
  }, [node, nodeNames, activeUserName])

  const activeSourceOptions = useMemo(() => {
    const raw = live?.active_items ?? []
    const byIp = new Map<string, { ip: string; count: number; rate: number; geo: string; users: Map<string, string> }>()
    for (const item of raw) {
      const ip = item.source_ip || normalizeIpLiteral(item.source)
      if (!ip) continue
      const rate = Math.max(0, item.upload_bps ?? 0) + Math.max(0, item.download_bps ?? 0)
      const uDisplay = resolveUserDisplay(item.user_id, item.user_name, userNames)
      const existing = byIp.get(ip)
      if (existing) {
        existing.count++
        existing.rate += rate
        if (item.user_id && uDisplay) existing.users.set(item.user_id, uDisplay)
      } else {
        const uMap = new Map<string, string>()
        if (item.user_id && uDisplay) uMap.set(item.user_id, uDisplay)
        byIp.set(ip, { ip, count: 1, rate, geo: item.source_geo ? formatGeoLocation(item.source_geo) : '', users: uMap })
      }
    }
    const list = [...byIp.values()].sort((a, b) => b.rate - a.rate || b.count - a.count || a.ip.localeCompare(b.ip))
    return list.map(entry => {
      const uList = [...entry.users.values()]
      const uCompact = uList.length > 1 ? `${uList[0]} 等 ${uList.length} 人` : (uList[0] ?? '')
      return {
        value: entry.ip,
        searchText: `${entry.ip} ${uList.join(' ')} ${[...entry.users.keys()].join(' ')} ${entry.geo}`.toLowerCase(),
        shortLabel: uCompact ? `${entry.ip} (${uCompact})` : entry.ip,
        label: (
          <div className="py-0.5 text-xs">
            <div className="flex items-center justify-between gap-2">
              <div className="flex min-w-0 items-center gap-1.5">
                <code className="truncate font-mono font-medium">{entry.ip}</code>
                {uCompact && (
                  <span className="inline-flex max-w-28 shrink-0 items-center gap-0.5 truncate rounded bg-primary/10 px-1 py-0 text-[10px] font-medium text-primary">
                    <User size={9} aria-hidden />
                    <span className="truncate">{uCompact}</span>
                  </span>
                )}
              </div>
              <span className="shrink-0 text-[11px] text-muted-foreground tabular-nums">
                {entry.rate > 0 ? `${formatRate(entry.rate)} · ` : ''}{entry.count} 条
              </span>
            </div>
            {entry.geo && <div className="truncate text-[11px] text-muted-foreground">{entry.geo}</div>}
          </div>
        ),
      }
    })
  }, [live?.active_items, userNames])

  const filteredActive = useMemo(() => {
    const raw = live?.active_items ?? []
    const q = activeFilter.trim().toLowerCase()
    const filtered = raw.filter(item => {
      if (userId && item.user_id !== userId) return false
      if (hideDirect && (item.inbound_type || '').toLowerCase() === 'direct') return false
      if (activeNet !== 'all' && (item.network || '').toLowerCase() !== activeNet) return false
      const srcIp = item.source_ip || normalizeIpLiteral(item.source)
      if (activeSourceIp && srcIp !== activeSourceIp) return false
      if (!q) return true
      const uDisplay = resolveUserDisplay(item.user_id, item.user_name, userNames)
      return [
        item.node_id, nodeNames.get(item.node_id), item.inbound, item.inbound_type, item.domain, item.destination_ip,
        item.destination, srcIp, item.outbound, item.rule, item.user_id, uDisplay,
        item.source_geo?.country, item.source_geo?.city, item.destination_geo?.country, item.destination_geo?.city,
      ].filter(Boolean).join(' ').toLowerCase().includes(q)
    })
    return sortRows(filtered, activeSort, {
      source: item => item.source_ip || normalizeIpLiteral(item.source) || '',
      user: item => resolveUserDisplay(item.user_id, item.user_name, userNames) || '',
      inbound: item => `${item.node_id} ${item.inbound || ''}`,
      target: item => item.domain || item.destination_ip || '',
      outbound: item => item.outbound || '',
      bps: item => (item.upload_bps ?? -1) + (item.download_bps ?? -1),
      bytes: item => parseBytesSafe(item.upload_bytes) + parseBytesSafe(item.download_bytes),
      started_at: item => Date.parse(item.started_at || '') || 0,
    }, item => item.connection_id)
  }, [live?.active_items, userId, activeFilter, activeSourceIp, activeNet, hideDirect, activeSort, nodeNames, userNames])

  const groupedBySource = useMemo(() => {
    const map = new Map<string, {
      ip: string
      geo?: Schema['IPGeolocation']
      upBps: number
      downBps: number
      bytes: bigint
      rows: Schema['TrafficConnection'][]
      services: Map<string, ServiceMatch>
      nodes: Set<string>
      users: Map<string, string>
    }>()
    for (const item of filteredActive) {
      const ip = item.source_ip || normalizeIpLiteral(item.source) || '未记录来源 IP'
      const dstIp = item.destination_ip || normalizeIpLiteral(item.destination)
      const svc = identifyService({ domain: item.domain, ip: dstIp, geo: item.destination_geo })
      const uDisplay = resolveUserDisplay(item.user_id, item.user_name, userNames)
      const up = Math.max(0, item.upload_bps ?? 0)
      const down = Math.max(0, item.download_bps ?? 0)
      const bytes = parseBytesSafe(item.upload_bytes) + parseBytesSafe(item.download_bytes)
      let g = map.get(ip)
      if (!g) {
        g = { ip, geo: item.source_geo, upBps: 0, downBps: 0, bytes: 0n, rows: [], services: new Map(), nodes: new Set(), users: new Map() }
        map.set(ip, g)
      }
      if (!g.geo && item.source_geo) g.geo = item.source_geo
      g.upBps += up
      g.downBps += down
      g.bytes += bytes
      g.rows.push(item)
      g.nodes.add(nodeNames.get(item.node_id) ?? item.node_id)
      if (item.user_id && uDisplay) g.users.set(item.user_id, uDisplay)
      if (svc) g.services.set(svc.id, svc)
    }
    return [...map.values()].sort((a, b) =>
      (b.upBps + b.downBps) - (a.upBps + a.downBps) ||
      (b.bytes > a.bytes ? 1 : b.bytes < a.bytes ? -1 : a.ip.localeCompare(b.ip)),
    )
  }, [filteredActive, nodeNames, userNames])

  const selectedIndex = useMemo(() => {
    if (!selectedConnKey) return -1
    return filteredActive.findIndex(item => `${item.node_id}/${item.connection_id}` === selectedConnKey)
  }, [filteredActive, selectedConnKey])
  const selectedRow = selectedIndex >= 0 ? filteredActive[selectedIndex] : externalDetailRow

  if (!live) {
    return (
      <section className="flex flex-wrap items-center justify-between gap-3 rounded-xl border bg-card p-4 text-sm text-muted-foreground" aria-live="polite">
        <span>{!online ? '网络已断开，无法获取实时数据' : fallback.isError ? `实时数据暂时无法连接${fallback.error?.message ? `（${fallback.error.message}）` : ''}` : '正在连接实时数据…'}</span>
        {online && fallback.isError && (
          <Button type="button" size="sm" variant="outline" onClick={() => { void fallback.refetch() }}>重试连接</Button>
        )}
      </section>
    )
  }
  const hasSamples = live.fresh_node_count > 0
  const rateNodes = live.rate_node_count ?? live.fresh_node_count
  const mode = frozenData ? '已暂停' : !online ? '网络离线' : !visible ? '后台暂停' : streamConnected ? '实时推送' : fallback.isError ? '连接异常' : latest === streamData ? '重连中' : '定时刷新'

  const handleDrawerFilter = (patch: TrafficFilters) => {
    update({ traffic_view: 'connections', ...patch })
  }

  return (
    <div className="min-w-0 space-y-4">
      <section className="panel min-w-0 overflow-hidden" aria-label="实时速率与热点排行">
        <header className="panel-header-band flex flex-wrap items-center justify-between gap-2 px-4 py-3 sm:px-5">
          <div className="flex min-w-0 flex-wrap items-center gap-2.5">
            <Radio size={15} className={streamConnected && !frozenData ? 'text-primary' : 'text-muted-foreground'} aria-hidden />
            <h2 className="text-sm font-semibold">实时监控</h2>
            <span className={`inline-flex items-center gap-1.5 rounded-full border px-2 py-0.5 text-[11px] font-medium ${
              streamConnected && !frozenData
                ? 'border-[var(--chart-2)]/35 bg-[var(--chart-2)]/10 text-foreground'
                : 'border-border/70 bg-muted/60 text-muted-foreground'
            }`}>
              {streamConnected && !frozenData && <span className="h-1.5 w-1.5 animate-pulse rounded-full bg-[var(--chart-2)]" />}
              {mode}
            </span>
            <span className="text-xs text-muted-foreground tabular-nums">
              {`${live.fresh_node_count}/${live.expected_node_count} 台上报${live.sampled_at ? ` · ${formatTime(live.sampled_at, true)}` : ''}`}
            </span>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <AntButton
              size="small"
              icon={<Maximize2 size={12} className="text-primary" />}
              onClick={() => setWallboardOpen(true)}
            >
              监控大屏
            </AntButton>
            {(hasSamples || frozenData) && (
              <AntButton
                size="small"
                type={frozenData ? 'primary' : 'default'}
                icon={frozenData ? <Play size={13} /> : <Pause size={13} />}
                onClick={() => setFrozen(frozenData ? null : latest ? { scopeKey, data: latest } : null)}
              >
                {frozenData ? '恢复刷新' : '暂停冻结'}
              </AntButton>
            )}
            {hasSamples && (
              <AntButton
                size="small"
                icon={<Activity size={13} />}
                aria-expanded={showActive}
                aria-controls="traffic-live-connections"
                onClick={() => setShowActive(v => !v)}
              >
                {showActive ? `收起活跃连接 (${live.active_connections})` : `展开活跃连接 (${live.active_connections})`}
              </AntButton>
            )}
          </div>
        </header>

        <div className="grid min-w-0 xl:grid-cols-[minmax(0,1.35fr)_minmax(0,1fr)]">
          <LiveThroughputPanel live={live} rateNodes={rateNodes} hasSamples={hasSamples} />
          <LiveRanksPanel
            live={live}
            nodeNames={nodeNames}
            userNames={userNames}
            dimension={rankDimension}
            onChangeDimension={dim => update({ live_dimension: dim })}
            onSelectSourceIp={ip => {
              setActiveSourceIp(prev => (prev === ip ? undefined : ip))
              setShowActive(true)
            }}
            onInspectSourceIp={ip => setInspectedSourceIp(ip)}
            onSelectNode={nid => update({ node: node === nid ? undefined : nid })}
            onDrill={onDrill}
          />
        </div>
      </section>

      {hasSamples && showActive && (
        <section id="traffic-live-connections" className="panel min-w-0 space-y-3 p-3.5 sm:p-4" aria-label="实时活跃连接">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2.5">
              <h3 className="text-sm font-semibold text-foreground">
                实时活跃连接
                <span className="ml-1.5 text-xs font-normal text-muted-foreground tabular-nums">
                  ({filteredActive.length}{filteredActive.length !== (live.active_items?.length ?? 0) ? ` / ${live.active_items?.length ?? 0}` : ''})
                </span>
              </h3>
              <Segmented
                size="small"
                aria-label="实时连接展示模式"
                value={liveViewMode}
                onChange={v => setLiveViewMode(v as 'table' | 'by_source')}
                options={[
                  { value: 'table', label: '平铺连接' },
                  { value: 'by_source', label: '按来源 IP 分组' },
                ]}
              />
              {userId && (
                <Tag color="blue" closable onClose={() => update({ user_id: undefined })} className="!m-0 text-[11px]">
                  <span className="inline-flex items-center gap-1">
                    <User size={11} />
                    用户：{activeUserName}（实时速率与排行已按该用户聚合）
                  </span>
                </Tag>
              )}
            </div>

            <div className="grid w-full grid-cols-2 items-center gap-2 sm:flex sm:w-auto sm:flex-wrap">
              <Select
                allowClear
                showSearch
                size="middle"
                aria-label="按来源 IP 筛选实时连接"
                className="col-span-2 w-full sm:col-span-1 sm:w-56"
                placeholder={
                  <span className="inline-flex items-center gap-1.5 text-xs">
                    <Laptop size={12} className="text-primary" />
                    <span>筛选来源 IP</span>
                  </span>
                }
                value={activeSourceIp}
                optionLabelProp="shortLabel"
                filterOption={(q, opt) => (opt?.searchText ?? '').includes(q.trim().toLowerCase())}
                options={activeSourceOptions}
                onChange={val => setActiveSourceIp(val || undefined)}
                popupMatchSelectWidth={isMobile ? true : 300}
              />
              <div className="relative col-span-2 sm:col-span-1">
                <Search size={13} className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-muted-foreground" aria-hidden />
                <Input
                  className="h-8 w-full pl-8 pr-6 text-xs sm:w-52"
                  aria-label="筛选实时活跃连接"
                  placeholder="搜索用户 / 域名 / IP / 节点 / 出站…"
                  value={activeFilter}
                  onChange={e => setActiveFilter(e.target.value)}
                />
                {activeFilter && (
                  <button
                    type="button"
                    aria-label="清空实时搜索"
                    onClick={() => setActiveFilter('')}
                    className="absolute right-2 top-1/2 -translate-y-1/2 text-muted-foreground hover:text-foreground"
                  >
                    <X size={12} />
                  </button>
                )}
              </div>
              <FilterSelect
                label="实时传输层过滤"
                triggerClassName="!h-8 !min-h-8 text-xs"
                value={activeNet}
                onChange={v => setActiveNet(v as 'all' | 'tcp' | 'udp')}
                options={[{ value: 'all', label: 'TCP/UDP' }, { value: 'tcp', label: 'TCP' }, { value: 'udp', label: 'UDP' }]}
              />
              <AntButton
                size="middle"
                type={hideDirect ? 'primary' : 'default'}
                className="w-full !text-xs sm:w-auto"
                onClick={() => setHideDirect(v => !v)}
              >
                隐藏端口转发
              </AntButton>
            </div>
          </div>

          {liveViewMode === 'by_source' ? (
            groupedBySource.length > 0 ? (
              <div className="grid gap-2">
                {groupedBySource.map(group => {
                  const open = Boolean(expandedGroups[group.ip])
                  const rate = group.upBps + group.downBps
                  const geoLine = group.geo ? [formatGeoLocation(group.geo), formatGeoNetwork(group.geo, true)].filter(Boolean).join(' · ') : ''
                  return (
                    <div key={group.ip} className="overflow-hidden rounded-xl border border-border/75 bg-card/75">
                      <div className="flex flex-wrap items-center justify-between gap-3 px-3.5 py-2.5">
                        <button
                          type="button"
                          onClick={() => setExpandedGroups(prev => ({ ...prev, [group.ip]: !prev[group.ip] }))}
                          className="flex min-w-0 flex-1 items-center gap-2.5 text-left"
                        >
                          <span className="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
                            {open ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
                          </span>
                          <div className="min-w-0 flex-1">
                            <div className="flex flex-wrap items-center gap-2">
                              <code className="truncate font-mono text-xs font-semibold text-foreground">{group.ip}</code>
                              {[...group.users.entries()].slice(0, 3).map(([uid, label]) => (
                                <Tag key={uid} color="blue" className="!m-0 inline-flex items-center gap-0.5 text-[10px] leading-4">
                                  <User size={9} className="inline shrink-0" aria-hidden />
                                  <span>{label}</span>
                                </Tag>
                              ))}
                              {group.users.size > 3 && (
                                <Tag className="!m-0 text-[10px] leading-4">+{group.users.size - 3} 人</Tag>
                              )}
                              <Tag className="!m-0 text-[10.5px] tabular-nums">{group.rows.length} 活跃</Tag>
                              {[...group.services.values()].slice(0, 4).map(s => (
                                <span key={s.id} className={`rounded-full border px-1.5 py-0 text-[10px] font-medium ${serviceToneClass(s.tone)}`}>
                                  {s.name}
                                </span>
                              ))}
                            </div>
                            <div className="mt-0.5 flex min-w-0 flex-wrap items-center gap-x-3 text-[11px] text-muted-foreground">
                              {geoLine && <span className="min-w-0 max-w-full truncate">{geoLine}</span>}
                              <span className="min-w-0 max-w-full truncate">{[...group.nodes].slice(0, 3).join('、')}</span>
                            </div>
                          </div>
                        </button>
                        <div className="flex shrink-0 items-center gap-3 text-right text-xs tabular-nums">
                          <div>
                            <div className="font-semibold text-foreground">{rate > 0 ? formatRate(rate) : formatBytes(group.bytes.toString())}</div>
                            <div className="text-[11px] text-muted-foreground">↓ {formatRate(group.downBps)} · ↑ {formatRate(group.upBps)}</div>
                          </div>
                          {group.ip !== '未记录来源 IP' && (
                            <div className="flex items-center gap-1.5">
                              <AntButton size="small" onClick={() => setInspectedSourceIp(group.ip)}>
                                来源详情
                              </AntButton>
                              <AntButton size="small" onClick={() => onDrill('source_ips', group.ip)}>
                                历史连接
                              </AntButton>
                            </div>
                          )}
                        </div>
                      </div>
                      {open && (
                        <div className="divide-y divide-border/50 border-t border-border/60 bg-muted/15 px-3.5 py-1.5">
                          {group.rows.map(item => {
                            const dstIp = item.destination_ip || normalizeIpLiteral(item.destination)
                            const itemRate = Math.max(0, item.upload_bps ?? 0) + Math.max(0, item.download_bps ?? 0)
                            return (
                              <button
                                key={`${item.node_id}/${item.connection_id}`}
                                type="button"
                                onClick={() => setSelectedConnKey(`${item.node_id}/${item.connection_id}`)}
                                className="flex w-full flex-wrap items-center justify-between gap-2 py-1.5 text-left text-xs hover:text-primary"
                              >
                                <div className="flex min-w-0 items-center gap-2">
                                  <span className="truncate font-medium text-foreground">{item.domain || dstIp || '未知目标'}</span>
                                  <span className="text-[11px] text-muted-foreground">
                                    {nodeNames.get(item.node_id) ?? item.node_id} · {item.outbound || '—'}
                                  </span>
                                </div>
                                <div className="flex shrink-0 items-center gap-2 tabular-nums">
                                  <span className="font-medium text-foreground">{itemRate > 0 ? formatRate(itemRate) : formatBytes(String(BigInt(item.upload_bytes || '0') + BigInt(item.download_bytes || '0')))}</span>
                                  <ChevronRight size={13} className="text-muted-foreground" />
                                </div>
                              </button>
                            )
                          })}
                        </div>
                      )}
                    </div>
                  )
                })}
              </div>
            ) : (
              <p className="py-6 text-center text-xs text-muted-foreground">没有匹配筛选条件的实时连接。</p>
            )
          ) : isMobile ? (
            filteredActive.length > 0 ? (
              <div className="surface-well space-y-2 rounded-xl p-2">
                {filteredActive.map(item => {
                  const rowKey = `${item.node_id}/${item.connection_id}`
                  const srcIp = item.source_ip || normalizeIpLiteral(item.source)
                  const dstIp = item.destination_ip || normalizeIpLiteral(item.destination)
                  const svc = portServiceInfo(item.destination_port)
                  const appMatch = identifyService({ domain: item.domain, ip: dstIp, geo: item.destination_geo })
                  const isL4Forward = (item.inbound_type || '').toLowerCase() === 'direct'
                  const blockReason = explainBlockedConnection(item)
                  const nodeLabel = nodeNames.get(item.node_id) ?? item.node_id
                  const itemRate = Math.max(0, item.upload_bps ?? 0) + Math.max(0, item.download_bps ?? 0)
                  const totalBytesStr = formatBytes(String(parseBytesSafe(item.upload_bytes) + parseBytesSafe(item.download_bytes)))
                  return (
                    <div
                      key={rowKey}
                      role="button"
                      tabIndex={0}
                      onClick={() => setSelectedConnKey(rowKey)}
                      onKeyDown={e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); setSelectedConnKey(rowKey) } }}
                      className={`space-y-1.5 rounded-xl border border-[var(--tile-border)] bg-card px-3 py-2.5 text-xs shadow-xs transition-colors active:bg-primary/[0.08] ${
                        selectedConnKey === rowKey ? 'border-primary/50 bg-primary/[0.06]' : ''
                      }`}
                    >
                      <div className="flex items-start justify-between gap-2">
                        <div className="min-w-0 flex-1">
                          <div className="flex flex-wrap items-center gap-1.5">
                            <span className="truncate font-semibold text-foreground">
                              {item.domain || dstIp || '目标未知'}
                            </span>
                            {appMatch && (
                              <span className={`shrink-0 rounded-full border px-1.5 py-0 text-[10px] font-medium ${serviceToneClass(appMatch.tone)}`}>
                                {appMatch.name}
                              </span>
                            )}
                            {isL4Forward && <Tag color="orange" className="!m-0 shrink-0 text-[10px] leading-4">L4</Tag>}
                            {svc && !appMatch && <Tag color={svc.sensitive ? 'error' : 'default'} className="!m-0 shrink-0 text-[10px] leading-4">{svc.name}</Tag>}
                          </div>
                        </div>
                        <div className="shrink-0 text-right tabular-nums">
                          <div className="font-semibold text-foreground">
                            {itemRate > 0 ? formatRate(itemRate) : totalBytesStr}
                          </div>
                          <div className="text-[10.5px] text-muted-foreground">
                            {itemRate > 0 ? totalBytesStr : formatClockTime(item.started_at)}
                          </div>
                        </div>
                      </div>
                      <div className="flex min-w-0 flex-wrap items-center justify-between gap-x-2 gap-y-0.5 text-[11px] text-muted-foreground">
                        <span className="inline-flex min-w-0 max-w-full items-center gap-1.5 truncate">
                          <code className="font-mono text-primary">{srcIp || '未记录'}</code>
                          {item.user_id && (
                            <span className="inline-flex shrink-0 items-center gap-0.5 rounded bg-primary/10 px-1 py-0 text-[10px] font-medium text-primary">
                              <User size={9} aria-hidden />
                              {resolveUserDisplay(item.user_id, item.user_name, userNames)}
                            </span>
                          )}
                          {item.source_geo ? ` · ${formatGeoLocation(item.source_geo)}` : ''}
                        </span>
                        <span className="inline-flex min-w-0 max-w-full items-center gap-1 tabular-nums" title={`${nodeLabel} → ${item.outbound || '—'}`}>
                          <span className="min-w-0 truncate">{nodeLabel} → {item.outbound || '—'}</span>
                          {blockReason.blocked && <Tag color="error" className="!m-0 shrink-0 text-[10px] leading-4">拦截</Tag>}
                        </span>
                      </div>
                      {blockReason.blocked && (
                        <div className="truncate text-[11px] font-medium text-destructive/90">
                          {blockReason.summary}
                        </div>
                      )}
                    </div>
                  )
                })}
              </div>
            ) : (
              <p className="py-6 text-center text-xs text-muted-foreground">
                {activeFilter || activeSourceIp || userId || activeNet !== 'all' || hideDirect
                  ? '没有匹配筛选条件的实时活跃连接。'
                  : '当前没有活跃传输连接。'}
              </p>
            )
          ) : (
            <div className="overflow-x-auto rounded-xl border border-border/75">
              <table className="w-full text-xs">
                <thead className="bg-muted/60">
                  <tr className="border-b text-left text-muted-foreground">
                    <SortableTh column="source" label="来源 IP / 归属地" sort={activeSort} onSort={handleActiveSort} defaultDir="asc" className="px-3 py-2" />
                    <SortableTh column="user" label="用户" sort={activeSort} onSort={handleActiveSort} defaultDir="asc" className="px-3 py-2" />
                    <SortableTh column="target" label="目标应用 / 域名 / IP" sort={activeSort} onSort={handleActiveSort} defaultDir="asc" className="px-3 py-2" />
                    <SortableTh column="inbound" label="节点 / 入站" sort={activeSort} onSort={handleActiveSort} defaultDir="asc" className="px-3 py-2" />
                    <SortableTh column="outbound" label="出站 / 规则" sort={activeSort} onSort={handleActiveSort} defaultDir="asc" className="px-3 py-2" />
                    <SortableTh column="bps" label="实时速率" sort={activeSort} onSort={handleActiveSort} align="right" className="px-3 py-2" />
                    <SortableTh column="bytes" label="已传输" sort={activeSort} onSort={handleActiveSort} align="right" className="px-3 py-2" />
                    <th className="w-9 px-2 py-2" scope="col"><span className="sr-only">详情</span></th>
                  </tr>
                </thead>
                <tbody>
                  {filteredActive.map(item => {
                    const rowKey = `${item.node_id}/${item.connection_id}`
                    const srcIp = item.source_ip || normalizeIpLiteral(item.source)
                    const dstIp = item.destination_ip || normalizeIpLiteral(item.destination)
                    const userDisplay = resolveUserDisplay(item.user_id, item.user_name, userNames)
                    const svc = portServiceInfo(item.destination_port)
                    const appMatch = identifyService({ domain: item.domain, ip: dstIp, geo: item.destination_geo })
                    const isL4Forward = (item.inbound_type || '').toLowerCase() === 'direct'
                    const blockReason = explainBlockedConnection(item)
                    const nodeLabel = nodeNames.get(item.node_id) ?? item.node_id
                    return (
                      <tr
                        key={rowKey}
                        onClick={e => {
                          if ((e.target as HTMLElement).closest('button, a, [role="dialog"]')) return
                          setSelectedConnKey(rowKey)
                        }}
                        className={`group/row cursor-pointer border-b align-middle transition-colors last:border-0 ${
                          selectedConnKey === rowKey ? 'bg-primary/[0.08]' : 'hover:bg-primary/[0.04]'
                        }`}
                      >
                        <td className="max-w-44 px-3 py-2">
                          {srcIp ? (
                            <button
                              type="button"
                              className="block truncate font-mono text-primary hover:underline text-left"
                              onClick={() => onDrill('source_ips', srcIp)}
                            >
                              {srcIp}
                            </button>
                          ) : <span className="text-muted-foreground">未记录</span>}
                          {item.source_geo ? (
                            <div className="mt-0.5 truncate text-[11px] text-muted-foreground">{formatGeoLocation(item.source_geo)}</div>
                          ) : srcIp ? (
                            <div className="mt-0.5"><IPGeoBadge ip={srcIp} label="来源 IP" /></div>
                          ) : null}
                        </td>
                        <td className="max-w-36 px-3 py-2">
                          {item.user_id ? (
                            <>
                              <button
                                type="button"
                                onClick={() => update({ user_id: item.user_id })}
                                title={`点击按用户「${userDisplay}」筛选`}
                                className="flex max-w-full items-center gap-1 text-left font-medium text-foreground hover:text-primary hover:underline"
                              >
                                <User size={11} className="shrink-0 text-primary/80" aria-hidden />
                                <span className="truncate">{userDisplay}</span>
                              </button>
                              {userDisplay !== item.user_id && (
                                <div className="mt-0.5 truncate pl-3.5 font-mono text-[10.5px] text-muted-foreground">{item.user_id}</div>
                              )}
                            </>
                          ) : (
                            <span className="text-[11px] text-muted-foreground/80">
                              {isL4Forward ? '端口转发' : '未归属'}
                            </span>
                          )}
                        </td>
                        <td className="max-w-64 px-3 py-2">
                          <div className="flex items-center gap-1.5">
                            <span className="min-w-0 truncate font-medium">
                              {item.domain ? (
                                <button type="button" className="truncate text-foreground hover:text-primary hover:underline text-left" onClick={() => onDrill('domains', item.domain)}>
                                  {item.domain}
                                </button>
                              ) : dstIp ? (
                                <button type="button" className="font-mono text-foreground hover:text-primary hover:underline" onClick={() => onDrill('destination_ips', dstIp)}>
                                  {dstIp}
                                </button>
                              ) : (
                                <span className="text-muted-foreground">目标未知</span>
                              )}
                            </span>
                            {appMatch && (
                              <span className={`shrink-0 rounded-full border px-1.5 py-0 text-[10px] font-medium ${serviceToneClass(appMatch.tone)}`}>
                                {appMatch.name}
                              </span>
                            )}
                            {isL4Forward && <Tag color="orange" className="!m-0 shrink-0 text-[10px] leading-4">L4</Tag>}
                            {svc && !appMatch && <Tag color={svc.sensitive ? 'error' : 'default'} className="!m-0 shrink-0 text-[10px] leading-4">{svc.name}</Tag>}
                            <span className="shrink-0 transition-opacity sm:opacity-0 sm:group-hover/row:opacity-100 sm:focus-within:opacity-100" onClick={e => e.stopPropagation()}>
                              <QuickBlockTrigger domain={item.domain} destinationIp={dstIp} destinationPort={item.destination_port} nodeId={item.node_id} />
                            </span>
                          </div>
                          <div className="mt-0.5 truncate text-[11px] text-muted-foreground tabular-nums">
                            {[
                              dstIp && item.domain ? dstIp : '',
                              item.destination_port ? `:${item.destination_port}` : '',
                              item.destination_geo ? formatGeoLocation(item.destination_geo) : '',
                            ].filter(Boolean).join(' · ') || '—'}
                          </div>
                        </td>
                        <td className="whitespace-nowrap px-3 py-2">
                          <div className="font-medium text-foreground">{nodeLabel}</div>
                          <div className="mt-0.5 font-mono text-[11px] text-muted-foreground">
                            {item.inbound || '—'}{item.inbound_type ? ` · ${item.inbound_type.toUpperCase()}` : ''}
                          </div>
                        </td>
                        <td className="max-w-52 px-3 py-2">
                          <div className="flex items-center gap-1.5">
                            <span className="truncate font-medium text-foreground">{item.outbound || '—'}</span>
                            {blockReason.blocked && <Tag color="error" className="!m-0 shrink-0 text-[10px]">拦截</Tag>}
                          </div>
                          {blockReason.blocked ? (
                            <div
                              className="mt-0.5 truncate text-[11px] font-medium text-destructive/90"
                              title={blockReason.rawRule ? `${blockReason.summary}\n原始规则：${blockReason.rawRule}` : blockReason.summary}
                            >
                              {blockReason.summary}
                            </div>
                          ) : (
                            <div className="mt-0.5 truncate font-mono text-[11px] text-muted-foreground" title={item.rule || undefined}>
                              {item.rule || '—'}
                            </div>
                          )}
                        </td>
                        <td className="whitespace-nowrap px-3 py-2 text-right tabular-nums">
                          {item.upload_bps !== undefined || item.download_bps !== undefined ? (
                            <>
                              <div className="font-semibold text-foreground">↓ {formatRate(item.download_bps ?? 0)}</div>
                              <div className="text-[11px] text-muted-foreground">↑ {formatRate(item.upload_bps ?? 0)}</div>
                            </>
                          ) : <span className="text-muted-foreground">采样中</span>}
                        </td>
                        <td className="whitespace-nowrap px-3 py-2 text-right tabular-nums">
                          <div className="font-semibold text-foreground">{formatBytes(String(parseBytesSafe(item.upload_bytes) + parseBytesSafe(item.download_bytes)))}</div>
                          <div className="text-[11px] text-muted-foreground">{formatClockTime(item.started_at)}</div>
                        </td>
                        <td className="w-9 px-2 py-2 text-right">
                          <button
                            type="button"
                            aria-label="连接详情"
                            onClick={() => setSelectedConnKey(rowKey)}
                            className="inline-flex h-7 w-7 items-center justify-center rounded-lg text-muted-foreground hover:bg-primary/12 hover:text-primary"
                          >
                            <ChevronRight size={14} />
                          </button>
                        </td>
                      </tr>
                    )
                  })}
                  {!filteredActive.length && (
                    <tr>
                      <td colSpan={8} className="py-6 text-center text-muted-foreground">
                        {activeFilter || activeSourceIp || userId || activeNet !== 'all' || hideDirect
                          ? '没有匹配筛选条件的实时活跃连接。'
                          : '当前没有活跃传输连接。'}
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            </div>
          )}
        </section>
      )}

      {selectedRow && (
        <Suspense fallback={null}>
          <LazyConnectionDetailDrawer
        row={selectedRow}
        nodeNames={nodeNames}
        userNames={userNames}
        index={selectedIndex >= 0 ? selectedIndex : 0}
        total={selectedIndex >= 0 ? filteredActive.length : (externalDetailRow ? 1 : 0)}
        onNavigate={nextIdx => {
          const target = filteredActive[nextIdx]
          if (target) {
            setExternalDetailRow(null)
            setSelectedConnKey(`${target.node_id}/${target.connection_id}`)
          }
        }}
        onClose={() => {
          setSelectedConnKey(null)
          setExternalDetailRow(null)
        }}
        onFilter={handleDrawerFilter}
        onInspectSourceIp={ip => setInspectedSourceIp(ip)}
          />
        </Suspense>
      )}
      {inspectedSourceIp && (
        <Suspense fallback={null}>
          <LazyClientIPProfileDrawer
        ip={inspectedSourceIp}
        node={node}
        userId={userId}
        users={users}
        nodeNames={nodeNames}
        onClose={() => setInspectedSourceIp(null)}
        onFilter={handleDrawerFilter}
        onInspectConnection={row => {
          setInspectedSourceIp(null)
          setSelectedConnKey(null)
          setExternalDetailRow(row)
            }}
          />
        </Suspense>
      )}
      {wallboardOpen && (
        <Suspense fallback={null}>
          <LazyNocWallboard
        open={wallboardOpen}
        onClose={() => setWallboardOpen(false)}
        regions={wallboardRegions}
        nodeRegions={nodeRegions}
        nodeNames={nodeNames}
        externalLive={live}
        externalConnected={streamConnected}
        scopeLabel={wallboardScopeLabel}
          />
        </Suspense>
      )}
    </div>
  )
}

