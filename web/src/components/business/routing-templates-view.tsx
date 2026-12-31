import { useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Button as AntButton, Checkbox, Drawer, Empty, Input, Modal, Popconfirm, Select, Space, Switch, Tag } from 'antd'
import { Copy, Edit3, Eye, History, Plus, RefreshCw, RotateCcw, Route, Send, Sliders, Trash2 } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { DataState } from '@/components/business/common'
import { generateIdempotencyKey } from '@/lib/format'
import { toast } from '@/lib/toast'

type RoutingTemplate = Schema['RoutingTemplate']
type RoutingRuleSet = Schema['RoutingRuleSet']
type RoutingTemplateRule = Schema['RoutingTemplateRule']
type NodeBindingView = Schema['NodeRoutingBindingView']

const MATCH_TYPE_OPTIONS: { value: RoutingTemplateRule['match_type']; label: string; placeholder: string }[] = [
  { value: 'rule_set', label: '规则集 (rule_set)', placeholder: 'geosite-openai, geosite-anthropic' },
  { value: 'domain_suffix', label: '域名后缀 (domain_suffix)', placeholder: 'openai.com, anthropic.com' },
  { value: 'domain', label: '精确域名 (domain)', placeholder: 'api.example.com' },
  { value: 'domain_keyword', label: '域名关键词 (domain_keyword)', placeholder: 'netflix, disney' },
  { value: 'ip_cidr', label: 'IP 网段 (ip_cidr)', placeholder: '1.1.1.0/24, 8.8.8.8/32' },
  { value: 'protocol', label: '协议 (protocol)', placeholder: 'bittorrent, dns, quic' },
  { value: 'port', label: '目标端口 (port)', placeholder: '25, 465, 587' },
  { value: 'inbound', label: '入站标签 (inbound)', placeholder: 'vless-reality-in' },
  { value: 'ip_is_private', label: '私有/局域网 IP', placeholder: '' },
]

const ACTION_OPTIONS: { value: RoutingTemplateRule['action']; label: string }[] = [
  { value: 'route', label: '转发到出站 (route)' },
  { value: 'reject', label: '拦截 (reject)' },
  { value: 'sniff', label: '协议嗅探 (sniff)' },
  { value: 'hijack-dns', label: '劫持 DNS (hijack-dns)' },
  { value: 'resolve', label: '解析域名 (resolve)' },
]

function emptyRule(idx: number): RoutingTemplateRule {
  return {
    id: `rule-${Date.now()}-${idx}`,
    name: '',
    enabled: true,
    match_type: 'domain_suffix',
    values: [],
    action: 'route',
    outbound: 'direct',
  }
}

function emptyTemplate(): RoutingTemplate {
  return {
    id: '',
    name: '',
    description: '',
    rule_sets: [],
    rules: [emptyRule(1)],
    final_outbound: '',
  }
}

