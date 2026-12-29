import { useId, useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Button as AntButton, Segmented, Space, Tag } from 'antd'
import { BookmarkPlus, Check, Copy, KeyRound, Sparkles, Trash2 } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { FilterSelect } from './common'
import { useNodeCommand } from '@/lib/node-jobs'
import { useCopyFeedback } from '@/hooks/use-copy-feedback'
import { toast } from '@/lib/toast'
import {
  buildScratchInboundSnippet,
  SCRATCH_PROTOCOL_OPTIONS,
  type ScratchProtocolKind,
} from '@/lib/protocol-snippet'

type Item = Schema['ProtocolItem']

function ScratchProtocolGenerator({ config, stale, onClose }: { config: Schema['NodeConfiguration']; stale: boolean; onClose: () => void }) {
  const defaultHost = config.draft.public_host || ''
  const defaultSubHost = config.draft.public_host || config.draft.public_ipv4 || config.draft.connection.address || ''
  const id = useId()
  const client = useQueryClient()
  const [kind, setKind] = useState<ScratchProtocolKind>('vless_reality')
  const [tag, setTag] = useState('vless-reality-in')
  const [listen, setListen] = useState('::')
  const [port, setPort] = useState(443)
  const [handshakeServer, setHandshakeServer] = useState('www.microsoft.com')
  const [handshakePort, setHandshakePort] = useState(443)
  const [ssMethod, setSsMethod] = useState<'2022-blake3-aes-128-gcm' | '2022-blake3-aes-256-gcm'>('2022-blake3-aes-128-gcm')
  const [sni, setSni] = useState(defaultHost)
  const [tlsMode, setTlsMode] = useState<'files' | 'acme'>('files')
  const [certPath, setCertPath] = useState('/etc/sing-box/fullchain.pem')
  const [keyPath, setKeyPath] = useState('/etc/sing-box/privkey.pem')
  const [acmeEmail, setAcmeEmail] = useState('')
  const [acmeDataDir, setAcmeDataDir] = useState('/etc/sing-box/acme')
  const [wsPath, setWsPath] = useState('/ws')
  const [upMbps, setUpMbps] = useState(100)
  const [downMbps, setDownMbps] = useState(100)
  const [overrideKeys, setOverrideKeys] = useState<Schema['ProtocolKeygenResult'] | null>(null)
  const [templateName, setTemplateName] = useState('')
  const [selectedTemplateJson, setSelectedTemplateJson] = useState<string | null>(null)
  const [joinSub, setJoinSub] = useState(!!defaultSubHost)
  const [subHost, setSubHost] = useState(defaultSubHost)
  const [pushed, setPushed] = useState(false)
  const [pushKey] = useState(() => crypto.randomUUID())
  const { submit, busy: nodeBusy } = useNodeCommand(config.draft.id)
  const { copied, copy } = useCopyFeedback()

  const templatesQuery = useQuery({
    queryKey: ['protocol-templates'],
    queryFn: ({ signal }) => api.protocolTemplates(signal),
    staleTime: 30_000,
  })
  const inboundTemplates = useMemo(
    () => (templatesQuery.data?.items ?? []).filter(t => t.category === 'inbound'),
    [templatesQuery.data],
  )

  const keygenMutation = useMutation({
    mutationFn: () => {
      const k: Schema['ProtocolKeygenInput']['kind'] =
        kind === 'vless_reality'
          ? 'reality'
          : kind === 'shadowsocks_2022'
            ? (ssMethod.includes('128') ? 'ss2022_128' : 'ss2022_256')
            : kind === 'vmess' || kind === 'tuic'
              ? 'uuid'
              : 'password'
      return api.protocolKeygen({ kind: k })
    },
    onSuccess: res => {
      setSelectedTemplateJson(null)
      setOverrideKeys(res)
      toast.success(res.public_key ? '已由后端安全生成真实 X25519 Reality 公私钥对' : '已由后端生成安全随机凭据')
    },
    onError: err => toast.error(err.message),
  })

  const option = SCRATCH_PROTOCOL_OPTIONS.find(o => o.value === kind) ?? SCRATCH_PROTOCOL_OPTIONS[0]

  const snippet = useMemo(() => buildScratchInboundSnippet({
    kind,
    tag,
    listen,
    port,
    handshakeServer,
    handshakePort,
    ssMethod,
    tlsMode,
    certPath,
    keyPath,
    acmeEmail,
    acmeDataDir,
    sni,
    wsPath,
    upMbps,
    downMbps,
    overrideKeys: overrideKeys ?? undefined,
  }), [kind, tag, listen, port, handshakeServer, handshakePort, ssMethod, tlsMode, certPath, keyPath, acmeEmail, acmeDataDir, sni, wsPath, upMbps, downMbps, overrideKeys])

  const saveTplMutation = useMutation({
    mutationFn: () => api.saveProtocolTemplate({
      name: templateName.trim(),
      category: 'inbound',
      protocol: String(snippet.object.type || kind),
      description: `入站模板 · ${tag}:${port}`,
      config: snippet.object,
    }, crypto.randomUUID()),
    onSuccess: async res => {
      setTemplateName('')
      toast.success(`已保存协议模板「${res.item.name}」`)
      await client.invalidateQueries({ queryKey: ['protocol-templates'] })
    },
    onError: err => toast.error(err.message),
  })

  const deleteTplMutation = useMutation({
    mutationFn: (tplId: string) => api.deleteProtocolTemplate(tplId),
    onSuccess: async () => {
      toast.success('已删除自定义模板')
      await client.invalidateQueries({ queryKey: ['protocol-templates'] })
    },
    onError: err => toast.error(err.message),
  })

  const activeJson = selectedTemplateJson ?? snippet.json

  const handleKindChange = (next: string) => {
    const k = next as ScratchProtocolKind
    setKind(k)
    setSelectedTemplateJson(null)
    setOverrideKeys(null)
    const meta = SCRATCH_PROTOCOL_OPTIONS.find(o => o.value === k)
    if (meta) {
      setTag(meta.defaultTag)
      setPort(meta.defaultPort)
    }
  }

  const handleCopy = () => copy(activeJson, '已复制 sing-box 入站 JSON 片段')
  const activeObject: Record<string, unknown> | null = useMemo(() => {
    if (!selectedTemplateJson) return snippet.object
    try {
      const parsed = JSON.parse(selectedTemplateJson) as unknown
      return parsed && typeof parsed === 'object' && !Array.isArray(parsed) ? (parsed as Record<string, unknown>) : null
    } catch {
      return null
    }
  }, [selectedTemplateJson, snippet.object])

  const canDirectPush = !!config.protocol_catalog && !!activeObject && !stale && !nodeBusy && !pushed && (!joinSub || subHost.trim().length > 0)
  const handleDirectPush = () => {
    if (!canDirectPush || !config.protocol_catalog || !activeObject) return
    const rawTag = String(activeObject.tag ?? tag).trim()
    if (!rawTag) {
      toast.error('入站配置缺少有效的 tag')
      return
    }
    const change: Schema['ProtocolChange'] = {
      action: 'create_raw',
      base_hash: config.protocol_catalog.hash,
      tag: rawTag,
      raw_inbound: activeObject,
      ...(joinSub && subHost.trim() ? { subscription_host: subHost.trim() } : {}),
      ...(joinSub && sni.trim() ? { server_name: sni.trim() } : {}),
    }
    submit.mutate(
      { key: pushKey, input: { kind: 'protocol_change', draft: config.draft, expected_version: config.version, inspection_id: '', protocol_change: change } },
      {
        onSuccess: () => {
          setPushed(true)
          toast.success(`全新协议「${rawTag}」直推任务已提交，节点预检通过后将自动热重载`)
        },
      },
    )
  }

  return (
    <div className="space-y-4">
      <div className="rounded-lg border bg-muted/20 p-3 text-xs leading-relaxed text-muted-foreground">
        <div className="mb-1 flex items-center gap-1.5 font-medium text-foreground">
          <Sparkles size={14} className="text-primary" />
          <span>从零生成全新协议入站配置 & 模板库（支持后端真实 X25519 Reality / SS2022 密钥对）</span>
        </div>
        <p>当节点上尚未存在该类协议时，可在此调用主控后端生成真实 X25519 / Blake3 密钥的标准 <code>inbound</code> JSON，写入节点 <code>config.json</code> 并重载后，主控将在 5 秒内自动发现并接管用户授权。</p>
      </div>

      {inboundTemplates.length > 0 && (
        <div className="space-y-1.5 rounded-lg border bg-muted/10 p-2.5">
          <div className="text-[11px] font-medium text-muted-foreground">协议模板库（点击套用预设或已保存模板）</div>
          <div className="flex flex-wrap gap-1.5">
            {inboundTemplates.map(tpl => (
              <span key={tpl.id} className="inline-flex items-center gap-1 rounded border bg-background px-2 py-0.5 text-[11px]">
                <button
                  type="button"
                  className="hover:text-primary"
                  onClick={() => setSelectedTemplateJson(JSON.stringify(tpl.config, null, 2))}
                >
                  {tpl.name}
                </button>
                {!tpl.built_in && (
                  <button
                    type="button"
                    aria-label={`删除模板 ${tpl.name}`}
                    className="text-muted-foreground hover:text-destructive"
                    onClick={() => deleteTplMutation.mutate(tpl.id)}
                  >
                    <Trash2 size={10} />
                  </button>
                )}
              </span>
            ))}
            {selectedTemplateJson && (
              <AntButton size="small" type="link" className="!h-5 !px-1 text-[11px]" onClick={() => setSelectedTemplateJson(null)}>
                返回表单生成
              </AntButton>
            )}
          </div>
        </div>
      )}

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
              <Label>TLS 证书管理方式</Label>
              <Segmented
                block
                value={tlsMode}
                onChange={v => setTlsMode(v as 'files' | 'acme')}
                options={[
                  { label: '挂载证书文件路径', value: 'files' },
                  { label: 'sing-box 原生 ACME 自动签发续签', value: 'acme' },
                ]}
              />
            </div>
            <div className="field sm:col-span-2">
              <Label htmlFor={`${id}-scratch-sni`}>TLS 域名 SNI{tlsMode === 'acme' ? '（必填，用于 ACME 签发）' : '（可选）'}</Label>
              <Input id={`${id}-scratch-sni`} value={sni} onChange={e => setSni(e.target.value)} placeholder="hk.example.com" />
            </div>
            {tlsMode === 'acme' ? (
              <>
                <div className="field">
                  <Label htmlFor={`${id}-acme-email`}>ACME 通知邮箱（可选）</Label>
                  <Input id={`${id}-acme-email`} value={acmeEmail} onChange={e => setAcmeEmail(e.target.value)} placeholder="ops@example.com" />
                </div>
                <div className="field">
                  <Label htmlFor={`${id}-acme-dir`}>ACME 证书存储目录</Label>
                  <Input id={`${id}-acme-dir`} value={acmeDataDir} onChange={e => setAcmeDataDir(e.target.value)} className="font-mono text-xs" />
                </div>
              </>
            ) : (
              <>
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
          </>
        )}
      </div>

      <div className="space-y-2">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <span className="text-xs font-medium">生成的 sing-box inbound JSON</span>
            <Tag color={overrideKeys ? 'success' : 'blue'} className="!m-0">
              {overrideKeys ? '后端真加密密钥' : '自动随机凭据'}
            </Tag>
          </div>
          <Space size={6} wrap>
            <AntButton size="small" icon={<KeyRound size={12} />} loading={keygenMutation.isPending} onClick={() => keygenMutation.mutate()}>
              重新生成密钥
            </AntButton>
            <AntButton size="small" type="primary" icon={copied ? <Check size={12} /> : <Copy size={12} />} onClick={handleCopy}>
              {copied ? '已复制' : '复制 JSON 配置'}
            </AntButton>
          </Space>
        </div>
        {snippet.publicKey && !selectedTemplateJson && (
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border bg-muted/25 px-3 py-1.5 text-[11px]">
            <span>Reality 客户端公钥 (public_key)：<code className="font-mono text-foreground">{snippet.publicKey}</code></span>
            <AntButton size="small" type="link" className="!h-5 !px-1 text-[11px]" onClick={() => copy(snippet.publicKey!, '已复制 Reality 公钥')}>复制公钥</AntButton>
          </div>
        )}
        <pre aria-label="生成的协议 JSON 片段" className="max-h-56 overflow-auto rounded-lg border bg-muted/35 p-3 font-mono text-xs leading-relaxed select-all">
          {activeJson}
        </pre>
        {!selectedTemplateJson && (
          <div className="flex flex-wrap items-center gap-2">
            <Input
              className="h-8 max-w-xs text-xs"
              placeholder="输入模板名称，例如：常用 Reality-443"
              value={templateName}
              onChange={e => setTemplateName(e.target.value)}
            />
            <AntButton
              size="small"
              icon={<BookmarkPlus size={12} />}
              disabled={!templateName.trim()}
              loading={saveTplMutation.isPending}
              onClick={() => saveTplMutation.mutate()}
            >
              保存到模板库
            </AntButton>
          </div>
        )}
        {snippet.notes.map((note, idx) => (
          <p key={idx} className="text-xs text-muted-foreground">{note}</p>
        ))}
      </div>

      <div className="space-y-2.5 rounded-lg border bg-muted/15 p-3">
        <label htmlFor={`${id}-scratch-join-sub`} className="flex items-start gap-2 text-xs font-medium cursor-pointer">
          <Checkbox
            id={`${id}-scratch-join-sub`}
            checked={joinSub}
            disabled={pushed || submit.isPending}
            onCheckedChange={v => {
              const next = v === true
              setJoinSub(next)
              if (next && !subHost.trim() && defaultSubHost) setSubHost(defaultSubHost)
            }}
            className="mt-0.5"
          />
          <span>直接下发后同步加入用户订阅托管（自动为同分组活跃用户签发独立凭据并更新节点列表）</span>
        </label>
        {joinSub && (
          <div className="field">
            <Label htmlFor={`${id}-scratch-sub-host`}>订阅连接地址（域名或公网 IP）</Label>
            <Input id={`${id}-scratch-sub-host`} value={subHost} disabled={pushed || submit.isPending} onChange={e => setSubHost(e.target.value)} placeholder="hk.example.com" />
          </div>
        )}
        {submit.error && <p role="alert" className="field-error">{submit.error.message}</p>}
        {pushed && <p role="status" className="notice">全新入站直推任务已提交，请在节点协议列表或管理任务中查看预检与热重载状态。</p>}
      </div>

      <DialogFooter className="gap-2">
        <Button type="button" variant="outline" disabled={submit.isPending} onClick={onClose}>关闭</Button>
        {!pushed && (
          <Button type="button" disabled={!canDirectPush} onClick={handleDirectPush}>
            {submit.isPending ? '正在下发…' : '直接下发至节点并热重载'}
          </Button>
        )}
      </DialogFooter>
    </div>
  )
}

