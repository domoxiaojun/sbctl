import type { Schema } from '@/api/types'

export type ScratchProtocolKind =
  | 'vless_reality'
  | 'shadowsocks_2022'
  | 'hysteria2'
  | 'tuic'
  | 'anytls'
  | 'trojan'
  | 'vmess'

export type ScratchProtocolParams = {
  kind: ScratchProtocolKind
  tag: string
  listen: string
  port: number
  handshakeServer: string
  handshakePort: number
  ssMethod: '2022-blake3-aes-128-gcm' | '2022-blake3-aes-256-gcm'
  certPath: string
  keyPath: string
  sni: string
  wsPath: string
  upMbps: number
  downMbps: number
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
  { value: 'shadowsocks_2022', label: 'Shadowsocks 2022 (TCP+UDP)', defaultTag: 'ss2022-in', defaultPort: 8388, needsCert: false, summary: '免 TLS 证书，自动生成 Blake3 服务端主密钥' },
  { value: 'anytls', label: 'AnyTLS (TCP)', defaultTag: 'anytls-in', defaultPort: 5443, needsCert: true, summary: '使用 VPS 已有 TLS 证书，适合多用户高并发' },
  { value: 'tuic', label: 'TUIC v5 (UDP)', defaultTag: 'tuic-in', defaultPort: 4443, needsCert: true, summary: 'QUIC/UDP 低延迟协议，需 TLS 证书' },
  { value: 'hysteria2', label: 'Hysteria2 (UDP)', defaultTag: 'hy2-in', defaultPort: 8443, needsCert: true, summary: '弱网抗丢包 UDP 协议，需 TLS 证书' },
  { value: 'trojan', label: 'Trojan (TCP)', defaultTag: 'trojan-in', defaultPort: 9443, needsCert: true, summary: '标准 TLS 伪装协议，客户端兼容性极佳' },
  { value: 'vmess', label: 'VMess + WS/TLS (TCP)', defaultTag: 'vmess-ws-in', defaultPort: 10443, needsCert: true, summary: '适合 CDN 中转与 WebSocket 场景' },
]

export function buildScratchInboundSnippet(params: ScratchProtocolParams): { json: string; notes: string[]; change: Schema['ProtocolChange'] } {
  const tag = params.tag.trim() || 'custom-in'
  const listen = params.listen.trim() || '::'
  const port = Math.min(65535, Math.max(1, Math.trunc(params.port || 443)))
  const notes: string[] = []
  let inbound: Record<string, unknown>

  switch (params.kind) {
    case 'vless_reality': {
      const priv = randomBytes(32)
      priv[0] &= 248
      priv[31] &= 127
      priv[31] |= 64
      const privateKey = toBase64Url(priv)
      const shortId = toHex(randomBytes(8))
      const uuid = crypto.randomUUID()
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
      notes.push('已自动生成符合 X25519 规范的 Reality 私钥、ShortID 与初始 UUID；写入节点 config.json 并重启后，主控将在 5 秒内自动发现该入口。')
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
        password: toBase64(randomBytes(keyBytes)),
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
        users: [{ name: 'local_user', password: randomPassword(24) }],
        tls: {
          enabled: true,
          alpn: ['h3'],
          ...(params.sni.trim() ? { server_name: params.sni.trim() } : {}),
          certificate_path: params.certPath.trim() || '/etc/letsencrypt/live/example.com/fullchain.pem',
          key_path: params.keyPath.trim() || '/etc/letsencrypt/live/example.com/privkey.pem',
        },
      }
      notes.push('请确认证书与私钥路径已只读挂载到 sing-box 容器内；配置生效后，主控会自动识别可授权的入口。')
      break
    }
    case 'tuic': {
      inbound = {
        type: 'tuic',
        tag,
        listen,
        listen_port: port,
        congestion_control: 'bbr',
        users: [{ name: 'local_user', uuid: crypto.randomUUID(), password: randomPassword(24) }],
        tls: {
          enabled: true,
          alpn: ['h3'],
          ...(params.sni.trim() ? { server_name: params.sni.trim() } : {}),
          certificate_path: params.certPath.trim() || '/etc/letsencrypt/live/example.com/fullchain.pem',
          key_path: params.keyPath.trim() || '/etc/letsencrypt/live/example.com/privkey.pem',
        },
      }
      notes.push('TUIC v5 使用 UDP 监听，请放行宿主机对应 UDP 端口。')
      break
    }
    case 'anytls': {
      inbound = {
        type: 'anytls',
        tag,
        listen,
        listen_port: port,
        users: [{ name: 'local_user', password: randomPassword(24) }],
        tls: {
          enabled: true,
          ...(params.sni.trim() ? { server_name: params.sni.trim() } : {}),
          certificate_path: params.certPath.trim() || '/etc/letsencrypt/live/example.com/fullchain.pem',
          key_path: params.keyPath.trim() || '/etc/letsencrypt/live/example.com/privkey.pem',
        },
      }
      break
    }
    case 'trojan': {
      inbound = {
        type: 'trojan',
        tag,
        listen,
        listen_port: port,
        users: [{ name: 'local_user', password: randomPassword(24) }],
        tls: {
          enabled: true,
          ...(params.sni.trim() ? { server_name: params.sni.trim() } : {}),
          certificate_path: params.certPath.trim() || '/etc/letsencrypt/live/example.com/fullchain.pem',
          key_path: params.keyPath.trim() || '/etc/letsencrypt/live/example.com/privkey.pem',
        },
      }
      break
    }
    case 'vmess': {
      inbound = {
        type: 'vmess',
        tag,
        listen,
        listen_port: port,
        users: [{ name: 'local_user', uuid: crypto.randomUUID(), alterId: 0 }],
        transport: { type: 'ws', path: params.wsPath.trim() || '/ws' },
        ...(params.certPath.trim() && params.keyPath.trim()
          ? {
            tls: {
              enabled: true,
              ...(params.sni.trim() ? { server_name: params.sni.trim() } : {}),
              certificate_path: params.certPath.trim(),
              key_path: params.keyPath.trim(),
            },
          }
          : {}),
      }
      break
    }
  }

  // Use the same generated credentials for preview, copy and the typed job.
  const first = (inbound.users as { name: string; uuid?: string; password?: string }[])[0]
  const tls = inbound.tls as { server_name?: string; certificate_path?: string; key_path?: string; reality?: { private_key: string; short_id: string[] } } | undefined
  const preset = {
    kind: params.kind,
    ...(tls?.reality ? { handshake_server: tls.server_name, handshake_port: params.handshakePort, short_id: tls.reality.short_id[0] } : {}),
    ...(inbound.method ? { method: params.ssMethod } : {}),
    ...(tls?.certificate_path ? { certificate_path: tls.certificate_path, key_path: tls.key_path } : {}),
    ...(inbound.transport ? { ws_path: params.wsPath.trim() || '/ws' } : {}),
    ...(inbound.up_mbps ? { up_mbps: params.upMbps } : {}),
    ...(inbound.down_mbps ? { down_mbps: params.downMbps } : {}),
  }
  const change: Schema['ProtocolChange'] = {
    action: 'create', base_hash: '', tag, listen, port, preset, username: first.name,
    uuid: first.uuid, password: first.password, server_name: tls?.server_name,
    preset_secret: tls?.reality?.private_key ?? (inbound.password as string | undefined),
  }
  return { json: JSON.stringify(inbound, null, 2), notes, change }
}
