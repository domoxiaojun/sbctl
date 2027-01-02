import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from '../src/api/client'
import { fetchAllNodes } from '@/shared/lib/grants'
import { buildScratchInboundSnippet } from '@/shared/lib/protocol-snippet'

describe('fetchAllNodes summary vs full view', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('defaults to lightweight view=summary with page_size=200', async () => {
    const spy = vi.spyOn(api, 'nodes').mockResolvedValue({
      items: [],
      total: 0,
      page: 1,
      page_size: 200,
    })

    await fetchAllNodes(undefined, { sort: 'name' })

    expect(spy).toHaveBeenCalledTimes(1)
    expect(spy).toHaveBeenCalledWith(
      { page: 1, page_size: 200, view: 'summary', sort: 'name' },
      undefined,
    )
  })

  it('uses page_size=50 without view=summary when view="full" is requested', async () => {
    const spy = vi.spyOn(api, 'nodes').mockResolvedValue({
      items: [],
      total: 0,
      page: 1,
      page_size: 50,
    })

    await fetchAllNodes(undefined, { view: 'full' })

    expect(spy).toHaveBeenCalledTimes(1)
    expect(spy).toHaveBeenCalledWith({ page: 1, page_size: 50 }, undefined)
  })
})

describe('shadowsocks_legacy protocol snippet', () => {
  it('places local_user in users array without conflicting top-level password', () => {
    const { object } = buildScratchInboundSnippet({
      kind: 'shadowsocks_legacy',
      tag: 'ss-legacy-in',
      listen: '::',
      port: 8389,
      handshakeServer: 'www.microsoft.com',
      handshakePort: 443,
      ssMethod: '2022-blake3-aes-128-gcm',
      certPath: '/etc/sing-box/cert.pem',
      keyPath: '/etc/sing-box/key.pem',
      sni: 'node.example.test',
      wsPath: '/ws',
      upMbps: 100,
      downMbps: 100,
    })
    expect(object.type).toBe('shadowsocks')
    expect(object.method).toBe('aes-256-gcm')
    expect(object.password).toBeUndefined()
    expect(Array.isArray(object.users)).toBe(true)
    const users = object.users as Array<{ name: string; password: string }>
    expect(users[0]?.name).toBe('local_user')
    expect(typeof users[0]?.password).toBe('string')
    expect(users[0]!.password.length).toBeGreaterThan(0)
  })
})
