import { useId, useMemo, useRef, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Button, Button as AntButton, Modal, Popconfirm, Segmented, Space, Tag } from 'antd'
import { BookmarkPlus, Check, Copy, KeyRound, Sparkles, Trash2 } from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { Input } from '@/shared/ui/input'
import { Label } from '@/shared/ui/label'
import { FilterSelect } from '@/shared/ui/common'
import { FirewallHintBox } from '@/shared/ui/firewall-hint-box'
import { useNodeCommand } from '@/shared/lib/node-jobs'
import { useCopyFeedback } from '@/shared/hooks/use-copy-feedback'
import { collectFirewallRules } from '@/shared/lib/firewall-hint'
import { generateIdempotencyKey } from '@/shared/lib/format'
import { toast } from '@/shared/lib/toast'
import {
  buildScratchInboundSnippet,
  SCRATCH_PROTOCOL_OPTIONS,
  type ScratchProtocolKind,
} from '@/shared/lib/protocol-snippet'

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
  const [subHost, setSubHost] = useState(defaultSubHost)
  const [pushedSig, setPushedSig] = useState<string | null>(null)
  const pushKeyRef = useRef<{ sig: string; key: string }>({ sig: '', key: '' })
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
            : kind === 'vmess' || kind === 'tuic' || kind === 'vless_tls'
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
    }, generateIdempotencyKey()),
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
      if (!meta.needsCert) setTlsMode('files')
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

  const scratchPayloadSig = useMemo(
    () => JSON.stringify([activeObject, subHost.trim(), sni.trim()]),
    [activeObject, subHost, sni],
  )
  const firewallRules = useMemo(() => collectFirewallRules([{
    protocol: String(activeObject?.type ?? kind),
    port: Number(activeObject?.listen_port ?? port),
    listen: String(activeObject?.listen ?? listen),
    tag: String(activeObject?.tag ?? tag),
  }]), [activeObject, kind, port, listen, tag])
  const pushed = pushedSig === scratchPayloadSig

  const canDirectPush = !!config.protocol_catalog && !!activeObject && !stale && !nodeBusy && !pushed && subHost.trim().length > 0
  const handleDirectPush = () => {
    if (!canDirectPush || !config.protocol_catalog || !activeObject) return
    const rawTag = String(activeObject.tag ?? tag).trim()
    if (!rawTag) {
      toast.error('入站配置缺少有效的 tag')
      return
    }
    const rawPort = Number(activeObject.listen_port ?? 0)
    if (!Number.isInteger(rawPort) || rawPort < 1 || rawPort > 65535) {
      toast.error('监听端口须为 1 至 65535 之间的整数')
      return
    }
    const rawListen = String(activeObject.listen ?? '').trim()
    if (!rawListen) {
      toast.error('监听地址不能为空（如 :: 或 0.0.0.0）')
      return
    }
    if (!selectedTemplateJson && option.needsCert && tlsMode === 'acme' && !sni.trim()) {
      toast.error('使用 ACME 自动签发证书时必须填写有效的域名 (SNI)')
      return
    }
    const change: Schema['ProtocolChange'] = {
      action: 'create_raw',
      base_hash: config.protocol_catalog.hash,
      tag: rawTag,
      raw_inbound: activeObject,
      ...(subHost.trim() ? { subscription_host: subHost.trim() } : {}),
      ...(!selectedTemplateJson && option.needsCert && sni.trim() ? { server_name: sni.trim() } : {}),
    }
    if (pushKeyRef.current.sig !== scratchPayloadSig) {
      pushKeyRef.current = { sig: scratchPayloadSig, key: generateIdempotencyKey() }
    }
    const submittedSig = scratchPayloadSig
    submit.mutate(
      { key: pushKeyRef.current.key, input: { kind: 'protocol_change', draft: config.draft, expected_version: config.version, inspection_id: '', protocol_change: change } },
      {
        onSuccess: () => {
          setPushedSig(submittedSig)
          toast.success(`新协议「${rawTag}」已提交下发，节点预检通过后将自动应用并短暂重启服务`)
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

      {selectedTemplateJson && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-primary/35 bg-primary/[0.06] px-3 py-2 text-xs">
          <span className="text-foreground">当前正在使用模板 JSON 片段（下方表单修改仅在切回表单模式后生效）。</span>
          <AntButton size="small" onClick={() => setSelectedTemplateJson(null)}>恢复表单编辑</AntButton>
        </div>
      )}

      {inboundTemplates.length > 0 && (
        <div className="space-y-1.5 rounded-lg border bg-muted/10 p-2.5">
          <div className="text-xs font-medium text-muted-foreground">协议模板库（点击套用预设或已保存模板）</div>
          <div className="flex flex-wrap gap-1.5">
            {inboundTemplates.map(tpl => (
              <span key={tpl.id} className="inline-flex items-center gap-1 rounded border bg-background px-2 py-0.5 text-xs">
                <button
                  type="button"
                  className="hover:text-primary"
                  onClick={() => setSelectedTemplateJson(JSON.stringify(tpl.config, null, 2))}
                >
                  {tpl.name}
                </button>
                {!tpl.built_in && (
                  <Popconfirm
                    title={`确认删除自定义模板「${tpl.name}」？`}
                    okText="删除"
                    cancelText="取消"
                    onConfirm={() => deleteTplMutation.mutate(tpl.id)}
                  >
                    <button
                      type="button"
                      aria-label={`删除模板 ${tpl.name}`}
                      className="text-muted-foreground hover:text-destructive"
                    >
                      <Trash2 size={10} />
                    </button>
                  </Popconfirm>
                )}
              </span>
            ))}
            {selectedTemplateJson && (
              <AntButton size="small" type="link" className="h-5 px-1 text-xs" onClick={() => setSelectedTemplateJson(null)}>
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
            <Tag color={overrideKeys ? 'success' : 'blue'} className="m-0">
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
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border bg-muted/25 px-3 py-1.5 text-xs">
            <span>Reality 客户端公钥 (public_key)：<code className="font-mono text-foreground">{snippet.publicKey}</code></span>
            <AntButton size="small" type="link" className="h-5 px-1 text-xs" onClick={() => copy(snippet.publicKey!, '已复制 Reality 公钥')}>复制公钥</AntButton>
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
        <div className="field">
          <Label htmlFor={`${id}-scratch-sub-host`}>连接地址（域名或公网 IP，下发后自动进入可用订阅列表）</Label>
          <Input id={`${id}-scratch-sub-host`} value={subHost} disabled={pushed || submit.isPending} onChange={e => setSubHost(e.target.value)} placeholder="hk.example.com" />
        </div>
        {submit.error && <p role="alert" className="field-error">{submit.error.message}</p>}
        {pushed && <p role="status" className="notice">新协议入口已提交下发，生效后即可直接分配用户；请同步确认下方 VPS 防火墙端口已放行。</p>}
      </div>

      <FirewallHintBox rules={firewallRules} mode="compact" title="新增端口后需在 VPS 放行防火墙" />

            <div className={`console-modal-footer ${"gap-2"}`}>
        <Button htmlType="button" disabled={submit.isPending} onClick={onClose}>关闭</Button>
        {!pushed && (
          <Button type="primary" htmlType="button" disabled={!canDirectPush} onClick={handleDirectPush}>
            {submit.isPending ? '正在下发…' : '下发至节点并应用'}
          </Button>
        )}
      </div>
    </div>
  )
}

export function ProtocolEditor({ config, item, action, stale, onClose }: { stale: boolean; config: Schema['NodeConfiguration']; item?: Item; action: Schema['ProtocolChange']['action']; onClose: () => void }) {
  const id = useId(), catalog = config.protocol_catalog!
  const isCreate = action === 'create' || action === 'create_raw'
  const [tag, setTag] = useState(item?.tag ?? '')
  const [listen, setListen] = useState(item?.listen || '::')
  const [port, setPort] = useState(item?.port ?? 0)
  const [targetHost, setTargetHost] = useState(item?.target_host ?? '')
  const [targetPort, setTargetPort] = useState(item?.target_port ?? 0)
  const [subscriptionHost, setSubscriptionHost] = useState('')
  const [serverName, setServerName] = useState('')
  const editKeyRef = useRef<{ sig: string; key: string }>({ sig: '', key: '' })
  const { submit, busy } = useNodeCommand(config.draft.id)
  const editPayloadSig = JSON.stringify([action, tag, listen, port, targetHost, targetPort, subscriptionHost, serverName])
  const protocol = item?.protocol
  const labels: Record<Schema['ProtocolChange']['action'], string> = { create: '新增协议入口', create_raw: '新增协议入口', edit: '编辑协议入口', enable: '启用协议入口', disable: '停用协议入口', delete: '删除协议入口' }
  const editing = action === 'edit'
  const needsTarget = editing && protocol === 'direct'
  const hasTargetHost = targetHost.trim().length > 0
  const supportsSubscription = editing && (['anytls', 'tuic', 'trojan', 'hysteria2', 'vless'].includes(protocol ?? '') ? !!item?.tls : ['vmess', 'shadowsocks'].includes(protocol ?? ''))
  const defaultNodeHost = config.draft.public_host || config.draft.public_ipv4 || config.draft.public_ipv6 || ''
  const editFirewallChanged = editing && !!item && (port !== item.port || listen.trim() !== (item.listen || '::'))
  const editFirewallRules = useMemo(() => (editFirewallChanged
    ? collectFirewallRules([{ protocol, port, listen, tag }])
    : []), [editFirewallChanged, protocol, port, listen, tag])
  const validationReason = !editing ? '' :
    !tag.trim() ? '请填写入口标签。' :
    !(Number.isInteger(port) && port > 0 && port <= 65535) ? '请填写有效的监听端口（1–65535）。' :
    !listen.trim() ? '请填写监听地址（如 :: 或 0.0.0.0）。' :
    needsTarget && hasTargetHost && !(Number.isInteger(targetPort) && targetPort > 0 && targetPort <= 65535) ? '填写了转发目标地址时，请填写有效的转发目标端口（1–65535）。' : ''
  const valid = !validationReason
  const blocked = !valid || busy || stale
  const confirm = () => {
    if (blocked || !item) return
    const subHost = supportsSubscription ? subscriptionHost.trim() : ''
    const subSni = supportsSubscription ? serverName.trim() : ''
    const cleanTag = tag.trim()
    const cleanListen = listen.trim()
    const cleanTargetHost = targetHost.trim()
    const change: Schema['ProtocolChange'] = {
      action,
      tag: item.tag,
      base_hash: catalog.hash,
      ...(action === 'edit' && item.tag !== cleanTag ? { new_tag: cleanTag } : {}),
      ...(subHost ? { subscription_host: subHost } : {}),
      ...(subSni ? { server_name: subSni } : {}),
      ...(editing ? { listen: cleanListen, port, ...(needsTarget && cleanTargetHost ? { target_host: cleanTargetHost, target_port: targetPort } : {}) } : {}),
    }
    if (editKeyRef.current.sig !== editPayloadSig) {
      editKeyRef.current = { sig: editPayloadSig, key: generateIdempotencyKey() }
    }
    submit.mutate(
      { key: editKeyRef.current.key, input: { kind: 'protocol_change', draft: config.draft, expected_version: config.version, inspection_id: '', protocol_change: change } },
      { onSuccess: () => onClose() },
    )
  }
  const description = isCreate
    ? '选择协议类型或从模板库套用，自动生成标准 sing-box 入站配置与密钥，预检通过后重启服务生效。'
    : `操作入口「${item!.tag}」。${item!.managed ? '该入口已加入用户订阅，停用或删除会从用户订阅移除该入口并撤销对应密码。' : '仅变更当前入口。'} 预检未通过不生效。`
  return <Modal open={true} onCancel={() => (v => { if (!v && !submit.isPending) onClose() })(false)} footer={null} centered destroyOnHidden width={576} closable={{ 'aria-label': '关闭' }}><div className="console-modal-body"><div className="console-modal-header"><h2 className="console-modal-title">{labels[action]}</h2><p className="console-modal-desc">{description}</p></div>
    {isCreate ? (
      <ScratchProtocolGenerator config={config} stale={stale} onClose={onClose} />
    ) : (
      <form className="space-y-4" onSubmit={e => { e.preventDefault(); confirm() }}>
        {editing && <div className="grid gap-4 sm:grid-cols-2">
          <div className="field"><Label htmlFor={`${id}-tag`}>入口标签</Label><Input id={`${id}-tag`} required maxLength={80} value={tag} readOnly={submit.isPending} onChange={e => setTag(e.target.value)} /></div>
          <div className="field"><Label htmlFor={`${id}-port`}>监听端口</Label><Input id={`${id}-port`} required type="number" min={1} max={65535} value={port || ''} readOnly={submit.isPending} onChange={e => setPort(Number(e.target.value))} /></div>
          <div className="field sm:col-span-2"><Label htmlFor={`${id}-listen`}>监听地址</Label><Input id={`${id}-listen`} required value={listen} readOnly={submit.isPending} onChange={e => setListen(e.target.value)} /><p className="text-xs text-muted-foreground">:: 同时监听 IPv6/IPv4；0.0.0.0 仅监听 IPv4。</p></div>
          {needsTarget && <>
            <div className="field"><Label htmlFor={`${id}-target`}>转发目标地址（可选）</Label><Input id={`${id}-target`} placeholder="留空保持原转发配置" value={targetHost} readOnly={submit.isPending} onChange={e => setTargetHost(e.target.value)} /></div>
            <div className="field"><Label htmlFor={`${id}-target-port`}>转发目标端口（可选）</Label><Input id={`${id}-target-port`} type="number" min={1} max={65535} placeholder="如 443" value={targetPort || ''} readOnly={submit.isPending} onChange={e => setTargetPort(Number(e.target.value))} /></div>
          </>}
        </div>}
        {editing && (supportsSubscription ? <div className="space-y-2.5 rounded-lg border p-3.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <p className="text-xs text-muted-foreground">
              {item?.managed
                ? '该入口已纳入节点可用订阅列表，留空连接地址保持现有配置。'
                : '该原版入口尚未纳入订阅托管；填写连接地址并保存后，即可启用面板多用户授权与订阅分发（留空则仅修改监听/标签）。'}
            </p>
            {!item?.managed && defaultNodeHost && subscriptionHost !== defaultNodeHost && (
              <AntButton size="small" type="link" className="h-5 px-1 text-xs" onClick={() => setSubscriptionHost(defaultNodeHost)}>
                填入节点地址 ({defaultNodeHost})
              </AntButton>
            )}
          </div>
          <div className="grid gap-4 sm:grid-cols-2">
            <div className="field"><Label htmlFor={`${id}-subscription-host`}>连接地址{item?.managed ? '（留空保持原配置）' : '（可选，填入即纳入用户授权）'}</Label><Input id={`${id}-subscription-host`} placeholder={defaultNodeHost || 'hk.example.com'} value={subscriptionHost} readOnly={submit.isPending} onChange={e => setSubscriptionHost(e.target.value)} /></div>
            <div className="field"><Label htmlFor={`${id}-server-name`}>TLS 域名 SNI（可选）</Label><Input id={`${id}-server-name`} placeholder="留空默认跟随连接域名" value={serverName} readOnly={submit.isPending} onChange={e => setServerName(e.target.value)} /></div>
          </div>
        </div> : <p className="text-xs text-muted-foreground">{protocol === 'direct' ? '转发入口不参与用户订阅分发，可直接编辑标签、监听地址/端口与可选目标转发。' : ['socks', 'http', 'mixed', 'shadowtls', 'naive', 'hysteria'].includes(protocol ?? '') ? '该协议入口可正常编辑标签与监听地址/端口，暂不参与面板订阅自动分发。' : '当前入口未启用 TLS，可直接编辑标签与监听地址/端口；如需用于用户订阅请先启用 TLS。'}</p>)}
        {editFirewallRules.length > 0 && (
          <FirewallHintBox rules={editFirewallRules} mode="compact" title="端口或监听地址已变更，请同步放行 VPS 防火墙" />
        )}
        {validationReason && !stale && <p className="text-xs text-muted-foreground">{validationReason}</p>}
        {stale && !submit.isPending ? <p role="alert" className="field-error">协议配置读取失败，请稍后重试。</p> : submit.error && <p role="alert" className="field-error">{submit.error.message}</p>}
        <div className="console-modal-footer"><Button htmlType="button" disabled={submit.isPending} onClick={onClose}>取消</Button><Button htmlType="submit" type="primary" danger={action === 'delete'} disabled={blocked}>{submit.isPending ? '正在提交…' : `确认${labels[action].slice(0, 2)}`}</Button></div>
      </form>
    )}
  </div></Modal>
}
