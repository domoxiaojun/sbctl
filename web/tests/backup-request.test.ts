import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { api } from '../src/api/client'
import { canRetryBackup, clearPendingBackup, submitBackup } from '@/shared/lib/backup-request'

const session = { admin_id: 'admin-a', display_name: '管理员', csrf_token: 'private-csrf' }
const reply = (body: unknown, status = 200) => Response.json(body, { status })
const receipt = { directory: '/private/backup', created_at: new Date().toISOString(), backups: [] }

describe('备份请求只按原管理员、原请求标识恢复', () => {
  let stored: string | null
  const transport = vi.fn<(request: Request) => Promise<Response>>()
  beforeEach(async () => {
    stored = null
    vi.stubGlobal('location', { origin: 'https://admin.test' })
    vi.stubGlobal('window', new EventTarget())
    vi.stubGlobal('sessionStorage', {
      getItem: () => stored,
      setItem: (_key: string, value: string) => { stored = value },
      removeItem: () => { stored = null },
    })
    vi.stubGlobal('fetch', transport)
    transport.mockResolvedValueOnce(reply(session))
    await api.session()
    transport.mockClear()
  })
  afterEach(() => {
    vi.unstubAllGlobals()
    vi.resetAllMocks()
  })

  it('不能保存请求时不发写入，超时、响应异常或重试被拒绝时保留原标识', async () => {
    const store = sessionStorage
    vi.stubGlobal('sessionStorage', { setItem: () => { throw new Error('quota') } })
    await expect(submitBackup('admin-a', null)).rejects.toThrow('未发送')
    expect(transport).not.toHaveBeenCalled()
    vi.stubGlobal('sessionStorage', store)
    transport.mockRejectedValueOnce(new TypeError('offline'))
      .mockResolvedValueOnce(reply({ directory: receipt.directory }, 201))
      .mockResolvedValueOnce(reply({ code: 'BUSY' }, 429))
      .mockResolvedValueOnce(reply(receipt, 201))
    await expect(submitBackup('admin-a', null)).rejects.toThrow()
    const pending = JSON.parse(stored!)
    expect(pending).toEqual({ adminId: 'admin-a', key: expect.any(String), startedAt: expect.any(Number) })
    await expect(submitBackup('admin-b', pending)).rejects.toThrow()
    await expect(submitBackup('admin-a', null)).rejects.toThrow()
    await expect(submitBackup('admin-a', pending)).rejects.toThrow('回执不完整')
    await expect(submitBackup('admin-a', pending)).rejects.toThrow()
    expect(JSON.parse(stored!)).toEqual(pending)
    await expect(submitBackup('admin-a', pending)).resolves.toEqual(receipt)
    expect(stored).toBeNull()
    expect(transport.mock.calls.map(([r]) => r.headers.get('Idempotency-Key'))).toEqual(Array(4).fill(pending.key))
  })

  it('CSRF 刷新切换管理员后不向新账号重发备份', async () => {
    transport.mockResolvedValueOnce(reply({ code: 'CSRF_REJECTED' }, 403))
      .mockResolvedValueOnce(reply({ ...session, admin_id: 'admin-b', csrf_token: 'new-csrf' }))
    await expect(submitBackup('admin-a', null)).rejects.toMatchObject({ code: 'SESSION_CHANGED' })
    expect(transport.mock.calls.map(([r]) => r.method)).toEqual(['POST', 'GET'])
    expect(stored).toBeNull()
  })

  it('重试窗口到期、时钟回拨时禁止重放；旧请求不得清除新请求', async () => {
    const now = Date.now()
    expect(canRetryBackup(now - 86_399_999, now)).toBe(true)
    expect(canRetryBackup(now - 86_400_000, now)).toBe(false)
    expect(canRetryBackup(now + 1, now)).toBe(false)
    const pending = { adminId: 'admin-a', key: 'a'.repeat(32), startedAt: now - 86_400_000 }
    stored = JSON.stringify(pending)
    await expect(submitBackup('admin-a', pending)).rejects.toThrow('超过重试时限')
    expect(transport).not.toHaveBeenCalled()
    clearPendingBackup({ ...pending, key: 'b'.repeat(32) })
    expect(stored).not.toBeNull()
    clearPendingBackup()
    expect(stored).toBeNull()
  })
})
