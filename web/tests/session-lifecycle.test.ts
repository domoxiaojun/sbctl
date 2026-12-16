import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const session = { admin_id: 'adm_1', display_name: '管理员', csrf_token: 'current-session' }
const expired = { code: 'UNAUTHENTICATED', message: '请重新登录' }
const json = (body: unknown, status = 200) => Response.json(body, { status })

describe('控制台会话与响应生命周期', () => {
  const events = new EventTarget()
  const onExpired = vi.fn()
  const transport = vi.fn<(request: Request) => Promise<Response>>()

  beforeEach(() => {
    vi.resetModules()
    vi.stubGlobal('location', { origin: 'https://admin.test' })
    vi.stubGlobal('window', events)
    vi.stubGlobal('fetch', transport)
    events.addEventListener('sbctl-session-expired', onExpired)
  })

  afterEach(() => {
    events.removeEventListener('sbctl-session-expired', onExpired)
    vi.useRealTimers()
    vi.unstubAllGlobals()
    vi.resetAllMocks()
  })

  it('已登录后会话刷新返回 401 时，立即清空工作区及旧令牌', async () => {
    const { api } = await import('../src/api/client')
    transport.mockResolvedValueOnce(json(session)).mockResolvedValueOnce(json(expired, 401))
    await api.session()
    await expect(api.session()).rejects.toMatchObject({ code: 'UNAUTHENTICATED', status: 401 })
    expect(onExpired).toHaveBeenCalledTimes(1)
    transport.mockResolvedValueOnce(json(session))
    await api.login({ login_name: 'admin', password: 'local-test' })
    expect(transport.mock.calls[2][0].headers.get('X-CSRF-Token')).toBe('')
  })

  it('退出时发现会话已过期，正常结束并清空旧令牌', async () => {
    const { api } = await import('../src/api/client')
    transport.mockResolvedValueOnce(json(session)).mockResolvedValueOnce(json(expired, 401))
    await api.session()
    await expect(api.logout()).resolves.toBeUndefined()
    transport.mockResolvedValueOnce(json(session))
    await api.login({ login_name: 'admin', password: 'local-test' })
    expect(transport.mock.calls[2][0].headers.get('X-CSRF-Token')).toBe('')
  })

  it('首次登录与二次验证错误不触发会话过期', async () => {
    const { api } = await import('../src/api/client')
    transport.mockResolvedValueOnce(json(expired, 401))
      .mockResolvedValueOnce(json({ code: 'TOTP_REQUIRED' }, 401))
      .mockResolvedValueOnce(json(session))
      .mockResolvedValueOnce(json({ code: 'INVALID_PASSWORD' }, 401))
    await expect(api.session()).rejects.toMatchObject({ status: 401 })
    await expect(api.login({ login_name: 'admin', password: 'local-test' })).rejects.toMatchObject({ code: 'TOTP_REQUIRED' })
    await api.session()
    await expect(api.setupTotp({ current_password: 'local-test' }, 'local-action-key')).rejects.toMatchObject({ code: 'INVALID_PASSWORD' })
    expect(onExpired).not.toHaveBeenCalled()
  })

  it('较早会话的过期响应不能清空新登录的工作区', async () => {
    const { api } = await import('../src/api/client')
    let resolve!: (value: Response) => void
    const deferred = new Promise<Response>(done => { resolve = done })
    transport.mockResolvedValueOnce(json(session))
      .mockReturnValueOnce(deferred)
      .mockResolvedValueOnce(json({ ...session, csrf_token: 'new-session' }))
    await api.session()
    const previous = api.overview()
    await api.login({ login_name: 'admin', password: 'local-test' })
    resolve(json(expired, 401))
    await expect(previous).rejects.toMatchObject({ status: 401 })
    expect(onExpired).not.toHaveBeenCalled()
  })

  it('响应头到达但数据中断时仍受超时与取消控制', async () => {
    const { api } = await import('../src/api/client')
    vi.useFakeTimers()
    transport.mockImplementation(async request => {
      const response = json({})
      response.json = () => new Promise((_resolve, reject) => {
        request.signal.addEventListener('abort', () => reject(request.signal.reason), { once: true })
      })
      return response
    })
    const timeout = expect(api.overview()).rejects.toMatchObject({ code: 'REQUEST_TIMEOUT', status: 0 })
    await vi.advanceTimersByTimeAsync(25_000)
    await timeout
    expect(transport.mock.calls[0][0].signal.aborted).toBe(true)
    const controller = new AbortController()
    const abort = expect(api.overview(controller.signal)).rejects.toMatchObject({ name: 'AbortError' })
    await vi.advanceTimersByTimeAsync(0)
    controller.abort()
    await abort
    expect(vi.getTimerCount()).toBe(0)
  })
})
