import { useState } from 'react'
import { Alert, Button, Checkbox, Modal, Segmented } from 'antd'
import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { ArrowUpRight, Bell, Check, Info, RefreshCw } from '@/shared/ui/icons'
import type { Schema } from '@/api/types'
import { api } from '@/api/client'
import { DataState, FilterBar, PageHeader, Pagination, StaleErrorBanner, useFilters } from '@/shared/ui/common'
import { StatusBadge } from '@/shared/ui/status'
import { formatTime, generateIdempotencyKey } from '@/shared/lib/format'
import { toast } from '@/shared/lib/toast'

const severities = {
  high: { label: '严重', tone: 'text-destructive' },
  medium: { label: '警告', tone: 'text-warning' },
  info: { label: '提示', tone: 'text-muted-foreground' },
}
const alertStates: [string, string][] = [['open', '待处理'], ['acknowledged', '已确认'], ['resolved', '已恢复']]

function AlertTargetAction({ alert }: { alert: Schema['Alert'] }) {
  if (alert.user_id) {
    const isSub = alert.category === 'subscription' || alert.category === 'subscription_leak'
    const label = alert.category === 'user_quota'
      ? '处理用户配额'
      : alert.category === 'user_expiry'
        ? '前往续期'
        : isSub
          ? '管理用户订阅'
          : '查看相关用户'
    return (
      <Link
        to="/users/$userId"
        params={{ userId: alert.user_id }}
        search={isSub ? { user_view: 'access' } : {}}
        className="inline-flex items-center gap-1 text-primary hover:underline"
      >
        {label}<ArrowUpRight size={12} />
      </Link>
    )
  }
  if (alert.node_id) {
    const hash = alert.category === 'certificate'
      ? 'node-certificates'
      : alert.category === 'config_sync'
        ? 'node-sync'
        : undefined
    const nodeView = alert.category === 'config_sync' ? 'config' as const : undefined
    const label = alert.category === 'certificate'
      ? '检查节点证书'
      : alert.category === 'config_sync'
        ? '核对节点同步'
        : alert.category === 'endpoint_probe'
          ? '查看节点延迟'
          : alert.category === 'node_resource'
            ? '查看节点资源'
            : alert.category === 'node_renewal'
              ? '核对节点续费'
              : '查看相关节点'
    return (
      <Link
        to="/nodes/$nodeId"
        params={{ nodeId: alert.node_id }}
        search={nodeView ? { node_view: nodeView } : {}}
        hash={hash}
        className="inline-flex items-center gap-1 text-primary hover:underline"
      >
        {label}<ArrowUpRight size={12} />
      </Link>
    )
  }
  const cat = (alert.category || '').toLowerCase()
  if (cat.includes('backup') || cat.includes('restore')) {
    return (
      <Link to="/settings" search={{ settings_view: 'backup' }} className="inline-flex items-center gap-1 text-primary hover:underline">
        检查备份与恢复<ArrowUpRight size={12} />
      </Link>
    )
  }
  if (cat.includes('audit') || cat.includes('block') || cat.includes('traffic')) {
    return (
      <Link to="/usage" search={{ traffic_view: 'connections' }} className="inline-flex items-center gap-1 text-primary hover:underline">
        查看连接审计<ArrowUpRight size={12} />
      </Link>
    )
  }
  if (cat.includes('webhook') || cat.includes('notif') || cat.includes('telegram')) {
    return (
      <Link to="/settings" search={{ settings_view: 'notifications' }} className="inline-flex items-center gap-1 text-primary hover:underline">
        检查通知通道<ArrowUpRight size={12} />
      </Link>
    )
  }
  if (cat.includes('ip_geo') || cat.includes('geo') || cat.includes('upgrade') || cat.includes('worker') || cat.includes('storage') || cat.includes('disk')) {
    return (
      <Link to="/settings" search={{ settings_view: 'health' }} className="inline-flex items-center gap-1 text-primary hover:underline">
        检查系统状态<ArrowUpRight size={12} />
      </Link>
    )
  }
  return null
}