function TemplateEditorModal({
  open,
  initial,
  catalog,
  saving,
  onClose,
  onSave,
}: {
  open: boolean
  initial: RoutingTemplate
  catalog: Schema['RoutingRuleSetCatalogItem'][]
  saving: boolean
  onClose: () => void
  onSave: (tpl: RoutingTemplate) => void
}) {
  const [draft, setDraft] = useState<RoutingTemplate>(() => structuredClone(initial))

  const toggleCatalogRuleSet = (item: Schema['RoutingRuleSetCatalogItem']) => {
    setDraft(prev => {
      const exists = prev.rule_sets.some(r => r.tag === item.tag)
      if (exists) {
        return { ...prev, rule_sets: prev.rule_sets.filter(r => r.tag !== item.tag) }
      }
      const added: RoutingRuleSet = {
        tag: item.tag,
        type: 'remote',
        format: item.format === 'source' ? 'source' : 'binary',
        url: item.url,
        download_detour: 'direct',
        update_interval: '1d',
      }
      return { ...prev, rule_sets: [...prev.rule_sets, added] }
    })
  }

  const updateRule = (idx: number, patch: Partial<RoutingTemplateRule>) => {
    setDraft(prev => ({
      ...prev,
      rules: prev.rules.map((r, i) => (i === idx ? { ...r, ...patch } : r)),
    }))
  }

  const removeRule = (idx: number) => {
    setDraft(prev => ({ ...prev, rules: prev.rules.filter((_, i) => i !== idx) }))
  }

  return (
    <Modal
      open={open}
      onCancel={onClose}
      width={860}
      title={initial.id ? `编辑分流模板：${initial.name}` : '新建通用分流模板'}
      okText="保存模板"
      cancelText="取消"
      confirmLoading={saving}
      onOk={() => {
        if (!draft.name.trim()) {
          toast.error('请填写模板名称')
          return
        }
        onSave(draft)
      }}
    >
      <div className="space-y-5 py-2">
        <div className="grid items-start gap-4 sm:grid-cols-2">
          <div className="field">
            <label className="text-xs font-medium text-foreground">模板名称</label>
            <Input
              value={draft.name}
              onChange={e => setDraft(d => ({ ...d, name: e.target.value }))}
              placeholder="例如：AI 与流媒体分流"
            />
          </div>
          <div className="field">
            <label className="text-xs font-medium text-foreground">默认出站（可选）</label>
            <Input
              value={draft.final_outbound ?? ''}
              onChange={e => setDraft(d => ({ ...d, final_outbound: e.target.value }))}
              placeholder="留空不覆盖，例如 direct"
            />
          </div>
          <div className="field sm:col-span-2">
            <label className="text-xs font-medium text-foreground">说明</label>
            <Input
              value={draft.description ?? ''}
              onChange={e => setDraft(d => ({ ...d, description: e.target.value }))}
              placeholder="说明该模板适用场景，出站支持 {{unlock}} 等占位槽位供单节点映射"
            />
          </div>
        </div>

        <div className="space-y-2.5 rounded-xl border border-[var(--soft-border)] p-4">
          <div className="flex items-center justify-between gap-2">
            <div>
              <h4 className="text-xs font-semibold text-foreground">引用的 sing-box 规则集（.srs）</h4>
              <p className="text-[11.5px] text-muted-foreground mt-0.5">点击常用官方规则集一键加入，规则里通过 rule_set 标签直接引用。</p>
            </div>
            <Tag className="!m-0">已选 {draft.rule_sets.length} 个</Tag>
          </div>
          <div className="flex flex-wrap gap-2">
            {catalog.map(item => {
              const active = draft.rule_sets.some(r => r.tag === item.tag)
              return (
                <button
                  key={item.tag}
                  type="button"
                  onClick={() => toggleCatalogRuleSet(item)}
                  className={`inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1.5 text-xs transition-colors ${
                    active
                      ? 'border-primary bg-primary/15 text-primary font-medium'
                      : 'border-[var(--soft-border)] text-muted-foreground hover:text-foreground hover:bg-muted/40'
                  }`}
                >
                  <span>{item.name}</span>
                  <span className="text-[10px] opacity-70">{item.category}</span>
                </button>
              )
            })}
          </div>
        </div>

        <div className="space-y-3">
          <div className="flex items-center justify-between">
            <h4 className="text-xs font-semibold text-foreground">分流规则列表（自上而下匹配，共 {draft.rules.length} 条）</h4>
            <AntButton
              size="small"
              icon={<Plus size={13} />}
              onClick={() => setDraft(d => ({ ...d, rules: [...d.rules, emptyRule(d.rules.length + 1)] }))}
            >
              添加规则
            </AntButton>
          </div>

          <div className="space-y-2.5 max-h-80 overflow-y-auto pr-1">
            {draft.rules.map((rule, idx) => {
              const meta = MATCH_TYPE_OPTIONS.find(o => o.value === rule.match_type)
              return (
                <div key={rule.id} className="rounded-xl border border-[var(--soft-border)] bg-[var(--muted)]/20 p-3 space-y-2.5">
                  <div className="flex flex-wrap items-center gap-2">
                    <Switch
                      size="small"
                      checked={rule.enabled}
                      onChange={enabled => updateRule(idx, { enabled })}
                    />
                    <Input
                      size="small"
                      className="!w-44"
                      value={rule.name ?? ''}
                      onChange={e => updateRule(idx, { name: e.target.value })}
                      placeholder="规则备注"
                    />
                    <Select
                      size="small"
                      className="w-44"
                      value={rule.match_type}
                      onChange={match_type => updateRule(idx, { match_type })}
                      options={MATCH_TYPE_OPTIONS.map(o => ({ value: o.value, label: o.label }))}
                    />
                    <Select
                      size="small"
                      className="w-40"
                      value={rule.action}
                      onChange={action => updateRule(idx, { action })}
                      options={ACTION_OPTIONS}
                    />
                    {rule.action === 'route' && (
                      <Input
                        size="small"
                        className="!w-36"
                        value={rule.outbound ?? ''}
                        onChange={e => updateRule(idx, { outbound: e.target.value })}
                        placeholder="direct 或 {{unlock}}"
                      />
                    )}
                    <AntButton
                      size="small"
                      type="text"
                      danger
                      icon={<Trash2 size={13} />}
                      onClick={() => removeRule(idx)}
                    />
                  </div>
                  {rule.match_type !== 'ip_is_private' && (
                    <Select
                      mode="tags"
                      size="small"
                      className="w-full"
                      tokenSeparators={[',', '，', '\n']}
                      value={rule.values ?? []}
                      onChange={vals =>
                        updateRule(idx, {
                          values: vals.map(s => s.trim()).filter(Boolean),
                        })
                      }
                      placeholder={meta?.placeholder || '输入多个值，按回车或逗号分隔'}
                      notFoundContent={null}
                    />
                  )}
                </div>
              )
            })}
          </div>
        </div>
      </div>
    </Modal>
  )
}

