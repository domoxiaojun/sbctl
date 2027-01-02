import { Alert, Button, Space } from 'antd'
import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate, useParams, useSearch } from '@tanstack/react-router'
import { IconArrowLeft, IconArrowRight, IconRefresh, IconRotate } from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Operation } from '@/api/types'
import { AuditLogPanel } from '@/features/operations'
import { DataState, FilterBar, PageHeader, Pagination, StaleErrorBanner, useFilters } from '@/shared/ui/common'
import { OperationProgress } from '@/features/operations'
import { StatusBadge } from '@/shared/ui/status'
import { WorkspaceTabs } from '@/shared/ui/workspace-tabs'
import { formatTime, operationNames, generateIdempotencyKey } from '@/shared/lib/format'
import { useI18n } from '@/shared/lib/i18n'
import { toast } from '@/shared/lib/toast'

function opPollInterval(states: (string | undefined)[]): number | false {
  if (states.some(s => s === 'queued' || s === 'running')) return 1000
  if (states.some(s => s === 'partial')) return 5000
  return false
}

function operationNotice(op: Operation) {
  if (op.state === 'failed') return { type: 'error' as const, title: '部分步骤执行失败，请查看下方节点结果与订阅状态。' }
  if (op.state === 'superseded') return { type: 'info' as const, title: '已有后续变更。此处仅保留当时的执行结果。' }
  if (op.state !== 'partial') return null
  if (op.targets.some(target => target.state === 'unreachable')) return {
    type: 'warning' as const,
    title: '部分完成：仍有节点等待恢复',
    description: '已完成的节点不代表其他节点也已生效，连接恢复后请再查看未完成节点的结果。',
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
  const { m } = useI18n()
  const navigate = useNavigate()
  const { ops_view: view = 'operations' } = useSearch({ strict: false })
  const { filters, update } = useFilters()
  const opFilters = { q: filters.q, status: filters.status, page: filters.page, page_size: filters.page_size }
  const search = useOperationSearch()
  const query = useQuery({
    queryKey: ['operations', opFilters],
    queryFn: ({ signal }) => api.operations(opFilters, signal),
    enabled: view === 'operations',
    placeholderData: keepPreviousData,
    refetchInterval: q => opPollInterval(q.state.data?.items.map(op => op.state) ?? []),
  })
  return <>
    <PageHeader title={m.operations.title} description={m.operations.description}
      action={view === 'operations' ? <Button aria-label={m.common.refresh} icon={<IconRefresh size={14} />} loading={query.isFetching} onClick={() => { void query.refetch() }}><span className="hide-small">{m.common.refresh}</span></Button> : undefined}
    />
    <WorkspaceTabs
      label="操作视图切换"
      value={view}
      options={[
        { value: 'operations', label: m.operations.tabOps },
        { value: 'audit', label: m.operations.tabAudit },
      ]}
      onChange={next => { void navigate({ to: '/operations', search: { ops_view: next }, resetScroll: false }) }}
    />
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
    mutationFn: () => api.retryOperation(operationId, generateIdempotencyKey()),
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
    <Link to="/operations" search={search} className="back-link"><IconArrowLeft size={15} />返回操作记录</Link>
    {!op ? <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} /> : <>
      <PageHeader
        title={`${operationNames[op.kind] ?? '操作'} · ${op.subject}`}
        description="查看这次变更在各节点的执行结果及当前订阅状态。"
        action={
          <Space size={8}>
            {canRetry && (
              <Button size="small" type="primary" icon={<IconRotate size={13} />} loading={retryMutation.isPending} onClick={() => retryMutation.mutate()}>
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
      {!op.user_id && <Link className="back-link mt-5" to="/operations" search={search}>返回列表<IconArrowRight size={14} /></Link>}
    </>}
  </>
}
