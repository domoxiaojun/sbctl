import { useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Button as AntButton, Checkbox, Empty, Input as AntInput, InputNumber, Popconfirm, Segmented, Select, Space, Tag } from 'antd'
import { ArrowDown, ArrowUp, BookmarkPlus, Check, Copy, FlaskConical, Globe, KeyRound, Network, Plus, Route, Send, Sparkles, Trash2, Upload } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { IPGeoBadge } from './ip-geo-badge'
import { useCopyFeedback } from '@/hooks/use-copy-feedback'
import { buildOutboundSnippet, type OutboundBuilderKind } from '@/lib/protocol-snippet'
import { toast } from '@/lib/toast'

type NodeConfigView = Schema['NodeConfigView']
type RouteRule = Record<string, unknown>

function toStringList(v: unknown): string[] {
  if (typeof v === 'string' && v.trim()) return [v.trim()]
  if (Array.isArray(v)) return v.map(x => String(x ?? '').trim()).filter(Boolean)
  return []
}

function summarizeRule(rule: RouteRule, userNames?: Map<string, string>): { matchText: string; actionText: string; actionColor: string; simple: boolean } {
  const parts: string[] = []
  const authUsers = toStringList(rule.auth_user)
  if (authUsers.length) {
    const labels = authUsers.map(u => {
      const display = userNames?.get(u)
      return display ? `${display} (${u})` : u
    })
    parts.push(`用户: ${labels.slice(0, 3).join(', ')}${labels.length > 3 ? ` 等 ${labels.length} 位` : ''}`)
  }
  const inbounds = toStringList(rule.inbound)
  if (inbounds.length) parts.push(`入站: ${inbounds.join(', ')}`)
  const domainSuffix = toStringList(rule.domain_suffix)
  if (domainSuffix.length) parts.push(`域名后缀: ${domainSuffix.slice(0, 4).join(', ')}${domainSuffix.length > 4 ? ` 等 ${domainSuffix.length} 项` : ''}`)
  const domainKw = toStringList(rule.domain_keyword)
  if (domainKw.length) parts.push(`关键词: ${domainKw.join(', ')}`)
  const domains = toStringList(rule.domain)
  if (domains.length) parts.push(`精确域名: ${domains.join(', ')}`)
  const cidrs = toStringList(rule.ip_cidr)
  if (cidrs.length) parts.push(`IP 网段: ${cidrs.join(', ')}`)
  const protos = toStringList(rule.protocol)
  if (protos.length) parts.push(`协议: ${protos.join(', ')}`)
  const ruleSets = toStringList(rule.rule_set)
  if (ruleSets.length) parts.push(`规则集: ${ruleSets.join(', ')}`)
  if (rule.ip_is_private === true) parts.push('私有/局域网 IP')
  if (!parts.length && rule.action === 'sniff') parts.push('全流量协议嗅探')

  const action = typeof rule.action === 'string' ? rule.action : ''
  const outbound = typeof rule.outbound === 'string' ? rule.outbound : ''
  let actionText = outbound ? `出站 → ${outbound}` : action ? `动作: ${action}` : '自定义规则'
  let actionColor = 'blue'
  if (action === 'reject' || outbound === 'block') {
    actionText = action === 'reject' ? '拦截 (reject)' : `拦截 → ${outbound}`
    actionColor = 'error'
  } else if (outbound === 'direct') {
    actionText = '直连 → direct'
    actionColor = 'success'
  } else if (action === 'sniff' || action === 'hijack-dns') {
    actionColor = 'default'
  }
  const matchText = parts.length ? parts.join(' · ') : JSON.stringify(rule)
  return { matchText, actionText, actionColor, simple: parts.length > 0 }
}

