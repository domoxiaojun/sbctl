import { useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Empty, Progress, Segmented, Space, Tag } from 'antd'
import { AlertTriangle, CheckCircle2, Cpu, Gauge, GitBranch, Layers, Server } from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Filters, Node } from '@/api/types'
import { DataState } from '@/shared/ui/common'
import { NodeLatencySummaryBadge } from '@/shared/ui/latency-badge'
import { StatusBadge } from '@/shared/ui/status'
import { formatBytes, formatRate } from '@/shared/lib/format'
import { fetchAllNodes } from '@/shared/lib/grants'

type GroupMode = 'region' | 'group'
type IssueFilter = 'all' | 'offline' | 'high_latency' | 'quota_warn' | 'drift' | 'version_skew'

function nodeAvgLatency(node: Node): number | null {
  const entries = node.endpoint_probe?.entries ?? []
  const latencies = entries
    .filter(e => e.transport === 'tcp' && e.reachable && typeof e.latency_ms === 'number')
    .map(e => e.latency_ms as number)
  if (!latencies.length) return null
  return Math.round(latencies.reduce((s, v) => s + v, 0) / latencies.length)
}

function compareSemverLike(a: string, b: string): number {
  const pa = a.replace(/^v/i, '').split(/[^0-9]+/).map(x => Number(x) || 0)
  const pb = b.replace(/^v/i, '').split(/[^0-9]+/).map(x => Number(x) || 0)
  const len = Math.max(pa.length, pb.length)
  for (let i = 0; i < len; i++) {
    const da = pa[i] ?? 0
    const db = pb[i] ?? 0
    if (da !== db) return da - db
  }
  return a.localeCompare(b)
}

