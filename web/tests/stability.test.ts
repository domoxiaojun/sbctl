import { afterEach, describe, expect, it, vi } from 'vitest'
import { api, ApiError } from '../src/api/client'
import { submitUserRequest } from '../src/lib/pending-request'
import { trafficSearch } from '../src/lib/traffic'
import { analysisSearch, searchText } from '../src/lib/connection-analysis'

describe('URL search 参数兼容性与越界保护', () => {
  it('把无引号数字和布尔参数规整为受控长度字符串', () => {
    expect(searchText(443, 100)).toBe('443')
    expect(searchText(true, 10)).toBe('true')
    expect(searchText('', 10)).toBeUndefined()
    expect(searchText('x'.repeat(120), 32)).toHaveLength(32)

    const traffic = trafficSearch({ node: 101, protocol: 443, conn_port: 8443, conn_page: 500000 })
    expect(traffic.node).toBe('101')
    expect(traffic.protocol).toBe('443')
    expect(traffic.conn_port).toBe('8443')
    expect(traffic.conn_page).toBe(100000)

    const analysis = analysisSearch({ conn_ip: '2001:db8::1', conn_port: 443, conn_page: 2 })
    expect(analysis.conn_ip).toBe('2001:db8::1')
    expect(analysis.conn_port).toBe('443')
    expect(analysis.conn_page).toBe(2)
  })
})

describe('用户请求挂起锁对确定性 4xx 与网络断连的区分处理', () => {
  const originalWindow = globalThis.window
  const originalStorage = globalThis.sessionStorage
  const originalLocation = globalThis.location
  const originalFetch = globalThis.fetch

  afterEach(() => {
    vi.restoreAllMocks()
    Object.defineProperty(globalThis, 'window', { value: originalWindow, configurable: true })
    Object.defineProperty(globalThis, 'sessionStorage', { value: originalStorage, configurable: true })
    if (originalLocation === undefined) {
      delete (globalThis as Record<string, unknown>).location
    } else {
      Object.defineProperty(globalThis, 'location', { value: originalLocation, configurable: true })
    }
    Object.defineProperty(globalThis, 'fetch', { value: originalFetch, configurable: true })
  })

  function installStorageMocks() {
    const store = new Map<string, string>()
    const events: string[] = []
    Object.defineProperty(globalThis, 'sessionStorage', {
      configurable: true,
      value: {
        getItem: (k: string) => store.get(k) ?? null,
        setItem: (k: string, v: string) => store.set(k, v),
        removeItem: (k: string) => store.delete(k),
      },
    })
    Object.defineProperty(globalThis, 'window', {
      configurable: true,
      value: {
        dispatchEvent: (e: Event) => { events.push(e.type); return true },
        addEventListener: () => undefined,
        removeEventListener: () => undefined,
      },
    })
    return { store, events }
  }

  it('任何未收录的 4xx（如 409 NODE_CREDENTIAL_LIMIT）都会自动解锁', async () => {
    const { store } = installStorageMocks()
    await expect(
      submitUserRequest('create_user', async () => {
        throw new ApiError('NODE_CREDENTIAL_LIMIT', '目标节点已达凭据上限', 409)
      }),
    ).rejects.toThrow('目标节点已达凭据上限')
    expect(store.get('sbctl-pending-create')).toBeUndefined()
  })

  it('网络中断或 5xx 保留挂起锁以便找回恢复', async () => {
    const { store } = installStorageMocks()
    await expect(
      submitUserRequest('disable_user', async () => {
        throw new ApiError('API_UNAVAILABLE', '无法连接管理服务', 0)
      }, 'usr-1'),
    ).rejects.toThrow('无法连接管理服务')
    const saved = JSON.parse(store.get('sbctl-pending-create') ?? '{}')
    expect(saved.kind).toBe('disable_user')
    expect(saved.target_id).toBe('usr-1')
  })

  it('收到 403 CSRF_REJECTED 时自动刷新 /session 并携带新 CSRF 重试一次', async () => {
    const { events } = installStorageMocks()
    Object.defineProperty(globalThis, 'location', { value: { origin: 'https://panel.example.test' }, configurable: true })
    const calls: { url: string; method: string; csrf: string | null }[] = []
    const jsonResp = (body: unknown, status: number) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
    Object.defineProperty(globalThis, 'fetch', {
      configurable: true,
      value: vi.fn(async (req: Request) => {
        const u = new URL(req.url)
        calls.push({ url: u.pathname, method: req.method, csrf: req.headers.get('X-CSRF-Token') })
        if (u.pathname === '/api/v1/session' && req.method === 'GET') {
          return jsonResp({ admin_id: 'adm-1', display_name: '管理员', csrf_token: 'csrf-refreshed' }, 200)
        }
        if (u.pathname === '/api/v1/users' && req.method === 'POST') {
          if (req.headers.get('X-CSRF-Token') !== 'csrf-refreshed') {
            return jsonResp({ code: 'CSRF_REJECTED', message: '会话校验失败' }, 403)
          }
          return jsonResp({ operation_id: 'op-retry-ok' }, 202)
        }
        return jsonResp({}, 500)
      }),
    })

    const res = await api.createUser({ display_name: '多标签恢复测试', note: '', group_ids: ['hk'] }, 'csrf-recover-key-01')
    expect(res).toEqual({ operation_id: 'op-retry-ok' })
    expect(calls.map(c => `${c.method} ${c.url}:${c.csrf}`)).toEqual([
      'POST /api/v1/users:',
      'GET /api/v1/session:null',
      'POST /api/v1/users:csrf-refreshed',
    ])
    expect(events).toEqual([])
  })

  it('CSRF 刷新 /session 返回 401 时触发 sbctl-session-expired 并抛出 401 ApiError', async () => {
    const { events } = installStorageMocks()
    Object.defineProperty(globalThis, 'location', { value: { origin: 'https://panel.example.test' }, configurable: true })
    const jsonResp = (body: unknown, status: number) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
    Object.defineProperty(globalThis, 'fetch', {
      configurable: true,
      value: vi.fn(async (req: Request) => {
        const u = new URL(req.url)
        if (u.pathname === '/api/v1/session' && req.method === 'GET') {
          return jsonResp({ code: 'UNAUTHENTICATED', message: '会话已失效' }, 401)
        }
        return jsonResp({ code: 'CSRF_REJECTED', message: '会话校验失败' }, 403)
      }),
    })

    await expect(
      api.createUser({ display_name: '登录过期测试', note: '', group_ids: ['hk'] }, 'csrf-expired-key-01'),
    ).rejects.toMatchObject({ status: 401, code: 'UNAUTHENTICATED' })
    expect(events).toEqual(['sbctl-session-expired'])
  })
})
