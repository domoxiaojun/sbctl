import { Tag, Tooltip } from 'antd'
import type { Schema } from '@/api/types'
import { formatTime } from '@/lib/format'

type Probe = Schema['NodeEndpointProbe']
type ProbeEntry = Schema['NodeEndpointProbeEntry']

function latencyTagColor(ms: number): 'success' | 'warning' | 'error' {
  if (ms < 150) return 'success'
  if (ms < 350) return 'warning'
  return 'error'
}

export function EndpointLatencyBadge({ entry, checkedAt }: { entry?: ProbeEntry; checkedAt?: string }) {
  if (!entry) return null
  if (entry.status === 'udp_skipped') {
    return (
      <Tooltip title={`${entry.server}:${entry.port} 为 UDP 协议，主控不做 TCP 延迟探活${checkedAt ? ` · 检测于 ${formatTime(checkedAt, true)}` : ''}`}>
        <Tag color="default" className="!m-0 text-[11px]">UDP</Tag>
      </Tooltip>
    )
  }
  if (entry.status === 'ok' && entry.reachable && entry.latency_ms !== null) {
    const detail = [
      `${entry.server}:${entry.port}`,
      `延迟 ${entry.latency_ms} ms`,
      entry.tls_days_remaining !== undefined ? `TLS 剩余 ${entry.tls_days_remaining} 天` : '',
      checkedAt ? `检测于 ${formatTime(checkedAt, true)}` : '',
    ].filter(Boolean).join(' · ')
    return (
      <Tooltip title={detail}>
        <Tag color={latencyTagColor(entry.latency_ms)} className="!m-0 tabular-nums text-[11px]">
          {entry.latency_ms} ms
        </Tag>
      </Tooltip>
    )
  }
  const detail = [
    `${entry.server}:${entry.port}`,
    entry.error || '连接失败',
    checkedAt ? `检测于 ${formatTime(checkedAt, true)}` : '',
  ].filter(Boolean).join(' · ')
  return (
    <Tooltip title={detail}>
      <Tag color="error" className="!m-0 text-[11px]">不可达</Tag>
    </Tooltip>
  )
}

export function NodeLatencySummaryBadge({ probe }: { probe?: Probe | null }) {
  if (!probe || !probe.entries?.length) return null
  const reachable = probe.entries.filter(e => e.status === 'ok' && e.reachable && e.latency_ms !== null)
  const unreachable = probe.entries.filter(e => e.status === 'error' || (e.status !== 'udp_skipped' && !e.reachable))
  const udpOnly = probe.entries.filter(e => e.status === 'udp_skipped')

  const tooltipText = [
    `最近巡检：${formatTime(probe.checked_at, true)}`,
    ...probe.entries.map(e => {
      if (e.status === 'ok' && e.reachable && e.latency_ms !== null) return `${e.tag} (${e.protocol.toUpperCase()}): ${e.latency_ms} ms`
      if (e.status === 'udp_skipped') return `${e.tag} (${e.protocol.toUpperCase()}): UDP`
      return `${e.tag} (${e.protocol.toUpperCase()}): 不可达 (${e.error || '失败'})`
    }),
  ].join('\n')

  if (reachable.length > 0) {
    const minMs = Math.min(...reachable.map(e => e.latency_ms ?? 0))
    const color = unreachable.length > 0 ? 'warning' : latencyTagColor(minMs)
    return (
      <Tooltip title={<span className="whitespace-pre-line text-xs">{tooltipText}</span>}>
        <Tag color={color} className="!m-0 tabular-nums text-[11px]">
          {minMs} ms{unreachable.length > 0 ? ` · ${unreachable.length} 异常` : ''}
        </Tag>
      </Tooltip>
    )
  }
  if (unreachable.length > 0) {
    return (
      <Tooltip title={<span className="whitespace-pre-line text-xs">{tooltipText}</span>}>
        <Tag color="error" className="!m-0 text-[11px]">
          不可达 ({unreachable.length})
        </Tag>
      </Tooltip>
    )
  }
  if (udpOnly.length > 0) {
    return (
      <Tooltip title={<span className="whitespace-pre-line text-xs">{tooltipText}</span>}>
        <Tag color="default" className="!m-0 text-[11px]">UDP ({udpOnly.length})</Tag>
      </Tooltip>
    )
  }
  return null
}
