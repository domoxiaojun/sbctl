import { useEffect, useMemo, useRef, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Button as AntButton, Checkbox as AntCheckbox, Modal, Popconfirm, Progress, Segmented, Select, Space, Tag } from 'antd'
import { CheckCircle2, Download, Layers, LoaderCircle, XCircle } from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Node, Schema } from '@/api/types'
import { Textarea } from '@/shared/ui/textarea'
import { generateIdempotencyKey } from '@/shared/lib/format'
import { fetchAllNodes } from '@/shared/lib/grants'
import { useI18n } from '@/shared/lib/i18n'
import { waitNodeJob } from '@/shared/lib/node-jobs'
import { toast } from '@/shared/lib/toast'

type Section = Schema['ConfigChange']['section']
type View = Schema['NodeConfigView']

type PushRow = {
  nodeId: string
  nodeName: string
  state: 'pending' | 'reading' | 'pushing' | 'done' | 'failed'
  message: string
}

const SECTION_OPTIONS: { value: Section; label: string }[] = [
  { value: 'route', label: '路由 (route)' },
  { value: 'dns', label: 'DNS (dns)' },
  { value: 'endpoints', label: '端点 (endpoints)' },
  { value: 'certificate', label: '证书 (certificate)' },
  { value: 'log', label: '日志 (log)' },
  { value: 'ntp', label: 'NTP (ntp)' },
]

function parseSectionJSON(text: string, section: Section): { value?: Record<string, unknown> | unknown[]; error?: string } {
  try {
    const parsed: unknown = JSON.parse(text)
    if (section === 'endpoints') {
      if (Array.isArray(parsed)) return { value: parsed as unknown[] }
      return { error: 'endpoints 片段请输入合法的 JSON 数组（例如 [] 或 [{"type":"wireguard",...}]）。' }
    }
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return { value: parsed as Record<string, unknown> }
    }
    return { error: '请输入合法的 JSON 对象（例如 {}）。' }
  } catch (err) {
    return { error: `JSON 语法错误：${err instanceof Error ? err.message : '无法解析'}` }
  }
}

