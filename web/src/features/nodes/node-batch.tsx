import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Button, Modal } from 'antd'
import { queryOptions, skipToken, useQueries, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Activity, Layers, ListChecks, RefreshCw } from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Filters, Node, Schema } from '@/api/types'
import { nodeCheck } from '@/shared/lib/node-check'
import { acceptedNodeJob, uncertainNodeWrite } from '@/shared/lib/node-job-receipts'
import { useI18n } from '@/shared/lib/i18n'
import { toast } from '@/shared/lib/toast'
import { Checkbox } from '@/shared/ui/checkbox'
import { NodeBatchConfigModal } from './node-batch-config-modal'
import { StatusBadge } from '@/shared/ui/status'
import { generateIdempotencyKey } from '@/shared/lib/format'

type Kind = 'check' | 'restart'
type Job = Schema['NodeJob']
type Row = { id: string; name: string; jobId?: string; error?: string; uncertain?: boolean }
type Run = { id: string; kind: Kind; rows: Row[] }
type Outcome = { mark: keyof typeof marks; note: string; tone?: 'bad' | 'warn' }
// The controller keeps at most 20 node jobs queued or running, so a larger batch could never be accepted whole.
const limit = 20
// The run is kept in the query cache: it survives a visit to a node's detail page and is dropped on logout with every other query.
const runKey = ['node-batch']
const titles = { check: '批量检查', restart: '批量重启' }
// StatusBadge prints a status it does not know as is, in its in-progress style; its own label for queued is “已接收”.
const marks = { submitting: '提交中', queued: '排队', running: 'running', completed: 'completed', failed: 'failed', attention: '需处理', unknown: '待核对' }
// The submit buttons stay focusable while they are unavailable, so :disabled styles do not reach them.
function matchesReceipt(job: Job, row: Row, kind: Kind) {
  return job.id === row.jobId && job.node_id === row.id && job.kind === kind
    && ['queued', 'running', 'completed', 'failed'].includes(job.state)
}
const jobQuery = (row: Row, kind: Kind) => queryOptions({
  queryKey: ['node-job', row.jobId],
  queryFn: ({ signal }) => api.nodeJob(row.jobId!, signal),
  // Validate in select, even for a cached response from another observer.
  select: (job: Job) => matchesReceipt(job, row, kind) ? job : null,
  refetchInterval: q => {
    const job = q.state.data
    return !q.state.error && job && matchesReceipt(job, row, kind)
      && ['queued', 'running'].includes(job.state) ? 1000 : false
  },
})
function outcome(kind: Kind, row: Row, job?: Job, unread = false): Outcome {
  if (row.uncertain) return { mark: 'unknown', note: '提交结果未确认，任务可能已经保存。请到该节点的管理任务核对，勿重复提交。', tone: 'warn' }
  if (row.error) return { mark: 'failed', note: row.error, tone: 'bad' }
  if (!row.jobId) return { mark: 'submitting', note: '正在读取节点配置并提交任务…' }
  if (unread) return { mark: 'unknown', note: '暂时无法确认任务状态。可重新读取回执，不会重复提交。', tone: 'warn' }
  const state = job?.state ?? 'queued'
  if (state === 'failed') return { mark: state, note: job?.message || '任务失败，请进入节点详情查看。', tone: 'bad' }
  if (state !== 'completed') return { mark: state, note: state === 'running' ? '正在与节点通信，请稍候…' : job?.message || '任务已保存，等待执行' }
  if (kind === 'check') {
    const { attention, note } = nodeCheck(job?.result ?? null)
    return attention ? { mark: 'attention', note, tone: 'warn' } : { mark: state, note }
  }
  return { mark: state, note: job?.message || '任务已完成' }
}
const Selection = createContext<{
  ids: string[]
  toggle: (id: string, checked: boolean) => void
  allChecked: boolean
  indeterminate: boolean
  disabled: boolean
  toggleAll: (checked: boolean) => void
}>({ ids: [], toggle: () => {}, allChecked: false, indeterminate: false, disabled: true, toggleAll: () => {} })

