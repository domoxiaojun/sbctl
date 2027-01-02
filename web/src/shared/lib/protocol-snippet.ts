import { generateIdempotencyKey } from '@/shared/lib/format'
export type ScratchProtocolKind =
  | 'vless_reality'
  | 'vless_tls'
  | 'shadowsocks_2022'
  | 'shadowsocks_legacy'
  | 'hysteria2'
  | 'tuic'
  | 'anytls'
  | 'trojan'
  | 'vmess'
  | 'naive'
  | 'shadowtls'
  | 'socks'
  | 'mixed'

export type ScratchProtocolParams = {
  kind: ScratchProtocolKind
  tag: string
  listen: string
  port: number
  handshakeServer: string
  handshakePort: number
  ssMethod: '2022-blake3-aes-128-gcm' | '2022-blake3-aes-256-gcm'
  tlsMode?: 'files' | 'acme'
  certPath: string
  keyPath: string
  acmeEmail?: string
  acmeDataDir?: string
  sni: string
  wsPath: string
  upMbps: number
  downMbps: number
  overrideKeys?: {
    private_key?: string
    public_key?: string
    short_id?: string
    uuid?: string
    password?: string
  }
}

function randomBytes(len: number): Uint8Array {
  const buf = new Uint8Array(len)
  crypto.getRandomValues(buf)
  return buf
}

function toBase64(bytes: Uint8Array): string {
  return btoa(String.fromCharCode(...bytes))
}