export function AlertsCenter() {
  const { filters, update } = useFilters(), client = useQueryClient()
  const selectionScope = JSON.stringify([filters.q, filters.status, filters.region, filters.page, filters.page_size])
  const [selection, setSelection] = useState({ scope: selectionScope, ids: [] as string[] })
  const [severityFilter, setSeverityFilter] = useState<'all' | 'high' | 'medium' | 'info'>('all')
  const [showAckAll, setShowAckAll] = useState(false)
  const [notice, setNotice] = useState('')
  const selectedIds = selection.scope === selectionScope ? selection.ids : []
  const setSelectedIds = (ids: string[]) => setSelection({ scope: selectionScope, ids })
  const alertFilters = { q: filters.q, status: filters.status, region: filters.region, page: filters.page, page_size: filters.page_size }
  const query = useQuery({
    queryKey: ['alerts', alertFilters],
    queryFn: ({ signal }) => api.alerts(alertFilters, signal),
    placeholderData: keepPreviousData,
    refetchInterval: 15_000,
  })
  const rawItems = query.data?.items ?? []
  const items = severityFilter === 'all' ? rawItems : rawItems.filter(a => a.severity === severityFilter)
  const openItems = items.filter(alert => alert.state === 'open')
  const chosenOpenIds = openItems.filter(alert => selectedIds.includes(alert.id)).map(alert => alert.id)
  const wholePage = chosenOpenIds.length > 0 && chosenOpenIds.length === openItems.length
  const globalScope = !filters.q && !filters.region && (!filters.status || filters.status === 'open')
  const overviewCache = client.getQueryData<Schema['Overview']>(['overview'])
  const canAckAll = filters.status === 'open'
    ? (query.data?.total ?? 0) > 0
    : (overviewCache ? overviewCache.alerts.length > 0 : (query.data?.total ?? 0) > 0)

  const invalidateAlerts = async () => {
    await Promise.all(['alerts', 'overview', 'system-health'].map(key => client.invalidateQueries({ queryKey: [key] })))
  }
  const ack = useMutation({
    mutationFn: (id: string) => api.acknowledge(id, generateIdempotencyKey()),
    onSuccess: async res => {
      const msg = res.state === 'acknowledged' ? '已确认这条告警。' : '这条告警状态已变化，请以最新状态为准。'
      setNotice(msg)
      toast.success(msg)
      await invalidateAlerts()
    },
  })
  const ackBatch = useMutation({
    mutationFn: (vars: { alert_ids?: string[]; ack_all?: boolean }) => api.acknowledgeAlertsBatch({ ...vars, reason: vars.ack_all ? '批量确认全部未处理告警' : '批量确认所选告警' }, generateIdempotencyKey()),
    onSuccess: async res => {
      const msg = res.acknowledged > 0 ? `已确认 ${res.acknowledged} 条告警。` : '没有需要确认的告警。'
      setNotice(msg)
      toast.success(msg)
      setShowAckAll(false)
      setSelectedIds([])
      await invalidateAlerts()
    },
  })
  const locked = !!query.error || ack.isPending || ackBatch.isPending
  const batch = (scope: 'all' | 'selected') => {
    setNotice('')
    ack.reset()
    if (scope === 'all') ackBatch.mutate({ ack_all: true })
    else if (chosenOpenIds.length > 0) ackBatch.mutate({ alert_ids: chosenOpenIds })
  }

  return <>
    <PageHeader title="告警中心" description="查看运行异常并确认已读。确认不会将故障标记为恢复。"
      action={<Button aria-label="刷新告警" icon={<RefreshCw size={15} />} loading={query.isFetching} onClick={() => { void query.refetch() }}><span className="hide-small">刷新</span></Button>}
    />
    {query.data && query.error && <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />}
    <section className="panel" aria-label="告警列表">
      <FilterBar placeholder="搜索告警…" filters={filters} onChange={next => {
        setSelectedIds([])
        setNotice('')
        return update(next)
      }} sort={false} statuses={alertStates} />
      {query.data && <div className="flex flex-wrap items-center gap-x-3 gap-y-2 border-b border-[var(--soft-border)] bg-[var(--muted)]/20 px-4 py-2.5 sm:px-6">
        <Checkbox checked={wholePage} indeterminate={chosenOpenIds.length > 0 && !wholePage} disabled={locked || !openItems.length}
          onChange={event => setSelectedIds(event.target.checked ? openItems.map(alert => alert.id) : [])}>
          {wholePage ? '取消本页选择' : '全选本页待处理'}
        </Checkbox>
        <Segmented
          size="small"
          aria-label="按本页严重度筛选"
          value={severityFilter}
          onChange={v => {
            setSeverityFilter(v as 'all' | 'high' | 'medium' | 'info')
            setSelectedIds([])
          }}
          options={[
            { label: `全部 (${rawItems.length})`, value: 'all' },
            { label: `严重 (${rawItems.filter(a => a.severity === 'high').length})`, value: 'high' },
            { label: `警告 (${rawItems.filter(a => a.severity === 'medium').length})`, value: 'medium' },
            { label: `提示 (${rawItems.filter(a => a.severity === 'info').length})`, value: 'info' },
          ]}
        />
        {chosenOpenIds.length > 0 && <Button disabled={locked} onClick={() => batch('selected')} icon={<Check size={14} />}>批量确认 ({chosenOpenIds.length})</Button>}
        {globalScope && <Button type="text" className="ml-auto" disabled={locked || !canAckAll} onClick={() => {
          setNotice('')
          ackBatch.reset()
          setShowAckAll(true)
        }}>全部确认</Button>}
      </div>}
      {(notice || ack.error || (!showAckAll && ackBatch.error)) && <div className="px-4 pt-3 sm:px-5">
        {notice && <Alert type="success" role="status" title={notice} showIcon />}
        {(ack.error || (!showAckAll && ackBatch.error)) && <Alert type="error" title={(ack.error ?? ackBatch.error)?.message} showIcon />}
      </div>}
      {!query.data ? <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} /> : <>
        {items.map(alert => {
          const severity = severities[alert.severity] ?? severities.info
          return <article key={alert.id} className="alert-item block px-4 py-3.5 sm:px-6 sm:py-4">
            <div className="flex flex-wrap items-start gap-3 sm:flex-nowrap">
              <div className="flex min-w-0 flex-[1_1_100%] items-start gap-3 sm:flex-1">
                {alert.state === 'open' && <Checkbox aria-label={`选择告警 ${alert.title}`} checked={selectedIds.includes(alert.id)} disabled={locked} className="mt-1"
                  onChange={event => setSelectedIds(event.target.checked ? [...new Set([...selectedIds, alert.id])] : selectedIds.filter(id => id !== alert.id))} />}
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
                    <span className={`inline-flex items-center gap-1 text-xs font-semibold ${severity.tone}`}><Bell size={13} aria-hidden />{severity.label}</span>
                    <h2 className="min-w-0 break-words">{alert.title}</h2>
                    <StatusBadge status={alert.state} />
                  </div>
                  <p className="mt-1 break-words text-sm leading-6 text-muted-foreground">{alert.description}</p>
                  <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs">
                    <time dateTime={alert.created_at} className="m-0 text-muted-foreground">{formatTime(alert.created_at)}</time>
                    <AlertTargetAction alert={alert} />
                  </div>
                </div>
              </div>
              {alert.state === 'open' && <Button disabled={locked} loading={ack.isPending && ack.variables === alert.id} onClick={() => {
                setNotice('')
                ackBatch.reset()
                ack.mutate(alert.id)
              }}>确认已读</Button>}
            </div>
          </article>
        })}
        {!items.length && <DataState title={filters.status === 'open' && !filters.q ? '没有待处理告警' : '没有匹配的告警'} />}
        <Pagination data={query.data} onChange={next => { setSelectedIds([]); return update(next) }} showPageSize />
      </>}
    </section>
    <p className="mt-3 flex items-start gap-2 text-xs text-muted-foreground"><Info size={14} className="shrink-0" />确认告警不会清除历史统计缺口。</p>
    <Modal open={showAckAll} title="确认全部待处理告警？" width={430} okText="确认全部待处理" cancelText="取消"
      mask={{ closable: false }} keyboard={!ackBatch.isPending} closable={!ackBatch.isPending} confirmLoading={ackBatch.isPending}
      cancelButtonProps={{ disabled: ackBatch.isPending }} okButtonProps={{ disabled: locked || !globalScope }}
      onCancel={() => { if (!ackBatch.isPending) { setShowAckAll(false); ackBatch.reset() } }} onOk={() => batch('all')}>
      <p className="mb-3 text-sm text-muted-foreground">会确认系统内所有待处理告警（含所有严重度与其他页面）。它们仍可在「已确认」中查看，故障状态不会变化。</p>
      {severityFilter !== 'all' && <Alert type="warning" showIcon className="mb-3" title="当前列表仅按严重度筛选了本页视图，「全部确认」仍会确认所有严重度的待处理告警；若仅需确认当前筛选结果，请使用「全选本页待处理 → 批量确认」。" />}
      {ackBatch.error && <Alert type="error" title={ackBatch.error.message} showIcon />}
    </Modal>
  </>
}
