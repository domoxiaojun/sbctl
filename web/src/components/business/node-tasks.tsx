import { useEffect, useRef, useState } from 'react'
import { Button as AntButton } from 'antd'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { RefreshCw } from 'lucide-react'
import { useNodeCommand } from '@/lib/node-jobs'
import { DataState, StaleErrorBanner } from './common'
import { DataTable, type DisplayColumn } from './data-table'
import { StatusBadge } from './status'
import { formatTime } from '@/lib/format'

export function RestartNodeButton({ config }: { config: Schema['NodeConfiguration'] }) {
  const [intent, setIntent] = useState<{ config: Schema['NodeConfiguration']; key: string } | null>(null)
  const { submit, job, busy } = useNodeCommand(config.draft.id)
  const stale = !!intent && (intent.config.version !== config.version || intent.config.draft.id !== config.draft.id)
  const confirm = () => {
    if (!intent || stale || busy) return
    const { draft, version } = intent.config
    submit.mutate({ key: intent.key, input: { kind: 'restart', draft, expected_version: version, inspection_id: '' } }, { onSuccess: () => setIntent(null) })
  }
  return <>
    <Button variant="outline" disabled={busy} onClick={() => { submit.reset(); setIntent({ config, key: crypto.randomUUID() }) }}><RefreshCw size={14} />重启 sing-box</Button>
    <Dialog open={!!intent} onOpenChange={open => { if (!open && !submit.isPending) setIntent(null) }}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>重启 sing-box？</DialogTitle>
          <DialogDescription>将重建「{intent?.config.draft.name}」的受管容器并检查运行结果，连接会短暂中断。现有配置、凭据和统计账本保留。</DialogDescription>
        </DialogHeader>
        {stale ? <p role="alert" className="field-error">节点配置已变化，请取消后重新核对。</p>
          : submit.error && <p role="alert" className="field-error">{submit.error.message}</p>}
        <DialogFooter>
          <Button variant="outline" disabled={submit.isPending} onClick={() => setIntent(null)}>取消</Button>
          <Button disabled={stale || busy} onClick={confirm}>确认重启</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
    {job.data && job.data.kind === 'restart' && <span role="status" className="text-xs text-muted-foreground">重启任务：{job.data.state === 'completed' ? '已完成' : job.data.state === 'failed' ? '失败，见「管理任务」' : '正在执行'}</span>}
  </>
}
type Job = Schema['NodeJob']
const jobNames: Record<string, string> = {
  inspect: '检查连接与容器', configure: '更新节点绑定', check: '检查节点',
  verify_inbounds: '节点侧拨测', protocols: '读取协议配置', protocol_change: '变更协议配置',
  config: '读取配置片段', config_change: '变更配置片段', restart: '重启 sing-box',
}
// The list omits result_json. A diagnostic finishing does not mean it passed.
const checkEnded = (j: Job) => j.kind === 'check' && j.state === 'completed'
const jobMessage = (j: Job) => checkEnded(j) && (!j.message || j.message === '操作已完成')
  ? '请在「配置与协议」核对最近检查结果。'
  : j.message || (j.state === 'queued' ? '任务已保存，等待执行' : j.state === 'running' ? '任务执行中，等待回执' : '暂无详细回执')
const jobState = (j: Job) => <StatusBadge status={checkEnded(j) ? '检查结束' : j.state} />

export function NodeTasks({ nodeId }: { nodeId: string }) {
  const client = useQueryClient()
  const query = useQuery({
    queryKey: ['node-jobs', nodeId], queryFn: ({ signal }) => api.nodeJobs(nodeId, signal),
    refetchInterval: q => q.state.data?.some(j => ['queued', 'running'].includes(j.state)) ? 1000 : false,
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
  const retry = useMutation({
    mutationFn: (id: string) => api.retryNodeJob(id, crypto.randomUUID()),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ['node-jobs', nodeId] })
      await client.invalidateQueries({ queryKey: ['node-job'] })
    },
  })
  const action = (j: Job) => j.state === 'failed' && <AntButton disabled={retry.isPending || !!query.error} onClick={() => retry.mutate(j.id)}>重试原任务</AntButton>
  const columns: DisplayColumn<Job>[] = [
    { id: 'kind', label: '任务', render: j => <div><strong>{jobNames[j.kind] ?? j.kind}</strong><br /><code className="text-xs text-muted-foreground">{j.id}</code></div> },
    { id: 'state', label: '状态', render: jobState },
    { id: 'message', label: '回执', render: j => <p className="max-w-xs whitespace-normal text-sm">{jobMessage(j)}</p> },
    { id: 'time', label: '更新时间', render: j => <time dateTime={j.updated_at} className="text-xs tabular-nums">{formatTime(j.updated_at, true)}</time> },
    { id: 'actions', label: '操作', render: action },
  ]
  const jobs = query.data ?? []
  return <section className="panel overflow-hidden" aria-label="节点管理任务">
    <header className="flex flex-wrap items-start justify-between gap-3 p-4 sm:p-5">
      <div>
        <h2>节点管理任务</h2>
        <p className="mt-1 text-sm text-muted-foreground">最近 20 项任务。离开页面不会取消已接收的任务。</p>
      </div>
      <AntButton loading={query.isFetching} icon={<RefreshCw size={15} />} onClick={() => { void query.refetch() }}>刷新任务</AntButton>
    </header>
    {retry.error && <p className="field-error px-4 pb-3 sm:px-5" role="alert">{retry.error.message}</p>}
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
