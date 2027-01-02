import { useEffect, useRef, useState } from 'react'
import { Button, Button as AntButton, Modal } from 'antd'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { RefreshCw } from '@/shared/ui/icons'
import { useNodeCommand } from '@/shared/lib/node-jobs'
import { nodeCheck } from '@/shared/lib/node-check'
import { acceptedNodeJob, matchesFailedJob, nodeRetryKey, uncertainNodeWrite } from '@/shared/lib/node-job-receipts'
import { DataState, StaleErrorBanner } from '@/shared/ui/common'
import { DataTable, type DisplayColumn } from '@/shared/ui/data-table'
import { StatusBadge } from '@/shared/ui/status'
import { formatTime, generateIdempotencyKey } from '@/shared/lib/format'

export function RestartNodeButton({ config }: { config: Schema['NodeConfiguration'] }) {
  const [intent, setIntent] = useState<{ config: Schema['NodeConfiguration']; key: string } | null>(null)
  const { submit, job, busy, unreadId, stopTracking } = useNodeCommand(config.draft.id)
  const stale = !!intent && intent.config.draft.id !== config.draft.id
  const confirm = () => {
    if (!intent || stale || busy) return
    submit.mutate({ key: intent.key, input: { kind: 'restart', draft: config.draft, expected_version: config.version, inspection_id: '' } }, { onSuccess: () => setIntent(null) })
  }
  return <>
    <Button disabled={busy} onClick={() => { submit.reset(); setIntent({ config, key: generateIdempotencyKey() }) }}><RefreshCw size={14} />重启 sing-box</Button>
    <Modal open={!!intent} onCancel={() => (open => { if (!open && !submit.isPending) setIntent(null) })(false)} footer={null} centered destroyOnHidden width={440} closable={{ 'aria-label': '关闭' }}><div className="console-modal-body">
        <div className="console-modal-header">
          <h2 className="console-modal-title">重启 sing-box？</h2>
          <p className="console-modal-desc">将重启「{intent?.config.draft.name}」的 sing-box 服务并检查运行状态，连接会短暂中断。现有配置、凭据和统计数据均保留。</p>
        </div>
        {stale ? <p role="alert" className="field-error">节点配置已变化，请取消后重新核对。</p>
          : submit.error && <p role="alert" className="field-error">{uncertainNodeWrite(submit.error)
            ? '提交结果未确认，可能已保存。请核对管理任务；在此窗口再次确认将沿用原请求标识。'
            : submit.error.message}</p>}
        <div className="console-modal-footer">
          <Button disabled={submit.isPending} onClick={() => setIntent(null)}>取消</Button>
          <Button type="primary" disabled={stale || busy} onClick={confirm}>确认重启</Button>
        </div>
      </div></Modal>
    {unreadId && <div role="alert" className="notice notice-warning flex basis-full flex-wrap items-center gap-2">
      <p className="min-w-0 flex-1 basis-64 wrap-anywhere">任务 {unreadId} 已接收，但暂时读不到回执。请先核对「管理任务」，停止跟踪不会取消任务。</p>
      <Button disabled={job.isFetching} onClick={() => { void job.refetch() }}>重新读取回执</Button>
      <Button type="text" disabled={job.isFetching} onClick={stopTracking}>已核对，停止跟踪</Button>
    </div>}
    {!unreadId && job.data && job.data.kind === 'restart' && <span role="status" className="text-xs text-muted-foreground">重启任务：{job.data.state === 'completed' ? '已完成' : job.data.state === 'failed' ? '失败，见「管理任务」' : '正在执行'}</span>}
  </>
}
type Job = Schema['NodeJob']
const jobNames: Record<string, string> = {
  inspect: '检查连接与容器', configure: '更新节点绑定', check: '检查节点',
  verify_inbounds: '连通性检测', protocols: '读取协议配置', protocol_change: '变更协议配置',
  config: '读取配置片段', config_change: '变更配置片段', restart: '重启 sing-box',
}
// The list omits result_json. A diagnostic finishing does not mean it passed.
const checkEnded = (j: Job) => j.kind === 'check' && j.state === 'completed'
const jobMessage = (j: Job) => checkEnded(j) && (!j.message || j.message === '操作已完成')
  ? '检查结束不代表就绪，请查看本次回执。'
  : j.message || (j.state === 'queued' ? '任务已保存，等待执行' : j.state === 'running' ? '任务执行中，等待回执' : '暂无详细回执')
const jobState = (j: Job) => <StatusBadge status={checkEnded(j) ? '检查结束' : j.state} />

