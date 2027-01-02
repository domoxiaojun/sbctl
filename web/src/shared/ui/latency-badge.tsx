import { Tooltip } from 'antd'
import type { Schema } from '@/api/types'
import { addressFamilyLabel, formatHostPort } from '@/shared/lib/firewall-hint'
import { formatTime } from '@/shared/lib/format'
import { cn } from '@/shared/lib/utils'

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
  const target = formatHostPort(entry.server, entry.port)
  const fam = addressFamilyLabel(entry.server)
  const proto = entry.transport === 'udp' ? 'UDP' : 'TCP'
  const stackTag = fam ? `${fam} ${proto}` : proto
  if (entry.status === 'udp_skipped') {
    return (
      <Tooltip title={`${target} (${stackTag}) 为混淆 QUIC/UDP 入口，已跳过测速${checkedAt ? ` · 检测于 ${formatTime(checkedAt, true)}` : ''}`}>
        <span><LatencyPill tone="neutral">UDP</LatencyPill></span>
      </Tooltip>
    )
  }
  if (entry.status === 'ok' && entry.reachable && entry.latency_ms !== null) {
    const detail = [
      `主控 → ${target} (${stackTag})`,
      `${proto} 连通耗时 ${entry.latency_ms} ms`,
      entry.tls_days_remaining !== undefined ? `TLS 剩余 ${entry.tls_days_remaining} 天` : '',
      checkedAt ? `检测于 ${formatTime(checkedAt, true)}` : '',
    ].filter(Boolean).join(' · ')
    return (
      <Tooltip title={detail}>
        <span><LatencyPill tone={latencyTone(entry.latency_ms)}>{entry.latency_ms} ms</LatencyPill></span>
      </Tooltip>
    )
  }
  const detail = [
    `主控 → ${target} (${stackTag})`,
    entry.error || '连接失败',
    '请核对 VPS 防火墙放行或节点公网地址',
    checkedAt ? `检测于 ${formatTime(checkedAt, true)}` : '',
  ].filter(Boolean).join(' · ')
  return (
    <Tooltip title={detail}>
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
      const target = formatHostPort(e.server, e.port)
      const fam = addressFamilyLabel(e.server)
      const addrDesc = fam && fam !== '域名' ? `${target} (${fam})` : target
      if (e.status === 'ok' && e.reachable && e.latency_ms !== null) return `${e.tag} (${e.protocol.toUpperCase()} · ${addrDesc}): ${e.latency_ms} ms`
      if (e.status === 'udp_skipped') return `${e.tag} (${e.protocol.toUpperCase()} · ${addrDesc}): UDP`
      return `${e.tag} (${e.protocol.toUpperCase()} · ${addrDesc}): 不可达 (${e.error || '失败'})`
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
        <span><LatencyPill tone="neutral">UDP ({udpOnly.length})</LatencyPill></span>
      </Tooltip>
    )
  }
  return null
}
