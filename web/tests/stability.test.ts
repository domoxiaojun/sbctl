import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '../src/api/client'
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

  afterEach(() => {
    vi.restoreAllMocks()
    Object.defineProperty(globalThis, 'window', { value: originalWindow, configurable: true })
    Object.defineProperty(globalThis, 'sessionStorage', { value: originalStorage, configurable: true })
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
})