export function NodeRoutingEditor({
  view,
  routeValue,
  onChangeRoute,
  onSaveRequest,
  onPushOutbound,
  onDeleteOutbound,
  outboundBusy = false,
  dirty,
  busy,
  stale,
}: {
  view: NodeConfigView
  routeValue: Record<string, unknown>
  onChangeRoute: (next: Record<string, unknown>) => void
  onSaveRequest: () => void
  onPushOutbound?: (tag: string, outbound: Record<string, unknown>) => void
  onDeleteOutbound?: (tag: string) => void
  outboundBusy?: boolean
  dirty: boolean
  busy: boolean
  stale: boolean
}) {
  const outbounds = useMemo(() => view.outbounds ?? [], [view.outbounds])
  const outboundTags = useMemo(() => outbounds.map(o => o.tag).filter(Boolean), [outbounds])
  const inboundTags = useMemo(() => view.inbound_tags ?? [], [view.inbound_tags])

  const rules: RouteRule[] = Array.isArray(routeValue.rules)
    ? (routeValue.rules.filter(r => r && typeof r === 'object' && !Array.isArray(r)) as RouteRule[])
    : []
  const finalOutbound = typeof routeValue.final === 'string' ? routeValue.final : ''

  const [matchType, setMatchType] = useState<'inbound' | 'auth_user' | 'domain_suffix' | 'domain_keyword' | 'ip_cidr' | 'ip_is_private'>('inbound')
  const [selectedInbounds, setSelectedInbounds] = useState<string[]>([])
  const [selectedAuthUsers, setSelectedAuthUsers] = useState<string[]>([])
  const [matchInput, setMatchInput] = useState('')
  const [actionMode, setActionMode] = useState<'outbound' | 'reject'>('outbound')
  const [targetOutbound, setTargetOutbound] = useState<string>(() => outboundTags.find(t => t !== 'direct' && t !== 'block') ?? outboundTags[0] ?? 'direct')

  // Outbound / Relay Chain Builder (uses multi-format paste, global external pool, fleet nodes, or manual form)
  const [builderOpen, setBuilderOpen] = useState(false)
  const [builderMode, setBuilderMode] = useState<'import' | 'pool' | 'relay' | 'external'>('import')
  const [importRaw, setImportRaw] = useState('')
  const [importAlsoSavePool, setImportAlsoSavePool] = useState(true)
  const [parsedImport, setParsedImport] = useState<Schema['ExternalOutboundParseResponse'] | null>(null)
  const [selectedImportIdx, setSelectedImportIdx] = useState<number>(0)
  const [poolSelectedId, setPoolSelectedId] = useState<string>('')
  const [poolTagOverride, setPoolTagOverride] = useState<string>('')
  const [relayTarget, setRelayTarget] = useState<string>('')
  const [obKind, setObKind] = useState<OutboundBuilderKind>('socks')
  const [obTag, setObTag] = useState('landing-out')
  const [obServer, setObServer] = useState('')
  const [obPort, setObPort] = useState(1080)
  const [obUser, setObUser] = useState('')
  const [obPass, setObPass] = useState('')
  const [obUuid, setObUuid] = useState('')
  const [obSni, setObSni] = useState('')
  const [obRealityPub, setObRealityPub] = useState('')
  const [obRealitySid, setObRealitySid] = useState('')
  const [obWgPriv, setObWgPriv] = useState('')
  const [obWgPeerPub, setObWgPeerPub] = useState('')
  const [obMembers, setObMembers] = useState<string[]>([])
  const [obDetour, setObDetour] = useState('')
  const [obTplName, setObTplName] = useState('')
  const [simTarget, setSimTarget] = useState('')
  const [simPort, setSimPort] = useState<number>(443)
  const [simNetwork, setSimNetwork] = useState<'tcp' | 'udp'>('tcp')
  const [simAuthUser, setSimAuthUser] = useState<string>('')
  const { copied, copy } = useCopyFeedback()
  const client = useQueryClient()

  const usersQuery = useQuery({
    queryKey: ['users', 'route-auth-user'],
    queryFn: ({ signal }) => api.users({ page: 1, page_size: 50, archived: 'false' }, signal),
    staleTime: 60_000,
  })
  const userOptions = useMemo(
    () => (usersQuery.data?.items ?? []).map(u => ({ value: u.id, label: `${u.display_name} (${u.id})` })),
    [usersQuery.data],
  )
  const userNameMap = useMemo(
    () => new Map((usersQuery.data?.items ?? []).map(u => [u.id, u.display_name])),
    [usersQuery.data],
  )

  const externalPoolQuery = useQuery({
    queryKey: ['external-outbounds'],
    queryFn: ({ signal }) => api.externalOutbounds(signal),
    enabled: builderOpen && builderMode === 'pool',
    staleTime: 15_000,
  })

  const parseImportMutation = useMutation({
    mutationFn: () => api.parseExternalOutbounds(importRaw),
    onSuccess: res => {
      setParsedImport(res)
      setSelectedImportIdx(0)
      if (res.items.length === 0) toast.warning('未解析出有效节点，请检查格式')
      else toast.success(`已识别 ${res.source_type} 格式，解析出 ${res.items.length} 条出站`)
    },
    onError: err => toast.error(err.message),
  })

  const pushFromPoolMutation = useMutation({
    mutationFn: () => {
      if (!poolSelectedId) throw new Error('请选择外部节点')
      return api.pushExternalOutbound(
        poolSelectedId,
        { node_ids: [view.node_id], ...(poolTagOverride.trim() ? { tag: poolTagOverride.trim() } : {}) },
        crypto.randomUUID(),
      )
    },
    onSuccess: res => {
      if (res.submitted.length > 0) {
        toast.success(`已提交出站「${res.tag}」下发任务，请稍候点击「重新读取」查看最新出站列表`)
      } else if (res.skipped.length > 0) {
        toast.error(res.skipped[0].error)
      }
    },
    onError: err => toast.error(err.message),
  })

  const simulateMutation = useMutation({
    mutationFn: () => {
      const trimmed = simTarget.trim()
      const looksLikeIP = /^[0-9.]+$/.test(trimmed) || trimmed.includes(':')
      return api.simulateNodeRoute(view.node_id, {
        ...(trimmed ? (looksLikeIP ? { ip: trimmed } : { domain: trimmed }) : {}),
        ...(simPort > 0 ? { port: simPort } : {}),
        network: simNetwork,
        ...(simAuthUser.trim() ? { auth_user: simAuthUser.trim() } : {}),
      })
    },
    onError: err => toast.error(err.message),
  })

  const nodesQuery = useQuery({
    queryKey: ['nodes', 'relay-targets'],
    queryFn: ({ signal }) => api.nodes({ page: 1, page_size: 100 }, signal),
    enabled: builderOpen,
    staleTime: 30_000,
  })
  const templatesQuery = useQuery({
    queryKey: ['protocol-templates'],
    queryFn: ({ signal }) => api.protocolTemplates(signal),
    enabled: builderOpen,
    staleTime: 30_000,
  })
  const outboundTemplates = useMemo(
    () => (templatesQuery.data?.items ?? []).filter(t => t.category === 'outbound'),
    [templatesQuery.data],
  )
  const relayOptions = useMemo(() => {
    const opts: Array<{ value: string; label: string; node: Schema['Node']; ep: NonNullable<Schema['Node']['managed_endpoints']>[number] }> = []
    for (const n of nodesQuery.data?.items ?? []) {
      if (n.id === view.node_id || n.enabled === false) continue
      for (const ep of n.managed_endpoints ?? []) {
        if (ep.retiring) continue
        const kindSupported = ['vless', 'shadowsocks', 'hysteria2'].includes(ep.protocol)
        if (!kindSupported) continue
        opts.push({
          value: `${n.id}::${ep.inbound_id}`,
          label: `${n.name} (${n.region}) · ${ep.protocol.toUpperCase()} ${ep.server}:${ep.port}`,
          node: n,
          ep,
        })
      }
    }
    return opts
  }, [nodesQuery.data, view.node_id])

  const wgKeygenMutation = useMutation({
    mutationFn: () => api.protocolKeygen({ kind: 'wireguard' }),
    onSuccess: res => {
      if (res.private_key) setObWgPriv(res.private_key)
      toast.success('已由后端生成 WireGuard X25519 密钥对')
    },
    onError: err => toast.error(err.message),
  })

  const generatedOutbound = useMemo(() => {
    if (builderMode === 'relay' && relayTarget) {
      const hit = relayOptions.find(o => o.value === relayTarget)
      if (hit) {
        const mappedKind: OutboundBuilderKind =
          hit.ep.protocol === 'vless' ? 'vless_reality' : hit.ep.protocol === 'hysteria2' ? 'hysteria2' : 'shadowsocks'
        return buildOutboundSnippet({
          kind: mappedKind,
          tag: obTag.trim() || `relay-${hit.node.id}`,
          server: hit.ep.server,
          port: hit.ep.port,
          sni: hit.ep.sni || hit.ep.server,
          uuid: obUuid,
          password: obPass,
          realityPublicKey: obRealityPub,
          realityShortId: obRealitySid,
          detour: obDetour,
        })
      }
    }
    return buildOutboundSnippet({
      kind: obKind,
      tag: obTag,
      server: obServer,
      port: obPort,
      username: obUser,
      password: obPass,
      uuid: obUuid,
      sni: obSni,
      realityPublicKey: obRealityPub,
      realityShortId: obRealitySid,
      wgPrivateKey: obWgPriv,
      wgPeerPublicKey: obWgPeerPub,
      members: obMembers,
      detour: obDetour,
    })
  }, [builderMode, relayTarget, relayOptions, obKind, obTag, obServer, obPort, obUser, obPass, obUuid, obSni, obRealityPub, obRealitySid, obWgPriv, obWgPeerPub, obMembers, obDetour])

  const saveObTplMutation = useMutation({
    mutationFn: () => api.saveProtocolTemplate({
      name: obTplName.trim(),
      category: 'outbound',
      protocol: String(generatedOutbound.object.type || obKind),
      description: `出站落地模板 · ${obTag}`,
      config: generatedOutbound.object,
    }, crypto.randomUUID()),
    onSuccess: async res => {
      setObTplName('')
      toast.success(`已保存出站模板「${res.item.name}」`)
      await client.invalidateQueries({ queryKey: ['protocol-templates'] })
    },
    onError: err => toast.error(err.message),
  })

  const updateRoute = (patch: Partial<Record<string, unknown>>) => {
    onChangeRoute({ ...routeValue, ...patch })
  }

  const addRule = () => {
    const rule: RouteRule = {}
    if (matchType === 'inbound') {
      if (!selectedInbounds.length) return
      rule.inbound = selectedInbounds
    } else if (matchType === 'auth_user') {
      if (!selectedAuthUsers.length) return
      rule.auth_user = selectedAuthUsers
    } else if (matchType === 'ip_is_private') {
      rule.ip_is_private = true
    } else {
      const vals = matchInput.split(/[,\n\s]+/).map(s => s.trim()).filter(Boolean)
      if (!vals.length) return
      rule[matchType] = vals
    }
    if (actionMode === 'reject') {
      rule.action = 'reject'
    } else {
      rule.outbound = targetOutbound || outboundTags[0] || 'direct'
    }
    updateRoute({ rules: [...rules, rule] })
    setMatchInput('')
    setSelectedInbounds([])
    setSelectedAuthUsers([])
  }

  const moveRule = (index: number, delta: -1 | 1) => {
    const target = index + delta
    if (target < 0 || target >= rules.length) return
    const next = [...rules]
    ;[next[index], next[target]] = [next[target], next[index]]
    updateRoute({ rules: next })
  }

  const removeRule = (index: number) => {
    updateRoute({ rules: rules.filter((_, i) => i !== index) })
  }

  const insertPreset = (preset: 'ai' | 'private' | 'reject_ads' | 'relay_inbound') => {
    const preferredOut = outboundTags.find(t => t !== 'direct' && t !== 'block') ?? outboundTags[0] ?? 'direct'
    if (preset === 'ai') {
      updateRoute({
        rules: [...rules, { domain_suffix: ['.openai.com', '.chatgpt.com', '.claude.ai', '.anthropic.com', '.gemini.google.com'], outbound: preferredOut }],
      })
    } else if (preset === 'private') {
      updateRoute({
        rules: [...rules, { ip_is_private: true, outbound: outboundTags.includes('direct') ? 'direct' : preferredOut }],
      })
    } else if (preset === 'reject_ads') {
      updateRoute({
        rules: [...rules, { domain_keyword: ['adservice', 'doubleclick'], action: 'reject' }],
      })
    } else if (preset === 'relay_inbound' && inboundTags.length > 0) {
      updateRoute({
        rules: [...rules, { inbound: [inboundTags[0]], outbound: preferredOut }],
      })
    }
  }

  const canAdd = matchType === 'ip_is_private'
    ? true
    : matchType === 'inbound'
      ? selectedInbounds.length > 0
      : matchType === 'auth_user'
        ? selectedAuthUsers.length > 0
        : matchInput.trim().length > 0

  return (
    <div className="space-y-4" aria-label="可视化出站与分流管理">
      <div className="rounded-lg border bg-muted/15 p-4 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-1.5 text-sm font-medium">
            <Route size={15} className="text-primary" />
            <span>节点已发现出站（{outbounds.length}）与默认出口</span>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-xs text-muted-foreground">默认出站 (final)：</span>
            <Select
              size="small"
              aria-label="默认出站"
              className="min-w-36"
              value={finalOutbound || undefined}
              placeholder="选择默认出站"
              onChange={v => updateRoute({ final: v })}
              options={outboundTags.map(tag => {
                const ob = outbounds.find(o => o.tag === tag)
                return { value: tag, label: `${tag} (${ob?.type ?? 'outbound'})` }
              })}
            />
          </div>
        </div>
        <Space wrap size={[6, 6]}>
          {outbounds.length ? outbounds.map(ob => {
            const deletable = !!onDeleteOutbound && !!ob.tag && ob.tag !== 'direct' && ob.tag !== 'block'
            return (
              <span key={ob.tag || ob.type} className="inline-flex items-center gap-1">
                <Tag color={ob.tag === finalOutbound ? 'blue' : ob.type === 'direct' ? 'success' : ob.type === 'block' ? 'error' : 'geekblue'} className="!m-0">
                  {ob.tag || '未命名'} · {ob.type}{ob.tag === finalOutbound ? ' (默认)' : ''}
                </Tag>
                {deletable && (
                  <Popconfirm
                    title={`从节点删除出站「${ob.tag}」？`}
                    description="若仍有分流规则引用该出站，节点预检会自动拒绝并保持原配置不变。"
                    okText="确认删除"
                    cancelText="取消"
                    onConfirm={() => onDeleteOutbound(ob.tag)}
                  >
                    <AntButton size="small" type="text" danger icon={<Trash2 size={11} />} aria-label={`删除出站 ${ob.tag}`} disabled={busy || stale} className="!h-5 !w-5 !p-0" />
                  </Popconfirm>
                )}
              </span>
            )
          }) : <span className="text-xs text-muted-foreground">未发现可用出站定义。</span>}
        </Space>
        <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-2.5">
          <span className="text-[11px] text-muted-foreground">需要新增住宅代理、WARP 或跨节点中转落地出站？展开下方生成器一键构造并复用模板。</span>
          <AntButton size="small" icon={<Network size={12} />} onClick={() => setBuilderOpen(v => !v)}>
            {builderOpen ? '收起出站构建器' : '新建中转 / 落地出站'}
          </AntButton>
        </div>

        {builderOpen && (
          <div className="space-y-3 rounded-lg border bg-background p-3.5 text-xs">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <Segmented
                size="small"
                value={builderMode}
                onChange={v => setBuilderMode(v as 'import' | 'pool' | 'relay' | 'external')}
                options={[
                  { label: '粘贴链接 / Clash / sing-box', value: 'import' },
                  { label: '从全局外部节点池引入', value: 'pool' },
                  { label: '面板节点中转', value: 'relay' },
                  { label: '手动填写出站', value: 'external' },
                ]}
              />
              {outboundTemplates.length > 0 && (
                <Space size={4} wrap>
                  <span className="text-[11px] text-muted-foreground">出站模板：</span>
                  {outboundTemplates.slice(0, 4).map(t => (
                    <AntButton
                      key={t.id}
                      size="small"
                      onClick={() => {
                        setBuilderMode('external')
                        const tp = String(t.config.type || 'socks')
                        const validKinds: OutboundBuilderKind[] = ['socks', 'http', 'wireguard', 'shadowsocks', 'hysteria2', 'tuic', 'anytls', 'trojan', 'naive', 'shadowtls', 'ssh', 'urltest', 'selector']
                        if (tp === 'vless') setObKind('vless_reality')
                        else if (validKinds.includes(tp as OutboundBuilderKind)) setObKind(tp as OutboundBuilderKind)
                        setObTag(String(t.config.tag || 'landing-out'))
                        setObServer(String(t.config.server || ''))
                        setObPort(Number(t.config.server_port || 443))
                        setObUser(String(t.config.username || t.config.user || ''))
                        setObPass(String(t.config.password || ''))
                        setObUuid(String(t.config.uuid || ''))
                        setObDetour(String(t.config.detour || ''))
                        const tlsCfg = (t.config.tls && typeof t.config.tls === 'object') ? t.config.tls as Record<string, unknown> : null
                        setObSni(String(tlsCfg?.server_name || ''))
                        const realityCfg = (tlsCfg?.reality && typeof tlsCfg.reality === 'object') ? tlsCfg.reality as Record<string, unknown> : null
                        if (realityCfg) {
                          setObRealityPub(String(realityCfg.public_key || ''))
                          setObRealitySid(String(realityCfg.short_id || ''))
                        }
                        if (Array.isArray(t.config.outbounds)) {
                          setObMembers(t.config.outbounds.map(x => String(x)).filter(Boolean))
                        }
                        toast.info(`已套用模板「${t.name}」`)
                      }}
                    >
                      {t.name}
                    </AntButton>
                  ))}
                </Space>
              )}
            </div>

            {builderMode === 'import' ? (
              <div className="space-y-2.5">
                <div className="text-[11px] text-muted-foreground">
                  直接粘贴单条/多条分享链接（vless/vmess/trojan/ss/hy2/tuic/anytls/socks5/http）、Base64 订阅、Clash YAML 或 sing-box JSON，解析后一键下发为本节点出站。
                </div>
                <AntInput.TextArea
                  rows={4}
                  className="font-mono text-xs"
                  placeholder="粘贴节点分享链接、Base64、Clash proxies YAML 或 sing-box outbounds JSON..."
                  value={importRaw}
                  onChange={e => { setImportRaw(e.target.value); setParsedImport(null) }}
                />
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <Checkbox checked={importAlsoSavePool} onChange={e => setImportAlsoSavePool(e.target.checked)}>
                    <span className="text-xs">下发时同步保存到「全局外部落地池」以便其他节点复用</span>
                  </Checkbox>
                  <AntButton size="small" type="primary" ghost icon={<Upload size={12} />} loading={parseImportMutation.isPending} disabled={!importRaw.trim()} onClick={() => parseImportMutation.mutate()}>
                    解析节点
                  </AntButton>
                </div>
                {parsedImport && parsedImport.items.length > 0 && (() => {
                  const chosen = parsedImport.items[selectedImportIdx] ?? parsedImport.items[0]
                  return (
                    <div className="space-y-2 rounded-md border bg-muted/15 p-3">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <span className="font-medium">已识别 <Tag color="blue" className="!m-0">{parsedImport.source_type}</Tag> · 共 {parsedImport.items.length} 条</span>
                        {parsedImport.items.length > 1 && (
                          <Select
                            size="small"
                            style={{ minWidth: 240 }}
                            value={selectedImportIdx}
                            onChange={setSelectedImportIdx}
                            options={parsedImport.items.map((it, idx) => ({
                              value: idx,
                              label: `${it.name} [${it.protocol.toUpperCase()} ${it.server}:${it.port}]`,
                            }))}
                          />
                        )}
                      </div>
                      <pre className="max-h-40 overflow-auto rounded border bg-background p-2 font-mono text-[11px] leading-relaxed">
                        {JSON.stringify(chosen.outbound, null, 2)}
                      </pre>
                      {onPushOutbound && (
                        <div className="flex justify-end">
                          <Popconfirm
                            title={`确认下发出站「${chosen.tag}」至当前节点？`}
                            description="将执行 sing-box 预检并热重载节点配置。"
                            okText="确认下发"
                            cancelText="取消"
                            disabled={busy || stale}
                            onConfirm={() => {
                              if (importAlsoSavePool) {
                                void api.createExternalOutbounds(
                                  { items: [{ name: chosen.name, tag: chosen.tag, outbound: chosen.outbound }] },
                                  crypto.randomUUID(),
                                ).then(() => client.invalidateQueries({ queryKey: ['external-outbounds'] })).catch(() => undefined)
                              }
                              onPushOutbound(chosen.tag, chosen.outbound)
                            }}
                          >
                            <AntButton size="small" type="primary" icon={<Send size={11} />} loading={outboundBusy} disabled={busy || stale}>
                              直接下发「{chosen.tag}」至本节点
                            </AntButton>
                          </Popconfirm>
                        </div>
                      )}
                    </div>
                  )
                })()}
              </div>
            ) : builderMode === 'pool' ? (
              <div className="space-y-2.5">
                <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-muted-foreground">
                  <span>从全局外部落地池选择一个已有节点，直接下发为本节点的转发出口（凭据由后端解密安全下发）。</span>
                  <span className="inline-flex items-center gap-1"><Globe size={12} />共 {externalPoolQuery.data?.total ?? 0} 个外部节点</span>
                </div>
                <div className="grid gap-2.5 sm:grid-cols-[minmax(0,1fr)_180px_auto] items-end">
                  <div>
                    <div className="mb-1 text-[11px] text-muted-foreground">选择全局外部落地节点</div>
                    <Select
                      size="small"
                      className="w-full"
                      loading={externalPoolQuery.isPending}
                      placeholder={externalPoolQuery.data?.items.length ? '选择外部落地节点' : '外部节点池为空，可先去「节点 → 外部落地池」导入'}
                      value={poolSelectedId || undefined}
                      onChange={v => {
                        setPoolSelectedId(v)
                        const hit = externalPoolQuery.data?.items.find(x => x.id === v)
                        if (hit) setPoolTagOverride(hit.tag)
                      }}
                      options={(externalPoolQuery.data?.items ?? []).map(it => ({
                        value: it.id,
                        label: `${it.name} · ${it.protocol.toUpperCase()} ${it.server}:${it.port}${it.last_probe_status === 'ok' && it.last_probe_latency_ms != null ? ` (${it.last_probe_latency_ms}ms)` : ''}`,
                      }))}
                    />
                  </div>
                  <div>
                    <div className="mb-1 text-[11px] text-muted-foreground">本节点出站标签 (tag)</div>
                    <AntInput size="small" value={poolTagOverride} onChange={e => setPoolTagOverride(e.target.value)} placeholder="默认沿用池内 tag" />
                  </div>
                  <AntButton
                    size="small"
                    type="primary"
                    icon={<Send size={11} />}
                    loading={pushFromPoolMutation.isPending}
                    disabled={!poolSelectedId || busy || stale}
                    onClick={() => pushFromPoolMutation.mutate()}
                  >
                    推送至本节点
                  </AntButton>
                </div>
              </div>
            ) : builderMode === 'relay' ? (
              <div className="grid gap-2.5 sm:grid-cols-2">
                <div className="sm:col-span-2">
                  <div className="mb-1 text-[11px] text-muted-foreground">目标落地托管节点与入口（自动填充服务器/端口/SNI）</div>
                  <Select
                    size="small"
                    className="w-full"
                    placeholder={relayOptions.length ? '选择本面板另一台节点的协议入口' : '暂无其他可用的落地托管节点，可切换至「自定义外部落地」'}
                    value={relayTarget || undefined}
                    onChange={v => {
                      setRelayTarget(v)
                      const hit = relayOptions.find(o => o.value === v)
                      if (hit) setObTag(`relay-${hit.node.id}`)
                    }}
                    options={relayOptions.map(o => ({ value: o.value, label: o.label }))}
                  />
                </div>
                <div>
                  <div className="mb-1 text-[11px] text-muted-foreground">出站标签 (tag)</div>
                  <AntInput size="small" value={obTag} onChange={e => setObTag(e.target.value)} placeholder="relay-us-01" />
                </div>
                <div>
                  <div className="mb-1 text-[11px] text-muted-foreground">链式前置出站 detour（可选）</div>
                  <Select
                    size="small"
                    allowClear
                    className="w-full"
                    placeholder="直连落地（不填）或选前置出站"
                    value={obDetour || undefined}
                    onChange={v => setObDetour(v ?? '')}
                    options={outboundTags.map(t => ({ value: t, label: t }))}
                  />
                </div>
                <div>
                  <div className="mb-1 text-[11px] text-muted-foreground">凭据 UUID / 密码（填入目标节点任一有效用户凭据）</div>
                  <AntInput size="small" value={obPass || obUuid} onChange={e => { setObPass(e.target.value); setObUuid(e.target.value) }} placeholder="粘贴目标落地节点的 UUID 或密码" />
                </div>
                <div>
                  <div className="mb-1 text-[11px] text-muted-foreground">Reality 公钥（仅 VLESS Reality 需填）</div>
                  <AntInput size="small" value={obRealityPub} onChange={e => setObRealityPub(e.target.value)} placeholder="可选 public_key" />
                </div>
              </div>
            ) : (
              <div className="grid gap-2.5 sm:grid-cols-3">
                <div>
                  <div className="mb-1 text-[11px] text-muted-foreground">落地协议类型</div>
                  <Select
                    size="small"
                    className="w-full"
                    value={obKind}
                    onChange={v => setObKind(v as OutboundBuilderKind)}
                    options={[
                      { value: 'socks', label: 'SOCKS5 住宅代理' },
                      { value: 'http', label: 'HTTP/HTTPS 代理' },
                      { value: 'wireguard', label: 'WireGuard / WARP' },
                      { value: 'vless_reality', label: 'VLESS Reality' },
                      { value: 'shadowsocks', label: 'Shadowsocks 2022' },
                      { value: 'hysteria2', label: 'Hysteria2' },
                      { value: 'tuic', label: 'TUIC v5' },
                      { value: 'anytls', label: 'AnyTLS' },
                      { value: 'trojan', label: 'Trojan' },
                      { value: 'naive', label: 'NaiveProxy' },
                      { value: 'shadowtls', label: 'ShadowTLS v3' },
                      { value: 'ssh', label: 'SSH 免代理落地' },
                      { value: 'urltest', label: 'URLTest 自动测速故障转移组' },
                      { value: 'selector', label: 'Selector 手动策略组' },
                    ]}
                  />
                </div>
                <div>
                  <div className="mb-1 text-[11px] text-muted-foreground">出站标签 (tag)</div>
                  <AntInput size="small" value={obTag} onChange={e => setObTag(e.target.value)} placeholder="warp-out" />
                </div>
                <div>
                  <div className="mb-1 text-[11px] text-muted-foreground">前置链式 detour（可选）</div>
                  <Select
                    size="small"
                    allowClear
                    className="w-full"
                    placeholder="无"
                    disabled={obKind === 'urltest' || obKind === 'selector'}
                    value={obDetour || undefined}
                    onChange={v => setObDetour(v ?? '')}
                    options={outboundTags.map(t => ({ value: t, label: t }))}
                  />
                </div>
                {(obKind === 'urltest' || obKind === 'selector') ? (
                  <div className="sm:col-span-3">
                    <div className="mb-1 text-[11px] text-muted-foreground">策略组成员出站（多选）</div>
                    <Select
                      mode="multiple"
                      size="small"
                      className="w-full"
                      placeholder="选择参与自动测速或切换的出站 tag"
                      value={obMembers}
                      onChange={setObMembers}
                      options={outboundTags.map(t => ({ value: t, label: t }))}
                    />
                  </div>
                ) : (
                  <>
                    <div className="sm:col-span-2">
                      <div className="mb-1 text-[11px] text-muted-foreground">目标服务器地址</div>
                      <AntInput size="small" value={obServer} onChange={e => setObServer(e.target.value)} placeholder="例如：1.2.3.4 或 engage.cloudflareclient.com" />
                    </div>
                    <div>
                      <div className="mb-1 text-[11px] text-muted-foreground">端口</div>
                      <InputNumber size="small" min={1} max={65535} style={{ width: '100%' }} value={obPort} onChange={v => setObPort(Number(v) || 443)} />
                    </div>
                  </>
                )}
                {(obKind === 'socks' || obKind === 'http') && (
                  <>
                    <div>
                      <div className="mb-1 text-[11px] text-muted-foreground">用户名（可选）</div>
                      <AntInput size="small" value={obUser} onChange={e => setObUser(e.target.value)} />
                    </div>
                    <div className="sm:col-span-2">
                      <div className="mb-1 text-[11px] text-muted-foreground">密码（可选）</div>
                      <AntInput size="small" value={obPass} onChange={e => setObPass(e.target.value)} />
                    </div>
                  </>
                )}
                {obKind === 'wireguard' && (
                  <>
                    <div className="sm:col-span-2">
                      <div className="mb-1 text-[11px] text-muted-foreground">WireGuard 私钥</div>
                      <Space.Compact size="small" className="w-full">
                        <AntInput value={obWgPriv} onChange={e => setObWgPriv(e.target.value)} placeholder="私钥或点击右侧生成" />
                        <AntButton icon={<KeyRound size={11} />} loading={wgKeygenMutation.isPending} onClick={() => wgKeygenMutation.mutate()}>生成</AntButton>
                      </Space.Compact>
                    </div>
                    <div>
                      <div className="mb-1 text-[11px] text-muted-foreground">对端公钥</div>
                      <AntInput size="small" value={obWgPeerPub} onChange={e => setObWgPeerPub(e.target.value)} placeholder="peer_public_key" />
                    </div>
                  </>
                )}
                {(obKind === 'shadowsocks' || obKind === 'hysteria2' || obKind === 'vless_reality' || obKind === 'tuic' || obKind === 'anytls' || obKind === 'trojan' || obKind === 'naive' || obKind === 'shadowtls' || obKind === 'ssh') && (
                  <>
                    {(obKind === 'tuic' || obKind === 'vless_reality') && (
                      <div>
                        <div className="mb-1 text-[11px] text-muted-foreground">UUID</div>
                        <AntInput size="small" value={obUuid} onChange={e => setObUuid(e.target.value)} placeholder="粘贴或输入 UUID" />
                      </div>
                    )}
                    {(obKind === 'naive' || obKind === 'ssh') && (
                      <div>
                        <div className="mb-1 text-[11px] text-muted-foreground">用户名</div>
                        <AntInput size="small" value={obUser} onChange={e => setObUser(e.target.value)} placeholder={obKind === 'ssh' ? 'root' : '用户名'} />
                      </div>
                    )}
                    {obKind !== 'vless_reality' && (
                      <div>
                        <div className="mb-1 text-[11px] text-muted-foreground">{obKind === 'ssh' ? '密码（可选）' : '密码'}</div>
                        <AntInput size="small" value={obPass} onChange={e => setObPass(e.target.value)} placeholder="输入连接密码" />
                      </div>
                    )}
                    {obKind !== 'ssh' && obKind !== 'shadowsocks' && (
                      <div>
                        <div className="mb-1 text-[11px] text-muted-foreground">TLS SNI（可选）</div>
                        <AntInput size="small" value={obSni} onChange={e => setObSni(e.target.value)} placeholder="www.microsoft.com" />
                      </div>
                    )}
                    {obKind === 'vless_reality' && (
                      <div>
                        <div className="mb-1 text-[11px] text-muted-foreground">Reality 公钥 / ShortID</div>
                        <Space.Compact size="small" className="w-full">
                          <AntInput value={obRealityPub} onChange={e => setObRealityPub(e.target.value)} placeholder="public_key" />
                          <AntInput value={obRealitySid} onChange={e => setObRealitySid(e.target.value)} placeholder="sid" style={{ width: 90 }} />
                        </Space.Compact>
                      </div>
                    )}
                  </>
                )}
              </div>
            )}

            {(builderMode === 'relay' || builderMode === 'external') && <div className="space-y-1.5">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="font-medium text-foreground">生成的 sing-box outbound JSON（可直接下发节点热重载，或复制使用）</span>
                <Space size={6} wrap>
                  <AntInput size="small" style={{ width: 150 }} placeholder="模板名（可选保存）" value={obTplName} onChange={e => setObTplName(e.target.value)} />
                  <AntButton size="small" icon={<BookmarkPlus size={11} />} disabled={!obTplName.trim()} loading={saveObTplMutation.isPending} onClick={() => saveObTplMutation.mutate()}>
                    存模板
                  </AntButton>
                  <AntButton size="small" icon={copied ? <Check size={11} /> : <Copy size={11} />} onClick={() => copy(generatedOutbound.json, '已复制 sing-box 出站 JSON')}>
                    {copied ? '已复制' : '复制 JSON'}
                  </AntButton>
                  {onPushOutbound && (
                    <Popconfirm
                      title={`确认直接下发出站「${String(generatedOutbound.object.tag ?? obTag).trim()}」？`}
                      description="将执行 sing-box 预检并热重载节点配置（预检失败会自动回滚）。"
                      okText="确认下发"
                      cancelText="取消"
                      disabled={busy || stale || !String(generatedOutbound.object.tag ?? '').trim()}
                      onConfirm={() => {
                        if (/<[A-Z0-9_]+>/.test(generatedOutbound.json)) {
                          toast.error('出站配置仍包含未填写的占位符（如 <PASSWORD> / <UUID>），请先补齐凭据再下发。')
                          return
                        }
                        onPushOutbound(String(generatedOutbound.object.tag ?? obTag).trim(), generatedOutbound.object)
                      }}
                    >
                      <AntButton
                        size="small"
                        type="primary"
                        icon={<Send size={11} />}
                        loading={outboundBusy}
                        disabled={busy || stale || !String(generatedOutbound.object.tag ?? '').trim()}
                      >
                        直接下发至节点
                      </AntButton>
                    </Popconfirm>
                  )}
                </Space>
              </div>
              <pre className="max-h-44 overflow-auto rounded-md border bg-muted/30 p-2.5 font-mono text-[11px] leading-relaxed select-all">
                {generatedOutbound.json}
              </pre>
            </div>}
          </div>
        )}
      </div>

      <div className="rounded-lg border p-4 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-sm font-semibold">新增可视化分流规则</h3>
          <Space wrap size={6}>
            <span className="inline-flex items-center gap-1 text-xs text-muted-foreground"><Sparkles size={12} />快捷模板：</span>
            {inboundTags.length > 0 && <AntButton size="small" onClick={() => insertPreset('relay_inbound')}>+ 入口绑定出站</AntButton>}
            <AntButton size="small" onClick={() => insertPreset('ai')}>+ AI 流量分流</AntButton>
            <AntButton size="small" onClick={() => insertPreset('private')}>+ 私有 IP 直连</AntButton>
            <AntButton size="small" onClick={() => insertPreset('reject_ads')}>+ 广告拦截</AntButton>
          </Space>
        </div>

        <div className="grid gap-3 md:grid-cols-[160px_minmax(0,1fr)_130px_170px_auto] items-end">
          <div className="space-y-1">
            <span className="text-xs text-muted-foreground">匹配条件</span>
            <Select
              className="w-full"
              aria-label="分流匹配条件"
              value={matchType}
              onChange={v => setMatchType(v)}
              options={[
                { value: 'inbound', label: '协议入口 (inbound)' },
                { value: 'auth_user', label: '指定用户 (auth_user)' },
                { value: 'domain_suffix', label: '域名后缀' },
                { value: 'domain_keyword', label: '域名关键词' },
                { value: 'ip_cidr', label: 'IP / CIDR 网段' },
                { value: 'ip_is_private', label: '私有局域网 IP' },
              ]}
            />
          </div>

          <div className="space-y-1 min-w-0">
            <span className="text-xs text-muted-foreground">匹配值</span>
            {matchType === 'inbound' ? (
              <Select
                mode="multiple"
                className="w-full"
                aria-label="选择入站标签"
                placeholder="选择一个或多个协议入口"
                value={selectedInbounds}
                onChange={setSelectedInbounds}
                options={inboundTags.map(t => ({ value: t, label: t }))}
              />
            ) : matchType === 'auth_user' ? (
              <Select
                mode="tags"
                className="w-full"
                aria-label="选择用户身份"
                placeholder="选择一个或多个用户（多用户入站生效，对应 users[].name）"
                value={selectedAuthUsers}
                onChange={setSelectedAuthUsers}
                options={userOptions}
              />
            ) : matchType === 'ip_is_private' ? (
              <AntInput disabled value="匹配 RFC1918 / 回环 / 链路本地地址" />
            ) : (
              <AntInput
                aria-label="分流匹配值"
                placeholder={matchType === 'domain_suffix' ? '例如：.openai.com, .netflix.com' : matchType === 'ip_cidr' ? '例如：1.1.1.0/24' : '多个值用逗号分隔'}
                value={matchInput}
                onChange={e => setMatchInput(e.target.value)}
              />
            )}
          </div>

          <div className="space-y-1">
            <span className="text-xs text-muted-foreground">执行方式</span>
            <Select
              className="w-full"
              aria-label="分流执行方式"
              value={actionMode}
              onChange={v => setActionMode(v)}
              options={[
                { value: 'outbound', label: '转发至出站' },
                { value: 'reject', label: '拒绝拦截' },
              ]}
            />
          </div>

          <div className="space-y-1">
            <span className="text-xs text-muted-foreground">目标出站</span>
            <Select
              className="w-full"
              aria-label="目标出站"
              disabled={actionMode === 'reject'}
              value={actionMode === 'reject' ? undefined : targetOutbound}
              placeholder={actionMode === 'reject' ? '直接拦截' : '选择出站'}
              onChange={setTargetOutbound}
              options={outboundTags.map(tag => ({ value: tag, label: tag }))}
            />
          </div>

          <AntButton type="primary" icon={<Plus size={14} />} disabled={!canAdd || busy} onClick={addRule}>
            添加规则
          </AntButton>
        </div>
      </div>

      <div className="space-y-2">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="text-xs font-medium text-muted-foreground">当前分流规则优先级（按顺序自上而下匹配，共 {rules.length} 条）</span>
          <AntButton type="primary" disabled={stale || !dirty || busy} onClick={onSaveRequest}>
            保存分流并预检生效
          </AntButton>
        </div>
        {rules.length === 0 ? (
          <div className="rounded-lg border py-6">
            <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="当前未配置额外分流规则，所有流量将直接走默认出站。" />
          </div>
        ) : (
          <ul className="divide-y rounded-lg border" aria-label="分流规则列表">
            {rules.map((rule, idx) => {
              const info = summarizeRule(rule, userNameMap)
              return (
                <li key={idx} className="flex flex-wrap items-center justify-between gap-3 px-3.5 py-2.5 text-xs">
                  <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
                    <span className="w-6 shrink-0 font-mono text-muted-foreground tabular-nums">#{idx + 1}</span>
                    <Tag color={info.actionColor} className="!m-0 shrink-0">{info.actionText}</Tag>
                    <span className="min-w-0 break-all text-foreground">{info.matchText}</span>
                  </div>
                  <Space size={4} className="shrink-0">
                    <AntButton size="small" type="text" icon={<ArrowUp size={13} />} aria-label={`上移规则 ${idx + 1}`} disabled={idx === 0 || busy} onClick={() => moveRule(idx, -1)} />
                    <AntButton size="small" type="text" icon={<ArrowDown size={13} />} aria-label={`下移规则 ${idx + 1}`} disabled={idx === rules.length - 1 || busy} onClick={() => moveRule(idx, 1)} />
                    <AntButton size="small" type="text" danger icon={<Trash2 size={13} />} aria-label={`删除规则 ${idx + 1}`} disabled={busy} onClick={() => removeRule(idx)} />
                  </Space>
                </li>
              )
            })}
          </ul>
        )}
        <Alert
          type="info"
          showIcon
          title="可视化编辑与 JSON 源码双向同步"
          description="所有增删改都会保留原有高级字段（如 rule_set / auto_detect_interface），保存时通过 sing-box check 预检后生效，校验失败会自动回滚。"
        />
      </div>

      <div className="rounded-lg border bg-muted/15 p-4 space-y-3" aria-label="路由命中模拟器">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-1.5 text-sm font-medium">
            <FlaskConical size={15} className="text-primary" />
            <span>路由规则测试</span>
          </div>
          <span className="text-xs text-muted-foreground">按当前已同步快照顺序演算规则命中、出站去向与审计封禁</span>
        </div>
        <div className="grid gap-2.5 sm:grid-cols-[minmax(0,1fr)_180px_100px_90px_auto] items-center">
          <AntInput
            size="small"
            aria-label="模拟目标域名或 IP"
            placeholder="输入域名或 IP，例如 claude.ai、1.1.1.1"
            value={simTarget}
            onChange={e => setSimTarget(e.target.value)}
            onPressEnter={() => { if (simTarget.trim() || simAuthUser.trim()) simulateMutation.mutate() }}
          />
          <Select
            size="small"
            allowClear
            showSearch
            aria-label="模拟用户身份"
            placeholder="用户 auth_user（可选）"
            value={simAuthUser || undefined}
            onChange={v => setSimAuthUser(v ?? '')}
            options={userOptions}
          />
          <InputNumber size="small" aria-label="模拟目标端口" min={0} max={65535} style={{ width: '100%' }} value={simPort} onChange={v => setSimPort(Number(v) || 0)} />
          <Select
            size="small"
            aria-label="模拟传输协议"
            value={simNetwork}
            onChange={v => setSimNetwork(v as 'tcp' | 'udp')}
            options={[{ value: 'tcp', label: 'TCP' }, { value: 'udp', label: 'UDP' }]}
          />
          <AntButton
            size="small"
            type="primary"
            icon={<FlaskConical size={12} />}
            loading={simulateMutation.isPending}
            disabled={!simTarget.trim() && simPort <= 0 && !simAuthUser.trim()}
            onClick={() => simulateMutation.mutate()}
          >
            模拟命中
          </AntButton>
        </div>
        {simulateMutation.data && (
          <div className="rounded-md border bg-background p-3 space-y-2 text-xs">
            <div className="flex flex-wrap items-center gap-2">
              <Tag color={simulateMutation.data.action === 'reject' ? 'error' : simulateMutation.data.outbound === 'direct' ? 'success' : 'blue'} className="!m-0">
                {simulateMutation.data.action === 'reject'
                  ? (simulateMutation.data.audit_blocked ? '全局审计封禁 (reject)' : '拦截 (reject)')
                  : `出站 → ${simulateMutation.data.outbound || simulateMutation.data.final_outbound}${simulateMutation.data.outbound_type ? ` (${simulateMutation.data.outbound_type})` : ''}`}
              </Tag>
              {simulateMutation.data.matched && simulateMutation.data.rule_index > 0 ? (
                <span className="font-medium">命中规则 #{simulateMutation.data.rule_index}</span>
              ) : (
                <span className="text-muted-foreground">走默认出口 final={simulateMutation.data.final_outbound}</span>
              )}
              <span className="text-muted-foreground">· {simulateMutation.data.reason}</span>
              {simulateMutation.data.ip_geo && <IPGeoBadge ip={simTarget.trim()} geo={simulateMutation.data.ip_geo} />}
            </div>
            {simulateMutation.data.warnings.length > 0 && (
              <p className="text-[11px] text-amber-600 dark:text-amber-400">{simulateMutation.data.warnings.join('；')}</p>
            )}
            {simulateMutation.data.trace.length > 0 && (
              <details className="text-[11px] text-muted-foreground">
                <summary className="cursor-pointer hover:text-foreground">展开逐条演算轨迹（共检查 {simulateMutation.data.trace.length} 条规则）</summary>
                <ul className="mt-1.5 space-y-0.5 pl-2 font-mono">
                  {simulateMutation.data.trace.map(step => (
                    <li key={step.index}>
                      #{step.index} [{step.matched ? 'HIT' : 'skip'}] {step.action}{step.outbound ? `→${step.outbound}` : ''} · {step.reason}
                    </li>
                  ))}
                </ul>
              </details>
            )}
          </div>
        )}
      </div>
    </div>
  )
}
