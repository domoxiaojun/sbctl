import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Collapse } from 'antd'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { formatBytes, formatRate, formatTime } from '@/lib/format'
import { DataState, FilterSelect, KeyValue } from './common'

type Report = Schema['HostInterfaceReport']
const states: Record<Report['state'], string> = { unavailable: '尚未收到网卡采样', baseline: '已建立基线，等待下一次采样', fresh: '采样新鲜', stale: '采样已过期', gap: '采样中断，等待连续读数', inactive: '历史接口，已停止上报' }
const gaps: Record<NonNullable<Report['last_gap_reason']>, string> = { interface_changed: '采集接口切换', boot_changed: '主机重启', interface_replaced: '网卡身份变化', counter_reset: '计数器回退', sample_gap: '采样间隔过长' }
const coverageLabels = { complete: '完整', partial: '部分覆盖', unavailable: '无有效区间' }
const bytes = (value: string | null) => value == null ? '未知' : formatBytes(value)

export function NodeInterfaceTraffic({ nodeId, cycleTimezone, active = true }: { nodeId: string; cycleTimezone?: string; active?: boolean }) {
  const [selected, setSelected] = useState('')
  const query = useQuery({ queryKey: ['host-interface', nodeId, selected], queryFn: ({ signal }) => api.hostInterface(nodeId, selected || undefined, signal), enabled: active, staleTime: 10_000, refetchInterval: 15_000 })
  const data = query.data
  const tzLabel = cycleTimezone || 'Asia/Singapore'
  return <section className="panel p-4 sm:p-5 space-y-4" aria-label="VPS 网卡计量">
    <header><h2>VPS 网卡计量</h2><p className="text-sm text-muted-foreground mt-1">按 Linux 接口收发计数差值记录，包含该接口承载的其他服务流量。供应商账单可另行核对。</p></header>
    {query.isPending || (!data && query.error) ? <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} /> : data && <>
      <div className="flex flex-wrap justify-between items-center gap-2"><p className="text-sm">{data.selected_interface && <strong className="font-mono mr-2">{data.selected_interface}</strong>}{states[data.state]}</p>
        {data.interfaces.length > 1 && <FilterSelect label="查看 VPS 网卡" value={selected || '@active'} onChange={v => setSelected(v === '@active' ? '' : v)} options={[{ value: '@active', label: '当前上报接口' }, ...data.interfaces.map(name => ({ value: name, label: name }))]} />}</div>
      {!data.selected_interface ? <p className="text-xs text-muted-foreground">在配套节点的 Compose 中指定 <code>SBCTL_TRAFFIC_INTERFACE</code> 可启用。留空或节点尚未上报时，网卡用量未知。</p> : <>
        <div className="grid gap-x-8 gap-y-2 md:grid-cols-2"><dl><KeyValue label="接收速率 RX">{data.state === 'fresh' && data.rx_bps != null ? formatRate(data.rx_bps) : '未知'}</KeyValue><KeyValue label="发送速率 TX">{data.state === 'fresh' && data.tx_bps != null ? formatRate(data.tx_bps) : '未知'}</KeyValue><KeyValue label="已观测接收 / 发送">{bytes(data.observed_rx_bytes)} / {bytes(data.observed_tx_bytes)}</KeyValue><KeyValue label="最近网卡采样">{formatTime(data.sampled_at, true)}</KeyValue></dl>
          <dl><KeyValue label={`账期（${tzLabel}）`}>{data.cycle_from} 至 {data.cycle_to}</KeyValue><KeyValue label="本期接收 RX">{data.cycle_coverage === 'partial' && data.cycle_rx_bytes != null && '至少 '}{bytes(data.cycle_rx_bytes)}</KeyValue><KeyValue label="本期发送 TX">{data.cycle_coverage === 'partial' && data.cycle_tx_bytes != null && '至少 '}{bytes(data.cycle_tx_bytes)}</KeyValue><KeyValue label="本期采样覆盖">{coverageLabels[data.cycle_coverage]} · 已覆盖 {Math.floor(data.cycle_covered_seconds / 60).toLocaleString()} / {Math.floor(data.cycle_elapsed_seconds / 60).toLocaleString()} 分钟</KeyValue></dl></div>
        {data.gap_count > 0 && <p className="text-sm text-muted-foreground">历史缺口 {data.gap_count} 次。最近一次 {formatTime(data.last_gap_at, true)}{data.last_gap_reason && ` · ${gaps[data.last_gap_reason]}`}。</p>}
        <Collapse
          size="small"
          items={[{
            key: 'daily-interface',
            label: '查看账期每日网卡记录',
            children: (
              <div className="max-h-64 overflow-auto">
                {data.days.length ? (
                  <table className="w-full text-left text-xs">
                    <thead><tr><th>日期</th><th>接收 RX</th><th>发送 TX</th><th>覆盖分钟</th><th>缺口</th></tr></thead>
                    <tbody>{data.days.map(day => <tr key={day.day} className="border-t"><td className="py-2">{day.day}</td><td>{bytes(day.rx_bytes)}</td><td>{bytes(day.tx_bytes)}</td><td>{Math.floor(day.covered_seconds / 60)}</td><td>{day.gap_count}</td></tr>)}</tbody>
                  </table>
                ) : (
                  <p className="text-xs text-muted-foreground">本期暂无可归属到具体日期的网卡记录。</p>
                )}
                {data.days.some(d => d.boundary_rx_bytes != null || d.boundary_tx_bytes != null) && (
                  <p className="mt-2 text-xs text-muted-foreground">存在跨日采样，跨日差值保留在观测累计中，单日表仅显示可归属的差值。</p>
                )}
              </div>
            ),
          }]}
        />
      </>}
    </>}
  </section>
}
