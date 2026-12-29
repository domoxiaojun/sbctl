import type { Schema } from '../api/types'

export type NodeState = { nodes: Schema['Node'][]; groups: Schema['Group'][]; users?: Schema['User'][]; operations?: Schema['Operation'][]; authorizedNodes?: Record<string, string[]>; nodeConfigHistory?: Record<string, Schema['NodeConfigHistoryItem'][]> }

export const applyBillingView = (n: Schema['Node'], b: Schema['NodeBilling']) => {
  const src = b.source || 'inbounds'
  const tz = b.cycle_timezone || 'Asia/Singapore'
  const drainPct = b.auto_drain_percent ?? 0
  const ifaceUsed = BigInt(n.billing.interface_used_bytes || n.billing.used_bytes || '0')
  const inboundUsed = BigInt(n.billing.upload_bytes || '0') + BigInt(n.billing.download_bytes || '0')
  const quota = BigInt(b.quota_bytes || '0')
  const used = src === 'host_interface' ? ifaceUsed : (inboundUsed > 0n ? inboundUsed : BigInt(n.billing.used_bytes || '0'))
  const pct = quota > 0n ? Math.round(Number(used * 10000n / quota)) / 100 : 0
  n.billing = {
    ...n.billing,
    quota_bytes: quota.toString(),
    used_bytes: used.toString(),
    interface_used_bytes: ifaceUsed.toString(),
    reset_day: b.reset_day,
    accounting_mode: b.accounting_mode,
    warn_percent: b.warn_percent,
    source: src,
    cycle_timezone: tz,
    auto_drain_percent: drainPct,
    auto_drained: n.billing.auto_drained ?? false,
    used_percent: pct,
    state: quota === 0n ? 'unconfigured' : pct >= 100 ? 'exceeded' : pct >= b.warn_percent ? 'warning' : n.billing.completeness === 'complete' ? 'normal' : 'unknown',
  }
}
export const hydrateCatalogUsers = (state: () => NodeState, nodeId: string, cat: Schema['ProtocolCatalog'] | null): Schema['ProtocolCatalog'] | null => {
  if (!cat) return null
  const allUsers = state().users ?? []
  return {
    ...cat,
    items: cat.items.map(item => {
      const iid = item.inbound_id
      const managed_users = iid
        ? allUsers
          .filter(u => u.status !== 'disabled' && (u.active_endpoints ?? []).some(ep => ep.node_id === nodeId && ep.inbound_id === iid))
          .map(u => ({ id: u.id, display_name: u.display_name, status: u.status }))
        : []
      return { ...item, managed_users }
    }),
  }
}
export const reconcileDemoUsers = (cur: NodeState, id: string) => {
  const n = cur.nodes.find(x => x.id === id)
  if (!n || n.enabled === false) return []
  const coveredGroups = new Set(cur.groups.filter(g => g.node_ids.includes(id)).map(g => g.id))
  const opIDs: string[] = []
  const stamp = new Date().toISOString()
  for (const u of cur.users ?? []) {
    if (u.status === 'disabled') continue
    if (!u.group_ids.some(gid => coveredGroups.has(gid))) continue
    const auth = cur.authorizedNodes?.[u.id] ?? cur.groups.filter(g => u.group_ids.includes(g.id)).flatMap(g => g.node_ids)
    if (auth.includes(id)) continue
    cur.authorizedNodes ??= {}
    cur.authorizedNodes[u.id] = [...new Set([...auth, id])]
    u.revision++
    u.node_count = cur.authorizedNodes[u.id].length
    n.users_count++
    const opId = `op-${crypto.randomUUID()}`
    opIDs.push(opId)
    cur.operations?.unshift({
      id: opId,
      kind: 'update_grants',
      subject: u.display_name,
      user_id: u.id,
      state: 'queued',
      created_at: stamp,
      targets: [{ node_id: n.id, name: n.name, state: 'queued', message: '等待应用授权' }],
      subscription_state: u.subscription_state,
    })
  }
  return opIDs
}