function NodeBindingDrawer({
  nodeView,
  templates,
  saving,
  onClose,
  onSave,
}: {
  nodeView: NodeBindingView | null
  templates: RoutingTemplate[]
  saving: boolean
  onClose: () => void
  onSave: (nodeId: string, input: Schema['NodeRoutingBindingInput']) => void
}) {
  const [templateIds, setTemplateIds] = useState<string[]>(() => nodeView?.binding.template_ids ?? [])
  const [outboundMap, setOutboundMap] = useState<Record<string, string>>(() => ({ ...(nodeView?.binding.outbound_map ?? {}) }))
  const [disabledRuleIds, setDisabledRuleIds] = useState<string[]>(() => [...(nodeView?.binding.disabled_rule_ids ?? [])])
  const [customRules, setCustomRules] = useState<RoutingTemplateRule[]>(() => structuredClone(nodeView?.binding.custom_rules ?? []))
  const [finalOutbound, setFinalOutbound] = useState<string>(() => nodeView?.binding.final_outbound ?? '')

  const selectedTemplates = useMemo(
    () => templateIds.map(id => templates.find(t => t.id === id)).filter((t): t is RoutingTemplate => !!t),
    [templateIds, templates],
  )

  const requiredSlots = useMemo(() => {
    const s = new Set<string>()
    for (const t of selectedTemplates) {
      for (const r of t.rules) {
        if (r.outbound?.startsWith('{{') && r.outbound.endsWith('}}')) {
          s.add(r.outbound.slice(2, -2).trim())
        }
      }
    }
    return [...s]
  }, [selectedTemplates])

  if (!nodeView) return null

  const buildInput = (apply: boolean): Schema['NodeRoutingBindingInput'] => ({
    template_ids: templateIds,
    outbound_map: outboundMap,
    disabled_rule_ids: disabledRuleIds,
    custom_rules: customRules,
    final_outbound: finalOutbound,
    apply,
  })

  return (
    <Drawer
      open={!!nodeView}
      onClose={onClose}
      size="large"
      title={`节点分流配置：${nodeView.node_name} (${nodeView.node_id})`}
      extra={
        <Space>
          <AntButton loading={saving} onClick={() => onSave(nodeView.node_id, buildInput(false))}>
            仅保存
          </AntButton>
          <AntButton
            type="primary"
            icon={<Send size={13} />}
            loading={saving}
            onClick={() => onSave(nodeView.node_id, buildInput(true))}
          >
            保存并下发
          </AntButton>
        </Space>
      }
    >
      <div className="space-y-6">
        <div className="space-y-2">
          <h4 className="text-xs font-semibold text-foreground">1. 绑定通用分流模板（按选择顺序生效）</h4>
          <Select
            mode="multiple"
            className="w-full"
            placeholder="选择要应用到该节点的通用规则模板"
            value={templateIds}
            onChange={setTemplateIds}
            options={templates.map(t => ({ value: t.id, label: `${t.name}（${t.rules.length} 条规则）` }))}
          />
        </div>

        {requiredSlots.length > 0 && (
          <div className="space-y-2.5 rounded-xl border border-[var(--soft-border)] p-4">
            <h4 className="text-xs font-semibold text-foreground">2. 出站槽位映射</h4>
            <p className="text-xs text-muted-foreground">将模板中的占位出站映射到当前节点的真实出站 tag（如 warp-out、jp-socks）。</p>
            <div className="grid gap-3 sm:grid-cols-2">
              {requiredSlots.map(slot => (
                <div key={slot} className="field">
                  <label className="text-xs text-muted-foreground"><code>{`{{${slot}}}`}</code> → 本节点出站</label>
                  <Input
                    value={outboundMap[slot] ?? ''}
                    onChange={e => setOutboundMap(prev => ({ ...prev, [slot]: e.target.value }))}
                    placeholder="例如 warp-out（留空回退 direct）"
                  />
                </div>
              ))}
            </div>
          </div>
        )}

        {selectedTemplates.length > 0 && (
          <div className="space-y-2.5 rounded-xl border border-[var(--soft-border)] p-4">
            <h4 className="text-xs font-semibold text-foreground">3. 单节点针对性开关（禁用某条模板规则）</h4>
            <div className="space-y-2">
              {selectedTemplates.flatMap(t =>
                t.rules.map(r => {
                  const isDisabled = disabledRuleIds.includes(r.id)
                  return (
                    <label key={`${t.id}:${r.id}`} className="flex items-center justify-between gap-3 text-xs cursor-pointer">
                      <span className="flex items-center gap-2 min-w-0">
                        <Checkbox
                          checked={!isDisabled}
                          onChange={e => {
                            setDisabledRuleIds(prev =>
                              e.target.checked ? prev.filter(id => id !== r.id) : [...prev, r.id],
                            )
                          }}
                        />
                        <span className={isDisabled ? 'line-through text-muted-foreground' : 'text-foreground'}>
                          {r.name || r.id}
                        </span>
                        <Tag className="!m-0 !text-[10px]">{t.name}</Tag>
                      </span>
                      <span className="text-muted-foreground shrink-0">
                        {r.action === 'route' ? `→ ${r.outbound}` : r.action}
                      </span>
                    </label>
                  )
                }),
              )}
            </div>
          </div>
        )}

        <div className="space-y-3 rounded-xl border border-[var(--soft-border)] p-4">
          <div className="flex items-center justify-between">
            <div>
              <h4 className="text-xs font-semibold text-foreground">4. 本节点专属自定义规则（优先于模板执行）</h4>
              <p className="text-[11.5px] text-muted-foreground mt-0.5">只对该节点生效，用于单机特殊分流或自定义白名单。</p>
            </div>
            <AntButton
              size="small"
              icon={<Plus size={13} />}
              onClick={() => setCustomRules(prev => [...prev, emptyRule(prev.length + 1)])}
            >
              新增节点规则
            </AntButton>
          </div>
          {customRules.length === 0 ? (
            <p className="text-xs text-muted-foreground">暂无本节点专属规则。</p>
          ) : (
            <div className="space-y-2.5">
              {customRules.map((rule, idx) => (
                <div key={rule.id} className="rounded-lg border border-[var(--soft-border)] p-2.5 space-y-2">
                  <div className="flex flex-wrap items-center gap-2">
                    <Input
                      size="small"
                      className="!w-36"
                      value={rule.name ?? ''}
                      onChange={e => setCustomRules(list => list.map((r, i) => (i === idx ? { ...r, name: e.target.value } : r)))}
                      placeholder="规则名称"
                    />
                    <Select
                      size="small"
                      className="w-40"
                      value={rule.match_type}
                      onChange={match_type => setCustomRules(list => list.map((r, i) => (i === idx ? { ...r, match_type } : r)))}
                      options={MATCH_TYPE_OPTIONS.map(o => ({ value: o.value, label: o.label }))}
                    />
                    <Select
                      size="small"
                      className="w-36"
                      value={rule.action}
                      onChange={action => setCustomRules(list => list.map((r, i) => (i === idx ? { ...r, action } : r)))}
                      options={ACTION_OPTIONS}
                    />
                    {rule.action === 'route' && (
                      <Input
                        size="small"
                        className="!w-32"
                        value={rule.outbound ?? ''}
                        onChange={e => setCustomRules(list => list.map((r, i) => (i === idx ? { ...r, outbound: e.target.value } : r)))}
                        placeholder="出站 tag"
                      />
                    )}
                    <AntButton
                      size="small"
                      type="text"
                      danger
                      icon={<Trash2 size={13} />}
                      onClick={() => setCustomRules(list => list.filter((_, i) => i !== idx))}
                    />
                  </div>
                  {rule.match_type !== 'ip_is_private' && (
                    <Select
                      mode="tags"
                      size="small"
                      className="w-full"
                      tokenSeparators={[',', '，', '\n']}
                      value={rule.values ?? []}
                      onChange={vals =>
                        setCustomRules(list =>
                          list.map((r, i) =>
                            i === idx
                              ? { ...r, values: vals.map(s => s.trim()).filter(Boolean) }
                              : r,
                          ),
                        )
                      }
                      placeholder="匹配值，回车或逗号分隔"
                      notFoundContent={null}
                    />
                  )}
                </div>
              ))}
            </div>
          )}
        </div>

        <div className="field">
          <label className="text-xs font-semibold text-foreground">5. 自定义默认出站（可选）</label>
          <Input
            value={finalOutbound}
            onChange={e => setFinalOutbound(e.target.value)}
            placeholder="留空沿用模板或节点当前 final"
          />
        </div>
      </div>
    </Drawer>
  )
}

