import type { Schema } from '@/api/types'
import { toast } from './toast'

export function probeSummary(probe: Schema['NodeEndpointProbe']) {
  const tcp = probe.entries.filter(e => e.transport === 'tcp')
  const reachable = tcp.filter(e => e.reachable && e.status === 'ok').length
  const skipped = probe.entries.length - tcp.length
  return { reachable, measured: tcp.length, skipped }
}

export function reportProbe(probe: Schema['NodeEndpointProbe']) {
  const { reachable, measured, skipped } = probeSummary(probe)
  if (!measured) {
    if (skipped) toast.info(`当前仅有 ${skipped} 个 UDP 入口（跳过 TCP 测速）`)
    else toast.warning('未发现可测速的代理入口，请先读取协议配置并核对节点公网地址')
    return
  }
  const message = `入口延迟巡检完成：${reachable}/${measured} 个 TCP 入口可达${skipped ? ` · ${skipped} 个 UDP 未测速` : ''}`
  if (reachable === measured) toast.success(message)
  else toast.warning(message)
}