function toBase64Url(bytes: Uint8Array): string {
  return toBase64(bytes).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

function toHex(bytes: Uint8Array): string {
  return [...bytes].map(b => b.toString(16).padStart(2, '0')).join('')
}

function randomPassword(len = 24): string {
  return toBase64Url(randomBytes(len)).slice(0, len)
}

export const SCRATCH_PROTOCOL_OPTIONS: { value: ScratchProtocolKind; label: string; defaultTag: string; defaultPort: number; needsCert: boolean; summary: string }[] = [
  { value: 'vless_reality', label: 'VLESS + Reality (TCP)', defaultTag: 'vless-reality-in', defaultPort: 443, needsCert: false, summary: '免 TLS 证书，自动生成 X25519 私钥与 ShortID' },
  { value: 'vless_tls', label: 'VLESS + WS/TLS (TCP)', defaultTag: 'vless-tls-in', defaultPort: 2053, needsCert: true, summary: '支持 WebSocket 与 CDN 中转，需 TLS 证书或 ACME' },
  { value: 'shadowsocks_2022', label: 'Shadowsocks 2022 (TCP+UDP)', defaultTag: 'ss2022-in', defaultPort: 8388, needsCert: false, summary: '免 TLS 证书，自动生成 Blake3 服务端主密钥' },
  { value: 'shadowsocks_legacy', label: 'Shadowsocks 经典 (TCP+UDP)', defaultTag: 'ss-in', defaultPort: 8389, needsCert: false, summary: '兼容旧客户端的 AEAD 加密（aes-256-gcm）' },
  { value: 'anytls', label: 'AnyTLS (TCP)', defaultTag: 'anytls-in', defaultPort: 5443, needsCert: true, summary: '使用 VPS 已有 TLS 证书或 ACME，适合多用户高并发' },
  { value: 'tuic', label: 'TUIC v5 (UDP)', defaultTag: 'tuic-in', defaultPort: 4443, needsCert: true, summary: 'QUIC/UDP 低延迟协议，需 TLS 证书' },
  { value: 'hysteria2', label: 'Hysteria2 (UDP)', defaultTag: 'hy2-in', defaultPort: 8443, needsCert: true, summary: '弱网抗丢包 UDP 协议，需 TLS 证书' },
  { value: 'trojan', label: 'Trojan (TCP)', defaultTag: 'trojan-in', defaultPort: 9443, needsCert: true, summary: '标准 TLS 伪装协议，客户端兼容性极佳' },
  { value: 'vmess', label: 'VMess + WS/TLS (TCP)', defaultTag: 'vmess-ws-in', defaultPort: 10443, needsCert: true, summary: '适合 CDN 中转与 WebSocket 场景' },
  { value: 'naive', label: 'NaiveProxy (HTTPS/2)', defaultTag: 'naive-in', defaultPort: 11443, needsCert: true, summary: '标准 HTTP/2 TLS 流量伪装，需 TLS 证书或 ACME' },
  { value: 'shadowtls', label: 'ShadowTLS v3 (TCP)', defaultTag: 'shadowtls-in', defaultPort: 12443, needsCert: false, summary: '免证书 TLS 握手伪装，可套壳 SS/Trojan' },
  { value: 'socks', label: 'SOCKS5 (TCP+UDP)', defaultTag: 'socks-in', defaultPort: 1080, needsCert: false, summary: '通用 SOCKS5 入口，适合内网与落地中转' },
  { value: 'mixed', label: 'Mixed HTTP/SOCKS (TCP+UDP)', defaultTag: 'mixed-in', defaultPort: 7890, needsCert: false, summary: '同时支持 HTTP 与 SOCKS5 的统一代理端口' },
]

export function buildScratchInboundSnippet(params: ScratchProtocolParams): { json: string; object: Record<string, unknown>; publicKey?: string; notes: string[] } {
  const tag = params.tag.trim() || 'custom-in'
  const listen = params.listen.trim() || '::'
  const rawPort = Number.isFinite(params.port) ? Math.trunc(params.port) : 0
  const port = rawPort > 0 ? Math.min(65535, rawPort) : 0
  const notes: string[] = []
  let inbound: Record<string, unknown>
  let publicKey: string | undefined

  const buildTlsObject = (alpn?: string[]) => {
    const domain = params.sni.trim() || 'node.example.com'
    if (params.tlsMode === 'acme') {
      return {
        enabled: true,
        ...(alpn ? { alpn } : {}),
        server_name: domain,
        acme: {
          domain: [domain],
          ...(params.acmeEmail?.trim() ? { email: params.acmeEmail.trim() } : {}),
          data_directory: params.acmeDataDir?.trim() || '/etc/sing-box/acme',
        },
      }
    }
    return {
      enabled: true,
      ...(alpn ? { alpn } : {}),
      ...(params.sni.trim() ? { server_name: params.sni.trim() } : {}),
      certificate_path: params.certPath.trim() || '/etc/letsencrypt/live/example.com/fullchain.pem',
      key_path: params.keyPath.trim() || '/etc/letsencrypt/live/example.com/privkey.pem',
    }
  }
  const acmeHint = '已启用 sing-box 原生 ACME（Let\'s Encrypt 自动签发与续签）：请确保域名已解析到本节点并放行 TCP 80/443（或自行补充 dns01_challenge）。'

  switch (params.kind) {
    case 'vless_reality': {
      let privateKey = params.overrideKeys?.private_key || ''
      if (!privateKey) {
        const priv = randomBytes(32)
        priv[0] &= 248
        priv[31] &= 127
        priv[31] |= 64
        privateKey = toBase64Url(priv)
      }
      publicKey = params.overrideKeys?.public_key || undefined
      const shortId = params.overrideKeys?.short_id || toHex(randomBytes(8))
      const uuid = params.overrideKeys?.uuid || generateIdempotencyKey()
      const server = params.handshakeServer.trim() || 'www.microsoft.com'
      const handshakePort = Math.min(65535, Math.max(1, Math.trunc(params.handshakePort || 443)))
      inbound = {
        type: 'vless',
        tag,
        listen,
        listen_port: port,
        users: [{ name: 'local_user', uuid, flow: 'xtls-rprx-vision' }],
        tls: {
          enabled: true,
          server_name: server,
          reality: {
            enabled: true,
            handshake: { server, server_port: handshakePort },
            private_key: privateKey,
            short_id: [shortId],
          },
        },
      }
      notes.push(publicKey
        ? `已由主控后端加密生成真实 X25519 Reality 密钥对（对应客户端公钥 ${publicKey}）；写入节点 config.json 并重载后，主控将在 5 秒内自动发现该入口。`
        : '已生成符合 X25519 规范的 Reality 私钥、ShortID 与初始 UUID；点击「重新生成密钥」可同时派生客户端公钥。')
      break
    }
    case 'shadowsocks_2022': {
      const keyBytes = params.ssMethod.includes('128') ? 16 : 32
      inbound = {
        type: 'shadowsocks',
        tag,
        listen,
        listen_port: port,
        method: params.ssMethod,
        password: params.overrideKeys?.password || toBase64(randomBytes(keyBytes)),
        users: [{ name: 'local_user', password: toBase64(randomBytes(keyBytes)) }],
      }
      notes.push(`已生成 ${params.ssMethod} 所需的 ${keyBytes} 字节 Base64 服务端密钥与初始用户密钥。`)
      break
    }
    case 'hysteria2': {
      inbound = {
        type: 'hysteria2',
        tag,
        listen,
        listen_port: port,
        ...(params.upMbps > 0 ? { up_mbps: params.upMbps } : {}),
        ...(params.downMbps > 0 ? { down_mbps: params.downMbps } : {}),
        users: [{ name: 'local_user', password: params.overrideKeys?.password?.trim() || randomPassword(24) }],
        tls: buildTlsObject(['h3']),
      }
      notes.push(params.tlsMode === 'acme' ? acmeHint : '请确认证书与私钥路径已只读挂载到 sing-box 容器内；重启后主控自动发现并纳入托管，即可直接分发给用户。')
      break
    }
    case 'tuic': {
      inbound = {
        type: 'tuic',
        tag,
        listen,
        listen_port: port,
        congestion_control: 'bbr',
        users: [{ name: 'local_user', uuid: params.overrideKeys?.uuid?.trim() || generateIdempotencyKey(), password: params.overrideKeys?.password?.trim() || randomPassword(24) }],
        tls: buildTlsObject(['h3']),
      }
      notes.push(params.tlsMode === 'acme' ? acmeHint : 'TUIC v5 使用 UDP 监听，请放行宿主机对应 UDP 端口。')
      break
    }
    case 'anytls': {
      inbound = {
        type: 'anytls',
        tag,
        listen,
        listen_port: port,
        users: [{ name: 'local_user', password: params.overrideKeys?.password?.trim() || randomPassword(24) }],
        tls: buildTlsObject(),
      }
      if (params.tlsMode === 'acme') notes.push(acmeHint)
      break
    }
    case 'trojan': {
      inbound = {
        type: 'trojan',
        tag,
        listen,
        listen_port: port,
        users: [{ name: 'local_user', password: params.overrideKeys?.password?.trim() || randomPassword(24) }],
        tls: buildTlsObject(),
      }
      if (params.tlsMode === 'acme') notes.push(acmeHint)
      break
    }
    case 'vmess': {
      inbound = {
        type: 'vmess',
        tag,
        listen,
        listen_port: port,
        users: [{ name: 'local_user', uuid: params.overrideKeys?.uuid?.trim() || generateIdempotencyKey(), alterId: 0 }],
        transport: { type: 'ws', path: params.wsPath.trim() || '/ws' },
        ...(params.tlsMode === 'acme' || (params.certPath.trim() && params.keyPath.trim())
          ? { tls: buildTlsObject() }
          : {}),
      }
      if (params.tlsMode === 'acme') notes.push(acmeHint)
      break
    }
    case 'vless_tls': {
      inbound = {
        type: 'vless',
        tag,
        listen,
        listen_port: port,
        users: [{ name: 'local_user', uuid: params.overrideKeys?.uuid?.trim() || generateIdempotencyKey() }],
        transport: { type: 'ws', path: params.wsPath.trim() || '/vless' },
        tls: buildTlsObject(['h2', 'http/1.1']),
      }
      if (params.tlsMode === 'acme') notes.push(acmeHint)
      break
    }
    case 'shadowsocks_legacy': {
      inbound = {
        type: 'shadowsocks',
        tag,
        listen,
        listen_port: port,
        method: 'aes-256-gcm',
        users: [{ name: 'local_user', password: params.overrideKeys?.password?.trim() || randomPassword(24) }],
      }
      break
    }
    case 'naive': {
      inbound = {
        type: 'naive',
        tag,
        listen,
        listen_port: port,
        users: [{ username: 'local_user', password: params.overrideKeys?.password?.trim() || randomPassword(24) }],
        tls: buildTlsObject(['h2', 'http/1.1']),
      }
      if (params.tlsMode === 'acme') notes.push(acmeHint)
      break
    }
    case 'shadowtls': {
      const handshakeServer = params.handshakeServer.trim() || 'www.microsoft.com'
      const handshakePort = Math.min(65535, Math.max(1, Math.trunc(params.handshakePort || 443)))
      inbound = {
        type: 'shadowtls',
        tag,
        listen,
        listen_port: port,
        version: 3,
        users: [{ name: 'local_user', password: params.overrideKeys?.password?.trim() || randomPassword(24) }],
        handshake: { server: handshakeServer, server_port: handshakePort },
      }
      break
    }
    case 'socks': {
      inbound = {
        type: 'socks',
        tag,
        listen,
        listen_port: port,
        users: [{ username: 'local_user', password: params.overrideKeys?.password?.trim() || randomPassword(18) }],
      }
      break
    }
    case 'mixed': {
      inbound = {
        type: 'mixed',
        tag,
        listen,
        listen_port: port,
        users: [{ username: 'local_user', password: params.overrideKeys?.password?.trim() || randomPassword(18) }],
      }
      break
    }
  }

  return { json: JSON.stringify(inbound, null, 2), object: inbound, publicKey, notes }
}

export type OutboundBuilderKind =
  | 'socks'
  | 'http'
  | 'wireguard'
  | 'vless_reality'
  | 'shadowsocks'
  | 'hysteria2'
  | 'tuic'
  | 'anytls'
  | 'trojan'
  | 'naive'
  | 'shadowtls'
  | 'ssh'
  | 'urltest'
  | 'selector'

export function buildOutboundSnippet(params: {
  kind: OutboundBuilderKind
  tag: string
  server: string
  port: number
  username?: string
  password?: string
  uuid?: string
  sni?: string
  realityPublicKey?: string
  realityShortId?: string
  ssMethod?: string
  wgPrivateKey?: string
  wgPeerPublicKey?: string
  wgLocalAddress?: string
  members?: string[]
  detour?: string
}): { json: string; object: Record<string, unknown> } {
  const tag = params.tag.trim() || `${params.kind}-out`
  const server = params.server.trim() || '127.0.0.1'
  const port = Math.min(65535, Math.max(1, Math.trunc(params.port || 443)))
  const detour = params.detour?.trim() ? { detour: params.detour.trim() } : {}
  let obj: Record<string, unknown>
  switch (params.kind) {
    case 'socks':
      obj = {
        type: 'socks', tag, server, server_port: port, version: '5',
        ...(params.username?.trim() ? { username: params.username.trim() } : {}),
        ...(params.password?.trim() ? { password: params.password.trim() } : {}),
        ...detour,
      }
      break
    case 'http':
      obj = {
        type: 'http', tag, server, server_port: port,
        ...(params.username?.trim() ? { username: params.username.trim() } : {}),
        ...(params.password?.trim() ? { password: params.password.trim() } : {}),
        ...detour,
      }
      break
    case 'wireguard':
      obj = {
        type: 'wireguard', tag, server, server_port: port,
        local_address: (params.wgLocalAddress || '172.16.0.2/32').split(/[,\s]+/).filter(Boolean),
        private_key: params.wgPrivateKey?.trim() || '<WG_PRIVATE_KEY>',
        peer_public_key: params.wgPeerPublicKey?.trim() || '<WG_PEER_PUBLIC_KEY>',
        mtu: 1280,
        ...detour,
      }
      break
    case 'vless_reality':
      obj = {
        type: 'vless', tag, server, server_port: port,
        uuid: params.uuid?.trim() || '<USER_UUID>',
        flow: 'xtls-rprx-vision',
        tls: {
          enabled: true,
          server_name: params.sni?.trim() || 'www.microsoft.com',
          utls: { enabled: true, fingerprint: 'chrome' },
          reality: {
            enabled: true,
            public_key: params.realityPublicKey?.trim() || '<REALITY_PUBLIC_KEY>',
            short_id: params.realityShortId?.trim() || '',
          },
        },
        ...detour,
      }
      break
    case 'shadowsocks':
      obj = {
        type: 'shadowsocks', tag, server, server_port: port,
        method: params.ssMethod?.trim() || '2022-blake3-aes-128-gcm',
        password: params.password?.trim() || '<SS_PASSWORD>',
        ...detour,
      }
      break
    case 'hysteria2':
      obj = {
        type: 'hysteria2', tag, server, server_port: port,
        password: params.password?.trim() || '<HY2_PASSWORD>',
        tls: { enabled: true, server_name: params.sni?.trim() || server },
        ...detour,
      }
      break
    case 'tuic':
      obj = {
        type: 'tuic', tag, server, server_port: port,
        uuid: params.uuid?.trim() || '<USER_UUID>',
        password: params.password?.trim() || '<TUIC_PASSWORD>',
        congestion_control: 'bbr',
        tls: { enabled: true, server_name: params.sni?.trim() || server, alpn: ['h3'] },
        ...detour,
      }
      break
    case 'anytls':
      obj = {
        type: 'anytls', tag, server, server_port: port,
        password: params.password?.trim() || '<ANYTLS_PASSWORD>',
        tls: { enabled: true, server_name: params.sni?.trim() || server },
        ...detour,
      }
      break
    case 'trojan':
      obj = {
        type: 'trojan', tag, server, server_port: port,
        password: params.password?.trim() || '<TROJAN_PASSWORD>',
        tls: { enabled: true, server_name: params.sni?.trim() || server },
        ...detour,
      }
      break
    case 'naive':
      obj = {
        type: 'http', tag, server, server_port: port,
        username: params.username?.trim() || 'user',
        password: params.password?.trim() || '<NAIVE_PASSWORD>',
        tls: { enabled: true, server_name: params.sni?.trim() || server },
        ...detour,
      }
      break
    case 'shadowtls':
      obj = {
        type: 'shadowtls', tag, server, server_port: port,
        version: 3,
        password: params.password?.trim() || '<SHADOWTLS_PASSWORD>',
        tls: { enabled: true, server_name: params.sni?.trim() || 'www.microsoft.com', utls: { enabled: true, fingerprint: 'chrome' } },
        ...detour,
      }
      break
    case 'ssh':
      obj = {
        type: 'ssh', tag, server, server_port: port || 22,
        user: params.username?.trim() || 'root',
        password: params.password?.trim() || '<SSH_PASSWORD>',
        ...detour,
      }
      break
    case 'urltest':
      obj = {
        type: 'urltest',
        tag,
        outbounds: params.members?.length ? params.members : ['direct'],
        url: 'https://www.gstatic.com/generate_204',
        interval: '3m',
        tolerance: 50,
      }
      break
    case 'selector':
      obj = {
        type: 'selector',
        tag,
        outbounds: params.members?.length ? params.members : ['direct'],
        default: params.members?.[0] || 'direct',
      }
      break
  }
  return { json: JSON.stringify(obj, null, 2), object: obj }
}
