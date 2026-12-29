import { test, expect } from 'vitest'
import { buildScratchInboundSnippet, SCRATCH_PROTOCOL_OPTIONS } from '../src/lib/protocol-snippet'

for (const option of SCRATCH_PROTOCOL_OPTIONS) {
  test(`preset shares exactly the preview's credentials: ${option.value}`, () => {
    const { json, change } = buildScratchInboundSnippet({
      kind: option.value, tag: option.defaultTag, port: option.defaultPort, listen: '::',
      handshakeServer: 'example.org', handshakePort: 443, ssMethod: '2022-blake3-aes-128-gcm',
      certPath: '/cert/a.pem', keyPath: '/cert/key.pem', sni: 'example.org', wsPath: '/mesh', upMbps: 25, downMbps: 50,
    })
    const parsed = JSON.parse(json)
    expect(change.preset?.kind).toBe(option.value)
    expect(change.username).toBe(parsed.users[0].name)
    expect(change.password).toBe(parsed.users[0].password)
    expect(change.uuid).toBe(parsed.users[0].uuid)
    expect(change.preset_secret).toBe(parsed.tls?.reality?.private_key ?? parsed.password)
    expect(change.preset?.certificate_path).toBe(parsed.tls?.certificate_path)
    expect(change.preset?.ws_path).toBe(parsed.transport?.path)
    expect(change.source_tag).toBeUndefined()
  })
}