export function NodeFleetMatrix({ listSearch }: { listSearch: Filters }) {
  const [groupMode, setGroupMode] = useState<GroupMode>('region')
  const [issueFilter, setIssueFilter] = useState<IssueFilter>('all')

  const nodesQuery = useQuery({
    queryKey: ['nodes', 'fleet-matrix'],
    queryFn: ({ signal }) => fetchAllNodes(signal, { view: 'full' }),
    refetchInterval: 10_000,
  })
  const groupsQuery = useQuery({
    queryKey: ['groups'],
    queryFn: ({ signal }) => api.groups(signal),
    staleTime: 15_000,
  })

  const allNodes = useMemo(() => nodesQuery.data ?? [], [nodesQuery.data])
  const allGroups = useMemo(() => groupsQuery.data ?? [], [groupsQuery.data])

  const { latestEngine, latestAgent, kpi } = useMemo(() => {
    const engines = [...new Set(allNodes.map(n => n.version).filter(Boolean))].sort(compareSemverLike)
    const agents = [...new Set(allNodes.map(n => n.agent_version).filter(Boolean))].sort(compareSemverLike)
    const maxEngine = engines.at(-1) ?? ''
    const maxAgent = agents.at(-1) ?? ''

    let online = 0
    let enabledTotal = 0
    let agentOnline = 0
    let highLatency = 0
    let quotaWarn = 0
    let drift = 0
    let versionSkew = 0
    const latPool: number[] = []

    for (const n of allNodes) {
      if (n.enabled) enabledTotal++
      if (n.enabled && n.status === 'online') online++
      if (n.agent_state === 'online') agentOnline++
      const avg = nodeAvgLatency(n)
      if (avg !== null) {
        latPool.push(avg)
        if (avg > 150) highLatency++
      } else if (n.endpoint_probe?.status === 'error') {
        highLatency++
      }
      if (n.billing.state === 'warning' || n.billing.state === 'exceeded') quotaWarn++
      if (n.config_external_drift || n.config_sync_state === 'conflict' || n.config_sync_state === 'pending_restart') drift++
      if ((maxEngine && n.version && n.version !== maxEngine) || (maxAgent && n.agent_version && n.agent_version !== maxAgent)) {
        versionSkew++
      }
    }

    const fleetAvgMs = latPool.length ? Math.round(latPool.reduce((s, v) => s + v, 0) / latPool.length) : null
    return {
      latestEngine: maxEngine,
      latestAgent: maxAgent,
      kpi: {
        total: allNodes.length,
        online,
        onlineRate: enabledTotal ? Math.round((online / enabledTotal) * 100) : 0,
        agentOnline,
        fleetAvgMs,
        highLatency,
        quotaWarn,
        drift,
        versionSkew,
      },
    }
  }, [allNodes])

  const filteredNodes = useMemo(() => {
    return allNodes.filter(n => {
      if (issueFilter === 'all') return true
      if (issueFilter === 'offline') return !n.enabled || n.status !== 'online' || n.agent_state !== 'online'
      if (issueFilter === 'high_latency') {
        const avg = nodeAvgLatency(n)
        return (avg !== null && avg > 150) || n.endpoint_probe?.status === 'error'
      }
      if (issueFilter === 'quota_warn') return n.billing.state === 'warning' || n.billing.state === 'exceeded'
      if (issueFilter === 'drift') return n.config_external_drift || n.config_sync_state === 'conflict' || n.config_sync_state === 'pending_restart'
      if (issueFilter === 'version_skew') {
        return (!!latestEngine && !!n.version && n.version !== latestEngine) || (!!latestAgent && !!n.agent_version && n.agent_version !== latestAgent)
      }
      return true
    })
  }, [allNodes, issueFilter, latestEngine, latestAgent])

  const buckets = useMemo(() => {
    const map = new Map<string, { key: string; title: string; subtitle: string; nodes: Node[] }>()
    if (groupMode === 'region') {
      for (const n of filteredNodes) {
        const key = (n.region || 'unknown').toLowerCase()
        const cur = map.get(key) ?? { key, title: n.location || key.toUpperCase(), subtitle: `地区代码 ${key}`, nodes: [] }
        cur.nodes.push(n)
        map.set(key, cur)
      }
    } else {
      const nodeById = new Map(filteredNodes.map(n => [n.id, n]))
      const assigned = new Set<string>()
      for (const g of allGroups) {
        const members = g.node_ids.map(id => nodeById.get(id)).filter((n): n is Node => !!n)
        if (!members.length) continue
        members.forEach(m => assigned.add(m.id))
        map.set(g.id, { key: g.id, title: g.name, subtitle: g.id, nodes: members })
      }
      const ungrouped = filteredNodes.filter(n => !assigned.has(n.id))
      if (ungrouped.length) {
        map.set('_ungrouped', { key: '_ungrouped', title: '未归属分组', subtitle: '独立节点', nodes: ungrouped })
      }
    }
    return [...map.values()].sort((a, b) => b.nodes.length - a.nodes.length || a.title.localeCompare(b.title, 'zh-CN'))
  }, [filteredNodes, groupMode, allGroups])

  if (nodesQuery.isPending || nodesQuery.error) {
    return <section className="panel p-5"><DataState loading={nodesQuery.isPending} error={nodesQuery.error} retry={() => nodesQuery.refetch()} /></section>
  }

  return (
    <section className="space-y-4" aria-label="多节点健康矩阵">
      <div className="grid grid-cols-1 items-stretch gap-3 sm:grid-cols-2 xl:grid-cols-4">
        <div className="panel flex flex-col justify-between p-5">
          <div className="flex items-center justify-between text-xs text-muted-foreground">
            <span>在线健康率</span>
            <CheckCircle2 size={15} className="text-success" />
          </div>
          <div className="mt-2 flex flex-wrap items-baseline gap-2">
            <strong className="text-2xl tabular-nums">{kpi.onlineRate}%</strong>
            <span className="text-xs text-muted-foreground tabular-nums">{kpi.online} / {kpi.total} 节点在线 · Agent {kpi.agentOnline}</span>
          </div>
        </div>
        <div className="panel flex flex-col justify-between p-5">
          <div className="flex items-center justify-between text-xs text-muted-foreground">
            <span>平均入口延迟</span>
            <Gauge size={15} className="text-primary" />
          </div>
          <div className="mt-2 flex flex-wrap items-baseline gap-2">
            <strong className="text-2xl tabular-nums">{kpi.fleetAvgMs !== null ? `${kpi.fleetAvgMs} ms` : '—'}</strong>
            <span className="text-xs text-muted-foreground">高延迟 / 异常 {kpi.highLatency} 台</span>
          </div>
        </div>
        <div className="panel flex flex-col justify-between p-5">
          <div className="flex items-center justify-between text-xs text-muted-foreground">
            <span>版本一致性</span>
            <Cpu size={15} className="text-primary" />
          </div>
          <div className="mt-2 space-y-1 text-xs">
            <div className="truncate">最新内核：<code>{latestEngine || '—'}</code></div>
            <div className="text-muted-foreground">
              {kpi.versionSkew > 0 ? <span className="text-warning">{kpi.versionSkew} 台版本待更新</span> : '所有节点版本一致'}
            </div>
          </div>
        </div>
        <div className="panel flex flex-col justify-between p-5">
          <div className="flex items-center justify-between text-xs text-muted-foreground">
            <span>配额与同步状态</span>
            <AlertTriangle size={15} className={kpi.quotaWarn + kpi.drift > 0 ? 'text-warning' : 'text-muted-foreground'} />
          </div>
          <div className="mt-2 flex flex-wrap gap-2 text-xs">
            <Tag color={kpi.quotaWarn > 0 ? 'warning' : 'default'} className="!m-0">配额预警 {kpi.quotaWarn}</Tag>
            <Tag color={kpi.drift > 0 ? 'error' : 'default'} className="!m-0">配置不同步 {kpi.drift}</Tag>
          </div>
        </div>
      </div>

      <section className="panel p-5 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3 border-b pb-3.5">
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-xs font-medium text-muted-foreground">分组维度：</span>
            <Segmented
              size="small"
              value={groupMode}
              onChange={v => setGroupMode(v as GroupMode)}
              options={[
                { label: '按地区', value: 'region' },
                { label: '按节点组', value: 'group' },
              ]}
            />
          </div>
          <div className="flex flex-wrap items-center gap-1.5">
            {([
              ['all', `全部 (${kpi.total})`],
              ['offline', `离线/异常 (${allNodes.filter(n => !n.enabled || n.status !== 'online' || n.agent_state !== 'online').length})`],
              ['high_latency', `高延迟 (${kpi.highLatency})`],
              ['quota_warn', `配额预警 (${kpi.quotaWarn})`],
              ['drift', `配置不同步 (${kpi.drift})`],
              ['version_skew', `版本落后 (${kpi.versionSkew})`],
            ] as const).map(([key, label]) => (
              <button
                key={key}
                type="button"
                aria-pressed={issueFilter === key}
                onClick={() => setIssueFilter(key)}
                className={`inline-flex h-8 items-center rounded-full border px-3 text-xs transition-colors ${issueFilter === key ? 'border-primary bg-primary/10 font-medium text-primary' : 'border-border bg-card text-muted-foreground hover:bg-muted/60'}`}
              >
                {label}
              </button>
            ))}
          </div>
        </div>

        {buckets.length === 0 ? (
          <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="当前筛选条件下没有需要关注的节点。" />
        ) : (
          <div className="space-y-4">
            {buckets.map(bucket => {
              const onlineInBucket = bucket.nodes.filter(n => n.enabled && n.status === 'online').length
              const pct = Math.round((onlineInBucket / bucket.nodes.length) * 100)
              const versions = [...new Set(bucket.nodes.map(n => n.version).filter(Boolean))]
              return (
                <div key={bucket.key} className="rounded-lg border bg-muted/10 p-3.5 space-y-3">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex flex-wrap items-center gap-2">
                      {groupMode === 'region' ? <Server size={15} className="text-primary" /> : <Layers size={15} className="text-primary" />}
                      <strong className="text-sm">{bucket.title}</strong>
                      <span className="text-xs text-muted-foreground">{bucket.subtitle}</span>
                      <Tag color={pct === 100 ? 'success' : pct >= 50 ? 'warning' : 'error'} className="!m-0 tabular-nums">
                        在线 {onlineInBucket}/{bucket.nodes.length} ({pct}%)
                      </Tag>
                    </div>
                    <Space size={4} wrap>
                      {versions.map(ver => (
                        <Tag key={ver} color={ver === latestEngine ? 'blue' : 'orange'} className="!m-0 text-[11px]">
                          sing-box {ver}{ver !== latestEngine ? ' (待升级)' : ''}
                        </Tag>
                      ))}
                    </Space>
                  </div>

                  <div className="grid grid-cols-1 items-stretch gap-2.5 sm:grid-cols-2 lg:grid-cols-3">
                    {bucket.nodes.map(node => {
                      const hasDrift = node.config_external_drift || node.config_sync_state === 'conflict' || node.config_sync_state === 'pending_restart'
                      const versionBehind = (!!latestEngine && !!node.version && node.version !== latestEngine) || (!!latestAgent && !!node.agent_version && node.agent_version !== latestAgent)
                      const quotaConfigured = node.billing.state !== 'unconfigured' && node.billing.quota_bytes !== '0'
                      return (
                        <Link
                          key={node.id}
                          to="/nodes/$nodeId"
                          params={{ nodeId: node.id }}
                          search={listSearch}
                          className="flex h-full min-w-0 flex-col rounded-lg border bg-card p-3.5 transition-colors hover:border-primary/60 hover:bg-muted/25"
                        >
                          <div className="flex min-w-0 items-start justify-between gap-2">
                            <div className="min-w-0 flex-1">
                              <div className="truncate text-sm font-medium text-foreground">{node.name}</div>
                              <div className="truncate text-[11px] text-muted-foreground">
                                <code>{node.id}</code> · {node.users_count} 位用户
                              </div>
                            </div>
                            <StatusBadge status={!node.enabled ? 'paused' : node.status === 'offline' && node.agent_state === 'unregistered' ? 'unregistered' : node.status} />
                          </div>

                          <div className="mt-2.5 flex min-h-6 flex-wrap items-center gap-1.5">
                            <NodeLatencySummaryBadge probe={node.endpoint_probe} />
                            {hasDrift && (
                              <Tag color="error" className="!m-0 inline-flex items-center gap-1 text-[11px]">
                                <GitBranch size={10} />配置漂移
                              </Tag>
                            )}
                            {versionBehind && <Tag color="orange" className="!m-0 text-[11px]">版本落后</Tag>}
                            {node.agent_state !== 'online' && <Tag color="default" className="!m-0 text-[11px]">Agent {node.agent_state === 'offline' ? '失联' : '未登记'}</Tag>}
                          </div>

                          <div className="mt-auto space-y-1.5 pt-3 text-[11px] text-muted-foreground">
                            <div className="flex items-center justify-between tabular-nums">
                              <span>{node.live_fresh && node.live_rate_valid !== false ? `↓ ${formatRate(node.download_bps)} / ↑ ${formatRate(node.upload_bps)}` : '暂无实时速率'}</span>
                              <span>{node.active_connections} 连接</span>
                            </div>
                            {quotaConfigured && (
                              node.billing.completeness === 'unavailable' ? (
                                <div className="text-[11px] text-muted-foreground">月配额：用量未知</div>
                              ) : (
                                <div>
                                  <div className="flex justify-between tabular-nums">
                                    <span>月配额 {node.billing.completeness === 'partial' ? '≥' : ''}{formatBytes(node.billing.used_bytes)} / {formatBytes(node.billing.quota_bytes)}</span>
                                    <span>{node.billing.used_percent.toFixed(0)}%</span>
                                  </div>
                                  <Progress
                                    percent={Math.min(100, Math.max(0, node.billing.used_percent))}
                                    size={['100%', 4]}
                                    showInfo={false}
                                    strokeColor={node.billing.state === 'exceeded' ? 'var(--destructive)' : node.billing.state === 'warning' ? 'var(--warning)' : 'var(--primary)'}
                                    railColor="var(--muted)"
                                  />
                                </div>
                              )
                            )}
                          </div>
                        </Link>
                      )
                    })}
                  </div>
                </div>
              )
            })}
          </div>
        )}
      </section>
    </section>
  )
}
