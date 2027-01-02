import { afterEach, describe, expect, it, vi } from 'vitest'
import { api, ApiError } from '../src/api/client'
import {
  byteParts,
  exactBytes,
  formatBytes,
  formatRate,
  formatTime,
  totalBytes,
  usageChartScale,
} from '@/shared/lib/format'
import { clearPendingRequest, submitUserRequest } from '@/shared/lib/pending-request'
import {
  DEFAULT_TIMEZONE,
  formatDateTimeLocalInput,
  getActiveTimeZone,
  parseDateTimeLocalInput,
  setTimeZonePreference,
} from '@/shared/lib/timezone'

describe('统一时区配置与 DST 往返转换', () => {
  const originalWindow = globalThis.window
  const originalLocalStorage = globalThis.localStorage

  afterEach(() => {
    vi.restoreAllMocks()
    Object.defineProperty(globalThis, 'window', { value: originalWindow, configurable: true })
    Object.defineProperty(globalThis, 'localStorage', { value: originalLocalStorage, configurable: true })
  })

  function installTimezoneEnv() {
    const store = new Map<string, string>()
    const events: string[] = []
    Object.defineProperty(globalThis, 'localStorage', {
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
        dispatchEvent: (e: Event) => {
          events.push(e.type)
          return true
        },
        addEventListener: () => undefined,
        removeEventListener: () => undefined,
      },
    })
    return { store, events }
  }

  it('校验合法时区保存、非法时区回退默认时区及变更事件通知', () => {
    const { store, events } = installTimezoneEnv()
    expect(getActiveTimeZone()).toBe(DEFAULT_TIMEZONE)

    setTimeZonePreference('America/New_York')
    expect(store.get('sbctl-timezone')).toBe('America/New_York')
    expect(getActiveTimeZone()).toBe('America/New_York')

    setTimeZonePreference('Mars/Olympus_Mons')
    expect(store.get('sbctl-timezone')).toBe(DEFAULT_TIMEZONE)
    expect(getActiveTimeZone()).toBe(DEFAULT_TIMEZONE)
    expect(events).toEqual(['sbctl-timezone-changed', 'sbctl-timezone-changed'])
  })

  it('拒绝跳过或重复的本地时间，并保留已有到期时间的偏移和秒数', () => {
    const zone = 'America/New_York'
    expect(() => parseDateTimeLocalInput('2026-03-08T02:30', zone)).toThrow('不存在')
    expect(() => parseDateTimeLocalInput('2026-11-01T01:30', zone)).toThrow('出现两次')
    for (const iso of ['2026-11-01T05:30:00Z', '2026-11-01T06:30:23Z']) {
      expect(parseDateTimeLocalInput(formatDateTimeLocalInput(iso, zone), zone, iso)).toBe(iso)
    }
    expect(() => parseDateTimeLocalInput('2026-02-30T08:00', 'UTC')).toThrow('不存在')
  })

  it('在 Asia/Singapore 与跨越夏令时 America/New_York 下实现精确往返转换', () => {
    installTimezoneEnv()

    expect(formatDateTimeLocalInput('2026-07-15T00:00:00Z', 'Asia/Singapore')).toBe('2026-07-15T08:00')
    expect(parseDateTimeLocalInput('2026-07-15T08:00', 'Asia/Singapore')).toBe('2026-07-15T00:00:00.000Z')

    // 冬季 EST (UTC-5)
    expect(formatDateTimeLocalInput('2026-01-15T15:30:00Z', 'America/New_York')).toBe('2026-01-15T10:30')
    expect(parseDateTimeLocalInput('2026-01-15T10:30', 'America/New_York')).toBe('2026-01-15T15:30:00.000Z')

    // 夏季 EDT (UTC-4)
    expect(formatDateTimeLocalInput('2026-07-15T15:30:00Z', 'America/New_York')).toBe('2026-07-15T11:30')
    expect(parseDateTimeLocalInput('2026-07-15T11:30', 'America/New_York')).toBe('2026-07-15T15:30:00.000Z')

    expect(formatDateTimeLocalInput('not-a-date', 'UTC')).toBe('')
    expect(parseDateTimeLocalInput('   ', 'UTC')).toBeNull()
  })
})

