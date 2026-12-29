import { IPHint } from './ip-location'
import { Tooltip } from 'antd'
import type { Schema } from '@/api/types'
import { formatTime } from '@/lib/format'
import { cn } from '@/lib/utils'

type Probe = Schema['NodeEndpointProbe']
type ProbeEntry = Schema['NodeEndpointProbeEntry']
type Tone = 'good' | 'warn' | 'bad' | 'neutral'

function latencyTone(ms: number): Tone {
  if (ms < 350) return 'good'
  if (ms < 600) return 'warn'
  return 'bad'
}

function LatencyPill({ tone, children }: { tone: Tone; children: React.ReactNode }) {
  return (
    <span
      className={cn(
        'inline-flex h-6 shrink-0 items-center rounded-md border px-2 text-xs font-normal leading-none tabular-nums whitespace-nowrap',
        tone === 'good' && 'border-success/25 bg-success/8 text-success',
        tone === 'warn' && 'border-warning/25 bg-warning/8 text-warning',
        tone === 'bad' && 'border-destructive/25 bg-destructive/8 text-destructive',
        tone === 'neutral' && 'border-border bg-muted text-muted-foreground',
      )}
    >
      {children}
    </span>
  )
}

export function EndpointLatencyBadge({ entry, checkedAt }: { entry?: ProbeEntry; checkedAt?: string }) {
  if (!entry) return null
  if (entry.status === 'udp_skipped') {
    return (
      <Tooltip title={<>{`${entry.server}:${entry.port} 为 UDP 协议，主控不做 TCP 探活${checkedAt ? ` · 检测于 ${formatTime(checkedAt, true)}` : ''}`}<IPHint value={entry.server} /></>}>
        <span><LatencyPill tone="neutral">UDP 未测速</LatencyPill></span>
      </Tooltip>
    )
  }
  if (entry.status === 'ok' && entry.reachable && entry.latency_ms !== null) {
    const detail = [
      `主控 → ${entry.server}:${entry.port}`,
      `TCP 连通耗时 ${entry.latency_ms} ms`,
      entry.tls_days_remaining !== undefined ? `TLS 剩余 ${entry.tls_days_remaining} 天` : '',
      checkedAt ? `检测于 ${formatTime(checkedAt, true)}` : '',
    ].filter(Boolean).join(' · ')
    return (
      <Tooltip title={<>{detail}<IPHint value={entry.server} /></>}>
        <span><LatencyPill tone={latencyTone(entry.latency_ms)}>{entry.latency_ms} ms</LatencyPill></span>
      </Tooltip>
    )
  }
  const detail = [
    `主控 → ${entry.server}:${entry.port}`,
    entry.error || '连接失败',
    checkedAt ? `检测于 ${formatTime(checkedAt, true)}` : '',
  ].filter(Boolean).join(' · ')
  return (
    <Tooltip title={<>{detail}<IPHint value={entry.server} /></>}>
      <span><LatencyPill tone="bad">不可达</LatencyPill></span>
    </Tooltip>
  )
}

export function NodeLatencySummaryBadge({ probe }: { probe?: Probe | null }) {
  if (!probe || !probe.entries?.length) return null
  const reachable = probe.entries.filter(e => e.status === 'ok' && e.reachable && e.latency_ms !== null)
  const unreachable = probe.entries.filter(e => e.status === 'error' || (e.status !== 'udp_skipped' && !e.reachable))
  const udpOnly = probe.entries.filter(e => e.status === 'udp_skipped')

  const tooltipText = [
    `主控侧最近巡检：${formatTime(probe.checked_at, true)}`,
    ...probe.entries.map(e => {
      if (e.status === 'ok' && e.reachable && e.latency_ms !== null) return `${e.tag} (${e.protocol.toUpperCase()}): ${e.latency_ms} ms`
      if (e.status === 'udp_skipped') return `${e.tag} (${e.protocol.toUpperCase()}): UDP 未测速`
      return `${e.tag} (${e.protocol.toUpperCase()}): 不可达 (${e.error || '失败'})`
    }),
  ].join('\n')

  if (reachable.length > 0) {
    const minMs = Math.min(...reachable.map(e => e.latency_ms ?? 0))
    const tone: Tone = unreachable.length > 0 ? 'warn' : latencyTone(minMs)
    return (
      <Tooltip title={<span className="whitespace-pre-line text-xs">{tooltipText}</span>}>
        <span>
          <LatencyPill tone={tone}>
            {minMs} ms{unreachable.length > 0 ? ` · ${unreachable.length} 异常` : ''}
          </LatencyPill>
        </span>
      </Tooltip>
    )
  }
  if (unreachable.length > 0) {
    return (
      <Tooltip title={<span className="whitespace-pre-line text-xs">{tooltipText}</span>}>
        <span><LatencyPill tone="bad">不可达 ({unreachable.length})</LatencyPill></span>
      </Tooltip>
    )
  }
  if (udpOnly.length > 0) {
    return (
      <Tooltip title={<span className="whitespace-pre-line text-xs">{tooltipText}</span>}>
        <span><LatencyPill tone="neutral">UDP 未测速 ({udpOnly.length})</LatencyPill></span>
      </Tooltip>
    )
  }
  return null
}
