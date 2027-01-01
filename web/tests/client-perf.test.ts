import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { api, clearEtagCache } from '@/api/client'
import { fetchAllUsers } from '@/lib/grants'

describe('api client ETag 304 conditional GET cache & pagination', () => {
  beforeEach(() => {
    vi.stubGlobal('location', { origin: 'https://admin.test' })
  })

  afterEach(() => {
    clearEtagCache()
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  it('sends If-None-Match and reuses cached response identity on 304 Not Modified', async () => {
    const firstPayload = { as_of: '2026-01-01T00:00:00Z', node_count: 3, alerts: [], operations: [], regions: [] }
    const requests: Array<{ url: string; inm: string | null }> = []

    vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const req = input as Request
      requests.push({ url: req.url, inm: req.headers.get('if-none-match') })
      if (requests.length === 1) {
        return new Response(JSON.stringify(firstPayload), {
          status: 200,
          headers: {
            'Content-Type': 'application/json',
            'Cache-Control': 'no-store',
            ETag: 'W/"abc123def456"',
          },
        })
      }
      return new Response(null, {
        status: 304,
        headers: {
          'Cache-Control': 'no-store',
          ETag: 'W/"abc123def456"',
        },
      })
    })

    const res1 = await api.overview()
    const res2 = await api.overview()

    expect(requests).toHaveLength(2)
    expect(requests[0].inm).toBeNull()
    expect(requests[1].inm).toBe('W/"abc123def456"')
    // Same object identity preserves React/TanStack memoization on unchanged polls.
    expect(res2).toBe(res1)
  })

  it('clears ETag cache after a successful mutation', async () => {
    const requests: Array<{ method: string; inm: string | null }> = []
    vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const req = input as Request
      requests.push({ method: req.method, inm: req.headers.get('if-none-match') })
      if (req.method === 'POST') {
        return new Response(JSON.stringify({ id: 'op_1', state: 'queued' }), {
          status: 202,
          headers: { 'Content-Type': 'application/json' },
        })
      }
      return new Response(JSON.stringify({ as_of: '2026-01-01T00:00:00Z', node_count: 1, alerts: [], operations: [], regions: [] }), {
        status: 200,
        headers: { 'Content-Type': 'application/json', ETag: 'W/"v1"' },
      })
    })

    await api.overview()
    await api.createUser({ display_name: 'Alice', note: '', group_ids: [] }, 'idem-key-clear-etag-0001')
    await api.overview()

    expect(requests.map(r => r.method)).toEqual(['GET', 'POST', 'GET'])
    expect(requests[2].inm).toBeNull()
  })

  it('fetchAllUsers paginates with page_size=50 (never 200) and fetches remaining pages in parallel', async () => {
    const requestedUrls: string[] = []
    vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const req = input as Request
      requestedUrls.push(req.url)
      const u = new URL(req.url)
      const page = Number(u.searchParams.get('page') ?? '1')
      const pageSize = Number(u.searchParams.get('page_size') ?? '0')
      if (pageSize > 50) {
        return new Response(JSON.stringify({ code: 'INVALID_REQUEST', message: 'page_size too large' }), {
          status: 422,
          headers: { 'Content-Type': 'application/json' },
        })
      }
      const start = (page - 1) * pageSize
      const items = Array.from({ length: Math.min(pageSize, Math.max(0, 75 - start)) }, (_, i) => ({
        id: `usr_${start + i + 1}`,
        display_name: `User ${start + i + 1}`,
        status: 'active',
      }))
      return new Response(JSON.stringify({ items, total: 75, page, page_size: pageSize }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      })
    })

    const users = await fetchAllUsers(undefined, { archived: 'false' })
    expect(users).toHaveLength(75)
    expect(requestedUrls).toHaveLength(2)
    for (const url of requestedUrls) {
      expect(new URL(url).searchParams.get('page_size')).toBe('50')
    }
  })
})
