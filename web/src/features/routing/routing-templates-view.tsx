import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Button as AntButton, Drawer, Empty, Modal, Popconfirm, Space, Tag } from 'antd'
import { Copy, Edit3, Eye, History, Plus, RefreshCw, RotateCcw, Route, Send, Sliders, Trash2 } from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { DataState } from '@/shared/ui/common'
import { formatTime, generateIdempotencyKey } from '@/shared/lib/format'
import { toast } from '@/shared/lib/toast'
import { emptyTemplate, type NodeBindingView, type RoutingTemplate } from './routing-template-defaults'
import { TemplateEditorModal } from './routing-template-editor-modal'
import { NodeBindingDrawer } from './routing-node-binding-drawer'
import { useIsMobile } from '@/shared/hooks/use-mobile'

export function RoutingTemplatesView() {
  const isMobile = useIsMobile()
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
      api.rollbackRoutingTemplate(id, revisionId, generateIdempotencyKey()),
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
    mutationFn: (tpl: RoutingTemplate) => api.saveRoutingTemplate(tpl, generateIdempotencyKey()),
    onSuccess: data => {
      client.setQueryData(['routing-templates'], data)
      setEditingTemplate(null)
      toast.success('分流模板已保存')
    },
    onError: err => toast.error(err.message),
  })

  const deleteTpl = useMutation({
    mutationFn: (id: string) => api.deleteRoutingTemplate(id, generateIdempotencyKey()),
    onSuccess: data => {
      client.setQueryData(['routing-templates'], data)
      toast.success('模板已删除')
    },
    onError: err => toast.error(err.message),
  })

  const saveBinding = useMutation({
    mutationFn: ({ nodeId, input }: { nodeId: string; input: Schema['NodeRoutingBindingInput'] }) =>
      api.updateNodeRoutingBinding(nodeId, input, generateIdempotencyKey()),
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
        <header className="panel-header-band flex flex-wrap items-center justify-between gap-3 px-4 py-3.5 sm:px-6 sm:py-4">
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

        <div className="surface-well grid grid-cols-1 gap-3.5 p-4 sm:gap-4 sm:p-6 md:grid-cols-2 xl:grid-cols-3">
          {data.templates.map(tpl => {
            const boundCount = data.node_bindings.filter(n => n.binding.template_ids.includes(tpl.id)).length
            return (
              <article
                key={tpl.id}
                className="flex min-w-0 flex-col justify-between rounded-xl border border-[var(--tile-border)] bg-[var(--tile-bg)] p-4 shadow-[var(--tile-shadow)] transition-colors hover:border-primary/40 space-y-3"
              >
                <div className="min-w-0 space-y-2">
                  <div className="flex min-w-0 items-start justify-between gap-2">
                    <div className="min-w-0 flex-1">
                      <h3 className="text-sm font-semibold text-foreground truncate" title={tpl.name}>{tpl.name}</h3>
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
                <div className="flex flex-wrap items-center justify-end gap-1.5 border-t border-[var(--soft-border)] pt-3">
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
                    onClick={() => {
                      const cloned = structuredClone(tpl)
                      setEditingTemplate({
                        ...cloned,
                        id: '',
                        name: `${tpl.name} (副本)`,
                        builtin: false,
                        rules: cloned.rules.map(r => ({ ...r, id: generateIdempotencyKey().slice(0, 12) })),
                      })
                    }}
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
        <header className="panel-header-band flex flex-wrap items-center justify-between gap-3 px-4 py-3.5 sm:px-6 sm:py-4">
          <div>
            <h2 className="text-base font-semibold">节点分流绑定</h2>
            <p className="mt-0.5 text-xs text-muted-foreground">
              查看每台节点应用的分流模板，支持单节点映射出站变量、跳过单条规则或追加节点专属规则。
            </p>
          </div>
          <Space wrap>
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
              description="同步将执行节点配置预检（sing-box check）并重启服务生效（连接会短暂中断），建议先点击 Diff 预览核对差异。"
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
                className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2.5 px-4 py-3.5 sm:px-6 hover:bg-[var(--muted)]/20 transition-colors"
              >
                <div className="min-w-0 max-w-full sm:min-w-44">
                  <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5 min-w-0">
                    <strong className="min-w-0 max-w-full truncate text-sm font-medium text-foreground" title={item.node_name}>{item.node_name}</strong>
                    <code className="shrink-0 text-xs text-muted-foreground">{item.node_id}</code>
                  </div>
                  <div className="mt-0.5 text-xs text-muted-foreground">
                    {item.location || item.region} · {item.compiled_rule_count} 条生效规则
                    {item.rule_set_count > 0 ? ` · ${item.rule_set_count} 个规则集` : ''}
                  </div>
                </div>

                <div className="flex min-w-0 max-w-full basis-full flex-wrap items-center gap-1.5 sm:basis-auto sm:flex-1">
                  {item.binding.template_ids.length > 0 ? (
                    item.binding.template_ids.map(tid => {
                      const label = tplNameMap.get(tid) ?? tid
                      return (
                        <Tag key={tid} color="blue" className="!m-0 max-w-full truncate" title={label}>
                          {label}
                        </Tag>
                      )
                    })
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
        size={isMobile ? '100%' : 'large'}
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
                    disabled={idx === 0}
                    onConfirm={() => rollbackTpl.mutate({ id: historyTemplate!.id, revisionId: rev.revision_id })}
                  >
                    <AntButton
                      size="small"
                      icon={<RotateCcw size={12} />}
                      disabled={idx === 0}
                      loading={rollbackTpl.isPending && rollbackTpl.variables?.revisionId === rev.revision_id}
                    >
                      {idx === 0 ? '当前版本' : '回滚到此版'}
                    </AntButton>
                  </Popconfirm>
                </div>
                <div className="text-muted-foreground tabular-nums">
                  {formatTime(rev.saved_at, true)} · 操作人 {rev.saved_by} · {rev.rule_count} 条规则 / {rev.set_count} 个规则集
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
                      <div key={i} className="rounded bg-emerald-500/12 px-2 py-1 font-mono text-[11px] text-emerald-700 dark:text-emerald-300">
                        + {r}
                      </div>
                    ))}
                  </div>
                )}
                {item.removed_rules.length > 0 && (
                  <div className="space-y-1">
                    {item.removed_rules.map((r, i) => (
                      <div key={i} className="rounded bg-rose-500/12 px-2 py-1 font-mono text-[11px] text-rose-700 dark:text-rose-300">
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
