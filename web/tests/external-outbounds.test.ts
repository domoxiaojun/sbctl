import { describe, expect, it } from 'vitest'
import { createDemoService } from '../src/demo/transport'

function makeMemoryStorage(): Storage {
  const map = new Map<string, string>()
  return {
    get length() { return map.size },
    clear() { map.clear() },
    getItem(k: string) { return map.get(k) ?? null },
    key(i: number) { return Array.from(map.keys())[i] ?? null },
    removeItem(k: string) { map.delete(k) },
    setItem(k: string, v: string) { map.set(k, v) },
  }
}

describe('外部落地节点池与多格式解析（前端 Demo 契约）', () => {
  it('支持多格式解析预览、入池、测速、推送与删除', async () => {
    const service = createDemoService(makeMemoryStorage())
    const callDemo = async (path: string, method = 'GET', body?: unknown, key?: string) => {
      const headers: Record<string, string> = { 'X-CSRF-Token': 'synthetic-csrf' }
      if (body !== undefined) headers['Content-Type'] = 'application/json'
      if (key) headers['Idempotency-Key'] = key
      const req = new Request(`https://demo.test/api/v1${path}`, {
        method,
        headers,
        body: body !== undefined ? JSON.stringify(body) : undefined,
      })
      const res = await service(req)
      return { status: res.status, data: await res.json() }
    }
    const parseRes = await callDemo('/external-outbounds/parse', 'POST', {
      raw: '{"outbounds":[{"type":"direct","tag":"direct"},{"type":"socks","tag":"jp-home","server":"1.2.3.4","server_port":1080}]}',
    })
    expect(parseRes.status).toBe(200)
    expect(parseRes.data.source_type).toBe('sing-box')
    expect(parseRes.data.items).toHaveLength(1)
    expect(parseRes.data.items[0].tag).toBe('jp-home')

    const createRes = await callDemo(
      '/external-outbounds',
      'POST',
      { raw: 'vless://11111111-1111-1111-1111-111111111111@hk.example.com:443#HK-Test', remark: 'test' },
      'demo-ext-create-0001',
    )
    expect(createRes.status).toBe(200)
    expect(createRes.data.count).toBe(1)
    const id = createRes.data.created[0].id as string

    const probeRes = await callDemo(`/external-outbounds/${id}/probe`, 'POST')
    expect(probeRes.status).toBe(200)
    expect(probeRes.data.last_probe_status).toBe('ok')

    const pushRes = await callDemo(
      `/external-outbounds/${id}/push`,
      'POST',
      { node_ids: ['sg-01'] },
      'demo-ext-push-00001',
    )
    expect(pushRes.status).toBe(200)
    expect(pushRes.data.submitted).toHaveLength(1)

    const delRes = await callDemo(`/external-outbounds/${id}`, 'DELETE', undefined, 'demo-ext-del-000001')
    expect(delRes.status).toBe(200)
    expect(delRes.data.deleted).toBe(true)
  })
})
