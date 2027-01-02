import fs from 'node:fs'
import { describe, expect, it } from 'vitest'
import { buildScratchInboundSnippet, SCRATCH_PROTOCOL_OPTIONS } from '@/shared/lib/protocol-snippet'
import { asRecord, defaultBilling, emptyDraft, suggestedID, text } from '@/shared/lib/node-draft'
import { formatTime } from '@/shared/lib/format'
import { getTimeZonePreference, setTimeZonePreference } from '@/shared/lib/timezone'

describe('protocol-snippet & node-draft 工具行为', () => {
  it('全部 7 种从零生成协议产出合法 JSON、正确端口边界与密钥规范', () => {
    for (const opt of SCRATCH_PROTOCOL_OPTIONS) {
      const { json, notes } = buildScratchInboundSnippet({
        kind: opt.value,
        tag: opt.defaultTag,
        listen: '::',
        port: 99999, // clamped to 65535
        handshakeServer: 'www.microsoft.com',
        handshakePort: 0, // clamped to 443 via || 443
        ssMethod: '2022-blake3-aes-128-gcm',
        certPath: '/etc/ssl/fullchain.pem',
        keyPath: '/etc/ssl/privkey.pem',
        sni: 'edge.example.test',
        wsPath: '/ws',
        upMbps: 100,
        downMbps: 200,
      })
      const parsed = JSON.parse(json) as Record<string, unknown>
      expect(parsed.tag).toBe(opt.defaultTag)
      expect(parsed.listen_port).toBe(65535)
      expect(typeof parsed.type).toBe('string')
      expect(Array.isArray(notes)).toBe(true)
      if (opt.value === 'vless_reality') {
        const reality = (parsed.tls as Record<string, Record<string, unknown>>).reality
        expect(String(reality.private_key).length).toBeGreaterThan(40)
        expect((reality.short_id as string[])[0]).toMatch(/^[a-f0-9]{16}$/)
      }
      if (opt.value === 'shadowsocks_2022') {
        expect(parsed.method).toBe('2022-blake3-aes-128-gcm')
        expect(Buffer.from(String(parsed.password), 'base64')).toHaveLength(16)
      }
    }

    const ss256 = JSON.parse(buildScratchInboundSnippet({
      kind: 'shadowsocks_2022',
      tag: 'ss-256',
      listen: '::',
      port: 8388,
      handshakeServer: '',
      handshakePort: 443,
      ssMethod: '2022-blake3-aes-256-gcm',
      certPath: '',
      keyPath: '',
      sni: '',
      wsPath: '/ws',
      upMbps: 100,
      downMbps: 100,
    }).json) as Record<string, unknown>
    expect(Buffer.from(String(ss256.password), 'base64')).toHaveLength(32)
  })

  it('node-draft 归一化与 ID 推导符合契约规范', () => {
    expect(suggestedID(' 100.70.0.10 ')).toBe('node_100_70_0_10')
    expect(suggestedID('HK-Edge.01')).toBe('node_hk_edge_01')
    expect(suggestedID('   ')).toBe('')
    expect(emptyDraft().subscription_address_mode).toBe('dual_stack')
    expect(defaultBilling().cycle_timezone).toBe('Asia/Singapore')
    expect(asRecord(null)).toEqual({})
    expect(asRecord({ a: 1 })).toEqual({ a: 1 })
    expect(text(42)).toBe('42')
    expect(text(null)).toBe('')
  })

  it('时区偏好切换立即刷新缓存的 formatTime 输出', () => {
    const prev = getTimeZonePreference()
    try {
      const iso = '2026-06-15T00:30:00Z'
      setTimeZonePreference('UTC')
      expect(formatTime(iso, true)).toBe('2026/06/15 00:30:00')
      setTimeZonePreference('Asia/Shanghai')
      expect(formatTime(iso, true)).toBe('2026/06/15 08:30:00')
      setTimeZonePreference('America/Los_Angeles')
      expect(formatTime(iso, true)).toBe('2026/06/14 17:30:00')
    } finally {
      setTimeZonePreference(prev)
    }
  })

  it('OpenAPI 3.1 契约内所有 $ref 均可解析且无悬空引用', () => {
    const raw = fs.readFileSync(new URL('../../contracts/openapi.json', import.meta.url), 'utf8')
    const doc = JSON.parse(raw) as {
      components: { schemas: Record<string, unknown>; responses: Record<string, unknown> }
    }
    const refs: string[] = []
    const walk = (node: unknown) => {
      if (!node || typeof node !== 'object') return
      if (Array.isArray(node)) {
        node.forEach(walk)
        return
      }
      for (const [k, v] of Object.entries(node as Record<string, unknown>)) {
        if (k === '$ref' && typeof v === 'string') refs.push(v)
        else walk(v)
      }
    }
    walk(doc)
    expect(refs.length).toBeGreaterThan(200)
    for (const ref of refs) {
      if (ref.startsWith('#/components/schemas/')) {
        const key = ref.slice('#/components/schemas/'.length)
        expect(doc.components.schemas[key], `missing schema ${key}`).toBeDefined()
      } else if (ref.startsWith('#/components/responses/')) {
        const key = ref.slice('#/components/responses/'.length)
        expect(doc.components.responses[key], `missing response ${key}`).toBeDefined()
      } else {
        throw new Error(`unexpected $ref format: ${ref}`)
      }
    }
  })
})
