import type { Schema } from '@/api/types'
import { Info, MapPin, ShieldAlert, User } from '@/shared/ui/icons'
import { averageBytes, resolveUserDisplay, TRAFFIC_DIRECTION_HINT, type Dimension } from '@/shared/lib/connection-analysis'
import { exactBytes, formatBytes } from '@/shared/lib/format'
import type { TrafficFilters } from '@/shared/lib/traffic'
import type { InsightTab } from './connection-insights-panel'

export function ConnectionKpiStrip({
  report,
  insights,
  search,
  dimension,
  totalBig,
  downloadPct,
  uploadPct,
  ipv6Pct,
  anomalyTotal,
  fallbackUniqueSourceIps,
  userNames,
  uniqueUsersCount,
  singleAttributedUser,
  onOpenUsersRank,
  onOpenRegions,
  onOpenFullSourceIps,
  onToggleUploadHeavy,
  onChange,
}: {
  report: Schema['TrafficConnectionReport']
  insights?: Schema['TrafficConnectionReport']['audit_insights']
  search: TrafficFilters
  dimension: Dimension
  totalBig: bigint
  downloadPct: number
  uploadPct: number
  ipv6Pct: number
  anomalyTotal: number
  fallbackUniqueSourceIps: number
  userNames: ReadonlyMap<string, string>
  uniqueUsersCount: number
  singleAttributedUser?: Schema['TrafficConnectionSummary']
  onOpenUsersRank: () => void
  onOpenRegions: () => void
  onOpenFullSourceIps: () => void
  onToggleUploadHeavy: () => void
  onChange: (next: TrafficFilters) => void
}) {
  return (
    <div className="grid grid-cols-2 gap-2.5 sm:gap-3 lg:grid-cols-4" aria-label="已结束连接汇总">
      <div className="kpi-tile px-3 py-2.5 sm:px-4 sm:py-3" data-accent="primary" title={TRAFFIC_DIRECTION_HINT}>
        <div className="flex items-center justify-between gap-1 text-xs text-muted-foreground">
          <span className="inline-flex items-center gap-1 truncate">
            <span className="truncate">总流量</span>
            <Info size={11} className="shrink-0 opacity-65" aria-hidden />
          </span>
          <span className="hidden shrink-0 text-[11px] tabular-nums sm:inline">↓ {downloadPct}% / ↑ {uploadPct}%</span>
        </div>
        <div className="mt-1 text-xl font-bold tracking-tight text-foreground tabular-nums" title={exactBytes(totalBig.toString())}>
          {formatBytes(totalBig.toString())}
        </div>
        <div className="mt-2 flex h-1.5 w-full overflow-hidden rounded-full bg-[var(--track-bg)]" aria-hidden>
          <span style={{ width: `${downloadPct}%`, background: 'var(--chart-1)' }} />
          <span style={{ width: `${uploadPct}%`, background: 'var(--chart-2)' }} />
        </div>
        <div className="mt-1 flex items-center justify-between text-[11px] text-muted-foreground tabular-nums">
          <span title={exactBytes(report.download_bytes ?? '0')}>↓ {formatBytes(report.download_bytes ?? '0')}</span>
          <span title={exactBytes(report.upload_bytes ?? '0')}>↑ {formatBytes(report.upload_bytes ?? '0')}</span>
        </div>
      </div>

      <div className="kpi-tile px-3 py-2.5 sm:px-4 sm:py-3" data-accent="cyan">
        <div className="flex items-center justify-between gap-1 text-xs text-muted-foreground">
          <span className="truncate">连接总数与均值</span>
          {singleAttributedUser ? (
            <button
              type="button"
              onClick={() => onChange({ user_id: singleAttributedUser.name })}
              title={`对应用户：${resolveUserDisplay(singleAttributedUser.name, singleAttributedUser.label, userNames)} (${singleAttributedUser.name})`}
              className="inline-flex max-w-[140px] shrink-0 items-center gap-1 truncate rounded-full bg-primary/12 px-2 py-0 text-xs font-medium text-primary hover:bg-primary/20"
            >
              <User size={10} className="shrink-0" aria-hidden />
              <span className="truncate">{resolveUserDisplay(singleAttributedUser.name, singleAttributedUser.label, userNames)}</span>
            </button>
          ) : uniqueUsersCount > 1 ? (
            <button
              type="button"
              onClick={onOpenUsersRank}
              className="inline-flex shrink-0 items-center gap-0.5 text-xs font-medium text-primary hover:underline tabular-nums"
            >
              <User size={10} aria-hidden />
              <span>{uniqueUsersCount.toLocaleString()} 位用户</span>
            </button>
          ) : report.total > 0 ? (
            <span className="shrink-0 text-xs text-muted-foreground/80">未归属用户</span>
          ) : null}
        </div>
        <div className="mt-1 text-xl font-bold tracking-tight text-foreground tabular-nums">
          {report.total.toLocaleString()}
          <span className="ml-1.5 text-xs font-normal text-muted-foreground">条</span>
        </div>
        <div className="mt-2 text-[11px] text-muted-foreground tabular-nums">
          {`均值 ${report.total > 0 ? formatBytes(averageBytes(totalBig, report.total)) : '—'} / 条`}
        </div>
        {insights && (
          <div className="mt-0.5 text-[11px] text-muted-foreground tabular-nums">
            {`${insights.unique_domains.toLocaleString()} 域名 · ${insights.unique_destination_ips.toLocaleString()} 目标 IP`}
          </div>
        )}
      </div>

      <div className="kpi-tile px-3 py-2.5 sm:px-4 sm:py-3" data-accent="emerald">
        <div className="flex items-center justify-between text-xs text-muted-foreground">
          <span>来源 IP</span>
          {(report.source_ip_regions?.length ?? 0) > 0 ? (
            <button
              type="button"
              onClick={onOpenRegions}
              className="inline-flex items-center gap-0.5 text-[11px] font-medium text-primary tabular-nums hover:underline"
            >
              <MapPin size={10} />
              <span>{report.source_ip_regions!.length} 个地区</span>
            </button>
          ) : (
            <span className="text-[11px] tabular-nums">IPv6 {ipv6Pct}%</span>
          )}
        </div>
        <div className="mt-1 flex items-baseline justify-between gap-2">
          <div className="text-xl font-bold tracking-tight text-foreground tabular-nums">
            {(insights?.unique_source_ips ?? fallbackUniqueSourceIps).toLocaleString()}
            <span className="ml-1.5 text-xs font-normal text-muted-foreground">个独立 IP</span>
          </div>
          {(report.summary.source_ips?.length ?? 0) > 0 && (
            <button
              type="button"
              onClick={() => {
                if (dimension !== 'source_ips') onChange({ conn_dimension: 'source_ips' })
                onOpenFullSourceIps()
              }}
              className="shrink-0 text-[11px] font-medium text-primary hover:underline"
            >
              全量排行 →
            </button>
          )}
        </div>
        <div className="mt-2 flex h-1.5 w-full overflow-hidden rounded-full bg-[var(--track-bg)]" aria-hidden>
          <span style={{ width: `${100 - ipv6Pct}%`, background: 'var(--primary)' }} />
          <span style={{ width: `${ipv6Pct}%`, background: 'var(--chart-2)' }} />
        </div>
        <div className="mt-1 flex items-center justify-between text-[11px] text-muted-foreground tabular-nums">
          <span>TCP {(insights?.tcp_connections ?? 0).toLocaleString()}</span>
          <span>UDP {(insights?.udp_connections ?? 0).toLocaleString()}</span>
        </div>
      </div>

      <div className="kpi-tile px-3 py-2.5 sm:px-4 sm:py-3" data-accent={anomalyTotal > 0 ? 'amber' : 'slate'}>
        <div className="flex items-center justify-between gap-1 text-xs text-muted-foreground">
          <span className="inline-flex min-w-0 items-center gap-1 truncate">
            <ShieldAlert size={12} className={`shrink-0 ${anomalyTotal > 0 ? 'text-amber-500' : 'text-muted-foreground'}`} />
            <span className="truncate">异常与拦截</span>
          </span>
          <span className="shrink-0 whitespace-nowrap text-[11px] tabular-nums">保留 {report.retention_days} 天</span>
        </div>
        <div className="mt-1 text-xl font-bold tracking-tight text-foreground tabular-nums">
          {anomalyTotal.toLocaleString()}
          <span className="ml-1.5 text-xs font-normal text-muted-foreground">
            {anomalyTotal > 0 ? '条需关注' : '无异常命中'}
          </span>
        </div>
        <div className="mt-2 flex flex-wrap items-center gap-x-2.5 gap-y-0.5 text-[11px] tabular-nums">
          <button
            type="button"
            onClick={() => onChange({ conn_outbound_type: search.conn_outbound_type === 'block' ? undefined : 'block' })}
            className="text-muted-foreground hover:text-destructive hover:underline"
          >
            拦截 {(insights?.blocked_connections ?? 0).toLocaleString()}
          </button>
          <button
            type="button"
            onClick={() => onChange({ conn_port_group: search.conn_port_group === 'sensitive' ? undefined : 'sensitive' })}
            className="text-muted-foreground hover:text-destructive hover:underline"
          >
            敏感端口 {(insights?.sensitive_port_connections ?? 0).toLocaleString()}
          </button>
          <button
            type="button"
            onClick={onToggleUploadHeavy}
            className="text-muted-foreground hover:text-amber-500 hover:underline"
          >
            高上传 {(insights?.upload_heavy_connections ?? 0).toLocaleString()}
          </button>
        </div>
      </div>
    </div>
  )
}
export type { InsightTab }