export function NodeBatchConfigModal({
  nodes: initialNodes,
  initialSelectedIds,
  open,
  onClose,
}: {
  nodes: Node[]
  initialSelectedIds?: string[]
  open: boolean
  onClose: () => void
}) {
  const client = useQueryClient()
  const { m, t } = useI18n()
  const allNodesQuery = useQuery({
    queryKey: ['nodes', 'batch-config-all'],
    queryFn: ({ signal }) => fetchAllNodes(signal),
    enabled: open,
    staleTime: 15_000,
  })
  const nodes = useMemo(() => (allNodesQuery.data && allNodesQuery.data.length > 0 ? allNodesQuery.data : initialNodes), [allNodesQuery.data, initialNodes])
  const [section, setSection] = useState<Section>('route')
  const [selectedIds, setSelectedIds] = useState<string[]>(() =>
    initialSelectedIds && initialSelectedIds.length > 0 ? initialSelectedIds : initialNodes.map(n => n.id),
  )
  const [templateNodeId, setTemplateNodeId] = useState<string>(() => initialSelectedIds?.[0] ?? initialNodes[0]?.id ?? '')
  const [loadingTemplate, setLoadingTemplate] = useState(false)
  const [jsonText, setJsonText] = useState('{\n  "auto_detect_interface": true\n}')
  const [running, setRunning] = useState(false)
  const [rows, setRows] = useState<PushRow[]>([])
  const templateAbortRef = useRef<AbortController | null>(null)
  const pushAbortRef = useRef<AbortController | null>(null)
  useEffect(() => () => {
    templateAbortRef.current?.abort()
    pushAbortRef.current?.abort()
  }, [])

  const parsed = useMemo(() => parseSectionJSON(jsonText, section), [jsonText, section])
  const targets = useMemo(() => nodes.filter(n => selectedIds.includes(n.id)), [nodes, selectedIds])

  const loadTemplate = async () => {
    if (!templateNodeId || running) return
    templateAbortRef.current?.abort()
    const controller = new AbortController()
    templateAbortRef.current = controller
    setLoadingTemplate(true)
    try {
      const cfg = await api.nodeConfig(templateNodeId, controller.signal)
      const { job_id } = await api.submitNodeJob(
        { kind: 'config', draft: cfg.draft, expected_version: cfg.version, inspection_id: '' },
        generateIdempotencyKey(),
      )
      const job = await waitNodeJob(job_id, { signal: controller.signal })
      if (controller.signal.aborted) return
      const view = job.result as View | null
      if (!view?.sections) throw new Error('未能读取节点配置片段')
      const content = view.sections[section] ?? {}
      setJsonText(JSON.stringify(content, null, 2))
      toast.success(`已从「${cfg.draft.name}」读取 ${section} 模板`)
    } catch (err) {
      if (controller.signal.aborted) return
      toast.error(err instanceof Error ? err.message : '读取模板失败')
    } finally {
      if (!controller.signal.aborted) setLoadingTemplate(false)
    }
  }

  const runPush = async () => {
    if (!parsed.value || targets.length === 0 || running) return
    templateAbortRef.current?.abort()
    pushAbortRef.current?.abort()
    const controller = new AbortController()
    pushAbortRef.current = controller
    const { signal } = controller
    const payload = parsed.value
    setRunning(true)
    setRows(targets.map(n => ({ nodeId: n.id, nodeName: n.name, state: 'pending', message: '排队中…' })))

    const updateRow = (nodeId: string, patch: Partial<PushRow>) => {
      if (signal.aborted) return
      setRows(prev => prev.map(r => r.nodeId === nodeId ? { ...r, ...patch } : r))
    }

    let cursor = 0
    let okCount = 0
    const concurrency = Math.min(3, targets.length)
    const worker = async () => {
      while (cursor < targets.length && !signal.aborted) {
        const node = targets[cursor++]
        try {
          updateRow(node.id, { state: 'reading', message: '读取最新配置基线…' })
          const cfg = await api.nodeConfig(node.id, signal)
          const readAccepted = await api.submitNodeJob(
            { kind: 'config', draft: cfg.draft, expected_version: cfg.version, inspection_id: '' },
            generateIdempotencyKey(),
          )
          const readJob = await waitNodeJob(readAccepted.job_id, { signal })
          const view = readJob.result as View | null
          if (!view?.hash) throw new Error('读取节点配置哈希失败')

          updateRow(node.id, { state: 'pushing', message: `下发 ${section} 并预检重启…` })
          const writeAccepted = await api.submitNodeJob(
            {
              kind: 'config_change',
              draft: cfg.draft,
              expected_version: cfg.version,
              inspection_id: '',
              config_change: { base_hash: view.hash, section, content: payload },
            },
            generateIdempotencyKey(),
          )
          await waitNodeJob(writeAccepted.job_id, { signal })
          updateRow(node.id, { state: 'done', message: '已生效并通过健康检查' })
          okCount++
        } catch (err) {
          if (signal.aborted) return
          updateRow(node.id, {
            state: 'failed',
            message: err instanceof Error ? err.message : '下发失败（原配置已保留）',
          })
        }
      }
    }

    await Promise.all(Array.from({ length: concurrency }, () => worker()))
    if (signal.aborted) return
    await Promise.all([
      client.invalidateQueries({ queryKey: ['nodes'], refetchType: 'active' }),
      ...targets.flatMap(n => [
        client.invalidateQueries({ queryKey: ['node', n.id], refetchType: 'active' }),
        client.invalidateQueries({ queryKey: ['node-config', n.id], refetchType: 'active' }),
        client.invalidateQueries({ queryKey: ['node-config-history', n.id], refetchType: 'active' }),
        client.invalidateQueries({ queryKey: ['node-jobs', n.id], refetchType: 'active' }),
      ]),
    ])
    setRunning(false)
    if (okCount === targets.length) {
      toast.success(`已向全部 ${okCount} 台节点完成 ${section} 配置下发`)
    } else if (okCount > 0) {
      toast.warning(`完成 ${okCount}/${targets.length} 台，失败节点已自动保持原配置`)
    } else {
      toast.error('批量下发全部失败，请查看各节点明细')
    }
  }

  const finished = rows.filter(r => r.state === 'done' || r.state === 'failed').length
  const pct = rows.length > 0 ? Math.round((finished / rows.length) * 100) : 0

  return (
    <Modal
      open={open}
      onCancel={() => { if (!running) onClose() }}
      destroyOnHidden
      width={720}
      title={
        <div className="flex items-center gap-2 pr-6">
          <Layers size={16} className="text-primary" />
          <span>{m.nodes.batchModalTitle}</span>
        </div>
      }
      footer={
        <Space>
          <AntButton disabled={running} onClick={onClose}>
            {rows.length > 0 && !running ? m.common.confirm : m.common.cancel}
          </AntButton>
          <Popconfirm
            title={`确认向 ${targets.length} 台节点批量下发 ${section} 配置？`}
            description="每台节点将通过 sing-box check 预检并重启生效，失败时自动保持原配置。"
            okText="确认下发"
            cancelText="取消"
            disabled={running || !parsed.value || targets.length === 0}
            onConfirm={() => { void runPush() }}
          >
            <AntButton
              type="primary"
              loading={running}
              disabled={running || !parsed.value || targets.length === 0}
            >
              {running ? `${m.nodes.batchSubmitting} (${finished}/${rows.length})` : t(m.nodes.batchSubmit, { count: targets.length })}
            </AntButton>
          </Popconfirm>
        </Space>
      }
    >
      <div className="space-y-4 pt-1">
        <p className="text-xs leading-relaxed text-muted-foreground">
          {m.nodes.batchModalDesc}
        </p>

        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="mobile-scroll-x w-full sm:w-auto">
            <Segmented
              value={section}
              disabled={running}
              onChange={v => {
                const next = v as Section
                setSection(next)
                if (next === 'endpoints' && jsonText.trim().startsWith('{')) setJsonText('[]')
                else if (next !== 'endpoints' && jsonText.trim() === '[]') setJsonText('{}')
              }}
              options={SECTION_OPTIONS}
            />
          </div>
          <Space size={6}>
            <Select
              size="small"
              className="w-44"
              aria-label="选择模板来源节点"
              placeholder="选择模板节点"
              disabled={running || loadingTemplate || nodes.length === 0}
              value={templateNodeId || undefined}
              onChange={setTemplateNodeId}
              options={nodes.map(n => ({ value: n.id, label: `${n.name} (${n.id})` }))}
            />
            <AntButton
              size="small"
              icon={<Download size={12} />}
              loading={loadingTemplate}
              disabled={running || !templateNodeId}
              onClick={() => { void loadTemplate() }}
            >
              {m.nodes.batchImportBtn}
            </AntButton>
          </Space>
        </div>

        <div className="space-y-1.5">
          <div className="flex items-center justify-between">
            <label htmlFor="batch-config-json" className="text-xs font-medium">
              {t(m.nodes.batchTargetJson, { section })}
            </label>
            <AntButton
              size="small"
              type="link"
              disabled={!parsed.value || running}
              onClick={() => { if (parsed.value) setJsonText(JSON.stringify(parsed.value, null, 2)) }}
            >
              {m.common.formatJson}
            </AntButton>
          </div>
          <Textarea
            id="batch-config-json"
            aria-label="批量配置 JSON"
            aria-invalid={!!parsed.error}
            className="min-h-44 font-mono text-xs"
            spellCheck={false}
            disabled={running}
            value={jsonText}
            onChange={e => setJsonText(e.target.value)}
          />
          {parsed.error && <p role="alert" className="field-error">{parsed.error}</p>}
        </div>

        <div className="space-y-2">
          <div className="flex items-center justify-between">
            <span className="text-xs font-medium">{t(m.nodes.batchTargets, { selected: targets.length, total: nodes.length })}</span>
            <Space size={4}>
              <AntButton size="small" type="link" disabled={running} onClick={() => setSelectedIds(nodes.map(n => n.id))}>{m.common.selectAll}</AntButton>
              <AntButton size="small" type="link" disabled={running} onClick={() => setSelectedIds([])}>{m.common.clear}</AntButton>
            </Space>
          </div>
          <div className="grid max-h-36 gap-1.5 overflow-y-auto rounded-lg border p-2.5 sm:grid-cols-2">
            {nodes.map(n => (
              <label key={n.id} className="flex cursor-pointer items-center justify-between gap-2 rounded px-2 py-1 text-xs hover:bg-muted/40">
                <span className="flex min-w-0 items-center gap-2">
                  <AntCheckbox
                    checked={selectedIds.includes(n.id)}
                    disabled={running}
                    onChange={e => setSelectedIds(prev => e.target.checked ? [...new Set([...prev, n.id])] : prev.filter(id => id !== n.id))}
                  />
                  <span className="truncate font-medium">{n.name}</span>
                  <code className="text-xs text-muted-foreground">{n.id}</code>
                </span>
                <Tag color={n.agent_state === 'online' ? 'success' : 'default'} className="m-0 text-xs">
                  {n.agent_state === 'online' ? '在线' : '离线'}
                </Tag>
              </label>
            ))}
          </div>
        </div>

        {rows.length > 0 && (
          <div className="space-y-2 rounded-lg border bg-muted/20 p-3">
            <div className="flex items-center justify-between text-xs">
              <span className="font-medium">下发进度（每节点独立隔离）</span>
              <span className="tabular-nums">{finished}/{rows.length}</span>
            </div>
            <Progress percent={pct} size="small" status={rows.some(r => r.state === 'failed') && !running ? 'exception' : undefined} />
            <ul className="max-h-36 space-y-1.5 overflow-y-auto text-xs">
              {rows.map(r => (
                <li key={r.nodeId} className="flex items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-1.5">
                    {(r.state === 'reading' || r.state === 'pushing') && <LoaderCircle size={13} className="animate-spin text-primary" />}
                    {r.state === 'done' && <CheckCircle2 size={13} className="text-success" />}
                    {r.state === 'failed' && <XCircle size={13} className="text-destructive" />}
                    <span className="font-medium">{r.nodeName}</span>
                    <code className="text-muted-foreground">{r.nodeId}</code>
                  </span>
                  <span className={r.state === 'failed' ? 'text-destructive' : 'text-muted-foreground'}>{r.message}</span>
                </li>
              ))}
            </ul>
          </div>
        )}
      </div>
    </Modal>
  )
}