describe('字节、速率、图表刻度与时间格式化容错', () => {
  it('对异常字符、负数、NaN 与超大整型字符串保持安全兜底', () => {
    expect(totalBytes({ upload_bytes: 'bad', download_bytes: '100' })).toBe('100')
    expect(totalBytes({ upload_bytes: '9007199254740993123', download_bytes: '7' })).toBe('9007199254740993130')

    expect(byteParts('not-int')).toEqual({ value: '—', unit: '' })
    expect(() => byteParts('-1')).toThrow(RangeError)

    expect(formatBytes('-5')).toBe('—')
    expect(formatBytes(null)).toBe('—')
    expect(formatBytes('1536')).toBe('1.50 KiB')

    expect(exactBytes('invalid')).toBe('—')
    expect(exactBytes('-10')).toBe('—')
    expect(exactBytes('1024')).toBe('1,024 字节')

    expect(formatRate(Number.NaN)).toBe('0 B/s')
    expect(formatRate(-10)).toBe('0 B/s')
    expect(formatRate(null)).toBe('0 B/s')
    expect(formatRate(2048)).toBe('2.00 KiB/s')

    const scale = usageChartScale([{ upload_bytes: 'bad', download_bytes: '1024' }])
    expect(scale.unit).toBe('KiB')
    expect(scale.value('bad')).toBe(0)
    expect(scale.value('-5')).toBe(0)
    expect(scale.value('2048')).toBe(2)

    expect(formatTime(undefined)).toBe('尚无记录')
    expect(formatTime('not-iso')).toBe('—')
    expect(formatTime('2026-07-15T00:00:00Z', true, 'Invalid/Timezone')).toBe('—')
    const formattedSG = formatTime('2026-07-15T00:00:00Z', false, 'Asia/Singapore')
    expect(formattedSG).toContain('07')
    expect(formattedSG).toContain('08:00')
  })
})