function CheckReceipt({ job, onClose }: { job: Job; onClose: () => void }) {
  // The latest node check can refer to another job entirely. Read only the
  // selected receipt, and never display an unrelated or superseded result.
  const receipt = useQuery({
    queryKey: ['node-check-receipt', job.id, job.updated_at],
    gcTime: 0,
    queryFn: async ({ signal }) => {
      const detail = await api.nodeJob(job.id, signal)
      if (detail.id !== job.id || detail.node_id !== job.node_id || !checkEnded(detail) || detail.updated_at !== job.updated_at) {
        throw new Error('回执与所选检查不符，请刷新管理任务后重新核对。')
      }
      return nodeCheck(detail.result)
    },
  })
  return <Modal open={true} onCancel={() => (open => { if (!open) onClose() })(false)} footer={null} centered destroyOnHidden width={440} closable={{ 'aria-label': '关闭' }}><div className="console-modal-body">
      <div className="console-modal-header">
        <h2 className="console-modal-title">检查结果</h2>
        <p className={`console-modal-desc ${"wrap-anywhere"}`}>{job.node_id} · {formatTime(job.updated_at, true)}<br />{job.id}</p>
      </div>
      {receipt.isPending || receipt.error
        ? <DataState loading={receipt.isPending} error={receipt.error} retry={() => { void receipt.refetch() }} />
        : <div className={receipt.data.attention ? 'notice notice-warning' : 'notice'} role={receipt.data.attention ? 'alert' : 'status'}>
          <p className="wrap-anywhere">{receipt.data.note}</p>
        </div>}
      <p className="text-xs text-muted-foreground">仅反映当时的节点检查，不代表当前状态、订阅下载或客户端连通性。</p>
      <div className="console-modal-footer"><Button type="primary" onClick={onClose}>返回任务列表</Button></div>
    </div></Modal>
}

const diagnosticJobs = new Set(['check', 'inspect', 'verify_inbounds', 'protocols', 'config'])

