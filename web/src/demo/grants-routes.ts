import type { Schema } from '../api/types'
import { type DemoRequest } from './state'

export async function grantsRoutes({ state, now, normalizeDemoEndpoints, resolveDemoEndpoints, refreshDemoNodeCounts, recordPublication, save, json, fail, p, method, body, key, signature }: DemoRequest) {
  if (method === 'POST' && /^\/nodes\/[^/]+\/inbounds\/[^/]+\/users$/.test(p)) {
    const parts = p.split('/')
    const nodeId = parts[2], inboundId = parts[4]
    const node = state.nodes.find(n => n.id === nodeId)
    if (!node) return fail('NOT_FOUND', '节点不存在', 404)
    if (node.enabled === false) return fail('NODE_DISABLED', '节点已暂停，请先恢复启用再管理协议用户', 409)
    const targetEp = (node.managed_endpoints ?? []).find(ep => ep.inbound_id === inboundId && !ep.retiring)
    if (!targetEp) return fail('INBOUND_NOT_GRANTABLE', '该协议入口不存在、配置未就绪或正在退役', 409)
    const addIDs = [...new Set<string>(Array.isArray(body?.add_user_ids) ? body.add_user_ids : [])]
    const removeIDs = [...new Set<string>(Array.isArray(body?.remove_user_ids) ? body.remove_user_ids : [])]
    if (addIDs.length + removeIDs.length < 1) return fail('INVALID_REQUEST', '请至少选择一位需要添加或移除的用户', 422)
    const opIDs: string[] = []
    let addedUsers = 0, removedUsers = 0
    for (const uid of addIDs) {
      const u = state.users.find(x => x.id === uid)
      if (!u) return fail('NOT_FOUND', `用户不存在: ${uid}`, 404)
      if (u.archived) return fail('USER_ARCHIVED', `用户已归档: ${u.display_name}`, 409)
      if (u.status === 'disabled') return fail('USER_DISABLED', `用户已禁用: ${u.display_name}`, 409)
      const dg = normalizeDemoEndpoints([...(u.direct_grants ?? []), { node_id: nodeId, inbound_id: inboundId }])
      u.direct_grants = dg
      const had = (u.active_endpoints ?? []).some(ep => ep.node_id === nodeId && ep.inbound_id === inboundId)
      if (!had) {
        u.active_endpoints = resolveDemoEndpoints(u.group_ids, u.direct_grants)
        const uniqueNodes = [...new Set(u.active_endpoints.map(e => e.node_id))]
        state.authorizedNodes ??= {}; state.authorizedNodes[u.id] = uniqueNodes
        u.node_count = uniqueNodes.length
        u.revision++
        u.status = 'provisioning'
        u.subscription_state = 'pending'
        const opId = `op-${crypto.randomUUID()}`
        opIDs.push(opId)
        state.operations.unshift({ id: opId, kind: 'update_grants', subject: u.display_name, user_id: u.id, state: 'queued', created_at: new Date(now()).toISOString(), targets: [{ node_id: node.id, name: node.name, state: 'queued', message: '等待应用授权' }], subscription_state: 'pending' })
        state.operationRevisions ??= {}; state.operationRevisions[opId] = u.revision
        recordPublication(u)
        addedUsers++
      }
    }
    for (const uid of removeIDs) {
      const u = state.users.find(x => x.id === uid)
      if (!u) return fail('NOT_FOUND', `用户不存在: ${uid}`, 404)
      const coveringGroups = state.groups.filter(g => u.group_ids.includes(g.id) && g.node_ids.includes(nodeId))
      const hasWildcard = (u.direct_grants ?? []).some(d => d.node_id === nodeId && d.inbound_id === '*')
      if (coveringGroups.length > 0 || hasWildcard) {
        const expanded = resolveDemoEndpoints(coveringGroups.map(g => g.id), hasWildcard ? [{ node_id: nodeId, inbound_id: '*' }] : [])
          .filter(ep => !(ep.node_id === nodeId && ep.inbound_id === inboundId))
          .map(ep => ({ node_id: ep.node_id, inbound_id: ep.inbound_id }))
        u.group_ids = u.group_ids.filter(gid => !coveringGroups.some(cg => cg.id === gid))
        u.direct_grants = normalizeDemoEndpoints([
          ...(u.direct_grants ?? []).filter(d => !(d.node_id === nodeId && d.inbound_id === '*')),
          ...expanded,
        ])
      }
      u.direct_grants = (u.direct_grants ?? []).filter(d => !(d.node_id === nodeId && d.inbound_id === inboundId))
      const had = (u.active_endpoints ?? []).some(ep => ep.node_id === nodeId && ep.inbound_id === inboundId)
      if (had) {
        u.active_endpoints = resolveDemoEndpoints(u.group_ids, u.direct_grants)
        const uniqueNodes = [...new Set(u.active_endpoints.map(e => e.node_id))]
        state.authorizedNodes ??= {}; state.authorizedNodes[u.id] = uniqueNodes
        u.node_count = uniqueNodes.length
        u.revision++
        if (u.status !== 'disabled') {
          u.status = 'provisioning'
          u.subscription_state = uniqueNodes.length ? 'pending' : 'revoked'
        }
        const opId = `op-${crypto.randomUUID()}`
        opIDs.push(opId)
        state.operations.unshift({ id: opId, kind: 'update_grants', subject: u.display_name, user_id: u.id, state: 'queued', created_at: new Date(now()).toISOString(), targets: [{ node_id: node.id, name: node.name, state: 'queued', message: '等待撤销该协议入口权限' }], subscription_state: u.subscription_state })
        state.operationRevisions ??= {}; state.operationRevisions[opId] = u.revision
        recordPublication(u)
        removedUsers++
      }
    }
    refreshDemoNodeCounts()
    const result: Schema['UpdateInboundUsersResult'] = { node_id: nodeId, inbound_id: inboundId, added_users: addedUsers, removed_users: removedUsers, operation_ids: opIDs }
    state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
  }
  if (method === 'POST' && /^\/users\/[^/]+\/grants(?:\/preview)?$/.test(p)) {
    const user = state.users.find(u => u.id === p.split('/')[2])
    if (!user) return fail('NOT_FOUND', '用户不存在。', 404)
    if (user.revision !== body?.revision) return fail('STALE_REVISION', '用户状态已变化，请刷新后重试。', 409)
    if (user.status === 'disabled') return fail('USER_DISABLED', '请先重新启用用户，再调整授权。', 409)
    const groupIDs = Array.isArray(body?.group_ids) ? [...new Set<string>(body.group_ids)].sort() : []
    const directGrants = normalizeDemoEndpoints(body?.endpoints)
    if (groupIDs.length + directGrants.length < 1 || !groupIDs.every((id: string) => state.groups.some(g => g.id === id))) return fail('INVALID_REQUEST', '请选择有效节点组或节点协议。', 422)
    const wantedEps = resolveDemoEndpoints(groupIDs, directGrants)
    if (!wantedEps.length) return fail('GRANT_EMPTY', '所选节点组或协议没有可管理入口。')
    const wantedKeySet = new Set(wantedEps.map(ep => `${ep.node_id}/${ep.inbound_id}`))
    const currentEps = user.active_endpoints ?? resolveDemoEndpoints(user.group_ids, user.direct_grants ?? [])
    const currentKeySet = new Set(currentEps.map(ep => `${ep.node_id}/${ep.inbound_id}`))
    const currentNodeSet = new Set(state.authorizedNodes?.[user.id] ?? currentEps.map(ep => ep.node_id))
    const wantedNodeSet = new Set(wantedEps.map(ep => ep.node_id))
    const pendingNodes = new Set(state.operations.filter(op => op.user_id === user.id && !['completed', 'superseded'].includes(op.state)).flatMap(op => op.targets.filter(t => t.state !== 'verified').map(t => t.node_id)))
    const toSummary = (ep: Schema['UserActiveEndpoint']): Schema['GrantEndpointSummary'] => ({ node_id: ep.node_id, node_name: ep.node_name, inbound_id: ep.inbound_id, tag: ep.tag, protocol: ep.protocol, port: ep.port })
    const added_endpoints = wantedEps.filter(ep => !currentKeySet.has(`${ep.node_id}/${ep.inbound_id}`)).map(toSummary)
    const retained_endpoints = wantedEps.filter(ep => currentKeySet.has(`${ep.node_id}/${ep.inbound_id}`)).map(toSummary)
    const removed_endpoints = currentEps.filter(ep => !wantedKeySet.has(`${ep.node_id}/${ep.inbound_id}`)).map(toSummary)
    const addedNodeSet = new Set(added_endpoints.map(e => e.node_id))
    const retainedNodeSet = new Set(retained_endpoints.map(e => e.node_id))
    const removedNodeSet = new Set(removed_endpoints.map(e => e.node_id))
    const nodes = state.nodes.map(n => ({ id: n.id, name: n.name })).sort((a, b) => a.id.localeCompare(b.id))
    const added = nodes.filter(n => addedNodeSet.has(n.id))
    const retained = nodes.filter(n => !addedNodeSet.has(n.id) && retainedNodeSet.has(n.id))
    const removed = nodes.filter(n => removedNodeSet.has(n.id) || (!wantedNodeSet.has(n.id) && (currentNodeSet.has(n.id) || pendingNodes.has(n.id))))
    const changed = JSON.stringify([...user.group_ids].sort()) !== JSON.stringify(groupIDs) || JSON.stringify(user.direct_grants ?? []) !== JSON.stringify(directGrants) || added.length + removed.length + added_endpoints.length + removed_endpoints.length > 0
    const unsigned = { revision: user.revision, group_ids: groupIDs, endpoints: directGrants, added, retained, removed, added_endpoints, retained_endpoints, removed_endpoints, changed }
    const hash = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(JSON.stringify({ user_id: user.id, ...unsigned })))
    const preview = { ...unsigned, preview_hash: [...new Uint8Array(hash)].map(v => v.toString(16).padStart(2, '0')).join('') } satisfies Schema['GrantPreview']
    if (p.endsWith('/preview')) return json(preview)
    if (!body.reason?.trim()) return fail('INVALID_REQUEST', '请填写调整原因。', 422)
    if (body.preview_hash !== preview.preview_hash) return fail('GRANT_PREVIEW_CHANGED', '节点组或授权状态已变化，请重新预览并确认。', 409)
    if (!changed) return fail('GRANT_UNCHANGED', '授权范围没有变化。', 409)
    state.linkRevisions ??= {}; state.linkRevisions[user.id] ??= user.revision
    user.group_ids = groupIDs; user.direct_grants = directGrants; user.active_endpoints = wantedEps; user.node_count = wantedNodeSet.size; user.revision++; user.status = 'provisioning'; user.subscription_state = 'pending'
    state.authorizedNodes ??= {}; state.authorizedNodes[user.id] = [...wantedNodeSet]
    refreshDemoNodeCounts()
    const seenTargets = new Set<string>()
    const opTargets = [...removed, ...added, ...retained].filter(n => { if (seenTargets.has(n.id)) return false; seenTargets.add(n.id); return true }).map(n => ({ node_id: n.id, name: n.name, state: 'queued' as const, message: removed.some(r => r.id === n.id) ? '等待撤销访问权限' : '等待应用授权' }))
    const op: Schema['Operation'] = { id: `op-${crypto.randomUUID()}`, kind: 'update_grants', subject: user.display_name, user_id: user.id, state: 'queued', created_at: new Date(now()).toISOString(), targets: opTargets, subscription_state: 'pending' }
    state.operationRevisions ??= {}; state.operationRevisions[op.id] = user.revision
    state.operations.unshift(op); recordPublication(user); state.requests[key!] = { signature, operation_id: op.id }; save()
    return json({ operation_id: op.id }, 202)
  }
}
