import type { Schema } from '../api/types'
import { type DemoRequest } from './state'

export function groupsRoutes({ state, save, json, fail, p, method, body, key, signature }: DemoRequest) {
  if (p === '/groups' && method === 'GET') return json(state.groups)
  if (p === '/groups' && method === 'POST') {
    const id = String(body?.id ?? '').trim(), name = String(body?.name ?? '').trim()
    if (!/^[a-z][a-z0-9_-]{2,79}$/.test(id) || !name || !Array.isArray(body?.node_ids)) return fail('INVALID_REQUEST', '分组参数无效', 422)
    const nodeIDs = [...new Set<string>(body.node_ids)].sort()
    const missing = nodeIDs.find(nid => !state.nodes.some(n => n.id === nid))
    if (missing) return fail('NOT_FOUND', `节点不存在: ${missing}`, 404)
    const existing = state.groups.find(g => g.id === id)
    const oldSet = new Set(existing?.node_ids ?? [])
    if (existing) { existing.name = name; existing.node_ids = nodeIDs } else state.groups.push({ id, name, node_ids: nodeIDs })
    const changed = oldSet.size !== nodeIDs.length || nodeIDs.some(nid => !oldSet.has(nid))
    const opIDs: string[] = []
    if (changed) {
      for (const u of state.users.filter(u => u.status !== 'disabled' && u.group_ids.includes(id))) {
        const covered = [...new Set(state.groups.filter(g => u.group_ids.includes(g.id)).flatMap(g => g.node_ids))]
        state.authorizedNodes ??= {}; state.authorizedNodes[u.id] = covered
        u.node_count = covered.length; u.revision++
        opIDs.push(`op-${crypto.randomUUID()}`)
      }
    }
    const result: Schema['SaveGroupResult'] = { id, name, node_ids: nodeIDs, reconciled_users: opIDs.length, operation_ids: opIDs }
    state.managementRequests ??= {}; if (key) state.managementRequests[key] = { signature, result }
    save(); return json(result)
  }
  if (/^\/groups\/[^/]+$/.test(p) && method === 'DELETE') {
    const id = p.split('/')[2]
    const g = state.groups.find(x => x.id === id)
    if (!g) return fail('NOT_FOUND', '分组不存在', 404)
    if (state.users.some(u => u.group_ids.includes(id))) return fail('GROUP_IN_USE', '分组仍存在用户授权', 409)
    const sole = g.node_ids.find(nid => state.groups.filter(x => x.id !== id && x.node_ids.includes(nid)).length === 0)
    if (sole) return fail('GROUP_IN_USE', `节点 ${sole} 仅归属于当前分组`, 409)
    state.groups = state.groups.filter(x => x.id !== id); save(); return json({ deleted: true, id } satisfies Schema['DeleteGroupResult'])
  }
}