export function NodeSelectBox({ node }: { node: Node }) {
  const { ids, toggle } = useContext(Selection)
  return <Checkbox aria-label={`选择 ${node.name} ${node.id}`} checked={ids.includes(node.id)} onCheckedChange={v => toggle(node.id, v === true)} />
}

export function NodeSelectAllBox() {
  const { allChecked, indeterminate, disabled, toggleAll } = useContext(Selection)
  const { m } = useI18n()
  return (
    <Checkbox
      aria-label={m.nodes.selectAllPage}
      checked={allChecked}
      indeterminate={indeterminate}
      disabled={disabled}
      onCheckedChange={v => toggleAll(v === true)}
    />
  )
}

export function NodeBatch({ nodes, scope, children, returnSearch }: { nodes: Node[]; scope: string; children: ReactNode; returnSearch: Filters }) {
  const { m } = useI18n()
  const client = useQueryClient()
  const [selectionState, setSelectionState] = useState<{ scope: string; ids: string[] }>({ scope, ids: [] })
  const [confirmingScope, setConfirmingScope] = useState<string | null>(null)
  const [batchConfigOpen, setBatchConfigOpen] = useState(false)
  const [probingBatch, setProbingBatch] = useState(false)
  // Paging or filtering shows another list; a selection made on the previous one must neither follow nor come back.
  const selected = useMemo(() => (selectionState.scope === scope ? selectionState.ids : []), [selectionState, scope])
  const toggle = useCallback((id: string, checked: boolean) => {
    setSelectionState(prev => {
      const base = prev.scope === scope ? prev.ids : []
      const next = checked ? (base.includes(id) ? base : [...base, id]) : base.filter(v => v !== id)
      if (!next.length) setConfirmingScope(null)
      return { scope, ids: next }
    })
  }, [scope])
  const toggleAll = useCallback((checked: boolean) => {
    if (!checked) setConfirmingScope(null)
    setSelectionState({ scope, ids: checked ? nodes.map(n => n.id) : [] })
  }, [nodes, scope])
  const chosen = nodes.filter(n => selected.includes(n.id)), over = chosen.length > limit
  const allChecked = nodes.length > 0 && chosen.length === nodes.length
  const indeterminate = chosen.length > 0 && !allChecked
  const selection = useMemo(
    () => ({ ids: selected, toggle, allChecked, indeterminate, disabled: !nodes.length, toggleAll }),
    [selected, toggle, allChecked, indeterminate, nodes.length, toggleAll],
  )
  const confirming = confirmingScope === scope && chosen.length > 0
  const run = useQuery<Run | null>({ queryKey: runKey, queryFn: skipToken }).data ?? null
  const submitted = run?.rows.filter(r => r.jobId) ?? []
  const jobs = useQueries({ queries: run ? submitted.map(r => jobQuery(r, run.kind)) : [] })
  const unread = jobs.filter(j => j.error || j.data === null)
  const rows = run ? run.rows.map(row => {
    const job = jobs[submitted.indexOf(row)]
    return { ...row, ...outcome(run.kind, row, job?.data ?? undefined, unread.includes(job)) }
  }) : []
  const completed = rows.filter(r => r.mark === 'completed').length
  const failed = rows.filter(r => r.mark === 'failed').length
  const attention = rows.filter(r => r.mark === 'attention').length
  const unknown = rows.filter(r => r.mark === 'unknown').length
  const ended = completed + failed + attention
  const busy = ended + unknown < rows.length || unread.some(j => j.isFetching)
  const blocked = busy || unknown > 0 || over || !chosen.length
  const counts = `${completed} 台完成${attention ? `，${attention} 台需处理` : ''}${failed ? `，${failed} 台失败` : ''}`
  const summary = busy ? `正在执行，${ended}/${rows.length} 台已结束。${unknown ? `另有 ${unknown} 台待核对。` : ''}`
    : unknown ? `${counts}，${unknown} 台待核对。` : `已全部结束：${counts}。`
  const wasBusy = useRef(false)
  useEffect(() => {
    if (busy) { wasBusy.current = true; return }
    if (!wasBusy.current) return
    wasBusy.current = false
    // Besides the list, each node that got a job has a changed check result, version or task history.
    for (const key of [['nodes'], ...(run?.rows ?? []).filter(r => r.jobId || r.uncertain).flatMap(r => [['node', r.id], ['node-config', r.id], ['node-jobs', r.id]])]) void client.invalidateQueries({ queryKey: key })
  }, [busy, run, client])
  const start = (kind: Kind) => {
    if (blocked) return
    const id = generateIdempotencyKey()
    const record = (nodeId: string, result: Partial<Row>) => client.setQueryData<Run | null>(runKey, old => old?.id === id ? { ...old, rows: old.rows.map(r => r.id === nodeId ? { ...r, ...result } : r) } : old)
    client.setQueryData<Run>(runKey, { id, kind, rows: chosen.map(n => ({ id: n.id, name: n.name })) })
    // Queue with bounded concurrency (max 4 in-flight) to avoid saturating the controller or browser connections.
    const concurrency = 4
    let cursor = 0
    const runWorker = async () => {
      while (cursor < chosen.length) {
        const n = chosen[cursor++]
        let sent = false
        try {
          const config = await api.nodeConfig(n.id)
          if (config.draft?.id !== n.id || !Number.isSafeInteger(config.version) || config.version < 0) {
            throw new Error('读取的配置与所选节点不符或版本无效，未提交任务。')
          }
          sent = true
          record(n.id, { jobId: acceptedNodeJob(await api.submitNodeJob({ kind, draft: config.draft, inspection_id: '', expected_version: config.version }, generateIdempotencyKey())) })
        } catch (error) {
          // A write that never answered may still have been saved; say so rather than invite a second restart.
          record(n.id, sent && uncertainNodeWrite(error) ? { uncertain: true }
            : { error: error instanceof Error && error.message ? error.message : '提交失败，请稍后重试。' })
        }
      }
    }
    for (let i = 0; i < Math.min(concurrency, chosen.length); i++) void runWorker()
  }
  const runBatchProbe = async () => {
    if (!chosen.length || probingBatch) return
    setProbingBatch(true)
    let ok = 0
    let cursor = 0
    const worker = async () => {
      while (cursor < chosen.length) {
        const target = chosen[cursor++]
        try {
          await api.probeNodeEndpoints(target.id, generateIdempotencyKey())
          ok++
        } catch {
          // Non-fatal; continue probing remaining nodes.
        }
      }
    }
    await Promise.all(Array.from({ length: Math.min(4, chosen.length) }, () => worker()))
    await Promise.all([
      client.invalidateQueries({ queryKey: ['nodes'] }),
      ...chosen.map(n => client.invalidateQueries({ queryKey: ['node', n.id] })),
    ])
    setProbingBatch(false)
    if (ok === chosen.length) {
      toast.success(`已完成 ${ok} 台节点的入口延迟巡检`)
    } else if (ok > 0) {
      toast.warning(`完成 ${ok}/${chosen.length} 台节点延迟巡检`)
    } else {
      toast.error('批量延迟巡检失败，请稍后重试')
    }
  }
  return <Selection value={selection}>
    {chosen.length > 0 && (
      <div className="border-b border-[var(--soft-border)] bg-[var(--muted)]/25 px-6 py-2.5 flex flex-wrap items-center gap-x-4 gap-y-2">
        <div role="group" aria-label="批量节点操作" className="flex flex-wrap items-center gap-2"><span role="status" className="mr-1 text-xs font-medium text-foreground">已选 <strong className="tabular-nums">{chosen.length}</strong> 台</span><Button size="small" aria-label="批量检查所选节点" disabled={blocked} onClick={() => start('check')}><ListChecks />批量检查</Button><Button size="small" aria-label="批量重启所选节点" disabled={blocked} onClick={() => setConfirmingScope(scope)}><RefreshCw />批量重启</Button><Button size="small" aria-label="批量下发配置到所选节点" disabled={over || !chosen.length} onClick={() => setBatchConfigOpen(true)}><Layers />{m.nodes.batchConfig}</Button><Button size="small" aria-label="批量延迟巡检所选节点" disabled={probingBatch || !chosen.length} onClick={() => { void runBatchProbe() }}><Activity className={probingBatch ? 'animate-pulse' : ''} />{probingBatch ? '巡检中…' : '批量测延迟'}</Button><Button size="small" type="text" aria-label="取消选择节点" onClick={() => { setConfirmingScope(null); setSelectionState({ scope, ids: [] }) }}>{m.common.cancel}</Button></div>
        {over ? <p role="alert" className="field-error basis-full">最多同时选择 {limit} 台节点，请减少选择后再操作。</p> : busy && <p className="basis-full text-xs text-muted-foreground">批量任务进行中，全部结束后可再次提交。</p>}
      </div>
    )}
    {run && <section aria-label="批量任务进度" className="border-b p-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0 flex-1">
          <h2>{titles[run.kind]}进度</h2>
          <p className="text-xs text-muted-foreground mt-1"><span role="status">{summary}</span>{busy && '已保存的任务不会因离开页面而取消，可在节点详情继续查看。'}</p>
        </div>
        <Button type="text" aria-label="清除批量任务结果" disabled={busy} onClick={() => client.setQueryData(runKey, null)}>清除结果</Button>
      </div>
      {unknown > 0 && <div role="alert" className="notice notice-warning mt-3 flex flex-wrap items-center justify-between gap-2">
        <p>点击节点名称核对管理任务。核对后可清除结果，再开始下一批。清除不会取消已提交的任务。</p>
        {unread.length > 0 && <Button disabled={unread.some(j => j.isFetching)} onClick={() => {
          for (const job of unread) void job.refetch()
        }}><RefreshCw />重新读取回执</Button>}
      </div>}
      <ul className="mt-3 divide-y">{rows.map(r => <li key={r.id} className="py-3 flex flex-wrap items-center gap-x-3 gap-y-2 text-sm"><Link to="/nodes/$nodeId" params={{ nodeId: r.id }} search={{ ...returnSearch, node_view: 'tasks' }} className="min-w-0 break-all font-medium hover:text-primary sm:w-44">{r.name}</Link><span className="flex sm:w-20"><StatusBadge status={marks[r.mark]} /></span><span className={`basis-full min-w-0 break-words sm:basis-0 sm:grow ${r.tone === 'bad' ? 'text-destructive' : r.tone === 'warn' ? 'text-warning' : 'text-muted-foreground'}`}>{r.note}</span></li>)}</ul>
    </section>}
    <Modal open={confirming} onCancel={() => setConfirmingScope(null)} footer={null} centered destroyOnHidden width={440} closable={{ 'aria-label': '关闭' }}><div className="console-modal-body"><div className="console-modal-header"><h2 className="console-modal-title">批量重启 {chosen.length} 台节点？</h2><p className="console-modal-desc">将重启以下节点的 sing-box 服务并检查运行状态，现有连接会短暂中断。主控分批并行执行（默认最多 3 台同时进行），配置、凭据和统计数据均保留。</p></div><ul className="max-h-60 overflow-auto text-sm space-y-2">{chosen.map(n => <li key={n.id}>{n.name}<code className="block text-xs text-muted-foreground break-all">{n.id}</code></li>)}</ul><div className="console-modal-footer"><Button onClick={() => setConfirmingScope(null)}>取消</Button><Button type="primary" disabled={blocked} onClick={() => { setConfirmingScope(null); start('restart') }}>确认重启</Button></div></div></Modal>
    {batchConfigOpen && (
      <NodeBatchConfigModal
        nodes={nodes}
        initialSelectedIds={chosen.map(n => n.id)}
        open={batchConfigOpen}
        onClose={() => setBatchConfigOpen(false)}
      />
    )}
    {children}
  </Selection>
}
