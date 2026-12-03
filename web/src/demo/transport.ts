import type { Schema, Filters } from '../api/types'
import { demoPublications, recordDemoPublication } from './subscription-publications'
import { fixtures } from './fixtures'
import { demoHostInterface, demoTraffic, demoTrafficConnections, demoTrafficLive, demoTrafficMinutes } from './traffic'
import { createNodeManagementDemo } from './node-management'

type State = { publications?: Record<string, Schema['PublicationVersion'][]>; managementRequests?: Record<string, { signature: string; result: unknown }>; userAudits?: Record<string, Schema['UserAudit']>; nodeRoutes?: Record<string, Schema['NodeRouteItem'][]> } & ReturnType<typeof fixtures> & { requests: Record<string, { signature: string; operation_id: string }>; signedIn: boolean; operationRevisions?: Record<string, number>; authorizedNodes?: Record<string, string[]>; linkRevisions?: Record<string, number> }
const storageKey = 'sbctl-f0-synthetic-state-v1'
export function paginate<T extends { id?: string; user_id?: string | null; title?: string; name?: string; display_name?: string; subject?: string; status?: string; state?: string; region?: string; upload_bytes?: string; download_bytes?: string; created_at?: string }>(items: T[], f: Filters) {
  const filtered = items.filter(row => (!f.q || `${row.name ?? row.display_name ?? row.subject ?? row.title ?? ''} ${row.id ?? ''}`.toLowerCase().includes(f.q.toLowerCase())) && (!f.status || (row.status ?? row.state) === f.status) && (!f.region || row.region === f.region))
  filtered.sort((a, b) => {
    if (f.sort === 'bytes') {
      const x = BigInt(a.upload_bytes ?? 0) + BigInt(a.download_bytes ?? 0), y = BigInt(b.upload_bytes ?? 0) + BigInt(b.download_bytes ?? 0)
      if (x !== y) return x > y ? -1 : 1
    }
    if (f.sort === 'created' && a.created_at !== b.created_at) return (b.created_at ?? '').localeCompare(a.created_at ?? '')
    return (a.name ?? a.display_name ?? a.id ?? '').localeCompare(b.name ?? b.display_name ?? b.id ?? '', 'zh-CN') || (a.id ?? a.user_id ?? '').localeCompare(b.id ?? b.user_id ?? '')
  })
  const pageSize = Math.min(50, Math.max(1, f.page_size ?? 8)), page = Math.max(1, f.page ?? 1)
  return { items: filtered.slice((page - 1) * pageSize, page * pageSize), total: filtered.length, page, page_size: pageSize }
}
export function createDemoService(storage?: Pick<Storage, 'getItem' | 'setItem'>, now = () => Date.now()) {
  let state: State = { ...fixtures(now()), requests: {}, signedIn: true }
  try { const saved = storage?.getItem(storageKey); if (saved) { const parsed = JSON.parse(saved) as State; if (parsed.marker === state.marker) state = parsed } } catch { /* Synthetic demo can reset if browser storage is unavailable. */ }
  const recomputeUserQuota = (user: Schema['User']) => {
    const up = BigInt(user.quota_upload_bytes || '0')
    const down = BigInt(user.quota_download_bytes || '0')
    const used = up + down
    const limit = BigInt(user.quota_limit_bytes || '0')
    user.quota_upload_bytes = up.toString()
    user.quota_download_bytes = down.toString()
    user.quota_used_bytes = used.toString()
    if (limit <= 0n) {
      user.quota_used_percent = 0
      user.quota_state = 'unconfigured'
      return
    }
    user.quota_used_percent = Math.round(Number(used * 10000n / limit)) / 100
    user.quota_state = used >= limit ? 'exceeded' : used * 100n >= limit * 80n ? 'warning' : 'normal'
  }
  for (const u of state.users) {u.metadata_version??=0;u.archived??=false;u.archived_at??=null;u.expires_at??=null;u.quota_limit_bytes??='0';u.quota_upload_bytes??='0';u.quota_download_bytes??='0';recomputeUserQuota(u);u.subscription_generation??=1}
  for (const n of state.nodes) {n.enabled??=true;n.config_event_seq??=0;n.config_semantic_hash??='';n.config_sync_state??='unknown';n.config_sync_at??=null;n.config_sync_error??=null;n.config_external_drift??=false;n.agent_state??='unregistered';n.agent_version??='';n.agent_last_seen??=null;n.live_fresh??=(n.agent_state==='online' && n.status==='online');n.live_sampled_at??=null;n.live_received_at??=null;n.outbounds??=[];n.outbound_upload_bytes??='0';n.outbound_download_bytes??='0';n.upload_bps??=0;n.download_bps??=0;n.active_connections??=0;n.billing??={quota_bytes:'0',used_bytes:'0',upload_bytes:'0',download_bytes:'0',interface_used_bytes:'0',used_percent:0,reset_day:1,accounting_mode:'both',warn_percent:80,source:'inbounds',cycle_timezone:'Asia/Singapore',auto_drain_percent:0,auto_drained:false,cycle_from:'2026-11-01',cycle_to:'2026-11-30',state:'unconfigured',completeness:'unavailable'};n.billing.interface_used_bytes??='0';n.billing.source??='inbounds';n.billing.cycle_timezone??='Asia/Singapore';n.billing.auto_drain_percent??=0;n.billing.auto_drained??=false}
  const recordPublication = (user: Schema['User']) => recordDemoPublication(state, user, new Date(now()).toISOString())
  for (const user of state.users) if (!state.publications?.[user.id]) recordPublication(user)
  const nodeManagement = createNodeManagementDemo(() => state, storage)
  const save = () => { try { storage?.setItem(storageKey, JSON.stringify(state)) } catch { /* In-memory demo still works. */ } }
  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' } })
  const fail = (code: string, message: string, status = 400) => json({ code, message }, status)
  function advance() {
    for (const op of state.operations.filter(op => op.state === 'queued' || op.state === 'running')) {
      const user = state.users.find(u => u.id === op.user_id)
      const revision = state.operationRevisions?.[op.id]
      if (user && revision !== undefined && revision !== user.revision) {
        op.state = 'superseded'
        op.targets.forEach(target => { if (target.state !== 'verified') { target.state = 'superseded'; target.message = '已由后续用户变更替代' } })
        continue
      }
      const age = now() - Date.parse(op.created_at)
      if (age < 1000) continue
      op.state = 'running'
      op.targets.forEach(t => { const online = state.nodes.find(n => n.id === t.node_id)?.status !== 'offline'; t.state = !online ? 'unreachable' : age > 4000 ? 'verified' : 'applied'; t.message = !online ? '等待管理链路恢复' : age > 4000 ? '演示验证完成' : '演示配置已应用，等待验证' })
      if (age > 4000) {
        op.state = op.targets.some(t => t.state === 'unreachable') ? 'partial' : 'completed'
        op.subscription_state = op.kind === 'disable_user' ? 'revoked' : 'published'
        if (user) { user.subscription_state = op.subscription_state; if (['create_user', 'enable_user', 'update_grants', 'rotate_credentials'].includes(op.kind)) user.status = 'active'; recordPublication(user) }
      }
    }
    save()
  }
  return async (req: Request): Promise<Response> => {
    advance()
    const url = new URL(req.url), p = decodeURIComponent(url.pathname.replace('/api/v1', '')), method = req.method
    const nodeRequest = req.clone()
    const body = req.body && req.headers.get('content-type')?.includes('json') ? await req.json() : undefined
    if (p === '/session') {
      if (method === 'DELETE') { state.signedIn = false; save(); return new Response(null, { status: 204 }) }
      if (method === 'POST') state.signedIn = true
      if (!state.signedIn) return fail('UNAUTHENTICATED', '请登录管理后台。', 401)
      save(); return json({ admin_id: 'demo-admin', display_name: '管理员', csrf_token: 'synthetic-csrf' } satisfies Schema['Session'])
    }
    if (!state.signedIn) return fail('UNAUTHENTICATED', '请重新登录。', 401)
    if (method !== 'GET' && req.headers.get('X-CSRF-Token') !== 'synthetic-csrf') return fail('CSRF_FAILED', '请求校验失败。', 403)
    const managed = await nodeManagement(nodeRequest, p)
    if (managed) { save(); return managed }
    const key = req.headers.get('Idempotency-Key')
    if (method === 'POST' && !p.endsWith('/grants/preview') && !key) return fail('KEY_REQUIRED', '缺少请求标识。')
    const signature = JSON.stringify({ method, path: p, body })
    if(key && state.managementRequests?.[key]){const previous=state.managementRequests[key];return previous.signature===signature ? json(previous.result) : fail('HASH_CONFLICT','请求标识对应其他内容',409)}
    if (key && state.requests[key]) return state.requests[key].signature === signature ? json({ operation_id: state.requests[key].operation_id }, 202) : fail('HASH_CONFLICT', '同一请求标识不能用于不同操作。', 409)
    const f: Filters = { q: url.searchParams.get('q') ?? '', status: url.searchParams.get('status') ?? '', region: url.searchParams.get('region') ?? '', page: Number(url.searchParams.get('page') ?? 1), page_size: Number(url.searchParams.get('page_size') ?? 8), archived: (url.searchParams.get('archived') ?? 'false') as Filters['archived'], sort: (url.searchParams.get('sort') ?? 'name') as Filters['sort'] }
    if (p === '/overview') {
      const reporting = state.nodes.filter(n => n.live_fresh)
      const measured = reporting.filter(n => n.live_rate_valid !== false)
      return json({ fresh_node_count: reporting.length, rate_node_count: measured.length, node_count: state.nodes.length, online_count: state.nodes.filter(n => n.status === 'online').length, degraded_count: state.nodes.filter(n => n.status === 'degraded').length, offline_count: state.nodes.filter(n => n.status === 'offline').length, user_count: state.users.filter(u => u.status !== 'disabled').length, pending_count: state.operations.filter(op => op.state !== 'completed').length, upload_bps: measured.reduce((s, n) => s + n.upload_bps, 0), download_bps: measured.reduce((s, n) => s + n.download_bps, 0), active_connections: reporting.reduce((s, n) => s + n.active_connections, 0), regions: [...new Set(state.nodes.map(n => n.region))].map(id => ({ id, name: state.nodes.find(n => n.region === id)!.location, node_count: state.nodes.filter(n => n.region === id).length, online_count: state.nodes.filter(n => n.region === id && n.status === 'online').length })), operations: state.operations.slice(0, 3), alerts: state.alerts.filter(a => a.state === 'open'), as_of: new Date(now()).toISOString() } satisfies Schema['Overview'])
    }
    if (p === '/traffic') { try { return json(demoTraffic(state, url.searchParams, now())) } catch { return fail('DATE_RANGE_INVALID', '日期范围无效。', 422) } }
    if (p === '/traffic/interface') {
      const node = state.nodes.find(n => n.id === url.searchParams.get('node'))
      return node ? json(demoHostInterface(node, url.searchParams.get('interface'), now())) : fail('NOT_FOUND', '节点不存在', 404)
    }
    if (p === '/traffic/live/minutes') { try { return json(demoTrafficMinutes(state, url.searchParams, now())) } catch { return fail('DATE_RANGE_INVALID', '分钟回看范围无效。', 422) } }
    if (p === '/traffic/live') return json(demoTrafficLive(state, url.searchParams, now()))
    if (p === '/traffic/connections') { try { return json(demoTrafficConnections(state, url.searchParams, now())) } catch { return fail('DATE_RANGE_INVALID', '日期范围无效。', 422) } }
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
    if (method === 'GET') {
      if (p === '/nodes') return json(paginate(state.nodes, f))
      if (/^\/nodes\/[^/]+\/billing\/history$/.test(p)) {
        const node = state.nodes.find(n => n.id === p.split('/')[2])
        if (!node) return fail('NOT_FOUND', '节点不存在', 404)
        const count = Math.min(12, Math.max(1, Number(url.searchParams.get('cycles') || 6)))
        const baseMonth = Date.parse(node.billing.cycle_from + 'T00:00:00Z')
        const cycles: Schema['NodeBillingView'][] = Array.from({ length: count }, (_, i) => {
          const dt = new Date(baseMonth)
          dt.setUTCMonth(dt.getUTCMonth() - i)
          const from = dt.toISOString().slice(0, 10)
          const end = new Date(Date.UTC(dt.getUTCFullYear(), dt.getUTCMonth() + 1, 0)).toISOString().slice(0, 10)
          const factor = i === 0 ? 100n : BigInt(Math.max(20, 95 - i * 12))
          const used = (BigInt(node.billing.used_bytes) * factor / 100n).toString()
          const quota = BigInt(node.billing.quota_bytes)
          const pct = quota > 0n ? Math.round(Number(BigInt(used) * 10000n / quota)) / 100 : 0
          return { ...node.billing, used_bytes: used, upload_bytes: (BigInt(used) / 4n).toString(), download_bytes: (BigInt(used) * 3n / 4n).toString(), interface_used_bytes: (BigInt(used) * 102n / 100n).toString(), used_percent: pct, cycle_from: from, cycle_to: end, auto_drained: i === 0 ? node.billing.auto_drained : false, state: quota === 0n ? 'unconfigured' : pct >= 100 ? 'exceeded' : pct >= node.billing.warn_percent ? 'warning' : 'normal' }
        })
        return json({ node_id: node.id, cycles } satisfies Schema['NodeBillingHistory'])
      }
      if (/^\/nodes\/[^/]+\/routes$/.test(p)) {
        const id = p.split('/')[2]
        if (!state.nodes.some(n => n.id === id)) return fail('NOT_FOUND', '节点不存在', 404)
        return json({ node_id: id, routes: state.nodeRoutes?.[id] ?? [] } satisfies Schema['NodeRoutes'])
      }
      if (/^\/users\/[^/]+\/subscription-access$/.test(p)) {
        const id = p.split('/')[2]
        if (!state.users.some(u => u.id === id)) return fail('NOT_FOUND', '用户不存在', 404)
        return json({ user_id: id, unique_ips_24h: 2, blocked_count: 1, leak_warning: false, items: [{ at: new Date(now() - 120_000).toISOString(), ip: '198.51.100.18', user_agent: 'Mihomo/1.18.9', format: 'mihomo.yaml', status: 'delivered' }, { at: new Date(now() - 3600_000).toISOString(), ip: '203.0.113.42', user_agent: 'TelegramBot (like TwitterBot)', format: 'adaptive', status: 'blocked_bot' }] } satisfies Schema['SubscriptionAccessReport'])
      }
      if (p === '/users') return json(paginate(state.users.filter(u=>f.archived==='all' || u.archived===(f.archived==='true')), f))
      if (/^\/users\/[^/]+\/audit$/.test(p)) return json(state.userAudits?.[p.split('/')[2]] ?? [])
      if (p === '/operations') return json(paginate(state.operations, { ...f, sort: 'created' }))
      if (p === '/alerts') return json(paginate(state.alerts, f))
      if (p.startsWith('/requests/')) { const result = state.requests[p.split('/')[2]]; return result ? json({ operation_id: result.operation_id }) : fail('NOT_FOUND', '没有找到该请求，可检查操作列表。', 404) }
      if (/^\/users\/[^/]+\/subscription\/publications$/.test(p)) {
        const user = state.users.find(u => u.id === p.split('/')[2])
        if (!user) return fail('NOT_FOUND', '用户订阅不存在', 404)
        const values = url.searchParams.getAll('revision')
        if (values.length > 1 || (values.length && !/^[1-9]\d*$/.test(values[0]))) return fail('INVALID_REQUEST', '发布版本必须是正整数', 422)
        const result = demoPublications(state, user, values.length ? Number(values[0]) : null)
        return result ? json(result) : fail('NOT_FOUND', '该用户没有此版本的发布明细', 404)
      }
      if (/^\/users\/[^/]+\/subscription$/.test(p)) { const u = state.users.find(u => u.id === p.split('/')[2]); return u ? json({ state: u.subscription_state, published_nodes: new Set(state.publications?.[u.id]?.at(-1)?.entries.map(e => e.node_id)).size, total_nodes: u.node_count }) : fail('NOT_FOUND', '用户不存在。', 404) }
      for (const [prefix, items] of [['nodes', state.nodes], ['users', state.users], ['operations', state.operations]] as const) {
        if (p.startsWith(`/${prefix}/`)) { const item = items.find(x => x.id === p.split('/')[2]); return item ? json(item) : fail('NOT_FOUND', '记录不存在。', 404) }
      }
    }
    if (method === 'POST' && p === '/users/delete') {
      if (!Array.isArray(body?.users) || body.users.length < 1 || body.users.length > 50 || new Set(body.users.map((u: Schema['UserVersion']) => u.id)).size !== body.users.length) return fail('INVALID_REQUEST', '每次请选择 1 至 50 位不同用户', 422)
      const users: Schema['User'][] = []
      for (const item of body.users as Schema['UserVersion'][]) {
        const user = state.users.find(u => u.id === item.id)
        if (!user) return fail('NOT_FOUND', '用户不存在', 404)
        if (user.metadata_version !== item.version || user.revision !== item.revision) return fail('STALE_REVISION', '用户状态或资料已变化，请刷新后重试', 409)
        if (!user.archived || user.status !== 'disabled' || user.subscription_state !== 'revoked' || state.operations.some(o => o.user_id === user.id && !['completed','superseded'].includes(o.state))) return fail('DELETE_NOT_READY', '仅可删除已归档且撤销完成的用户', 409)
        users.push(user)
      }
      for (const user of users) {
        state.users = state.users.filter(u => u.id !== user.id)
        delete state.publications?.[user.id]
        state.operations.forEach(o => { if (o.user_id === user.id) o.user_id = null })
        state.userAudits ??= {}; (state.userAudits[user.id] ??= []).unshift({ action: 'delete_user', summary: '删除已归档用户，保留历史', created_at: new Date(now()).toISOString() })
      }
      const result = { saved: true, count: users.length }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if(method==='POST' && (p==='/users/archive' || /^\/users\/[^/]+\/(metadata|subscription-reset|quota-reset)$/.test(p))) {
      let result:unknown
      const appendAudit=(id:string,action:string,summary:string)=>{state.userAudits??={};(state.userAudits[id]??=[]).unshift({action,summary,created_at:new Date(now()).toISOString()})}
      if(p==='/users/archive'){
        const users=body.users.map((item:Schema['UserVersion'])=>({item,user:state.users.find(u=>u.id===item.id)})) as {item:Schema['UserVersion'];user:Schema['User']|undefined}[]
        for(const {item,user} of users){if(!user || user.metadata_version!==item.version || user.revision!==item.revision)return fail('STALE_REVISION','用户状态已变化，请刷新后重试',409);if(body.archived && (user.status!=='disabled' || user.subscription_state!=='revoked' || state.operations.some(op=>op.user_id===user.id && !['completed','superseded'].includes(op.state))))return fail('ARCHIVE_NOT_READY','先完成用户禁用和所有节点撤销后归档',409)}
        for(const {user} of users){user!.archived=body.archived;user!.archived_at=body.archived?new Date(now()).toISOString():null;user!.metadata_version++;appendAudit(user!.id,body.archived?'archive_user':'restore_user','更新归档状态，保留身份和历史')}
        result={saved:true,count:users.length}
      } else {
        const user=state.users.find(u=>u.id===p.split('/')[2]);if(!user)return fail('NOT_FOUND','用户不存在',404)
        if(p.endsWith('/metadata')){if(user.metadata_version!==body.version)return fail('STALE_REVISION','用户资料已变化，请重新打开编辑',409);user.display_name=body.display_name.trim();user.note=body.note;user.expires_at=body.expires_at||null;user.quota_limit_bytes=body.quota_limit_bytes||'0';recomputeUserQuota(user);user.metadata_version++;result={saved:true,version:user.metadata_version};appendAudit(user.id,'edit_user','编辑用户名称、备注与配额有效期')}
        else if(p.endsWith('/quota-reset')){if(user.metadata_version!==body?.version)return fail('STALE_REVISION','用户资料已变化，请重新打开操作',409);if(!body?.reason?.trim())return fail('INVALID_REQUEST','请填写重置原因。',422);user.quota_upload_bytes='0';user.quota_download_bytes='0';recomputeUserQuota(user);user.metadata_version++;result={saved:true,version:user.metadata_version,quota_used_bytes:'0'};appendAudit(user.id,'reset_user_quota',body.reason.trim())}
        else {if(user.revision!==body.revision || user.subscription_generation!==body.generation)return fail('STALE_REVISION','订阅已变化，请刷新',409);if(user.status!=='active' || user.subscription_state!=='published')return fail('NOT_READY','订阅未发布或用户已禁用',409);user.subscription_generation++;state.linkRevisions??={};state.linkRevisions[user.id]=(state.linkRevisions[user.id]??user.revision)+1;result={saved:true,generation:user.subscription_generation};appendAudit(user.id,'reset_subscription',body.reason);recordPublication(user)}
      }
      state.managementRequests??={};state.managementRequests[key!]={signature,result};save();return json(result)
    }
    if (method === 'POST' && /^\/nodes\/[^/]+\/routes$/.test(p)) {
      const id = p.split('/')[2]
      if (!state.nodes.some(n => n.id === id)) return fail('NOT_FOUND', '节点不存在', 404)
      const routes: Schema['NodeRouteItem'][] = Array.isArray(body?.routes) ? body.routes.filter((r: Schema['NodeRouteItem']) => r.route_label || r.server_override || r.port_override) : []
      state.nodeRoutes ??= {}; state.nodeRoutes[id] = routes
      const result: Schema['NodeRoutes'] = { node_id: id, routes }
      state.managementRequests ??= {}; if (key) state.managementRequests[key] = { signature, result }
      save(); return json(result)
    }
    if (/^\/alerts\/[^/]+\/ack$/.test(p)) { const alert = state.alerts.find(a => a.id === p.split('/')[2]); if (!alert) return fail('NOT_FOUND', '告警不存在。', 404); alert.state = 'acknowledged'; save(); return json(alert) }
    if (/^\/users\/[^/]+\/subscription-link$/.test(p)) { const u = state.users.find(u => u.id === p.split('/')[2]); if (!u || u.subscription_state !== 'published') return fail('NOT_READY', '订阅尚未发布，当前不能交付。', 409); const revision = state.linkRevisions?.[u.id] ?? u.revision; const base = `https://subscription.example.invalid/s/DEMO-NOT-A-SECRET-${u.id}-r${revision}`; return json({ url: `${base}/surge.conf`, adaptive_url: base, mihomo_url: `${base}/mihomo.yaml`, proxies_url: `${base}/proxies.yaml`, singbox_url: `${base}/sing-box.json`, v2ray_url: `${base}/v2ray.txt` } satisfies Schema['SubscriptionLink']) }
    if (method === 'POST' && /^\/users\/[^/]+\/grants(?:\/preview)?$/.test(p)) {
      const user = state.users.find(u => u.id === p.split('/')[2])
      if (!user) return fail('NOT_FOUND', '用户不存在。', 404)
      if (user.revision !== body?.revision) return fail('STALE_REVISION', '用户状态已变化，请刷新后重试。', 409)
      if (user.status === 'disabled') return fail('USER_DISABLED', '请先重新启用用户，再调整授权。', 409)
      if (!Array.isArray(body.group_ids) || !body.group_ids.length || !body.group_ids.every((id: string) => state.groups.some(g => g.id === id))) return fail('INVALID_REQUEST', '请选择有效节点组。', 422)
      const groupIDs = [...new Set<string>(body.group_ids)].sort()
      const selected = new Set(state.groups.filter(g => groupIDs.includes(g.id)).flatMap(g => g.node_ids))
      if (!selected.size) return fail('GRANT_EMPTY', '所选节点组没有可管理节点。')
      const current = new Set(state.authorizedNodes?.[user.id] ?? state.groups.filter(g => user.group_ids.includes(g.id)).flatMap(g => g.node_ids))
      const pendingNodes = new Set(state.operations.filter(op => op.user_id === user.id && !['completed', 'superseded'].includes(op.state)).flatMap(op => op.targets.filter(t => t.state !== 'verified').map(t => t.node_id)))
      const nodes = state.nodes.map(n => ({ id: n.id, name: n.name })).sort((a, b) => a.id.localeCompare(b.id))
      const added = nodes.filter(n => selected.has(n.id) && !current.has(n.id)), retained = nodes.filter(n => selected.has(n.id) && current.has(n.id))
      const removed = nodes.filter(n => !selected.has(n.id) && (current.has(n.id) || pendingNodes.has(n.id)))
      const changed = JSON.stringify([...user.group_ids].sort()) !== JSON.stringify(groupIDs) || added.length + removed.length > 0
      const unsigned = { revision: user.revision, group_ids: groupIDs, added, retained, removed, changed }
      const hash = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(JSON.stringify({ user_id: user.id, ...unsigned })))
      const preview = { ...unsigned, preview_hash: [...new Uint8Array(hash)].map(v => v.toString(16).padStart(2, '0')).join('') } satisfies Schema['GrantPreview']
      if (p.endsWith('/preview')) return json(preview)
      if (!body.reason?.trim()) return fail('INVALID_REQUEST', '请填写调整原因。', 422)
      if (body.preview_hash !== preview.preview_hash) return fail('GRANT_PREVIEW_CHANGED', '节点组或授权状态已变化，请重新预览并确认。', 409)
      if (!changed) return fail('GRANT_UNCHANGED', '授权范围没有变化。', 409)
      state.linkRevisions ??= {}; state.linkRevisions[user.id] ??= user.revision
      user.group_ids = groupIDs; user.node_count = selected.size; user.revision++; user.status = 'provisioning'; user.subscription_state = 'pending'
      state.authorizedNodes ??= {}; state.authorizedNodes[user.id] = [...selected]
      const op: Schema['Operation'] = { id: `op-${crypto.randomUUID()}`, kind: 'update_grants', subject: user.display_name, user_id: user.id, state: 'queued', created_at: new Date(now()).toISOString(), targets: [...removed, ...added, ...retained].map(n => ({ node_id: n.id, name: n.name, state: 'queued', message: removed.some(r => r.id === n.id) ? '等待撤销访问权限' : '等待应用授权' })), subscription_state: 'pending' }
      state.operationRevisions ??= {}; state.operationRevisions[op.id] = user.revision
      state.operations.unshift(op); recordPublication(user); state.requests[key!] = { signature, operation_id: op.id }; save()
      return json({ operation_id: op.id }, 202)
    }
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
      if (!body?.display_name?.trim() || !Array.isArray(body.group_ids) || !body.group_ids.length || !body.group_ids.every((id: string) => state.groups.some(g => g.id === id))) return fail('VALIDATION_ERROR', '请填写名称并选择有效节点组。')
      const targets = new Set(state.groups.filter(g => body.group_ids.includes(g.id)).flatMap(g => g.node_ids))
      user = { ...state.users[0], metadata_version:0,archived:false,archived_at:null,expires_at:body.expires_at||null,quota_limit_bytes:body.quota_limit_bytes||'0',quota_upload_bytes:'0',quota_download_bytes:'0',quota_used_bytes:'0',quota_used_percent:0,quota_state:'unconfigured',subscription_generation:1,id: `usr-${crypto.randomUUID()}`, display_name: body.display_name.trim(), note: body.note ?? '', status: 'provisioning', revision: 1, group_ids: body.group_ids, node_count: targets.size, subscription_state: 'pending', created_at: new Date(now()).toISOString(), quality: { ...state.users[0].quality, started_at: new Date(now()).toISOString(), has_historical_gap: false, gap_count: 0 } }
      recomputeUserQuota(user)
      state.users.unshift(user)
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
      if (isEnable) { user.subscription_generation++;delete state.linkRevisions?.[user.id]; delete state.authorizedNodes?.[user.id] }
    }
    if (user && key) {
      const targets = new Set(state.groups.filter(g => user!.group_ids.includes(g.id)).flatMap(g => g.node_ids))
      const op: Schema['Operation'] = { id: `op-${crypto.randomUUID()}`, kind: isCreate ? 'create_user' : isEnable ? 'enable_user' : 'disable_user', subject: user.display_name, user_id: user.id, state: 'queued', created_at: new Date(now()).toISOString(), targets: state.nodes.filter(n => targets.has(n.id)).map(n => ({ node_id: n.id, name: n.name, state: 'queued', message: '已接收，等待执行' })), subscription_state: user.subscription_state }
      user.node_count = isDisable ? 0 : targets.size
      state.operationRevisions ??= {}
      state.operationRevisions[op.id] = user.revision
      state.operations.unshift(op); recordPublication(user); state.requests[key] = { signature, operation_id: op.id }; save(); return json({ operation_id: op.id }, 202)
    }
    return fail('NOT_FOUND', '此演示接口尚未提供。', 404)
  }
}
let service: ReturnType<typeof createDemoService> | undefined
export async function demoFetch(request: Request) {
  service ??= createDemoService(sessionStorage)
  await new Promise(resolve => setTimeout(resolve, 160))
  if (request.signal.aborted) throw new DOMException('Aborted', 'AbortError')
  return service(request)
}