describe('挂起操作锁存储故障与 API 容错、Single-Flight 与批量接口', () => {
  const originalWindow = globalThis.window
  const originalStorage = globalThis.sessionStorage
  const originalLocation = globalThis.location
  const originalFetch = globalThis.fetch

  afterEach(() => {
    vi.useRealTimers()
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

  function installApiEnv() {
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
        dispatchEvent: (e: Event) => {
          events.push(e.type)
          return true
        },
        addEventListener: () => undefined,
        removeEventListener: () => undefined,
      },
    })
    Object.defineProperty(globalThis, 'location', {
      configurable: true,
      value: { origin: 'https://panel.example.test' },
    })
    return { store, events }
  }

  it('sessionStorage 写入失败时拒绝发送且不触发回调；5xx 保留锁且阻塞重发', async () => {
    const { store } = installApiEnv()
    Object.defineProperty(globalThis, 'sessionStorage', {
      configurable: true,
      value: {
        getItem: () => null,
        setItem: () => {
          throw new Error('QuotaExceededError')
        },
        removeItem: () => undefined,
      },
    })
    const sendSpy = vi.fn(async () => ({ operation_id: 'op-never' }))
    await expect(submitUserRequest('create_user', sendSpy)).rejects.toMatchObject({
      code: 'STORAGE_UNAVAILABLE',
    })
    expect(sendSpy).not.toHaveBeenCalled()

    installApiEnv()
    const envStore = store
    await expect(
      submitUserRequest('update_grants', async () => {
        throw new ApiError('SERVER_ERROR', '服务繁忙', 503)
      }, 'usr-2'),
    ).rejects.toMatchObject({ code: 'SERVER_ERROR', status: 503 })
    await expect(submitUserRequest('update_grants', sendSpy, 'usr-2')).rejects.toMatchObject({
      code: 'PENDING_REQUEST',
    })
    expect(sendSpy).not.toHaveBeenCalled()
    clearPendingRequest()
    expect(envStore.size).toBe(0)
  })

  it('请求超时抛出 REQUEST_TIMEOUT，非 JSON 与破损 JSON 响应抛出 API_UNAVAILABLE', async () => {
    installApiEnv()
    vi.useFakeTimers()

    Object.defineProperty(globalThis, 'fetch', {
      configurable: true,
      value: vi.fn((req: Request) => new Promise<Response>((_resolve, reject) => {
        req.signal?.addEventListener('abort', () => reject(req.signal.reason), { once: true })
      })),
    })
    const pendingReq = api.overview()
    const checkTimeout = expect(pendingReq).rejects.toMatchObject({ code: 'REQUEST_TIMEOUT', status: 0 })
    await vi.advanceTimersByTimeAsync(25_000)
    await checkTimeout
    vi.useRealTimers()

    Object.defineProperty(globalThis, 'fetch', {
      configurable: true,
      value: vi.fn(async () => new Response('<html>502 Bad Gateway</html>', {
        status: 502,
        headers: { 'Content-Type': 'text/html' },
      })),
    })
    await expect(api.overview()).rejects.toMatchObject({ code: 'API_UNAVAILABLE', status: 502 })

    Object.defineProperty(globalThis, 'fetch', {
      configurable: true,
      value: vi.fn(async () => new Response('{broken-json', {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      })),
    })
    await expect(api.overview()).rejects.toMatchObject({ code: 'API_UNAVAILABLE', status: 200 })
  })

  it('业务接口 401 清空 CSRF 并派发过期事件；并发 403 CSRF_REJECTED 仅刷新一次 /session', async () => {
    const { events } = installApiEnv()
    let sessionCalls = 0
    const jsonResp = (body: unknown, status: number) =>
      new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })

    Object.defineProperty(globalThis, 'fetch', {
      configurable: true,
      value: vi.fn(async (req: Request) => {
        const u = new URL(req.url)
        if (u.pathname === '/api/v1/session' && req.method === 'GET') {
          sessionCalls++
          await new Promise(resolve => setTimeout(resolve, 15))
          return jsonResp({
            admin_id: 'adm-1',
            display_name: '管理员',
            csrf_token: sessionCalls === 1 ? 'csrf-v1' : 'csrf-v2',
          }, 200)
        }
        if (u.pathname === '/api/v1/overview') {
          return jsonResp({ code: 'UNAUTHENTICATED', message: '登录失效' }, 401)
        }
        if (u.pathname.endsWith('/metadata') && req.method === 'POST') {
          if (req.headers.get('X-CSRF-Token') !== 'csrf-v2') {
            return jsonResp({ code: 'CSRF_REJECTED', message: '令牌过期' }, 403)
          }
          return jsonResp({ saved: true }, 200)
        }
        return jsonResp({}, 500)
      }),
    })

    // 先建立 csrf-v1，再遇到业务 401 清空并派发过期事件
    await api.session()
    await expect(api.overview()).rejects.toMatchObject({ code: 'UNAUTHENTICATED', status: 401 })
    expect(events).toEqual(['sbctl-session-expired'])

    // 并发发出两个写请求均带着旧/空 CSRF，遇到 403 时 Single-Flight 只调一次 GET /session -> csrf-v2
    sessionCalls = 1
    const [r1, r2] = await Promise.all([
      api.editUser('usr_a', { display_name: '用户A', note: '', version: 1, expires_at: null, quota_limit_bytes: '0' }, 'sf-edit-1-0000001'),
      api.editUser('usr_b', { display_name: '用户B', note: '', version: 1, expires_at: null, quota_limit_bytes: '0' }, 'sf-edit-2-0000002'),
    ])
    expect(r1).toEqual({ saved: true })
    expect(r2).toEqual({ saved: true })
    expect(sessionCalls).toBe(2)
    expect(events).toEqual(['sbctl-session-expired'])
  })

  it('batchEditUsers 与 acknowledgeAlertsBatch 发送准确路由、载荷与 Idempotency-Key', async () => {
    installApiEnv()
    const recorded: { url: string; method: string; key: string | null; body: unknown }[] = []
    Object.defineProperty(globalThis, 'fetch', {
      configurable: true,
      value: vi.fn(async (req: Request) => {
        const u = new URL(req.url)
        recorded.push({
          url: u.pathname,
          method: req.method,
          key: req.headers.get('Idempotency-Key'),
          body: await req.json(),
        })
        if (u.pathname === '/api/v1/alerts/ack-batch') {
          return new Response(JSON.stringify({ acknowledged: 2 }), { status: 200, headers: { 'Content-Type': 'application/json' } })
        }
        return new Response(JSON.stringify({ updated: 2, user_ids: ['usr_1', 'usr_2'] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        })
      }),
    })

    const ackRes = await api.acknowledgeAlertsBatch({ alert_ids: ['alert_1', 'alert_2'], ack_all: false, reason: '批量处理' }, 'batch-ack-ui-key-1')
    const metaRes = await api.batchEditUsers({
      user_ids: ['usr_1', 'usr_2'],
      set_expires_at: true,
      expires_at: null,
      set_quota_limit: true,
      quota_limit_bytes: '0',
      reason: '解除限制',
    }, 'batch-meta-ui-key-1')

    expect(ackRes).toEqual({ acknowledged: 2 })
    expect(metaRes).toEqual({ updated: 2, user_ids: ['usr_1', 'usr_2'] })
    expect(recorded).toEqual([
      {
        url: '/api/v1/alerts/ack-batch',
        method: 'POST',
        key: 'batch-ack-ui-key-1',
        body: { alert_ids: ['alert_1', 'alert_2'], ack_all: false, reason: '批量处理' },
      },
      {
        url: '/api/v1/users/batch-metadata',
        method: 'POST',
        key: 'batch-meta-ui-key-1',
        body: {
          user_ids: ['usr_1', 'usr_2'],
          set_expires_at: true,
          expires_at: null,
          set_quota_limit: true,
          quota_limit_bytes: '0',
          reason: '解除限制',
        },
      },
    ])
  })
})