export function ProtocolEditor({ config, item, action, stale, initialJoinSubscription = false, onClose }: { stale: boolean; config: Schema['NodeConfiguration']; item?: Item; action: Schema['ProtocolChange']['action']; initialJoinSubscription?: boolean; onClose: () => void }) {
  const id = useId(), catalog = config.protocol_catalog!, sources = catalog.items.filter(i => i.enabled && ['anytls', 'tuic', 'vless', 'vmess', 'trojan', 'hysteria2', 'shadowsocks', 'direct'].includes(i.protocol))
  const [createMode, setCreateMode] = useState<'template' | 'scratch'>(() => (action === 'create' && sources.length === 0 ? 'scratch' : 'template'))
  const usedPorts = new Set(catalog.items.map(i => i.port))
  const suggestedPort = (() => {
    const base = (sources[0]?.port || 10000) + 1
    for (let p = Math.min(65535, Math.max(1024, base)); p <= 65535; p++) {
      if (!usedPorts.has(p)) return p
    }
    return 10443
  })()
  const suggestedTag = (() => {
    const base = sources[0]?.tag || 'inbound'
    for (let idx = 2; idx < 99; idx++) {
      const candidate = `${base}-${idx}`
      if (!catalog.items.some(i => i.tag === candidate)) return candidate
    }
    return `${base}-new`
  })()
  const [sourceTag, setSourceTag] = useState(item?.tag ?? sources[0]?.tag ?? ''), [tag, setTag] = useState(action === 'create' ? suggestedTag : item!.tag), [listen, setListen] = useState(item?.listen || '::'), [port, setPort] = useState(action === 'create' ? suggestedPort : (item?.port ?? 0))
  const [targetHost, setTargetHost] = useState(item?.target_host ?? ''), [targetPort, setTargetPort] = useState(item?.target_port ?? 443), [username, setUsername] = useState('local_user'), [password, setPassword] = useState(''), [uuid, setUUID] = useState<string>(() => crypto.randomUUID()), [show, setShow] = useState(false), [submitted, setSubmitted] = useState(false)
  const defaultSubHost = config.draft.public_host || config.draft.public_ipv4 || config.draft.connection.address || ''
  const [joinSubscription, setJoinSubscription] = useState(action === 'create' ? !!defaultSubHost : (!!item?.managed || initialJoinSubscription))
  const [subscriptionHost, setSubscriptionHost] = useState(() => (!item?.managed && (action === 'create' || initialJoinSubscription) ? defaultSubHost : ''))
  const [serverName, setServerName] = useState('')
  const [key] = useState(() => crypto.randomUUID()), { submit, busy } = useNodeCommand(config.draft.id)
  const source = sources.find(i => i.tag === sourceTag), protocol = action === 'create' ? source?.protocol : item?.protocol
  const labels: Record<Schema['ProtocolChange']['action'], string> = { create: '新增协议入口', create_raw: '新增协议入口', edit: '编辑协议入口', enable: '启用协议入口', disable: '停用协议入口', delete: '删除协议入口' }
  const editing = action === 'create' || action === 'edit'
  const requiresPassword = action === 'create' && ['anytls', 'tuic', 'trojan', 'hysteria2', 'shadowsocks'].includes(protocol ?? '')
  const requiresUUID = action === 'create' && ['tuic', 'vmess', 'vless'].includes(protocol ?? '')
  const needsTarget = editing && protocol === 'direct'
  const supportsSubscription = editing && (['anytls', 'tuic', 'trojan', 'hysteria2', 'vless'].includes(protocol ?? '') ? !!(source?.tls || item?.tls) : ['vmess', 'shadowsocks'].includes(protocol ?? ''))
  const needsNewSubscriptionHost = supportsSubscription && joinSubscription && !item?.managed && !subscriptionHost.trim()
  const validationReason = !editing ? '' :
    action === 'create' && !source ? '节点暂无可用的已启用协议模板，可切换至「从零生成新协议配置」标签页生成入站 JSON。' :
    !tag.trim() ? '请填写入口标签。' :
    !(port > 0 && port <= 65535) ? '请填写有效的监听端口（1–65535）。' :
    !listen.trim() ? '请填写监听地址（如 :: 或 0.0.0.0）。' :
    needsTarget && (!targetHost.trim() || !(targetPort > 0 && targetPort <= 65535)) ? '请填写有效的转发目标地址与端口。' :
    action === 'create' && protocol !== 'direct' && !username.trim() ? '请填写本地用户名。' :
    requiresPassword && password.length < 16 ? `密码至少需要 16 位（当前 ${password.length} 位），可点击“生成随机密码”。` :
    requiresUUID && !uuid.trim() ? '请填写有效的 UUID。' :
    needsNewSubscriptionHost ? '已勾选“加入用户订阅”，请填写订阅连接地址（域名或公网 IP）。' : ''
  const valid = !validationReason
  const blocked = !valid || busy || stale || submitted || (action === 'create' && !source)
  const confirm = () => {
    if (blocked) return
    const subHost = supportsSubscription && joinSubscription ? subscriptionHost.trim() : ''
    const subSni = supportsSubscription && joinSubscription ? serverName.trim() : ''
    const change: Schema['ProtocolChange'] = { action, tag: item?.tag ?? tag.trim(), base_hash: catalog.hash, ...(action === 'edit' && item?.tag !== tag.trim() ? { new_tag: tag.trim() } : {}), ...(subHost ? { subscription_host: subHost } : {}), ...(subSni ? { server_name: subSni } : {}), ...(editing ? { listen, port, ...(needsTarget ? { target_host: targetHost, target_port: targetPort } : {}) } : {}), ...(action === 'create' ? { source_tag: sourceTag, username, ...(requiresPassword ? { password } : {}), ...(requiresUUID ? { uuid } : {}) } : {}) }
    submit.mutate({ key, input: { kind: 'protocol_change', draft: config.draft, expected_version: config.version, inspection_id: '', protocol_change: change } }, { onSuccess: () => { if (action === 'create') setSubmitted(true); else onClose() } })
  }
  const description = action === 'create'
    ? (createMode === 'scratch'
      ? '按向导参数从零生成 sing-box 入站 JSON 片段（含自动生成的安全密钥），写入节点后主控将自动发现。'
      : '基于现有入口模板创建新端口与独立凭据（请及时保存下方凭据，关闭后不再显示）。校验通过后会自动生效，失败时保持原配置不变。')
    : `操作入口「${item!.tag}」。${item!.managed ? '该入口已加入用户订阅，停用或删除会从用户订阅移除该入口并撤销对应密码。' : '其他入口配置不受影响。'} 校验通过后生效，失败时自动恢复。`
  return <Dialog open onOpenChange={v => { if (!v && !submit.isPending) onClose() }}><DialogContent className="sm:max-w-xl"><DialogHeader><DialogTitle>{labels[action]}</DialogTitle><DialogDescription>{description}</DialogDescription></DialogHeader>
    {action === 'create' && !submitted && (
      <div className="mb-1">
        <Segmented
          block
          value={createMode}
          onChange={v => setCreateMode(v as 'template' | 'scratch')}
          options={[
            { label: '基于现有模板创建', value: 'template' },
            { label: '从零生成新协议配置', value: 'scratch' },
          ]}
        />
      </div>
    )}
    {action === 'create' && createMode === 'scratch' ? (
      <ScratchProtocolGenerator config={config} stale={stale} onClose={onClose} />
    ) : (
      <form className="space-y-4" onSubmit={e => { e.preventDefault(); confirm() }}>
        {editing && <><div className="grid gap-4 sm:grid-cols-2">{action === 'create' && <div className="field sm:col-span-2"><Label>配置模板</Label>{submitted || submit.isPending ? <p>{source?.protocol.toUpperCase()} · {sourceTag}</p> : <FilterSelect label="配置模板" value={sourceTag} onChange={v => { setSourceTag(v); const s = sources.find(i => i.tag === v); setTargetHost(s?.target_host ?? ''); setTargetPort(s?.target_port || 443); setPassword('') }} options={sources.map(i => ({ value: i.tag, label: `${i.protocol.toUpperCase()} · ${i.tag}` }))} />}</div>}<div className="field"><Label htmlFor={`${id}-tag`}>入口标签</Label><Input id={`${id}-tag`} required maxLength={80} value={tag} readOnly={submitted || submit.isPending} onChange={e => setTag(e.target.value)} /></div><div className="field"><Label htmlFor={`${id}-port`}>监听端口</Label><Input id={`${id}-port`} required type="number" min={1} max={65535} value={port || ''} readOnly={submitted || submit.isPending} onChange={e => setPort(Number(e.target.value))} /></div><div className="field sm:col-span-2"><Label htmlFor={`${id}-listen`}>监听地址</Label><Input id={`${id}-listen`} required value={listen} readOnly={submitted || submit.isPending} onChange={e => setListen(e.target.value)} /><p className="text-xs text-muted-foreground">:: 同时监听 IPv6/IPv4；0.0.0.0 仅监听 IPv4。</p></div>{needsTarget && <><div className="field"><Label htmlFor={`${id}-target`}>转发目标地址</Label><Input id={`${id}-target`} required value={targetHost} readOnly={submitted || submit.isPending} onChange={e => setTargetHost(e.target.value)} /></div><div className="field"><Label htmlFor={`${id}-target-port`}>转发目标端口</Label><Input id={`${id}-target-port`} required type="number" min={1} max={65535} value={targetPort} readOnly={submitted || submit.isPending} onChange={e => setTargetPort(Number(e.target.value))} /></div></>}{action === 'create' && protocol !== 'direct' && <div className="field sm:col-span-2"><Label htmlFor={`${id}-username`}>本地用户名</Label><Input id={`${id}-username`} value={username} readOnly={submitted || submit.isPending} onChange={e => setUsername(e.target.value)} required /></div>}{requiresUUID && <div className="field sm:col-span-2"><Label htmlFor={`${id}-uuid`}>新入口 UUID</Label><Input id={`${id}-uuid`} value={uuid} readOnly={submitted || submit.isPending} onChange={e => setUUID(e.target.value)} required className="font-mono" /></div>}{requiresPassword && <div className="field sm:col-span-2"><Label htmlFor={`${id}-password`}>新入口密码{source?.method && ` · ${source.method}`}</Label><Input id={`${id}-password`} type={show ? 'text' : 'password'} autoComplete="new-password" required minLength={16} value={password} readOnly={submitted || submit.isPending} onChange={e => setPassword(e.target.value)} /><div className="flex gap-2"><Button type="button" variant="ghost" aria-pressed={show} onClick={() => setShow(!show)}>{show ? '隐藏密码' : '显示密码'}</Button><Button type="button" variant="outline" disabled={submitted || submit.isPending} onClick={() => { const size = source?.method.includes('aes-128') ? 16 : 32; setPassword(btoa(String.fromCharCode(...crypto.getRandomValues(new Uint8Array(size))))) }}>生成随机密码</Button></div></div>}</div></>}
        {editing && (supportsSubscription ? <div className="space-y-3 rounded-lg border p-3.5">
          <label htmlFor={`${id}-join-sub`} className="flex items-start gap-2.5 text-sm font-medium cursor-pointer">
            <Checkbox id={`${id}-join-sub`} checked={joinSubscription} disabled={submitted || submit.isPending || !!item?.managed} onCheckedChange={v => {
              const next = v === true
              setJoinSubscription(next)
              if (next && !subscriptionHost.trim() && defaultSubHost) setSubscriptionHost(defaultSubHost)
            }} className="mt-0.5" />
            <span>{item?.managed ? '已加入用户订阅（由 sbctl 自动分配用户密码与订阅）' : '加入用户订阅（生效后自动为同分组活跃用户下发密码并更新订阅）'}</span>
          </label>
          {joinSubscription && <div className="grid gap-4 sm:grid-cols-2">
            <div className="field"><Label htmlFor={`${id}-subscription-host`}>订阅连接地址{item?.managed ? '（留空保持原配置）' : ''}</Label><Input id={`${id}-subscription-host`} placeholder={config.draft.public_host || 'hk.example.com'} value={subscriptionHost} readOnly={submitted || submit.isPending} onChange={e => setSubscriptionHost(e.target.value)} /></div>
            <div className="field"><Label htmlFor={`${id}-server-name`}>TLS 域名 SNI（可选）</Label><Input id={`${id}-server-name`} placeholder="留空默认跟随连接域名" value={serverName} readOnly={submitted || submit.isPending} onChange={e => setServerName(e.target.value)} /></div>
          </div>}
        </div> : <p className="text-xs text-muted-foreground">{protocol === 'direct' ? '转发入口不参与用户订阅分发。' : '当前入口未启用 TLS，暂不支持自动加入用户订阅。'}</p>)}
        {validationReason && !submitted && !stale && <p className="text-xs text-muted-foreground">{validationReason}</p>}
        {stale && !submitted && !submit.isPending ? <p role="alert" className="field-error">协议配置已变化或读取失败，请关闭后重新核对入口。</p> : submit.error && <p role="alert" className="field-error">{submit.error.message}</p>}{submitted && <p role="status" className="notice">协议新增任务已提交，请在页面查看生效状态并保存上述凭据后关闭。</p>}
        <DialogFooter><Button type="button" variant="outline" disabled={submit.isPending} onClick={onClose}>{submitted ? '关闭' : '取消'}</Button>{!submitted && <Button type="submit" variant={action === 'delete' ? 'destructive' : 'default'} disabled={blocked}>{submit.isPending ? '正在提交…' : `确认${labels[action].slice(0, 2)}`}</Button>}</DialogFooter>
      </form>
    )}
  </DialogContent></Dialog>
}
