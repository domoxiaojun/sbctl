import { useMemo, useState } from 'react'
import { Button as AntButton, Checkbox, Drawer, Input, Select, Space, Tag } from 'antd'
import { Plus, Send, Trash2 } from '@/shared/ui/icons'
import type { Schema } from '@/api/types'
import { ACTION_OPTIONS, emptyRule, MATCH_TYPE_OPTIONS, type NodeBindingView, type RoutingTemplate, type RoutingTemplateRule } from './routing-template-defaults'
import { useIsMobile } from '@/shared/hooks/use-mobile'

export function NodeBindingDrawer({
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
  const isMobile = useIsMobile()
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
      size={isMobile ? '100%' : 'large'}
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
            <h4 className="text-xs font-semibold text-foreground">2. 出站变量映射</h4>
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
            <h4 className="text-xs font-semibold text-foreground">3. 启用 / 停用模板规则（取消勾选即在本节点跳过）</h4>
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
