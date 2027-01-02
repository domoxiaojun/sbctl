import type { ReactNode } from 'react'
import { Link } from '@tanstack/react-router'
import { IconArrowRight, IconChevronDown } from '@/shared/ui/icons'
import type { Operation, Schema } from '@/api/types'
import { formatTime, operationNames } from '@/shared/lib/format'
import { knownCount, pendingRevocations, restorePoint, restorePointHours, syncConcern } from '@/shared/lib/operations-attention'

function TaskGroup({ label, note, urgent, children }: { label: string; note: string; urgent?: boolean; children: ReactNode }) {
  return <li>
    <details className="group">
      <summary className="flex min-h-11 cursor-pointer list-none items-center justify-between gap-2 rounded-lg px-2 -mx-2 py-2 text-sm transition-colors hover:bg-muted/45 [&::-webkit-details-marker]:hidden">
        <span className="min-w-0"><strong className={urgent ? 'atlas-severity-high' : 'atlas-severity-medium'}>{label}</strong>
          <span className="block text-xs atlas-dim">{note}</span></span>
        <IconChevronDown size={13} className="shrink-0 atlas-dim transition-transform group-open:rotate-180" />
      </summary>
      <div className="mb-2 mt-1 pl-3 border-l-2 border-[var(--soft-border)]">{children}</div>
    </details>
  </li>
}

function Line({ title, description }: { title: string; description: string }) {
  return <><span className="min-w-0 wrap-anywhere"><strong>{title}</strong><span className="block text-xs atlas-dim">{description}</span></span>
    <IconArrowRight size={13} className="shrink-0 atlas-dim" /></>
}

export function OverviewTasks({ data, operations, nodes, health, readError }: {
  data: Schema['Overview']
  operations: Operation[]
  nodes?: Schema['NodePage']
  health?: Schema['SystemHealth']
  readError: boolean
}) {
  const asOf = Date.parse(data.as_of)
  const alerts = data.alerts.filter(alert => alert.state === 'open')
  const operational = health?.operational
  const revoke = pendingRevocations(operations)
  const attentionNodes = new Map<string, { id: string; name: string; description: string }>()
  for (const alert of alerts) {
    if (alert.category === 'config_sync' && alert.node_id) {
      attentionNodes.set(alert.node_id, { id: alert.node_id, name: alert.node_id, description: alert.title })
    }
  }
  for (const node of nodes?.items ?? []) {
    const description = syncConcern(node, asOf)
    if (description) attentionNodes.set(node.id, { id: node.id, name: node.name, description })
    else attentionNodes.delete(node.id)
  }
  const sync = [...attentionNodes.values()]
  const certs = [...new Map(alerts.filter(alert => alert.category === 'certificate' && alert.node_id)
    .map(alert => [alert.node_id!, alert] as const)).values()]
  const restore = restorePoint(operational, asOf)
  const revokeTotal = operational?.revoke?.pending
  const showRevoke = revoke.length > 0 || (knownCount(revokeTotal) && revokeTotal > 0)
  const showRestore = !!operational && restore.state !== 'verified'
  const hasTasks = showRevoke || sync.length > 0 || certs.length > 0 || showRestore

  // No extra empty "all clear" tile. The adjacent existing feeds remain
  // the source for recent alerts and work not in these priority groups.
  if (!hasTasks) return null

  return <section aria-labelledby="overview-priority" className="min-w-0 pt-3 pb-2">
    <h3 id="overview-priority" className="atlas-queue-label mb-2">待处理事项</h3>
    {readError && <p className="mb-2 text-xs atlas-dim">部分数据未刷新，仅展示已获取的记录。</p>}
    <ul>
      {showRevoke && <TaskGroup label="权限撤销未完成" urgent
        note={knownCount(revokeTotal) && revokeTotal > 0 ? `${revokeTotal} 项撤销任务待完成` : `${revoke.length} 项操作待处理`}>
        {revoke.slice(0, 3).map(({ operation, pending }) => <Link key={operation.id} to="/operations/$operationId"
          params={{ operationId: operation.id }} search={{ status: operation.state }} className="atlas-attention-link">
          <Line title={`${operationNames[operation.kind] ?? '操作'} · ${operation.subject}`}
            description={pending > 0 ? `${pending} 台节点尚未完成撤销` : '订阅尚未完成停用'} />
        </Link>)}
        <Link to="/operations" search={{}} className="atlas-small-link">查看操作记录<IconArrowRight size={13} /></Link>
      </TaskGroup>}
      {sync.length > 0 && <TaskGroup label="配置同步异常" note={`涉及 ${sync.length} 台节点`}>
        {sync.slice(0, 3).map(node => <Link key={node.id} to="/nodes/$nodeId" params={{ nodeId: node.id }} search={{}} hash="node-sync" className="atlas-attention-link">
          <Line title={node.name} description={node.description} />
        </Link>)}
        {(sync.length > 3 || !!nodes && nodes.total > nodes.items.length) && <Link to="/nodes" search={{ status: 'degraded' }} className="atlas-small-link">
          查看异常节点<IconArrowRight size={13} /></Link>}
      </TaskGroup>}
      {certs.length > 0 && <TaskGroup label="证书需要关注" note={`涉及 ${certs.length} 台节点`} urgent={certs.some(alert => alert.severity === 'high')}>
        {certs.slice(0, 3).map(alert => <Link key={alert.id} to="/nodes/$nodeId" params={{ nodeId: alert.node_id! }} search={{}} hash="node-certificates" className="atlas-attention-link">
          <Line title={alert.node_id!} description={alert.description || '查看该节点的证书状态'} />
        </Link>)}
        {certs.length > 3 && <Link to="/alerts" search={{ status: 'open' }} className="atlas-small-link">查看告警中心<IconArrowRight size={13} /></Link>}
      </TaskGroup>}
      {showRestore && <TaskGroup label="备份尚未验证" note={restore.state === 'old' ? `上次恢复演练已超过 ${restorePointHours} 小时`
        : restore.state === 'unverified' ? '已有备份文件，尚未执行恢复演练' : '暂未执行过恢复演练'}>
        <Link to="/settings" search={{ settings_view: 'backup' }} className="atlas-attention-link">
          <Line title="查看备份与恢复" description={restore.state === 'old' ? `上次演练：${formatTime(restore.backupAt, true)}` : '前往检查备份与恢复状态'} />
        </Link>
      </TaskGroup>}
    </ul>
  </section>
}