export function NodeTasks({ nodeId }: { nodeId: string }) {
  const client = useQueryClient()
  const [intent, setIntent] = useState<Job | null>(null)
  const [check, setCheck] = useState<Job | null>(null)
  const query = useQuery({
    queryKey: ['node-jobs', nodeId],
    queryFn: async ({ signal }) => {
      const jobs = await api.nodeJobs(nodeId, signal)
      if (!Array.isArray(jobs) || jobs.some(j => !j?.id || j.node_id !== nodeId || !j.updated_at)) {
        throw new Error('任务列表与当前节点不符或回执不完整，请重新读取。')
      }
      return jobs
    },
    refetchOnMount: 'always',
    refetchInterval: q => q.state.data?.some(j => ['queued', 'running'].includes(j.state)) ? (q.state.error ? 5_000 : 1_000) : false,
  })
  const refreshed = useRef<string | null>(null)
  useEffect(() => {
    if (!query.data) return
    const completed = query.data.filter(j => ['completed', 'failed'].includes(j.state)).map(j => `${j.id}:${j.state}:${j.updated_at}`).join('|')
    if (refreshed.current === null) {
      refreshed.current = completed
      return
    }
    if (completed === refreshed.current) return
    refreshed.current = completed
    for (const key of [['node-config', nodeId], ['node', nodeId], ['nodes']]) void client.invalidateQueries({ queryKey: key })
  }, [query.data, client, nodeId])
  const jobs = query.data ?? []
  const retry = useMutation({
    mutationFn: async (job: Job) => {
      const key = await nodeRetryKey(job)
      return acceptedNodeJob(await api.retryNodeJob(job.id, key), job.id)
    },
    // Also re-read on a lost acknowledgment: the job may already be running.
    onSettled: async (_, _error, job) => {
      await Promise.all([
        client.invalidateQueries({ queryKey: ['node-jobs', nodeId] }),
        client.invalidateQueries({ queryKey: ['node-job', job.id], exact: true }),
      ])
    },
  })
  const stale = !!intent && (!!query.error || !matchesFailedJob(intent, jobs.find(j => j.id === intent.id)))
  const retryDisabled = retry.isPending || !!query.error || query.isFetching
  const action = (j: Job) => {
    if (checkEnded(j)) return <AntButton onClick={() => setCheck(j)}>查看本次回执</AntButton>
    if (j.state !== 'failed') return null
    return <AntButton disabled={retryDisabled} loading={retry.isPending && retry.variables.id === j.id}
      onClick={() => {
        if (diagnosticJobs.has(j.kind)) return retry.mutate(j)
        retry.reset()
        setIntent(j)
        void query.refetch()
      }}>重试原任务</AntButton>
  }
  const retried = jobs.find(j => j.id === retry.variables?.id)
  const uncertain = retry.isError && uncertainNodeWrite(retry.error)
  const columns: DisplayColumn<Job>[] = [
    { id: 'kind', label: '任务', render: j => <div><strong>{jobNames[j.kind] ?? j.kind}</strong><br /><code className="text-xs text-muted-foreground">{j.id}</code></div> },
    { id: 'state', label: '状态', render: jobState },
    { id: 'message', label: '执行结果', render: j => <p className="max-w-xs whitespace-normal text-sm">{jobMessage(j)}</p> },
    { id: 'time', label: '更新时间', render: j => <time dateTime={j.updated_at} className="text-xs tabular-nums">{formatTime(j.updated_at, true)}</time> },
    { id: 'actions', label: '操作', render: action },
  ]
  return <section className="panel overflow-hidden" aria-label="节点管理任务">
    <header className="flex flex-wrap items-start justify-between gap-3 p-4 sm:p-5">
      <div>
        <h2>节点管理任务</h2>
        <p className="mt-1 text-sm text-muted-foreground">最近 20 项任务。离开页面不会取消已接收的任务。</p>
      </div>
      <AntButton loading={query.isFetching} icon={<RefreshCw size={15} />} onClick={() => { void query.refetch() }}>刷新任务</AntButton>
    </header>
    {retry.error && <div className="notice notice-warning mx-4 mb-3 sm:mx-5" role="alert">
      <p className="wrap-anywhere">{jobNames[retry.variables.kind] ?? retry.variables.kind} · {retry.variables.id}：
        {uncertain ? (retried && !matchesFailedJob(retry.variables, retried)
          ? '未收到重试确认，任务状态已更新，请以最新回执为准。'
          : '重试结果未确认，主控可能已接收。请先刷新任务核对状态。') : retry.error.message}
      </p>
    </div>}
    {retry.isSuccess && (query.error || !retried || matchesFailedJob(retry.variables, retried)) &&
      <p className="px-4 pb-3 text-sm text-warning sm:px-5" role="status">主控已接收重试，请刷新任务核对执行结果。</p>}
    {check && <CheckReceipt job={check} onClose={() => setCheck(null)} />}
    <Modal open={!!intent} onCancel={() => (open => { if (!open) setIntent(null) })(false)} footer={null} centered destroyOnHidden width={440} closable={{ 'aria-label': '关闭' }}><div className="console-modal-body">
        <div className="console-modal-header">
          <h2 className="console-modal-title">确认重试「{intent && (jobNames[intent.kind] ?? intent.kind)}」？</h2>
          <p className="console-modal-desc">将按原任务参数在「{nodeId}」上重试，可能更改配置或中断现有连接。请确认上次失败原因已经排除。</p>
        </div>
        {intent && <div className="space-y-1 rounded-lg bg-muted p-3 wrap-anywhere">
          <p>{jobMessage(intent)}</p>
          <p className="text-xs text-muted-foreground">{formatTime(intent.updated_at, true)} · {intent.id}</p>
        </div>}
        {stale && <p className="field-error" role="alert">任务状态已变化或读取失败，请取消后刷新核对。</p>}
        <div className="console-modal-footer">
          <Button onClick={() => setIntent(null)}>取消</Button>
          <Button type="primary" disabled={retryDisabled || stale} onClick={() => {
            if (!intent || retryDisabled || stale) return
            retry.mutate(intent)
            setIntent(null)
          }}>{query.isFetching ? '正在核对…' : '确认重试'}</Button>
        </div>
      </div></Modal>
    {query.isPending || (!query.data && query.error) ? <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} /> : <>
      {query.error && <div className="px-4 sm:px-5"><StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} /></div>}
      {jobs.length ? <>
        <div className="desktop-table"><DataTable data={jobs} columns={columns} rowId={j => j.id} /></div>
        <div className="mobile-cards">
          {jobs.map(j => <article key={j.id} className="mobile-record space-y-2 border-t">
            <div className="flex flex-wrap items-center justify-between gap-2"><strong>{jobNames[j.kind] ?? j.kind}</strong>{jobState(j)}</div>
            <p className="text-sm wrap-anywhere">{jobMessage(j)}</p>
            <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
              <time dateTime={j.updated_at}>{formatTime(j.updated_at, true)}</time><code className="wrap-anywhere">{j.id}</code>
              {action(j)}
            </div>
          </article>)}
        </div>
      </> : <p className="border-t p-5 text-sm text-muted-foreground">暂无管理任务。</p>}
    </>}
  </section>
}
