import { useMemo, useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Button as AntButton, Popover, Tag } from 'antd'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { AlertTriangle, CheckCheck } from '@/shared/ui/icons'
import { formatGapReason } from '@/shared/lib/connection-analysis'
import { formatTime, generateIdempotencyKey } from '@/shared/lib/format'
import { toast } from '@/shared/lib/toast'

export function ConnectionGapPopover({
  report,
  nodeNames,
  activeNode,
  onToggleNode,
}: {
  report: Schema['TrafficConnectionReport']
  nodeNames: Map<string, string>
  activeNode?: string
  onToggleNode: (nodeId: string) => void
}) {
  const queryClient = useQueryClient()
  const [gapPopoverOpen, setGapPopoverOpen] = useState(false)
  const [ackPendingNode, setAckPendingNode] = useState<string | null>(null)

  const gapDetails = useMemo<Schema['TrafficConnectionGapDetail'][]>(() => {
    if (report.history_gap_details && report.history_gap_details.length > 0) {
      return report.history_gap_details
    }
    return (report.history_gap_nodes ?? []).map(node_id => ({
      node_id,
      count: 1,
      reason: 'legacy_unknown' as const,
      missing_estimate: 0,
    }))
  }, [report.history_gap_details, report.history_gap_nodes])

  const ackGapMutation = useMutation({
    mutationFn: async (opts: { nodes?: string[]; before?: string; label?: string }) => {
      setAckPendingNode(opts.nodes?.length === 1 ? opts.nodes[0] : '__all__')
      try {
        return await api.ackTrafficConnectionGaps(
          { nodes: opts.nodes, before: opts.before },
          `ack-conn-gaps-${generateIdempotencyKey()}`,
        )
      } finally {
        setAckPendingNode(null)
      }
    },
    onSuccess: (_res, vars) => {
      if (vars.label) {
        toast.success(`已忽略节点「${vars.label}」的采集缺口提示`)
      } else {
        toast.success('已忽略当前全部连接采集缺口提示')
      }
      if (!vars.nodes || vars.nodes.length === 0 || gapDetails.length <= 1) {
        setGapPopoverOpen(false)
      }
      void queryClient.invalidateQueries({ queryKey: ['traffic-connections'] })
    },
    onError: (err: Error) => {
      toast.error(`忽略失败：${err.message}`)
    },
  })

  return (
    <Popover
      open={gapPopoverOpen}
      onOpenChange={setGapPopoverOpen}
      trigger="click"
      placement="bottomLeft"
      content={
        <div className="w-80 space-y-2.5 text-xs sm:w-96">
          <div className="flex items-center justify-between gap-2">
            <div className="font-semibold text-foreground">当前时段连接采集缺口</div>
            <AntButton
              size="small"
              type="link"
              className="!h-auto !px-1 text-xs"
              icon={<CheckCheck size={12} />}
              loading={ackGapMutation.isPending && ackPendingNode === '__all__'}
              disabled={ackGapMutation.isPending}
              onClick={() =>
                ackGapMutation.mutate({
                  nodes: gapDetails.length > 0 ? gapDetails.map(d => d.node_id) : undefined,
                  before: report.to,
                })
              }
            >
              全部忽略
            </AntButton>
          </div>
          <p className="text-[11px] leading-relaxed text-muted-foreground">
            以下节点在当前查询时段内存在未确认的连接记录缺口，仅影响明细与排行审计，不影响流量总账与用户配额。
          </p>
          {gapDetails.length > 0 && (
            <div className="max-h-60 divide-y divide-border/60 overflow-y-auto rounded-lg border border-border/60 bg-muted/20">
              {gapDetails.map(item => {
                const label = nodeNames.get(item.node_id) ?? item.node_id
                const isPending = ackGapMutation.isPending && ackPendingNode === item.node_id
                return (
                  <div key={item.node_id} className="flex items-start justify-between gap-2 px-2.5 py-2">
                    <div className="min-w-0 space-y-0.5">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <button
                          type="button"
                          className="max-w-[140px] truncate font-medium text-foreground hover:text-primary"
                          title={`按节点「${label}」筛选`}
                          onClick={() => {
                            onToggleNode(item.node_id)
                            setGapPopoverOpen(false)
                          }}
                        >
                          {label}
                        </button>
                        <Tag color="warning" className="!m-0 text-[10px] leading-4">
                          {formatGapReason(item.reason)}
                        </Tag>
                      </div>
                      <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[11px] text-muted-foreground tabular-nums">
                        {item.last_at && <span>最近：{formatTime(item.last_at)}</span>}
                        {item.count > 1 && <span>共 {item.count} 次</span>}
                        {item.missing_estimate > 0 && <span>约缺 {item.missing_estimate.toLocaleString()} 条</span>}
                      </div>
                    </div>
                    <AntButton
                      size="small"
                      type="text"
                      className="shrink-0 !px-1.5 text-[11px] text-muted-foreground hover:!text-foreground"
                      loading={isPending}
                      disabled={ackGapMutation.isPending}
                      onClick={() =>
                        ackGapMutation.mutate({
                          nodes: [item.node_id],
                          before: item.last_at || report.to,
                          label,
                        })
                      }
                    >
                      忽略
                    </AntButton>
                  </div>
                )
              })}
            </div>
          )}
          <p className="text-[11px] text-muted-foreground">
            忽略后历史提示不再反复出现；若短期内再次触发，请检查该节点短连接并发或与主控的网络连通性。
          </p>
        </div>
      }
    >
      <button
        type="button"
        aria-pressed={activeNode ? gapDetails.some(d => d.node_id === activeNode) : undefined}
        className="inline-flex items-center gap-1 rounded-full border border-amber-500/40 bg-amber-500/10 px-2 py-0.5 text-[11px] font-medium text-amber-600 transition-colors hover:bg-amber-500/15 dark:text-amber-300"
      >
        <AlertTriangle size={11} />
        <span>{gapDetails.length > 0 ? `采集缺口 (${gapDetails.length})` : '采集缺口'}</span>
      </button>
    </Popover>
  )
}
