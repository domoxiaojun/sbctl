import type { Node } from '@/api/types'

export function nodeAvgLatency(node: Node): number | null {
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

export function fleetSummary(allNodes: Node[]) {
  const engines = [...new Set(allNodes.map(n => n.version).filter(Boolean))].sort(compareSemverLike)
  const agents = [...new Set(allNodes.map(n => n.agent_version).filter(Boolean))].sort(compareSemverLike)
  const maxEngine = engines.at(-1) ?? ''
  const maxAgent = agents.at(-1) ?? ''

  let online = 0
  let agentOnline = 0
  let highLatency = 0
  let quotaWarn = 0
  let drift = 0
  let versionSkew = 0
  const latPool: number[] = []

  for (const n of allNodes) {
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
      onlineRate: allNodes.length ? Math.round((online / allNodes.length) * 100) : 0,
      agentOnline,
      fleetAvgMs,
      highLatency,
      quotaWarn,
      drift,
      versionSkew,
    },
  }
}
