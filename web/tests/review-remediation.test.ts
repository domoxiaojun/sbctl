import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { csvSafeCell, generateIdempotencyKey } from '@/shared/lib/format'
import { analysisSearch } from '@/shared/lib/connection-analysis'
import { trafficSearch } from '@/shared/lib/traffic'

describe('全面审查回归测试（前端）', () => {
  it('generateIdempotencyKey 在无 crypto.randomUUID 时仍生成合法幂等键', () => {
    const origCrypto = globalThis.crypto
    vi.stubGlobal('crypto', {
      getRandomValues: (arr: Uint8Array) => {
        for (let i = 0; i < arr.length; i++) arr[i] = (i * 17 + 3) & 0xff
        return arr
      },
    })
    try {
      const k1 = generateIdempotencyKey()
      expect(k1).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/)
    } finally {
      vi.stubGlobal('crypto', origCrypto)
    }

    vi.stubGlobal('crypto', undefined)
    try {
      const k2 = generateIdempotencyKey()
      expect(k2.length).toBeGreaterThanOrEqual(16)
      expect(k2.length).toBeLessThanOrEqual(128)
      expect(k2).toMatch(/^[A-Za-z0-9_-]+$/)
    } finally {
      vi.stubGlobal('crypto', origCrypto)
    }
  })

  it('csvSafeCell 正确拦截表格公式注入并转义引号与换行', () => {
    expect(csvSafeCell('=cmd|calc')).toBe("'=cmd|calc")
    expect(csvSafeCell('+1+1')).toBe("'+1+1")
    expect(csvSafeCell('-2+3')).toBe("'-2+3")
    expect(csvSafeCell('@SUM(A1)')).toBe("'@SUM(A1)")
    expect(csvSafeCell('a,"b"\nc')).toBe('"a,""b""\nc"')
    expect(csvSafeCell(null)).toBe('')
  })
})

describe('跨账号 CSRF 切换保护', () => {
  const events = new EventTarget()
  const transport = vi.fn<(request: Request) => Promise<Response>>()

  beforeEach(() => {
    vi.resetModules()
    vi.stubGlobal('location', { origin: 'https://admin.test' })
    vi.stubGlobal('window', events)
    vi.stubGlobal('fetch', transport)
  })

  afterEach(() => {
    vi.unstubAllGlobals()
    vi.resetAllMocks()
  })

  it('旧管理员的变更请求遇到 CSRF 失效且会话已切换为新管理员时，拒绝静默重放并返回 409 SESSION_CHANGED', async () => {
    const { api } = await import('../src/api/client')
    transport
      .mockResolvedValueOnce(Response.json({ admin_id: 'adm_alice', display_name: 'Alice', csrf_token: 'csrf_alice' }, { status: 200 }))
      .mockResolvedValueOnce(Response.json({ code: 'CSRF_REJECTED', message: 'CSRF token mismatch' }, { status: 403 }))
      .mockResolvedValueOnce(Response.json({ admin_id: 'adm_bob', display_name: 'Bob', csrf_token: 'csrf_bob' }, { status: 200 }))

    await api.session()
    await expect(
      api.acknowledge('alt_1', 'idem-cross-account-test-01'),
    ).rejects.toMatchObject({ code: 'SESSION_CHANGED', status: 409 })
    // Must NOT have executed a 4th request replaying adm_alice's mutation under adm_bob
    expect(transport).toHaveBeenCalledTimes(3)
  })

  it('登出期间晚到的 GET /session 响应不得复活已清除的会话凭据，且 search 参数拒绝数组绕过', async () => {
    const { api } = await import('../src/api/client')
    let resolveLateSession!: (res: Response) => void
    const lateSession = new Promise<Response>(r => { resolveLateSession = r })
    transport
      .mockReturnValueOnce(lateSession)
      .mockResolvedValueOnce(new Response(null, { status: 204 }))
      .mockResolvedValueOnce(Response.json({ code: 'CSRF_REJECTED', message: 'missing csrf' }, { status: 403 }))

    const pendingSession = api.session()
    await api.logout()
    resolveLateSession(Response.json({ admin_id: 'adm_alice', display_name: 'Alice', csrf_token: 'leaked_csrf' }, { status: 200 }))
    await pendingSession

    // Subsequent mutating request must NOT carry the resurrected csrf_token from lateSession.
    transport.mockResolvedValueOnce(Response.json({ code: 'UNAUTHENTICATED', message: 'login required' }, { status: 401 }))
    await expect(api.acknowledge('alt_1', 'idem-after-logout-01')).rejects.toMatchObject({ status: 401 })
    const mutReq = transport.mock.calls[2]?.[0]
    expect(mutReq?.headers.get('X-CSRF-Token')).toBe('')

    // Array values in URL search params must not coerce via String(['active']) to 'active'.
    expect(trafficSearch({ activity: ['active'], scope: ['inbounds'] })).toMatchObject({
      activity: undefined,
      scope: undefined,
    })
    expect(analysisSearch({ conn_port_group: ['web'], conn_sort: ['bytes'] })).toEqual({})
  })
})
