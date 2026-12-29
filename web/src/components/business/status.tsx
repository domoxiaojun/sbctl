import { AlertCircle, Radio } from 'lucide-react'
import { Badge } from '@/components/ui/badge'
import { cn } from '@/lib/utils'
import type { Quality } from '@/api/types'
const labels: Record<string, string> = { online: '在线', degraded: '需关注', offline: '离线', unregistered: '待登记', paused: '已暂停', active: '已启用', disabled: '已禁用', provisioning: '配置中', queued: '排队中', running: '执行中', partial: '部分完成', completed: '已完成', failed: '失败', superseded: '已被新操作替代', revoke_blocked: '权限撤销失败', verified: '已生效', applied: '已下发', unreachable: '待恢复', pending: '待发布', published: '已发布', revoked: '已失效', revoke_pending: '作废中', open: '待处理', acknowledged: '已确认', resolved: '已恢复', ok: '正常', expiring: '即将到期', expired: '已过期', error: '异常', udp_skipped: 'UDP 跳过' }
export function StatusBadge({ status }: { status: string }) {
  const good = ['online', 'active', 'completed', 'verified', 'published', 'resolved', 'ok'].includes(status)
  const bad = ['offline', 'failed', 'unreachable', 'revoke_blocked', 'expired', 'error'].includes(status)
  const quiet = ['disabled', 'revoked', 'acknowledged', 'paused', 'udp_skipped'].includes(status)
  const pulse = ['online', 'running', 'provisioning', 'pending'].includes(status)
  return <Badge variant="outline" className={cn('status-badge h-6 px-2.5 font-medium', good ? 'border-success/25 bg-success/10 text-success' : bad ? 'border-destructive/25 bg-destructive/10 text-destructive' : quiet ? 'border-border bg-muted/80 text-muted-foreground' : 'border-warning/25 bg-warning/10 text-warning')}>
    <span className="status-dot" data-pulse={pulse || undefined} aria-hidden="true" />
    {labels[status] ?? status}
  </Badge>
}
export function DataFreshness({ quality, compact = false }: { quality: Quality; compact?: boolean }) {
  return <div className="flex flex-wrap items-center gap-2 text-xs">
    <span className={cn('inline-flex items-center gap-1.5', quality.freshness === 'current' ? 'text-muted-foreground' : 'text-warning')}><Radio size={13} />{quality.freshness === 'current' ? '数据当前' : quality.freshness === 'stale' ? '采样已过期' : '新鲜度未知'}</span>
    {quality.integrity_state !== 'ok' && <span className="text-destructive">计数异常</span>}
    {quality.has_historical_gap && <span className="text-warning inline-flex items-center gap-1"><AlertCircle size={13} />{compact ? '有缺口' : `历史有 ${quality.gap_count} 处缺口`}</span>}
  </div>
}
