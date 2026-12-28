import { Alert, Button, Space } from 'antd'
import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useParams, useSearch } from '@tanstack/react-router'
import { ArrowLeft, ArrowRight, FileClock, ListChecks, RefreshCw, RotateCcw } from 'lucide-react'
import { api } from '@/api/client'
import type { Operation } from '@/api/types'
import { AuditLogPanel } from '@/components/business/audit-log-panel'
import { DataState, FilterBar, PageHeader, Pagination, StaleErrorBanner, useFilters } from '@/components/business/common'
import { OperationProgress } from '@/components/business/operation-progress'
import { StatusBadge } from '@/components/business/status'
import { formatTime, operationNames } from '@/lib/format'
import { toast } from '@/lib/toast'

function opPollInterval(states: (string | undefined)[]): number | false {
  if (states.some(s => s === 'queued' || s === 'running')) return 1000
  if (states.some(s => s === 'partial')) return 5000
  return false
}

function operationNotice(op: Operation) {
  if (op.state === 'failed') return { type: 'error' as const, title: '有步骤失败，请核对节点回执与订阅状态。' }
  if (op.state === 'superseded') return { type: 'info' as const, title: '已有后续变更。此处仅保留当时的执行结果。' }
  if (op.state !== 'partial') return null
  if (op.targets.some(target => target.state === 'unreachable')) return {
    type: 'warning' as const,
    title: '部分完成：仍有节点等待恢复',
    description: '已完成的节点不代表其他节点也已生效。连接恢复后再核对这些节点的回执。',
  }
  if (op.targets.length > 0 && op.targets.every(target => target.state === 'verified') && ['pending', 'revoke_pending'].includes(op.subscription_state)) return {
    type: 'warning' as const,
    title: '节点已验证，订阅尚未完成',
    description: '核对下方订阅状态后再交付或确认吊销。',
  }
  return { type: 'warning' as const, title: '部分完成：请继续核对节点验证和订阅状态。' }
}

const statuses: [string, string][] = [['queued', '排队中'], ['running', '执行中'], ['partial', '部分完成'], ['completed', '已完成'], ['failed', '失败'], ['superseded', '已被新操作替代']]

function useOperationSearch() {
  const { q, status, page, page_size } = useSearch({ strict: false })
  return { q, status, page, page_size }
}

export function OperationsPage() {
  const { ops_view: view = 'operations' } = useSearch({ strict: false })
  const { filters, update } = useFilters()
  const search = useOperationSearch()
  const query = useQuery({
    queryKey: ['operations', filters],
    queryFn: ({ signal }) => api.operations(filters, signal),
    enabled: view === 'operations',
    placeholderData: keepPreviousData,
    refetchInterval: q => opPollInterval(q.state.data?.items.map(op => op.state) ?? []),
  })
  return <>
    <PageHeader title="操作记录" description="追踪用户授权下发进度，并检索主控全部安全与运维审计日志。"
      action={view === 'operations' ? <Button aria-label="刷新操作记录" icon={<RefreshCw size={15} />} loading={query.isFetching} onClick={() => { void query.refetch() }}><span className="hide-small">刷新</span></Button> : undefined}
    />
    <nav aria-label="操作视图切换" className="mb-4 inline-grid grid-cols-2 gap-1 rounded-lg border bg-card p-1">
      <Link to="/operations" search={{ ops_view: 'operations' }} activeOptions={{ exact: true, includeSearch: true }} resetScroll={false}
        aria-current={view === 'operations' ? 'page' : false}
        className={`flex min-h-9 items-center justify-center gap-1.5 rounded-md px-3.5 py-1 text-sm font-medium ${view === 'operations' ? 'bg-accent text-primary' : 'text-muted-foreground hover:bg-muted hover:text-foreground'}`}>
        <ListChecks size={15} aria-hidden />执行进度
      </Link>
      <Link to="/operations" search={{ ops_view: 'audit' }} activeOptions={{ exact: true, includeSearch: true }} resetScroll={false}
        aria-current={view === 'audit' ? 'page' : false}
        className={`flex min-h-9 items-center justify-center gap-1.5 rounded-md px-3.5 py-1 text-sm font-medium ${view === 'audit' ? 'bg-accent text-primary' : 'text-muted-foreground hover:bg-muted hover:text-foreground'}`}>
        <FileClock size={15} aria-hidden />全局审计日志
      </Link>
    </nav>
    {view === 'audit' ? <AuditLogPanel /> : <>
      {query.data && query.error && <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />}
      <section className="panel" aria-label="操作记录列表">
        <FilterBar placeholder="搜索操作对象…" filters={filters} onChange={update} sort={false} statuses={statuses} />
        <div className="border-t">
          {!query.data ? <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} /> : <>
            {query.data.items.length ? query.data.items.map(op => <OperationProgress key={op.id} operation={op} search={search} />) : <DataState title="没有匹配的操作记录" />}
            <Pagination data={query.data} onChange={update} showPageSize />
          </>}
        </div>
      </section>
    </>}
  </>
}

export function OperationDetail() {
  const { operationId = '' } = useParams({ strict: false })
  const search = useOperationSearch()
  const client = useQueryClient()
  const query = useQuery({
    queryKey: ['operation', operationId],
    queryFn: ({ signal }) => api.operation(operationId, signal),
    refetchInterval: q => opPollInterval([q.state.data?.state]),
  })
  const retryMutation = useMutation({
    mutationFn: () => api.retryOperation(operationId, crypto.randomUUID()),
    onSuccess: async res => {
      toast.success(`已立即重新下发 ${res.retried_targets} 台未完成节点`)
      await Promise.all([
        client.invalidateQueries({ queryKey: ['operation', operationId] }),
        client.invalidateQueries({ queryKey: ['operations'] }),
      ])
    },
    onError: err => toast.error(err.message),
  })
  const op = query.data
  const notice = op ? operationNotice(op) : null
  const canRetry = !!op && !['completed', 'superseded'].includes(op.state)

  return <>
    <Link to="/operations" search={search} className="back-link"><ArrowLeft size={16} />返回操作记录</Link>
    {!op ? <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} /> : <>
      <PageHeader
        title={`${operationNames[op.kind] ?? '操作'} · ${op.subject}`}
        description="核对这次变更的每个节点回执，以及当前订阅状态。"
        action={
          <Space size={8}>
            {canRetry && (
              <Button size="small" type="primary" icon={<RotateCcw size={13} />} loading={retryMutation.isPending} onClick={() => retryMutation.mutate()}>
                立即重推未完成节点
              </Button>
            )}
            <StatusBadge status={op.state} />
          </Space>
        }
      />
      {query.error && <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />}
      {notice && <Alert className="mb-4" showIcon {...notice} />}
      <section className="panel" aria-label="执行详情">
        <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 border-b bg-muted/35 px-4 py-3 text-xs text-muted-foreground sm:px-5">
          <span className="min-w-0">操作编号 <code className="break-all font-medium text-foreground">{op.id}</code></span>
          <time dateTime={op.created_at}>{formatTime(op.created_at, true)}</time>
        </div>
        <OperationProgress operation={op} detailed />
      </section>
      {op.user_id && <Link className="back-link mt-5" to="/users/$userId" params={{ userId: op.user_id }} search={{ user_view: 'access' }}>查看用户详情 →</Link>}
      {!op.user_id && <Link className="back-link mt-5" to="/operations" search={search}>返回列表<ArrowRight size={15} /></Link>}
    </>}
  </>
}
