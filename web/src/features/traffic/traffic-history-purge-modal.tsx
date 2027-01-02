import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, App, Button, Checkbox, Modal, Segmented, Select, Spin, Tag } from 'antd'
import { AlertTriangle, Database, Trash2 } from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { Input } from '@/shared/ui/input'
import { formatBytes, generateIdempotencyKey } from '@/shared/lib/format'
import { calendarDate } from '@/shared/lib/traffic'

type NodeOption = { id: string; name: string }
type Scope = Schema['TrafficHistoryPurgeScope']
type RangePreset = '30d' | '7d' | 'before_today' | 'all' | 'custom'

function computeBefore(preset: RangePreset, customDate: string, nowMs: number): string {
  if (preset === '30d') return calendarDate(nowMs - 30 * 86_400_000)
  if (preset === '7d') return calendarDate(nowMs - 7 * 86_400_000)
  if (preset === 'before_today') return calendarDate(nowMs)
  if (preset === 'custom') return customDate
  return ''
}

function isValidCalendarDate(day: string): boolean {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(day)) return false
  const ms = Date.parse(`${day}T00:00:00Z`)
  return Number.isFinite(ms) && new Date(ms).toISOString().slice(0, 10) === day
}

function PurgeModalContent({
  onClose,
  onPendingChange,
  nodes,
  defaultNode,
  multiSelectedCount = 0,
}: {
  onClose: () => void
  onPendingChange: (pending: boolean) => void
  nodes: NodeOption[]
  defaultNode?: string
  multiSelectedCount?: number
}) {
  const { message } = App.useApp()
  const queryClient = useQueryClient()
  const [nowMs] = useState(() => Date.now())
  const [node, setNode] = useState(() => (multiSelectedCount > 1 ? '__unset__' : (defaultNode ?? '')))
  const [preset, setPreset] = useState<RangePreset>('30d')
  const [customBefore, setCustomBefore] = useState(() => calendarDate(nowMs - 14 * 86_400_000))
  const [scopes, setScopes] = useState<Scope[]>(['connections'])
  const [confirmed, setConfirmed] = useState(false)

  const nodeChosen = node !== '__unset__'
  const effectiveNode = nodeChosen ? node : ''
  const before = computeBefore(preset, customBefore, nowMs)
  const todayDate = calendarDate(nowMs)
  const maxDate = calendarDate(nowMs + 86_400_000)
  const validCustom = preset !== 'custom' || (isValidCalendarDate(customBefore) && customBefore <= maxDate)
  const summaryQuery = useQuery({
    queryKey: ['traffic-history-summary', effectiveNode, before],
    queryFn: ({ signal }) => api.trafficHistorySummary({ node: effectiveNode || undefined, before: before || undefined }, signal),
    enabled: validCustom && nodeChosen,
    staleTime: 0,
  })
  const summary = summaryQuery.data

  const includesCumulative = scopes.includes('cumulative')
  const isHighRisk = preset === 'all' || preset === 'before_today' || (preset === 'custom' && validCustom && customBefore >= todayDate) || includesCumulative

  const toggleScope = (scope: Scope, checked: boolean) => {
    setConfirmed(false)
    setScopes(prev => checked ? (prev.includes(scope) ? prev : [...prev, scope]) : prev.filter(item => item !== scope))
  }

  const purgeMutation = useMutation({
    onMutate: () => onPendingChange(true),
    mutationFn: () => api.purgeTrafficHistory(
      {
        scopes,
        before: before || undefined,
        node: effectiveNode || undefined,
      },
      `purge-traffic-${generateIdempotencyKey()}`,
    ),
    onSuccess: result => {
      const reclaimed = Math.max(0, result.traffic_db_bytes_before - result.traffic_db_bytes_after)
      const parts: string[] = []
      if (result.deleted_connections > 0) parts.push(`连接 ${result.deleted_connections.toLocaleString()} 条`)
      if (result.deleted_history_days > 0 || result.deleted_history_hours > 0) {
        parts.push(`趋势 ${result.deleted_history_days} 天 / ${result.deleted_history_hours} 小时`)
      }
      if (result.deleted_live_minutes > 0) parts.push(`分钟记录 ${result.deleted_live_minutes.toLocaleString()} 条`)
      if (result.reset_ledger_nodes > 0) parts.push(`归零 ${result.reset_ledger_nodes} 台节点累计用量`)
      const reclaimedText = reclaimed > 0 ? `，已回收 ${formatBytes(String(reclaimed))}` : ''
      message.success(parts.length ? `清理完成：${parts.join('、')}${reclaimedText}` : '清理完成，当前范围内无待清理数据')
      for (const key of [
        'traffic',
        'traffic-catalog',
        'traffic-managed-users',
        'traffic-managed-users-top',
        'traffic-user-detail',
        'traffic-user-targets',
        'traffic-connections',
        'traffic-live-minutes',
        'traffic-live-pulse',
        'client-ip-profile',
        'traffic-history-summary',
        'nodes',
      ]) {
        void queryClient.invalidateQueries({ queryKey: [key] })
      }
      onClose()
    },
    onError: (err: Error) => {
      message.error(`清理失败：${err.message}`)
    },
    onSettled: () => onPendingChange(false),
  })

  const canSubmit = nodeChosen && scopes.length > 0 && validCustom && (!isHighRisk || confirmed) && !purgeMutation.isPending

  const scopeCards: Array<{
    key: Scope
    title: string
    description: string
    countText: string
    danger?: boolean
  }> = [
    {
      key: 'connections',
      title: '历史连接明细',
      description: '清除已记录的访问域名、目标/来源 IP 等连接日志。保留节点同步游标，Agent 不会重复回推旧连接。',
      countText: summary ? `${summary.connections_count.toLocaleString()} 条连接` : '—',
    },
    {
      key: 'trends',
      title: '分日 / 分时流量趋势',
      description: '清除趋势柱状图、小时分布及按日用户用量明细，保留节点月度网卡计费统计。',
      countText: summary
        ? `${summary.history_days_count} 天 · ${summary.history_hours_count} 小时 · ${summary.managed_usage_days_count} 条用户记录`
        : '—',
    },
    {
      key: 'live_minutes',
      title: '分钟级实时速率曲线',
      description: '清除最近 7 天内留存的每分钟上下行速率与活跃连接回看记录。',
      countText: summary ? `${summary.live_minutes_count.toLocaleString()} 条分钟记录` : '—',
    },
    {
      key: 'cumulative',
      title: '清空累计用量计数（归零重新统计）',
      description: '将当前节点累计计数设为新起点并隐藏已移除的旧入口残留，面板立即归零重新统计；不影响用户配额结算与 Agent 同步。',
      countText: summary ? `涉及 ${summary.snapshots_count} 台节点（不受日期限制）` : '—',
      danger: true,
    },
  ]

  return (
    <div className="space-y-4 pt-2">
      {multiSelectedCount > 1 && (
        <Alert
          type="warning"
          showIcon
          title={`当前顶部筛选已多选 ${multiSelectedCount} 台节点`}
          description="历史清理仅支持针对单台节点或全部节点执行，为防止误删全量历史，请在下方显式选择要清理的作用范围。"
        />
      )}
      <div className="space-y-3">
        <div className="space-y-1.5">
          <div className="text-xs font-medium text-muted-foreground">作用节点</div>
          <Select
            className="w-full"
            placeholder="请选择要清理的节点或全部节点…"
            value={node === '__unset__' ? undefined : (node || '__all__')}
            onChange={v => {
              setNode(v === '__all__' ? '' : v)
              setConfirmed(false)
            }}
            options={[
              { value: '__all__', label: '全部节点' },
              ...nodes.map(item => ({ value: item.id, label: item.name })),
            ]}
          />
        </div>
        <div className="space-y-1.5">
          <div className="text-xs font-medium text-muted-foreground">清理时间范围</div>
          <Segmented
            block
            size="middle"
            value={preset}
            onChange={v => {
              setPreset(v as RangePreset)
              setConfirmed(false)
            }}
            options={[
              { label: '30 天前', value: '30d' },
              { label: '7 天前', value: '7d' },
              { label: '今天以前', value: 'before_today' },
              { label: '全部', value: 'all' },
              { label: '自定义', value: 'custom' },
            ]}
          />
        </div>
      </div>

      {preset === 'custom' && (
        <div className="flex flex-wrap items-center gap-2 rounded-lg border bg-muted/25 px-3 py-2 text-xs">
          <span className="text-muted-foreground">清理该日期之前（不含当天）：</span>
          <Input
            type="date"
            aria-label="清理截止日期"
            className="h-8 w-40"
            value={customBefore}
            max={maxDate}
            onChange={e => {
              setCustomBefore(e.target.value)
              setConfirmed(false)
            }}
          />
        </div>
      )}

      <div className="space-y-2">
        <div className="flex items-center justify-between">
          <span className="text-xs font-medium text-muted-foreground">选择要清理的数据类型</span>
          {summaryQuery.isFetching && <Spin size="small" />}
        </div>
        <div className="space-y-2">
          {scopeCards.map(item => {
            const checked = scopes.includes(item.key)
            return (
              <label
                key={item.key}
                className={`flex cursor-pointer items-start gap-2.5 rounded-lg border px-3 py-2.5 transition-colors ${
                  checked
                    ? item.danger
                      ? 'border-destructive/50 bg-destructive/5'
                      : 'border-primary/40 bg-primary/5'
                    : 'bg-card hover:bg-muted/30'
                }`}
              >
                <Checkbox
                  checked={checked}
                  onChange={e => toggleScope(item.key, e.target.checked)}
                  className="mt-0.5"
                />
                <div className="min-w-0 flex-1 space-y-1">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className={`text-sm font-medium ${item.danger ? 'text-destructive' : ''}`}>
                      {item.title}
                    </span>
                    <Tag color={item.danger ? 'red' : checked ? 'blue' : 'default'} className="m-0 text-xs">
                      {item.countText}
                    </Tag>
                  </div>
                  <p className="text-xs leading-relaxed text-muted-foreground">{item.description}</p>
                </div>
              </label>
            )
          })}
        </div>
      </div>

      {summaryQuery.isError && (
        <Alert type="warning" showIcon title="预览统计暂不可用，你仍可以直接执行清理。" />
      )}

      {isHighRisk && (
        <div className="space-y-2 rounded-lg border border-destructive/35 bg-destructive/5 px-3 py-2.5">
          <div className="flex items-start gap-2 text-xs text-destructive">
            <AlertTriangle size={14} className="mt-0.5 shrink-0" />
            <span>
              {includesCumulative && preset === 'all'
                ? '即将清空所选范围的全部历史记录并归零节点累计用量显示，清理后数据无法恢复。'
                : includesCumulative
                  ? '即将归零所选节点的累计用量展示起点（不会影响用户配额），此操作无法撤回。'
                  : '即将清空所选数据类型的全部历史记录，清理后无法恢复。'}
            </span>
          </div>
          <Checkbox checked={confirmed} onChange={e => setConfirmed(e.target.checked)}>
            <span className="text-xs font-medium">我已知晓清理后无法恢复，确认执行</span>
          </Checkbox>
        </div>
      )}

      <div className="flex items-center justify-between gap-2 border-t pt-3">
        <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
          <Database size={13} />
          <span>
            当前流量库：{summary ? formatBytes(String(summary.traffic_db_bytes)) : '读取中…'}
          </span>
        </div>
        <div className="flex items-center gap-2">
          <Button onClick={onClose} disabled={purgeMutation.isPending}>取消</Button>
          <Button
            type="primary"
            danger
            loading={purgeMutation.isPending}
            disabled={!canSubmit}
            onClick={() => purgeMutation.mutate()}
          >
            确认清理
          </Button>
        </div>
      </div>
    </div>
  )
}

export function TrafficHistoryPurgeModal({
  open,
  onClose,
  nodes,
  defaultNode,
  multiSelectedCount,
}: {
  open: boolean
  onClose: () => void
  nodes: NodeOption[]
  defaultNode?: string
  multiSelectedCount?: number
}) {
  const [pending, setPending] = useState(false)
  return (
    <Modal
      open={open}
      onCancel={() => { if (!pending) onClose() }}
      mask={{ closable: false }}
      keyboard={!pending}
      closable={!pending}
      title={
        <div className="flex items-center gap-2">
          <Trash2 size={16} className="text-destructive" />
          <span>手动清理流量历史记录</span>
        </div>
      }
      width={580}
      footer={null}
      destroyOnHidden
    >
      {open && <PurgeModalContent onClose={onClose} onPendingChange={setPending} nodes={nodes} defaultNode={defaultNode} multiSelectedCount={multiSelectedCount} />}
    </Modal>
  )
}
