import { useId, useMemo, useState } from 'react'
import { Button as AntButton, Space, Tag } from 'antd'
import { Check, Copy, RefreshCw, Sparkles } from 'lucide-react'
import type { Schema } from '@/api/types'
import { Button } from '@/components/ui/button'
import { DialogFooter } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { FilterSelect } from './common'
import { useCopyFeedback } from '@/hooks/use-copy-feedback'
import {
  buildScratchInboundSnippet,
  SCRATCH_PROTOCOL_OPTIONS,
  type ScratchProtocolKind,
} from '@/lib/protocol-snippet'

export function ScratchProtocolGenerator({ defaultHost, onClose, catalog, onCreate, busy, error }: {
  defaultHost: string; onClose: () => void; catalog: Schema['ProtocolCatalog']
  onCreate: (change: Schema['ProtocolChange']) => void; busy: boolean; error?: string
}) {
  const id = useId()
  const [kind, setKind] = useState<ScratchProtocolKind>('vless_reality')
  const [tag, setTag] = useState('vless-reality-in')
  const [listen, setListen] = useState('::')
  const [port, setPort] = useState(443)
  const [handshakeServer, setHandshakeServer] = useState('www.microsoft.com')
  const [handshakePort, setHandshakePort] = useState(443)
  const [ssMethod, setSsMethod] = useState<'2022-blake3-aes-128-gcm' | '2022-blake3-aes-256-gcm'>('2022-blake3-aes-128-gcm')
  const [sni, setSni] = useState(defaultHost)
  const [certPath, setCertPath] = useState('/etc/letsencrypt/live/example.com/fullchain.pem')
  const [keyPath, setKeyPath] = useState('/etc/letsencrypt/live/example.com/privkey.pem')
  const [wsPath, setWsPath] = useState('/ws')
  const [upMbps, setUpMbps] = useState(100)
  const [downMbps, setDownMbps] = useState(100)
  const [nonce, setNonce] = useState(0)
  const { copied, copy } = useCopyFeedback()

  const option = SCRATCH_PROTOCOL_OPTIONS.find(o => o.value === kind) ?? SCRATCH_PROTOCOL_OPTIONS[0]

  const snippet = useMemo(() => {
    void nonce
    return buildScratchInboundSnippet({
      kind,
      tag,
      listen,
      port,
      handshakeServer,
      handshakePort,
      ssMethod,
      certPath,
      keyPath,
      sni,
      wsPath,
      upMbps,
      downMbps,
    })
  }, [kind, tag, listen, port, handshakeServer, handshakePort, ssMethod, certPath, keyPath, sni, wsPath, upMbps, downMbps, nonce])

  const handleKindChange = (next: string) => {
    const k = next as ScratchProtocolKind
    setKind(k)
    const meta = SCRATCH_PROTOCOL_OPTIONS.find(o => o.value === k)
    if (meta) {
      setTag(meta.defaultTag)
      setPort(meta.defaultPort)
    }
  }

  const conflict = catalog.items.some(item => item.tag === tag.trim() || (item.enabled && item.port === port))
  const invalid = !tag.trim() || !listen.trim() || !Number.isInteger(port) || port < 1 || port > 65535 || conflict
  const [review, setReview] = useState('')
  const handleCopy = () => copy(snippet.json, '已复制 sing-box 入站 JSON 片段')

  return (
    <div className="space-y-4">
      <div className="rounded-lg border bg-muted/20 p-3 text-xs leading-relaxed text-muted-foreground">
        <div className="mb-1 flex items-center gap-1.5 font-medium text-foreground">
          <Sparkles size={14} className="text-primary" />
          <span>从零生成全新协议入站配置（支持 VLESS Reality / SS2022 / Hysteria2 / TUIC / AnyTLS / Trojan / VMess）</span>
        </div>
        <p>{catalog.supports_presets ? '可直接创建入口。配置公网地址后，节点组和整节点授权会包含新入口。' : '此节点尚未报告预设创建能力。可复制 JSON 在节点本地导入，或升级配套 Agent 后刷新协议清单。'}</p>
      </div>

      <div className="grid gap-3 sm:grid-cols-2">
        <div className="field sm:col-span-2">
          <Label>目标协议类型</Label>
          <FilterSelect
            label="目标协议类型"
            value={kind}
            onChange={handleKindChange}
            options={SCRATCH_PROTOCOL_OPTIONS.map(o => ({ value: o.value, label: o.label }))}
          />
          <p className="text-xs text-muted-foreground">{option.summary}</p>
        </div>
        <div className="field">
          <Label htmlFor={`${id}-scratch-tag`}>入口标签 (tag)</Label>
          <Input id={`${id}-scratch-tag`} value={tag} onChange={e => setTag(e.target.value)} />
        </div>
        <div className="field">
          <Label htmlFor={`${id}-scratch-port`}>监听端口</Label>
          <Input id={`${id}-scratch-port`} type="number" min={1} max={65535} value={port || ''} onChange={e => setPort(Number(e.target.value))} />
        </div>
        <div className="field sm:col-span-2">
          <Label htmlFor={`${id}-scratch-listen`}>监听地址</Label>
          <Input id={`${id}-scratch-listen`} value={listen} onChange={e => setListen(e.target.value)} />
        </div>

        {kind === 'vless_reality' && (
          <>
            <div className="field">
              <Label htmlFor={`${id}-reality-sni`}>Reality 伪装域名 (SNI)</Label>
              <Input id={`${id}-reality-sni`} value={handshakeServer} onChange={e => setHandshakeServer(e.target.value)} />
            </div>
            <div className="field">
              <Label htmlFor={`${id}-reality-port`}>伪装目标端口</Label>
              <Input id={`${id}-reality-port`} type="number" min={1} max={65535} value={handshakePort || ''} onChange={e => setHandshakePort(Number(e.target.value))} />
            </div>
          </>
        )}

        {kind === 'shadowsocks_2022' && (
          <div className="field sm:col-span-2">
            <Label>加密套件</Label>
            <FilterSelect
              label="加密套件"
              value={ssMethod}
              onChange={v => setSsMethod(v as typeof ssMethod)}
              options={[
                { value: '2022-blake3-aes-128-gcm', label: '2022-blake3-aes-128-gcm（16B 密钥）' },
                { value: '2022-blake3-aes-256-gcm', label: '2022-blake3-aes-256-gcm（32B 密钥）' },
              ]}
            />
          </div>
        )}

        {kind === 'hysteria2' && (
          <>
            <div className="field">
              <Label htmlFor={`${id}-hy2-up`}>上行限速 (Mbps)</Label>
              <Input id={`${id}-hy2-up`} type="number" min={0} value={upMbps} onChange={e => setUpMbps(Number(e.target.value))} />
            </div>
            <div className="field">
              <Label htmlFor={`${id}-hy2-down`}>下行限速 (Mbps)</Label>
              <Input id={`${id}-hy2-down`} type="number" min={0} value={downMbps} onChange={e => setDownMbps(Number(e.target.value))} />
            </div>
          </>
        )}

        {kind === 'vmess' && (
          <div className="field sm:col-span-2">
            <Label htmlFor={`${id}-vmess-ws`}>WebSocket 路径</Label>
            <Input id={`${id}-vmess-ws`} value={wsPath} onChange={e => setWsPath(e.target.value)} placeholder="/ws" />
          </div>
        )}

        {option.needsCert && (
          <>
            <div className="field sm:col-span-2">
              <Label htmlFor={`${id}-scratch-sni`}>TLS 域名 SNI（可选）</Label>
              <Input id={`${id}-scratch-sni`} value={sni} onChange={e => setSni(e.target.value)} placeholder="hk.example.com" />
            </div>
            <div className="field">
              <Label htmlFor={`${id}-scratch-cert`}>容器内证书路径</Label>
              <Input id={`${id}-scratch-cert`} value={certPath} onChange={e => setCertPath(e.target.value)} className="font-mono text-xs" />
            </div>
            <div className="field">
              <Label htmlFor={`${id}-scratch-key`}>容器内私钥路径</Label>
              <Input id={`${id}-scratch-key`} value={keyPath} onChange={e => setKeyPath(e.target.value)} className="font-mono text-xs" />
            </div>
          </>
        )}
      </div>

      <div className="space-y-2">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <span className="text-xs font-medium">生成的 sing-box inbound JSON</span>
            <Tag color="blue" className="!m-0">自动随机凭据</Tag>
          </div>
          <Space size={6}>
            <AntButton size="small" icon={<RefreshCw size={12} />} onClick={() => setNonce(n => n + 1)}>
              重新生成密钥
            </AntButton>
            <AntButton size="small" type="primary" icon={copied ? <Check size={12} /> : <Copy size={12} />} onClick={handleCopy}>
              {copied ? '已复制' : '复制 JSON 配置'}
            </AntButton>
          </Space>
        </div>
        <pre aria-label="生成的协议 JSON 片段" className="max-h-60 overflow-auto rounded-lg border bg-muted/35 p-3 font-mono text-xs leading-relaxed select-all">
          {snippet.json}
        </pre>
        {snippet.notes.map((note, idx) => (
          <p key={idx} className="text-xs text-muted-foreground">{note}</p>
        ))}
      </div>

      {error && <p className="field-error" role="alert">{error}</p>}
      {catalog.supports_presets && (invalid ? <p className="field-error">{conflict ? '标签或监听端口已使用，请修改。' : '请填写有效的标签、监听地址和端口。'}</p> : review === snippet.json && <p className="notice notice-warning">将创建 {tag} · {listen} / {port}。请先保存凭据，确认已挂载所需证书。重载可能短暂中断连接。</p>)}
      <DialogFooter>
        {catalog.supports_presets && <Button type="button" disabled={busy || invalid} onClick={() => {
          if (review !== snippet.json) { setReview(snippet.json); return }
          onCreate({ ...snippet.change, base_hash: catalog.hash })
        }}>{review === snippet.json ? '确认创建并重载' : '在节点创建入口'}</Button>}
        <Button type="button" variant="outline" onClick={onClose}>关闭</Button>
      </DialogFooter>
    </div>
  )
}
