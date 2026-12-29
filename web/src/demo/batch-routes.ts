import type { Schema } from '../api/types'
import { type DemoRequest } from './state'

export function batchRoutes({ state, now, recomputeUserQuota, normalizeDemoEndpoints, resolveDemoEndpoints, refreshDemoNodeCounts, recordPublication, save, json, fail, p, method, body, key, signature }: DemoRequest) {
  if (method === 'POST' && p === '/users/batch') {
    const items = Array.isArray(body?.users) ? body.users : []
    const groupIDs = Array.isArray(body?.group_ids) ? [...new Set<string>(body.group_ids)] : []
    const direct = normalizeDemoEndpoints(body?.endpoints)
    if (items.length < 1 || items.length > 50 || (!groupIDs.length && !direct.length) || !groupIDs.every((id: string) => state.groups.some(g => g.id === id))) {
      return fail('INVALID_REQUEST', '请填写 1 至 50 位用户并选择有效的节点组、节点或协议。', 422)
    }
    const active = resolveDemoEndpoints(groupIDs, direct)
    const targetIDs = [...new Set(active.map(ep => ep.node_id))]
    if (!targetIDs.length) return fail('GRANT_EMPTY', '所选范围没有可授权的入口。', 409)
    const createdAt = new Date(now()).toISOString()
    const createdIDs: string[] = []
    for (const raw of items as { display_name?: string; note?: string }[]) {
      const displayName = String(raw.display_name ?? '').trim()
      if (!displayName) return fail('INVALID_REQUEST', '批量创建中的用户名不能为空。', 422)
      const u: Schema['User'] = {
        ...state.users[0],
        metadata_version: 0, archived: false, archived_at: null,
        expires_at: body.expires_at || null,
        quota_limit_bytes: body.quota_limit_bytes || '0',
        quota_reset_day: typeof body.quota_reset_day === 'number' ? body.quota_reset_day : 0,
        quota_upload_bytes: '0', quota_download_bytes: '0', quota_used_bytes: '0', quota_used_percent: 0, quota_state: 'unconfigured',
        subscription_generation: 1, id: `usr-${crypto.randomUUID()}`,
        display_name: displayName, note: String(raw.note ?? ''),
        status: 'provisioning', revision: 1, group_ids: groupIDs,
        direct_grants: [...direct], active_endpoints: [...active],
        node_count: targetIDs.length, subscription_state: 'pending', created_at: createdAt,
        quality: { ...state.users[0].quality, started_at: createdAt, has_historical_gap: false, gap_count: 0 },
      }
      recomputeUserQuota(u)
      state.users.unshift(u)
      createdIDs.push(u.id)
      recordPublication(u)
    }
    const opID = `op-${crypto.randomUUID()}`
    const op: Schema['Operation'] = {
      id: opID, kind: 'batch_create_users', subject: `批量创建 ${createdIDs.length} 位用户`, user_id: null,
      state: 'queued', created_at: createdAt,
      targets: state.nodes.filter(n => targetIDs.includes(n.id)).map(n => ({ node_id: n.id, name: n.name, state: 'queued', message: '已接收，等待执行' })),
      subscription_state: 'pending',
    }
    refreshDemoNodeCounts()
    state.batchUserIds ??= {}; state.batchUserIds[opID] = createdIDs
    state.operations.unshift(op)
    const result: Schema['BatchCreateUsersResult'] = { operation_id: opID, user_ids: createdIDs, count: createdIDs.length }
    state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result, status: 202 }
    state.requests[key!] = { signature, operation_id: opID }; save()
    return json(result, 202)
  }
  if (method === 'POST' && /^\/nodes\/[^/]+\/routes$/.test(p)) {
    const id = p.split('/')[2]
    if (!state.nodes.some(n => n.id === id)) return fail('NOT_FOUND', '节点不存在', 404)
    const rawRoutes: Schema['NodeRouteItem'][] = Array.isArray(body?.routes) ? body.routes : []
    for (const r of rawRoutes) {
      const label = String(r.route_label ?? '').trim()
      if ([...label].length > 60 || /[,;[\]=\r\n\0]/.test(label)) {
        return fail('INVALID_REQUEST', '自定义节点名称最多 60 字且不能包含 , ; [ ] = 或控制字符', 422)
      }
    }
    const routes: Schema['NodeRouteItem'][] = rawRoutes.filter((r: Schema['NodeRouteItem']) => r.route_label || r.server_override || r.port_override)
    state.nodeRoutes ??= {}; state.nodeRoutes[id] = routes
    const result: Schema['NodeRoutes'] = { node_id: id, routes }
    state.managementRequests ??= {}; if (key) state.managementRequests[key] = { signature, result }
    save(); return json(result)
  }
  if (p === '/alerts/ack-batch' && method === 'POST') {
    const ids = Array.isArray(body?.alert_ids) ? body.alert_ids as string[] : []
    const ackAll = body?.ack_all === true
    if (!ackAll && (ids.length < 1 || ids.length > 200)) return fail('INVALID_REQUEST', '请至少选择 1 条且不超过 200 条告警进行批量确认', 422)
    let acknowledged = 0
    for (const alert of state.alerts) {
      if (alert.state === 'open' && (ackAll || ids.includes(alert.id))) {
        alert.state = 'acknowledged'
        acknowledged++
      }
    }
    const result: Schema['AckAlertsBatchResult'] = { acknowledged }
    state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
  }
  if (p === '/users/batch-metadata' && method === 'POST') {
    const userIDs = Array.isArray(body?.user_ids) ? [...new Set<string>(body.user_ids as string[])] : []
    const setExpires = body?.set_expires_at === true
    const setQuota = body?.set_quota_limit === true
    const setResetDay = body?.set_quota_reset_day === true
    if (userIDs.length < 1 || userIDs.length > 100 || (!setExpires && !setQuota && !setResetDay)) {
      return fail('INVALID_REQUEST', '批量修改参数无效', 422)
    }
    const targets = userIDs.map(id => state.users.find(u => u.id === id))
    if (targets.some(u => !u)) return fail('NOT_FOUND', '用户不存在', 404)
    for (const u of targets as Schema['User'][]) {
      if (setExpires) u.expires_at = (body?.expires_at as string | null) ?? null
      if (setQuota) u.quota_limit_bytes = String(body?.quota_limit_bytes || '0')
      if (setResetDay) u.quota_reset_day = Number(body?.quota_reset_day ?? 0)
      u.metadata_version = (u.metadata_version ?? 0) + 1
      recomputeUserQuota(u)
    }
    const result: Schema['BatchUserMetadataResult'] = { updated: userIDs.length, user_ids: userIDs }
    state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
  }
  if (/^\/alerts\/[^/]+\/ack$/.test(p)) { const alert = state.alerts.find(a => a.id === p.split('/')[2]); if (!alert) return fail('NOT_FOUND', '告警不存在。', 404); alert.state = 'acknowledged'; save(); return json(alert) }
}