export function RoutingTemplatesView() {
  const client = useQueryClient()
  const query = useQuery({
    queryKey: ['routing-templates'],
    queryFn: ({ signal }) => api.routingTemplates(signal),
  })
  const [editingTemplate, setEditingTemplate] = useState<RoutingTemplate | null>(null)
  const [editingNode, setEditingNode] = useState<NodeBindingView | null>(null)
  const [historyTemplate, setHistoryTemplate] = useState<RoutingTemplate | null>(null)
  const [diffPreview, setDiffPreview] = useState<{ nodeIds?: string[]; items: Schema['RoutingSyncPreviewItem'][] } | null>(null)

  const historyQuery = useQuery({
    queryKey: ['routing-template-history', historyTemplate?.id],
    queryFn: ({ signal }) => api.routingTemplateHistory(historyTemplate!.id, signal),
    enabled: !!historyTemplate,
  })

  const rollbackTpl = useMutation({
    mutationFn: ({ id, revisionId }: { id: string; revisionId: string }) =>
      api.rollbackRoutingTemplate(id, revisionId, crypto.randomUUID()),
    onSuccess: async data => {
      client.setQueryData(['routing-templates'], data)
      await client.invalidateQueries({ queryKey: ['routing-template-history', historyTemplate?.id] })
      toast.success('已回滚模板至所选历史版本')
    },
    onError: err => toast.error(err.message),
  })

  const previewSync = useMutation({
    mutationFn: (nodeIds?: string[]) => api.previewRoutingSync(nodeIds ? { node_ids: nodeIds } : {}),
    onSuccess: (res, nodeIds) => {
      setDiffPreview({ nodeIds, items: res.previews })
    },
    onError: err => toast.error(err.message),
  })

  const saveTpl = useMutation({
    mutationFn: (tpl: RoutingTemplate) => api.saveRoutingTemplate(tpl, crypto.randomUUID()),
    onSuccess: data => {
      client.setQueryData(['routing-templates'], data)
      setEditingTemplate(null)
      toast.success('分流模板已保存')
    },
    onError: err => toast.error(err.message),
  })

  const deleteTpl = useMutation({
    mutationFn: (id: string) => api.deleteRoutingTemplate(id, crypto.randomUUID()),
    onSuccess: data => {
      client.setQueryData(['routing-templates'], data)
      toast.success('模板已删除')
    },
    onError: err => toast.error(err.message),
  })

  const saveBinding = useMutation({
    mutationFn: ({ nodeId, input }: { nodeId: string; input: Schema['NodeRoutingBindingInput'] }) =>
      api.updateNodeRoutingBinding(nodeId, input, crypto.randomUUID()),
    onSuccess: data => {
      client.setQueryData(['routing-templates'], data)
      setEditingNode(null)
      if (data.apply_result) {
        if (data.apply_result.status === 'queued') toast.success(data.apply_result.message)
        else toast.warning(data.apply_result.message)
      } else {
        toast.success('节点分流绑定已保存')
      }
    },
    onError: err => toast.error(err.message),
  })

  const syncAll = useMutation({
    mutationFn: (nodeIds?: string[]) => api.syncRoutingTemplates(nodeIds ? { node_ids: nodeIds } : {}, generateIdempotencyKey()),
    onSuccess: data => {
      client.setQueryData(['routing-templates'], data)
      const results = data.sync_results ?? []
      const queued = results.filter(r => r.status === 'queued').length
      const skipped = results.filter(r => r.status === 'skipped').length
      const failed = results.filter(r => r.status === 'failed')
      if (failed.length > 0 && queued === 0) {
        toast.error(`同步失败（${failed.length} 台）：${failed[0]?.message || '请检查节点配置基线与在线状态'}`)
      } else if (failed.length > 0) {
        toast.warning(`部分同步成功：${queued} 台已下发，${failed.length} 台失败${skipped ? `，${skipped} 台跳过` : ''}（${failed[0]?.message || ''}）`)
      } else {
        toast.success(`同步已提交：${queued} 台已下发${skipped ? `，${skipped} 台跳过` : ''}`)
      }
    },
    onError: err => toast.error(err.message),
  })

  const data = query.data
  if (!data) {
    return <DataState loading={query.isPending} error={query.error} retry={() => { void query.refetch() }} />
  }

  const tplNameMap = new Map(data.templates.map(t => [t.id, t.name]))

  return (
    <div className="space-y-6">
      <section className="panel" aria-label="通用分流规则模板">
        <header className="flex flex-wrap items-center justify-between gap-3 border-b border-[var(--soft-border)] px-6 py-4">
          <div>
            <h2 className="flex items-center gap-2 text-base font-semibold">
              <Route size={16} className="text-primary" />
              通用分流规则模板
            </h2>
            <p className="mt-0.5 text-xs text-muted-foreground">
              集中维护可复用的 sing-box 分流规则与 .srs 规则集，修改后可一键同步到所有已绑定节点。
            </p>
          </div>
          <AntButton
            type="primary"
            icon={<Plus size={14} />}
            onClick={() => setEditingTemplate(emptyTemplate())}
          >
            新建模板
          </AntButton>
        </header>

        <div className="grid gap-4 p-6 md:grid-cols-2 xl:grid-cols-3">
          {data.templates.map(tpl => {
            const boundCount = data.node_bindings.filter(n => n.binding.template_ids.includes(tpl.id)).length
            return (
              <article
                key={tpl.id}
                className="flex flex-col justify-between rounded-xl border border-[var(--soft-border)] bg-[var(--muted)]/20 p-4 space-y-3"
              >
                <div className="space-y-2">
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0">
                      <h3 className="text-sm font-semibold text-foreground truncate">{tpl.name}</h3>
                      <p className="mt-1 text-xs leading-5 text-muted-foreground line-clamp-2">
                        {tpl.description || '自定义分流规则模板'}
                      </p>
                    </div>
                    {tpl.builtin && <Tag color="blue" className="!m-0 shrink-0">内置</Tag>}
                  </div>
                  <div className="flex flex-wrap items-center gap-1.5 text-[11.5px] text-muted-foreground">
                    <Tag className="!m-0">{tpl.rules.length} 条规则</Tag>
                    <Tag className="!m-0">{tpl.rule_sets.length} 个 .srs 规则集</Tag>
                    <Tag color={boundCount > 0 ? 'cyan' : 'default'} className="!m-0">
                      已绑定 {boundCount} 台节点
                    </Tag>
                  </div>
                </div>
                <div className="flex items-center justify-end gap-1.5 border-t border-[var(--soft-border)] pt-3">
                  <AntButton
                    size="small"
                    type="text"
                    icon={<History size={13} />}
                    onClick={() => setHistoryTemplate(tpl)}
                  >
                    历史
                  </AntButton>
                  <AntButton
                    size="small"
                    type="text"
                    icon={<Copy size={13} />}
                    onClick={() =>
                      setEditingTemplate({
                        ...structuredClone(tpl),
                        id: '',
                        name: `${tpl.name} (副本)`,
                        builtin: false,
                      })
                    }
                  >
                    复制
                  </AntButton>
                  <AntButton
                    size="small"
                    type="text"
                    icon={<Edit3 size={13} />}
                    onClick={() => setEditingTemplate(structuredClone(tpl))}
                  >
                    编辑
                  </AntButton>
                  <Popconfirm
                    title={`删除模板「${tpl.name}」？`}
                    description="已绑定节点会自动解除对该模板的引用。"
                    okText="删除"
                    cancelText="取消"
                    onConfirm={() => deleteTpl.mutate(tpl.id)}
                  >
                    <AntButton size="small" type="text" danger icon={<Trash2 size={13} />}>
                      删除
                    </AntButton>
                  </Popconfirm>
                </div>
              </article>
            )
          })}
        </div>
      </section>

      <section className="panel" aria-label="节点规则绑定与同步状态">
        <header className="flex flex-wrap items-center justify-between gap-3 border-b border-[var(--soft-border)] px-6 py-4">
          <div>
            <h2 className="text-base font-semibold">节点分流绑定</h2>
            <p className="mt-0.5 text-xs text-muted-foreground">
              查看每台节点应用的分流模板，支持单节点映射出站槽位、关闭单条规则或追加节点专属规则。
            </p>
          </div>
          <Space>
            <AntButton icon={<RefreshCw size={13} />} loading={query.isFetching} onClick={() => { void query.refetch() }}>
              刷新
            </AntButton>
            <AntButton
              icon={<Eye size={13} />}
              loading={previewSync.isPending}
              onClick={() => previewSync.mutate(undefined)}
            >
              同步前 Diff 预览
            </AntButton>
            <Popconfirm
              title={`确认向 ${data.drifted_count} 台待更新节点同步分流规则？`}
              description="同步将触发各节点路由段预检（sing-box check）与热重载，建议先点击 Diff 预览核对差异。"
              okText="确认下发同步"
              cancelText="取消"
              disabled={data.drifted_count === 0}
              onConfirm={() => syncAll.mutate(undefined)}
            >
              <AntButton
                type="primary"
                icon={<Send size={13} />}
                disabled={data.drifted_count === 0}
                loading={syncAll.isPending}
              >
                同步全部待更新 ({data.drifted_count})
              </AntButton>
            </Popconfirm>
          </Space>
        </header>

        {data.node_bindings.length === 0 ? (
          <div className="p-8"><Empty description="暂无节点" /></div>
        ) : (
          <div className="divide-y divide-[var(--soft-border)]">
            {data.node_bindings.map(item => (
              <div
                key={item.node_id}
                className="flex flex-wrap items-center justify-between gap-4 px-6 py-3.5 hover:bg-[var(--muted)]/20 transition-colors"
              >
                <div className="min-w-44">
                  <div className="flex items-center gap-2">
                    <strong className="text-sm font-medium text-foreground">{item.node_name}</strong>
                    <code className="text-xs text-muted-foreground">{item.node_id}</code>
                  </div>
                  <div className="mt-0.5 text-xs text-muted-foreground">
                    {item.location || item.region} · {item.compiled_rule_count} 条生效规则
                    {item.rule_set_count > 0 ? ` · ${item.rule_set_count} 个规则集` : ''}
                  </div>
                </div>

                <div className="flex flex-1 flex-wrap items-center gap-1.5 min-w-48">
                  {item.binding.template_ids.length > 0 ? (
                    item.binding.template_ids.map(tid => (
                      <Tag key={tid} color="blue" className="!m-0">
                        {tplNameMap.get(tid) ?? tid}
                      </Tag>
                    ))
                  ) : (
                    <span className="text-xs text-muted-foreground">未绑定模板</span>
                  )}
                  {item.binding.custom_rules.length > 0 && (
                    <Tag color="purple" className="!m-0">+{item.binding.custom_rules.length} 条定制规则</Tag>
                  )}
                  {item.binding.disabled_rule_ids.length > 0 && (
                    <Tag className="!m-0">已屏蔽 {item.binding.disabled_rule_ids.length} 条</Tag>
                  )}
                </div>

                <div className="flex items-center gap-2.5 shrink-0">
                  {item.sync_state === 'synced' && <Tag color="success" className="!m-0">已同步</Tag>}
                  {item.sync_state === 'drifted' && <Tag color="warning" className="!m-0">待同步</Tag>}
                  {item.sync_state === 'unbound' && <Tag className="!m-0">未绑定</Tag>}
                  {item.sync_state === 'drifted' && (
                    <AntButton
                      size="small"
                      loading={syncAll.isPending}
                      onClick={() => syncAll.mutate([item.node_id])}
                    >
                      下发
                    </AntButton>
                  )}
                  <AntButton
                    size="small"
                    icon={<Sliders size={13} />}
                    onClick={() => setEditingNode(item)}
                  >
                    绑定与定制
                  </AntButton>
                </div>
              </div>
            ))}
          </div>
        )}
      </section>

      {editingTemplate && (
        <TemplateEditorModal
          key={editingTemplate.id || 'new'}
          open
          initial={editingTemplate}
          catalog={data.rule_set_catalog}
          saving={saveTpl.isPending}
          onClose={() => setEditingTemplate(null)}
          onSave={tpl => saveTpl.mutate(tpl)}
        />
      )}

      {editingNode && (
        <NodeBindingDrawer
          key={editingNode.node_id}
          nodeView={editingNode}
          templates={data.templates}
          saving={saveBinding.isPending}
          onClose={() => setEditingNode(null)}
          onSave={(nodeId, input) => saveBinding.mutate({ nodeId, input })}
        />
      )}

      <Drawer
        open={!!historyTemplate}
        size="large"
        title={historyTemplate ? `模板版本历史：${historyTemplate.name}` : ''}
        onClose={() => setHistoryTemplate(null)}
      >
        {historyQuery.isPending || historyQuery.isError ? (
          <DataState loading={historyQuery.isPending} error={historyQuery.error} retry={() => { void historyQuery.refetch() }} />
        ) : !historyQuery.data?.revisions.length ? (
          <Empty description="暂无历史修订记录（编辑保存后将自动留存）" />
        ) : (
          <div className="space-y-3">
            {historyQuery.data.revisions.map((rev, idx) => (
              <div key={rev.revision_id} className="rounded-lg border border-[var(--soft-border)] bg-muted/15 p-3.5 text-xs space-y-2">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <code className="font-mono text-foreground">{rev.revision_id}</code>
                    {idx === 0 && <Tag color="blue" className="!m-0">最新</Tag>}
                  </div>
                  <Popconfirm
                    title="确认回滚到此版本？"
                    description="回滚后将生成新的修订记录，需要点击同步才会下发至节点。"
                    okText="回滚"
                    cancelText="取消"
                    onConfirm={() => rollbackTpl.mutate({ id: historyTemplate!.id, revisionId: rev.revision_id })}
                  >
                    <AntButton size="small" icon={<RotateCcw size={12} />} loading={rollbackTpl.isPending}>
                      回滚到此版
                    </AntButton>
                  </Popconfirm>
                </div>
                <div className="text-muted-foreground">
                  {rev.saved_at} · 操作人 {rev.saved_by} · {rev.rule_count} 条规则 / {rev.set_count} 个规则集
                  {rev.note ? ` · ${rev.note}` : ''}
                </div>
              </div>
            ))}
          </div>
        )}
      </Drawer>

      <Modal
        open={!!diffPreview}
        width={760}
        title="同步前逐节点路由变更预览 (Diff)"
        okText="确认下发同步"
        cancelText="关闭"
        confirmLoading={syncAll.isPending}
        okButtonProps={{ disabled: !diffPreview?.items.some(i => i.changed && i.agent_online) }}
        onOk={() => {
          const targets = diffPreview?.items.filter(i => i.changed).map(i => i.node_id)
          setDiffPreview(null)
          if (targets && targets.length > 0) syncAll.mutate(targets)
        }}
        onCancel={() => setDiffPreview(null)}
      >
        {!diffPreview?.items.length ? (
          <Empty description="当前无已绑定分流规则的节点" />
        ) : (
          <div className="max-h-[60vh] overflow-y-auto space-y-3 pt-2 text-xs">
            {diffPreview.items.map(item => (
              <div key={item.node_id} className="rounded-lg border border-[var(--soft-border)] bg-muted/15 p-3.5 space-y-2">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <strong className="text-sm text-foreground">{item.node_name}</strong>
                    <code className="text-muted-foreground">{item.node_id}</code>
                    <Tag color={item.agent_online ? 'success' : 'default'} className="!m-0">
                      {item.agent_online ? 'Agent 在线' : 'Agent 离线'}
                    </Tag>
                  </div>
                  <Space size={6}>
                    <Tag color={item.changed ? 'warning' : 'success'} className="!m-0">
                      {item.changed ? '有变更' : '无差异'}
                    </Tag>
                    <span className="text-muted-foreground tabular-nums">
                      规则 {item.rule_count_before} → {item.rule_count_after} · 规则集 {item.rule_set_count}
                    </span>
                  </Space>
                </div>
                {item.added_rules.length > 0 && (
                  <div className="space-y-1">
                    {item.added_rules.map((r, i) => (
                      <div key={i} className="rounded bg-emerald-500/10 px-2 py-1 font-mono text-[11px] text-emerald-400">
                        + {r}
                      </div>
                    ))}
                  </div>
                )}
                {item.removed_rules.length > 0 && (
                  <div className="space-y-1">
                    {item.removed_rules.map((r, i) => (
                      <div key={i} className="rounded bg-rose-500/10 px-2 py-1 font-mono text-[11px] text-rose-400">
                        - {r}
                      </div>
                    ))}
                  </div>
                )}
              </div>
            ))}
          </div>
        )}
      </Modal>
    </div>
  )
}
