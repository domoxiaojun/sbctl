import { useState } from 'react'
import { Button as AntButton, Input, Modal, Select, Switch, Tag } from 'antd'
import { Plus, Trash2 } from '@/shared/ui/icons'
import type { Schema } from '@/api/types'
import { toast } from '@/shared/lib/toast'
import {
  ACTION_OPTIONS,
  emptyRule,
  MATCH_TYPE_OPTIONS,
  type RoutingRuleSet,
  type RoutingTemplate,
  type RoutingTemplateRule,
} from './routing-template-defaults'

export function TemplateEditorModal({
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
