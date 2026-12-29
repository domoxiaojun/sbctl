import type { Schema } from '../api/types'
import { type DemoRequest } from './state'

export function usersRoutes({ state, now, recomputeUserQuota, normalizeDemoEndpoints, resolveDemoEndpoints, refreshDemoNodeCounts, recordPublication, save, json, fail, p, method, body, key, signature }: DemoRequest) {
  if (method === 'POST' && /^\/users\/[^/]+\/rotate-credentials$/.test(p)) {
    const user = state.users.find(u => u.id === p.split('/')[2])
    if (!user) return fail('NOT_FOUND', '用户不存在。', 404)
    if (user.revision !== body?.revision) return fail('STALE_REVISION', '用户状态已变化，请刷新后重试。', 409)
    if (user.archived) return fail('USER_ARCHIVED', '请先恢复归档用户，再轮换凭证。', 409)
    if (user.status === 'disabled') return fail('USER_DISABLED', '已禁用用户请使用重新启用。', 409)
    if (!body?.reason?.trim()) return fail('INVALID_REQUEST', '请填写轮换原因。', 422)
    const resetSub = body.reset_subscription !== false
    const targetSet = new Set(state.groups.filter(g => user.group_ids.includes(g.id)).flatMap(g => g.node_ids))
    const targetNodes = state.nodes.filter(n => targetSet.has(n.id) && n.enabled !== false)
    if (!targetNodes.length) return fail('GRANT_EMPTY', '所选节点组没有可用的启用节点。', 409)
    if (resetSub) {
      user.subscription_generation++
      state.linkRevisions ??= {}
      state.linkRevisions[user.id] = (state.linkRevisions[user.id] ?? user.revision) + 1
    }
    user.status = 'provisioning'; user.revision++; user.subscription_state = 'pending'; user.node_count = targetNodes.length
    state.authorizedNodes ??= {}; state.authorizedNodes[user.id] = targetNodes.map(n => n.id)
    const op: Schema['Operation'] = { id: `op-${crypto.randomUUID()}`, kind: 'rotate_credentials', subject: user.display_name, user_id: user.id, state: 'queued', created_at: new Date(now()).toISOString(), targets: targetNodes.map(n => ({ node_id: n.id, name: n.name, state: 'queued', message: '等待轮换节点凭证' })), subscription_state: 'pending' }
    state.operationRevisions ??= {}; state.operationRevisions[op.id] = user.revision
    state.operations.unshift(op); recordPublication(user)
    state.userAudits ??= {}; (state.userAudits[user.id] ??= []).unshift({ action: 'rotate_credentials', summary: body.reason.trim(), created_at: new Date(now()).toISOString() })
    state.requests[key!] = { signature, operation_id: op.id }; save()
    return json({ operation_id: op.id }, 202)
  }
  let user: Schema['User'] | undefined
  const isCreate = p === '/users' && method === 'POST', isDisable = /^\/users\/[^/]+\/disable$/.test(p) && method === 'POST', isEnable = /^\/users\/[^/]+\/enable$/.test(p) && method === 'POST'
  if (isCreate) {
    const groupIDs = Array.isArray(body?.group_ids) ? [...new Set<string>(body.group_ids)] : []
    const directGrants = normalizeDemoEndpoints(body?.endpoints)
    if (!body?.display_name?.trim() || groupIDs.length + directGrants.length < 1 || !groupIDs.every((id: string) => state.groups.some(g => g.id === id))) return fail('VALIDATION_ERROR', '请填写名称并选择有效节点组或节点协议。')
    const resolved = resolveDemoEndpoints(groupIDs, directGrants)
    if (!resolved.length) return fail('GRANT_EMPTY', '所选节点组或协议没有可用入口。', 409)
    const targets = new Set(resolved.map(ep => ep.node_id))
    user = { ...state.users[0], metadata_version:0,archived:false,archived_at:null,expires_at:body.expires_at||null,quota_limit_bytes:body.quota_limit_bytes||'0',quota_reset_day:typeof body.quota_reset_day==='number'?body.quota_reset_day:0,quota_upload_bytes:'0',quota_download_bytes:'0',quota_used_bytes:'0',quota_used_percent:0,quota_state:'unconfigured',subscription_generation:1,id: `usr-${crypto.randomUUID()}`, display_name: body.display_name.trim(), note: body.note ?? '', status: 'provisioning', revision: 1, group_ids: groupIDs, direct_grants: directGrants, active_endpoints: resolved, node_count: targets.size, subscription_state: 'pending', created_at: new Date(now()).toISOString(), quality: { ...state.users[0].quality, started_at: new Date(now()).toISOString(), has_historical_gap: false, gap_count: 0 } }
    recomputeUserQuota(user)
    state.users.unshift(user)
    state.authorizedNodes ??= {}; state.authorizedNodes[user.id] = [...targets]
    refreshDemoNodeCounts()
  } else if (isDisable || isEnable) {
    user = state.users.find(u => u.id === p.split('/')[2]); if (!user) return fail('NOT_FOUND', '用户不存在。', 404)
    if (user.revision !== body?.revision) return fail('STALE_REVISION', '用户状态已变化，请刷新后重试。', 409)
    if (!body?.reason?.trim()) return fail('INVALID_REQUEST', '请填写变更原因。', 422)
    if(isEnable && user.archived)return fail('USER_ARCHIVED','请先恢复归档用户',409)
    if(isEnable && user.expires_at && Date.parse(user.expires_at)<=now())return fail('USER_EXPIRED','用户有效期已届满，请先修改或清空到期时间再重新启用',409)
    if(isEnable && user.quota_state === 'exceeded')return fail('USER_QUOTA_EXCEEDED','用户流量配额已用尽，请先重置已用流量或提高配额上限后再重新启用',409)
    if (isEnable && user.status !== 'disabled') return fail('NOT_DISABLED', '只能重新启用已禁用的用户。', 409)
    if (isDisable && user.status === 'disabled') return fail('ALREADY_DISABLED', '用户已经禁用。', 409)
    user.status = isEnable ? 'provisioning' : 'disabled'; user.revision++; user.subscription_state = isEnable ? 'pending' : 'revoke_pending'
    if (isDisable) { user.active_endpoints = [] }
    if (isEnable) { user.subscription_generation++; delete state.linkRevisions?.[user.id]; delete state.authorizedNodes?.[user.id]; user.active_endpoints = resolveDemoEndpoints(user.group_ids, user.direct_grants ?? []) }
    refreshDemoNodeCounts()
  }
  if (user && key) {
    const resolved = isDisable ? resolveDemoEndpoints(user.group_ids, user.direct_grants ?? []) : (user.active_endpoints ?? resolveDemoEndpoints(user.group_ids, user.direct_grants ?? []))
    const targets = new Set(resolved.map(ep => ep.node_id))
    const op: Schema['Operation'] = { id: `op-${crypto.randomUUID()}`, kind: isCreate ? 'create_user' : isEnable ? 'enable_user' : 'disable_user', subject: user.display_name, user_id: user.id, state: 'queued', created_at: new Date(now()).toISOString(), targets: state.nodes.filter(n => targets.has(n.id)).map(n => ({ node_id: n.id, name: n.name, state: 'queued', message: '已接收，等待执行' })), subscription_state: user.subscription_state }
    user.node_count = isDisable ? 0 : targets.size
    state.operationRevisions ??= {}
    state.operationRevisions[op.id] = user.revision
    state.operations.unshift(op); recordPublication(user); state.requests[key] = { signature, operation_id: op.id }; save(); return json({ operation_id: op.id }, 202)
  }
}
