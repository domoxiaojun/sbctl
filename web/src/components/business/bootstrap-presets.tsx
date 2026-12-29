import type { Schema } from '@/api/types'
import { Label } from '@/components/ui/label'
import { Checkbox } from '@/components/ui/checkbox'
import {
Field
} from './node-billing-editor'

type BootstrapTLS = NonNullable<Schema['NodeEnrollInput']['anytls']>
type BootstrapPreset = Schema['BootstrapInboundPreset']
type PresetKey = BootstrapPreset['protocol']

type Props = {
  presets: BootstrapPreset[]
  firstTLS: BootstrapTLS | null
  publicHost: string
  updateHost: (host: string) => void
  updatePresets: (next: BootstrapPreset[]) => void
  updateTLS: (next: BootstrapTLS | null) => void
}

export function BootstrapPresets({ presets, firstTLS, publicHost, updateHost, updatePresets, updateTLS }: Props) {
  const tlsPresetsSelected = presets.some(p => ['tuic', 'hysteria2', 'trojan', 'vmess'].includes(p.protocol))
  const togglePreset = (protocol: PresetKey, checked: boolean) => {
    if (!checked) {
      updatePresets(presets.filter(p => p.protocol !== protocol))
      return
    }
    const defaults: Record<PresetKey, BootstrapPreset> = {
      vless_reality: { protocol: 'vless_reality', port: 443, handshake_server: 'www.microsoft.com', handshake_port: 443 },
      shadowsocks_2022: { protocol: 'shadowsocks_2022', port: 8388, method: '2022-blake3-aes-128-gcm' },
      tuic: { protocol: 'tuic', port: 4443 },
      hysteria2: { protocol: 'hysteria2', port: 8443, up_mbps: 100, down_mbps: 100 },
      trojan: { protocol: 'trojan', port: 9443 },
      vmess: { protocol: 'vmess', port: 10443, transport_type: 'ws', transport_path: '/ws' },
    }
    if (!presets.some(p => p.protocol === protocol)) {
      updatePresets([...presets, defaults[protocol]])
      if (['tuic', 'hysteria2', 'trojan', 'vmess'].includes(protocol) && !firstTLS) {
        updateTLS({ port: 0, certificate_path: '', key_path: '', mount_dir: true })
      }
    }
  }
  const patchPreset = (protocol: PresetKey, patch: Partial<BootstrapPreset>) => {
    updatePresets(presets.map(p => p.protocol === protocol ? { ...p, ...patch } : p))
  }

  return <>
    <div className="space-y-4 rounded-xl border p-4">
      <div>
        <h3 className="text-sm font-medium">免 SSH 首启协议预设（可选，支持多协议开箱即用）</h3>
        <p className="text-xs text-muted-foreground mt-1">随节点首次启动写入初始 config.json，零 SSH 登录直接开放多种主流协议，无需后续手工接管。</p>
      </div>
      <div className="space-y-3">
        <div className="text-xs font-medium text-muted-foreground">免证书协议（无需域名或 TLS 证书）</div>
        <div className="grid gap-3 sm:grid-cols-2">
          {(() => {
            const reality = presets.find(p => p.protocol === 'vless_reality')
            return <div className="rounded-lg border p-3 space-y-2.5">
              <label className="flex items-center gap-2 text-sm font-medium cursor-pointer"><Checkbox checked={!!reality} onCheckedChange={v => togglePreset('vless_reality', v === true)} />VLESS + Reality (TCP)</label>
              {reality && <div className="grid gap-2 sm:grid-cols-2">
                <Field name="preset-reality-port" label="端口" type="number" required value={String(reality.port)} onChange={v => patchPreset('vless_reality', { port: Math.max(1, Number(v) || 443) })} />
                <Field name="preset-reality-sni" label="伪装目标域名" required value={reality.handshake_server ?? 'www.microsoft.com'} onChange={v => patchPreset('vless_reality', { handshake_server: v })} placeholder="www.microsoft.com" />
                <p className="text-[11px] text-muted-foreground sm:col-span-2">自动生成 X25519 密钥对与 ShortID，须填写节点公网地址或域名。</p>
              </div>}
            </div>
          })()}
          {(() => {
            const ss = presets.find(p => p.protocol === 'shadowsocks_2022')
            return <div className="rounded-lg border p-3 space-y-2.5">
              <label className="flex items-center gap-2 text-sm font-medium cursor-pointer"><Checkbox checked={!!ss} onCheckedChange={v => togglePreset('shadowsocks_2022', v === true)} />Shadowsocks 2022 (TCP+UDP)</label>
              {ss && <div className="grid gap-2 sm:grid-cols-2">
                <Field name="preset-ss-port" label="端口" type="number" required value={String(ss.port)} onChange={v => patchPreset('shadowsocks_2022', { port: Math.max(1, Number(v) || 8388) })} />
                <div className="field"><Label htmlFor="preset-ss-method">加密方式</Label><select id="preset-ss-method" className="h-10 rounded-md border bg-background px-2 text-xs" value={ss.method ?? '2022-blake3-aes-128-gcm'} onChange={e => patchPreset('shadowsocks_2022', { method: e.target.value })}><option value="2022-blake3-aes-128-gcm">2022-blake3-aes-128-gcm</option><option value="2022-blake3-aes-256-gcm">2022-blake3-aes-256-gcm</option></select></div>
              </div>}
            </div>
          })()}
        </div>

        <div className="text-xs font-medium text-muted-foreground pt-1">共享 VPS TLS 证书协议</div>
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
          {([
            ['tuic', 'TUIC v5 (UDP)', 4443],
            ['hysteria2', 'Hysteria2 (UDP)', 8443],
            ['trojan', 'Trojan (TCP)', 9443],
            ['vmess', 'VMess + TLS (TCP)', 10443],
          ] as const).map(([proto, title, defPort]) => {
            const item = presets.find(p => p.protocol === proto)
            return <div key={proto} className="rounded-lg border p-3 space-y-2">
              <label className="flex items-center gap-2 text-sm font-medium cursor-pointer"><Checkbox checked={!!item} onCheckedChange={v => togglePreset(proto, v === true)} />{title}</label>
              {item && <Field name={`preset-${proto}-port`} label="端口" type="number" required value={String(item.port || defPort)} onChange={v => patchPreset(proto, { port: Math.max(1, Number(v) || defPort) })} />}
            </div>
          })}
        </div>
        {presets.some(p => p.protocol === 'vless_reality' || p.protocol === 'shadowsocks_2022') && !firstTLS && (
          <div className="pt-1">
            <Field name="enroll-preset-public-host" label="公网 IP 或域名（首启预设必填）" required value={publicHost} onChange={updateHost} placeholder="hk.example.com 或 203.0.113.10" />
          </div>
        )}
      </div>
    </div>

    <label className="flex items-center gap-2 text-sm cursor-pointer"><Checkbox checked={!!firstTLS} disabled={tlsPresetsSelected} onCheckedChange={v => updateTLS(v === true ? { port: 443, certificate_path: '', key_path: '', mount_dir: true } : null)} />部署首个 AnyTLS 入口或配置共享 TLS 证书{tlsPresetsSelected && <span className="text-xs text-muted-foreground">（已由上方共享 TLS 预设启用）</span>}</label>
    {firstTLS && <fieldset className="grid gap-4 rounded-xl border p-4 sm:grid-cols-2"><legend className="px-1 text-sm font-medium">使用 VPS 上已有的 TLS 证书</legend>
      <Field name="enroll-anytls-host" label="对外域名" required value={publicHost} onChange={updateHost} placeholder="hk.example.com" />
      <Field name="enroll-anytls-port" label={tlsPresetsSelected ? 'AnyTLS 端口（填 0 表示仅启用其他 TLS 预设）' : 'AnyTLS 端口'} type="number" required={!tlsPresetsSelected} value={String(firstTLS.port)} onChange={v => updateTLS({ ...firstTLS, port: Number(v) || 0 })} />
      <Field name="enroll-anytls-cert" label="VPS 证书文件路径" required value={firstTLS.certificate_path} onChange={v => updateTLS({ ...firstTLS, certificate_path: v })} placeholder="/etc/letsencrypt/live/hk.example.com/fullchain.pem" />
      <Field name="enroll-anytls-key" label="VPS 私钥文件路径" required value={firstTLS.key_path} onChange={v => updateTLS({ ...firstTLS, key_path: v })} placeholder="/etc/letsencrypt/live/hk.example.com/privkey.pem" />
      <label className="flex items-center gap-2 text-sm sm:col-span-2 cursor-pointer"><Checkbox checked={!!firstTLS.mount_dir} onCheckedChange={v => updateTLS({ ...firstTLS, mount_dir: v === true })} />目录挂载（推荐：兼容 Certbot / Let&apos;s Encrypt 符号链接与 acme.sh 自动续期替换）</label>
      <p className="text-xs text-muted-foreground sm:col-span-2">证书和私钥在 VPS 上只读挂载。入口初始用户列表为空，确认接管或下发用户授权后即可使用。</p>
    </fieldset>}
  </>
}
