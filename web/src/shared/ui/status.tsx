import { IconAlerts, IconPulse } from '@/shared/ui/icons'
import { useI18n } from '@/shared/lib/i18n'
import { cn } from '@/shared/lib/utils'
import type { Quality } from '@/api/types'

export function StatusBadge({ status }: { status: string }) {
  const { m } = useI18n()
  const good = ['online', 'active', 'on', 'completed', 'verified', 'published', 'resolved', 'ok'].includes(status)
  const bad = ['offline', 'failed', 'unreachable', 'revoke_blocked', 'expired', 'error'].includes(status)
  const quiet = ['disabled', 'off', 'revoked', 'acknowledged', 'paused', 'udp_skipped'].includes(status)
  const tone = good ? 'ok' : bad ? 'error' : quiet ? 'idle' : 'warn'
  const label = (m.status as Record<string, string>)[status] ?? status
  return (
    <span
      className={cn(
        'status-badge inline-flex h-6 items-center gap-1.5 rounded-full px-2.5 text-xs font-medium whitespace-nowrap ring-1 ring-inset',
        good
          ? 'bg-success/12 text-success ring-success/25'
          : bad
            ? 'bg-destructive/12 text-destructive ring-destructive/25'
            : quiet
              ? 'bg-muted/80 text-muted-foreground ring-border/70'
              : 'bg-warning/12 text-warning ring-warning/25',
      )}
    >
      <span className="status-dot" data-tone={tone} />
      <span>{label}</span>
    </span>
  )
}

export function DataFreshness({ quality, compact = false }: { quality: Quality; compact?: boolean }) {
  return (
    <div className="flex flex-wrap items-center gap-2 text-xs">
      <span className={cn('inline-flex items-center gap-1.5', quality.freshness === 'current' ? 'text-muted-foreground' : 'text-warning')}>
        <IconPulse size={13} />
        {quality.freshness === 'current' ? '实时' : quality.freshness === 'stale' ? '更新超时' : '暂无数据'}
      </span>
      {quality.integrity_state !== 'ok' && <span className="text-destructive">计数异常</span>}
      {quality.has_historical_gap && (
        <span className="text-warning inline-flex items-center gap-1">
          <IconAlerts size={13} />
          {compact ? '有缺口' : `历史有 ${quality.gap_count} 处缺口`}
        </span>
      )}
    </div>
  )
}
