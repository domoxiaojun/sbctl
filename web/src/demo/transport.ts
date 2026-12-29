import type { Schema, Filters } from '../api/types'
import { createDemoState } from './state'
import { systemRoutes } from './system-routes'
import { overviewRoutes } from './overview-routes'
import { groupsRoutes } from './groups-routes'
import { queriesRoutes } from './queries-routes'
import { metadataRoutes } from './metadata-routes'
import { nodeChecksRoutes } from './node-checks-routes'
import { batchRoutes } from './batch-routes'
import { subscriptionRoutes } from './subscription-routes'
import { grantsRoutes } from './grants-routes'
import { usersRoutes } from './users-routes'
export { paginate } from './paginate'

export function createDemoService(storage?: Pick<Storage, 'getItem' | 'setItem'>, now = () => Date.now()) {
  const demo = createDemoState(storage, now)
  const { advance, state, nodeManagement, save, json, fail } = demo
  return async (req: Request): Promise<Response> => {
    advance()
    const url = new URL(req.url), p = decodeURIComponent(url.pathname.replace('/api/v1', '')), method = req.method
    const nodeRequest = req.clone()
    const body = req.body && req.headers.get('content-type')?.includes('json') ? await req.json() : undefined
    if (p === '/session') {
      if (method === 'DELETE') { state.signedIn = false; save(); return new Response(null, { status: 204 }) }
      if (method === 'POST') {
        const sec = state.security!
        if (sec.totpEnabled) {
          const code = String(body?.totp_code ?? '').trim()
          if (!code) return fail('TOTP_REQUIRED', '账号已启用两步验证，请输入动态验证码或备用恢复码', 401)
          const normalized = code.toUpperCase().replaceAll('-', '').replaceAll(' ', '')
          const recoveryIdx = sec.recoveryCodes.findIndex(rc => rc.replaceAll('-', '') === normalized)
          if (recoveryIdx >= 0) {
            sec.recoveryCodes.splice(recoveryIdx, 1)
          } else if (!/^\d{6}$/.test(code)) {
            return fail('TOTP_INVALID', '动态验证码或备用恢复码无效', 401)
          }
        }
        state.signedIn = true
      }
      if (!state.signedIn) return fail('UNAUTHENTICATED', '请登录管理后台。', 401)
      save(); return json({ admin_id: 'demo-admin', display_name: '管理员', csrf_token: 'synthetic-csrf' } satisfies Schema['Session'])
    }
    if (!state.signedIn) return fail('UNAUTHENTICATED', '请重新登录。', 401)
    if (method !== 'GET' && req.headers.get('X-CSRF-Token') !== 'synthetic-csrf') return fail('CSRF_REJECTED', '请求校验失败。', 403)
    const managed = await nodeManagement(nodeRequest, p)
    if (managed) { save(); return managed }
    const key = req.headers.get('Idempotency-Key')
    if (method === 'POST' && !p.endsWith('/grants/preview') && !key) return fail('KEY_REQUIRED', '缺少请求标识。')
    const signature = JSON.stringify({ method, path: p, body })
    if(key && state.managementRequests?.[key]){const previous=state.managementRequests[key];return previous.signature===signature ? json(previous.result, previous.status ?? 200) : fail('HASH_CONFLICT','请求标识对应其他内容',409)}
    if (key && state.requests[key]) return state.requests[key].signature === signature ? json({ operation_id: state.requests[key].operation_id }, 202) : fail('HASH_CONFLICT', '同一请求标识不能用于不同操作。', 409)
    const f: Filters = { q: url.searchParams.get('q') ?? '', status: url.searchParams.get('status') ?? '', region: url.searchParams.get('region') ?? '', page: Number(url.searchParams.get('page') ?? 1), page_size: Number(url.searchParams.get('page_size') ?? 8), archived: (url.searchParams.get('archived') ?? 'false') as Filters['archived'], sort: (url.searchParams.get('sort') ?? 'name') as Filters['sort'] }
    const context = { ...demo, req, url, p, method, body, key, signature, f }
    return systemRoutes(context) ??
      overviewRoutes(context) ??
      groupsRoutes(context) ??
      queriesRoutes(context) ??
      metadataRoutes(context) ??
      nodeChecksRoutes(context) ??
      batchRoutes(context) ??
      subscriptionRoutes(context) ??
      await grantsRoutes(context) ??
      usersRoutes(context) ??
      fail('NOT_FOUND', '此演示接口尚未提供。', 404)
  }
}
let service: ReturnType<typeof createDemoService> | undefined
export async function demoFetch(request: Request) {
  service ??= createDemoService(sessionStorage)
  await new Promise(resolve => setTimeout(resolve, 160))
  if (request.signal.aborted) throw new DOMException('Aborted', 'AbortError')
  return service(request)
}
