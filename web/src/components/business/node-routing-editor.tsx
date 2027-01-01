import { useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Alert, Button as AntButton, Empty, Input as AntInput, Popconfirm, Select, Space, Tag } from 'antd'
import { ArrowDown, ArrowUp, Network, Plus, Route, Sparkles, Trash2 } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { NodeOutboundBuilder } from './node-outbound-builder'
import { NodeRouteSimulator } from './node-route-simulator'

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
  const [builderOpen, setBuilderOpen] = useState(false)
  const effectiveTargetOutbound = outboundTags.includes(targetOutbound)
    ? targetOutbound
    : (outboundTags.find(t => t !== 'direct' && t !== 'block') ?? outboundTags[0] ?? 'direct')

  const usersQuery = useQuery({
    queryKey: ['users', 'route-auth-user'],
    queryFn: ({ signal }) => api.users({ view: 'summary', page: 1, page_size: 200, archived: 'false' }, signal),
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
      rule.outbound = effectiveTargetOutbound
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
          <NodeOutboundBuilder
            nodeId={view.node_id}
            outboundTags={outboundTags}
            busy={busy}
            stale={stale}
            outboundBusy={outboundBusy}
            onPushOutbound={onPushOutbound}
          />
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

      <NodeRouteSimulator
        nodeId={view.node_id}
        userOptions={userOptions}
        inboundOptions={inboundTags.map(t => ({ value: t, label: t }))}
        dirty={dirty}
      />
    </div>
  )
}
