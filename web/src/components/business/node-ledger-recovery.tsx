import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Alert, Button as AntButton } from 'antd'
import { AlertTriangle } from 'lucide-react'
import { api } from '@/api/client'
import type { Node, Schema } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { KeyValue } from '@/components/business/common'
import { formatTime, generateIdempotencyKey } from '@/lib/format'

type LedgerStatus = Schema['NodeLedgerStatus']
type PendingLedger = Schema['PendingLedgerReplacement']

export function LedgerRecovery({ node, ledger, readError, showDetails, onViewStatus }: {
  node: Node; ledger?: LedgerStatus; readError: Error | null; showDetails: boolean; onViewStatus: () => void
}) {
  const client = useQueryClient(), pending = ledger?.pending_replacement
  const [intent, setIntent] = useState<{ snapshot: PendingLedger; key: string } | null>(null)
  const replace = useMutation({
    mutationFn: ({ snapshot, key }: NonNullable<typeof intent>) => api.replaceNodeLedger(node.id, {
      previous_ledger_id: snapshot.previous_ledger_id, ledger_id: snapshot.new_ledger_id,
    }, key),
    onSuccess: async () => {
      setIntent(null)
      await Promise.all([['node', node.id], ['node-ledger', node.id], ['alerts'], ['overview']].map(
        queryKey => client.invalidateQueries({ queryKey }),
      ))
    },
  })
  const stale = !!intent && (!!readError || pending?.new_ledger_id !== intent.snapshot.new_ledger_id || pending?.previous_ledger_id !== intent.snapshot.previous_ledger_id)
  if (!intent && !replace.data && !pending && ledger?.observation_error !== 'LEDGER_CHANGED') return null
  return <div className="mb-4 space-y-3">
    {(pending || ledger?.observation_error === 'LEDGER_CHANGED') && <section aria-label="节点流量记录重置待确认">
      <Alert type="warning" showIcon icon={<AlertTriangle size={18} />} title="节点流量记录已重置，需要确认" description={<div className="min-w-0 space-y-3">
        <p>检测到节点统计从零重新开始（例如重装容器或清理了节点数据）。确认后会继续累计新流量，同时保留此前历史统计。</p>
        {showDetails && pending && <>
          <dl className="grid gap-2 text-xs sm:grid-cols-3">
            <div><dt className="text-muted-foreground">原记录 ID</dt><dd><code className="wrap-anywhere">{pending.previous_ledger_id}</code></dd></div>
            <div><dt className="text-muted-foreground">新记录 ID</dt><dd><code className="wrap-anywhere">{pending.new_ledger_id}</code></dd></div>
            <div><dt className="text-muted-foreground">发现时间</dt><dd>{formatTime(pending.detected_at, true)}</dd></div>
          </dl>
          <AntButton disabled={!!readError || replace.isPending} onClick={() => {
            replace.reset()
            setIntent({ snapshot: pending, key: generateIdempotencyKey() })
          }}>核对并确认续记</AntButton>
        </>}
        {!showDetails && <AntButton onClick={onViewStatus}>前往运行状态确认</AntButton>}
      </div>} />
    </section>}
    {replace.data && <Alert type="success" role="status" showIcon title="已确认新流量记录" description="原有历史流量已保留，后续将继续累加新统计数据。" />}
    <Dialog open={!!intent} onOpenChange={open => { if (!open && !replace.isPending) setIntent(null) }}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>确认续记「{node.name}」的流量统计？</DialogTitle>
          <DialogDescription>原有历史流量会完整保留，确认后主控将采纳新的节点计数继续累加。</DialogDescription>
        </DialogHeader>
        {intent && <dl className="text-xs">
          <KeyValue label="原记录 ID"><code className="wrap-anywhere">{intent.snapshot.previous_ledger_id}</code></KeyValue>
          <KeyValue label="新记录 ID"><code className="wrap-anywhere">{intent.snapshot.new_ledger_id}</code></KeyValue>
        </dl>}
        {stale && <p role="alert" className="field-error">统计记录状态已变化，请关闭后重新核对。</p>}
        {replace.error && <p role="alert" className="field-error">{replace.error.message}</p>}
        <DialogFooter>
          <Button variant="outline" disabled={replace.isPending} onClick={() => setIntent(null)}>取消</Button>
          <Button disabled={!intent || stale || replace.isPending} onClick={() => { if (intent && !stale && !replace.isPending) replace.mutate(intent) }}>
            {replace.isPending ? '正在确认…' : '确认续记历史流量'}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  </div>
}
