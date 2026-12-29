import { Progress } from 'antd'
import { ArrowRight, Check, CircleAlert, Clock3, CloudUpload, KeyRound, ShieldCheck, ShieldOff, Unplug, UserPlus, Users } from 'lucide-react'
import { Link } from '@tanstack/react-router'
import type { Filters, Operation } from '@/api/types'
import { StatusBadge } from './status'
import { formatTime, operationNames } from '@/lib/format'

const icons = { create_user: UserPlus, batch_create_users: Users, disable_user: ShieldOff, enable_user: ShieldCheck, update_grants: ShieldCheck, rotate_credentials: KeyRound, publish: CloudUpload } as const

export function OperationProgress({ operation, detailed = false, search }: {
  operation: Operation
  detailed?: boolean
  search?: Pick<Filters, 'q' | 'status' | 'page' | 'page_size'>
}) {
  const total = operation.targets.length
  const verified = operation.targets.filter(target => target.state === 'verified').length
  const unreachable = operation.targets.filter(target => target.state === 'unreachable').length
  const ActionIcon = icons[operation.kind] ?? Clock3
  const done = total > 0 && verified === total
  const verification = total ? `${verified}/${total} 个节点已验证` : '暂无节点回执'
  const strokeColor = done ? 'var(--success)' : operation.state === 'failed' ? 'var(--destructive)' : 'var(--primary)'

  if (!detailed) return <article className="border-b px-4 py-3 last:border-b-0 sm:px-5">
    <div className="flex min-w-0 items-start gap-2.5">
      <span className="mt-0.5 inline-grid size-8 shrink-0 place-items-center rounded-md bg-muted text-muted-foreground"><ActionIcon size={16} aria-hidden /></span>
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <Link to="/operations/$operationId" params={{ operationId: operation.id }} search={search ?? {}} className="group inline-flex min-w-0 flex-1 items-start gap-1.5 font-medium hover:text-primary">
            <span className="min-w-0 flex-1 break-words">{operationNames[operation.kind] ?? '操作'} · {operation.subject}</span>
            <ArrowRight size={14} className="mt-1 shrink-0 text-muted-foreground group-hover:text-primary" />
          </Link>
          <StatusBadge status={operation.state} />
        </div>
        <div className="mt-1 flex flex-wrap gap-x-3 gap-y-1 text-xs leading-5 text-muted-foreground">
          <time dateTime={operation.created_at}>{formatTime(operation.created_at)}</time>
          <span className="tabular-nums">{verification}</span>
          {unreachable > 0 && <span className="text-warning">{unreachable} 个待恢复</span>}
        </div>
      </div>
    </div>
  </article>

  return <>
    <div className="grid gap-px border-b bg-border md:grid-cols-2">
      <section className="min-w-0 bg-card p-4 sm:p-5" aria-label="节点验证">
        <h2 className="mb-1">节点验证</h2>
        <p className="text-sm text-muted-foreground">{verification}{unreachable > 0 && <span className="text-warning"> · {unreachable} 个待恢复</span>}</p>
        {total > 0 && <Progress size={['100%', 5]} status="normal" strokeColor={strokeColor} showInfo={false} percent={100 * verified / total} aria-label="节点验证进度" />}
      </section>
      <section className="flex min-w-0 items-start justify-between gap-3 bg-card p-4 sm:p-5" aria-label="订阅状态">
        <div><h2 className="mb-1">订阅状态</h2><p className="text-sm text-muted-foreground">{operation.subscription_state === 'revoked'
            ? (verified < total ? '下载已停止，部分节点的凭据撤销尚未确认。' : '下载已停止，请核对节点回执。')
            : '节点验证通过后自动更新订阅。'}</p></div>
        <StatusBadge status={operation.subscription_state} />
      </section>
    </div>
    <section className="px-4 py-4 sm:px-5" aria-labelledby="target-results">
      <h2 id="target-results">节点回执</h2>
      <p className="mt-1 text-xs text-muted-foreground">各节点独立下发并校验，关闭页面不会中断执行。</p>
      {total === 0 ? <p className="mt-4 text-sm text-muted-foreground">这次操作没有记录节点回执。</p> : <ul className="mt-2 divide-y">
        {operation.targets.map(target => {
          const Icon = target.state === 'verified' ? Check : target.state === 'unreachable' ? Unplug : (target.state === 'failed' || target.state === 'revoke_blocked') ? CircleAlert : Clock3
          return <li key={target.node_id} className="flex items-start gap-3 py-3">
            <span className={target.state === 'verified' ? 'mt-1 shrink-0 text-success' : 'mt-1 shrink-0 text-muted-foreground'}><Icon aria-hidden size={16} /></span>
            <div className="min-w-0 flex-1">
              <Link to="/nodes/$nodeId" params={{ nodeId: target.node_id }} search={{}} className="break-words font-medium hover:text-primary">{target.name}</Link>
              {target.message && <p className="mt-1 break-words text-xs text-muted-foreground">{target.message}</p>}
            </div>
            <StatusBadge status={target.state} />
          </li>
        })}
      </ul>}
    </section>
  </>
}
