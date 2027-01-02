import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Collapse } from 'antd'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { formatBytes, formatRate, formatTime } from '@/shared/lib/format'
import { DataState, FilterSelect } from '@/shared/ui/common'

type Report = Schema['HostInterfaceReport']
const states: Record<Report['state'], string> = { unavailable: '暂无数据', baseline: '初始化中', fresh: '正常', stale: '更新超时', gap: '统计中断', inactive: '已停用' }
const gaps: Record<NonNullable<Report['last_gap_reason']>, string> = { interface_changed: '网卡变更', boot_changed: '服务器重启', interface_replaced: '网卡重置', counter_reset: '计数归零', sample_gap: '上报中断' }
const coverageLabels = { complete: '完整', partial: '部分', unavailable: '暂无' }
const bytes = (value: string | null) => value == null ? '未知' : formatBytes(value)

export function NodeInterfaceTraffic({ nodeId, cycleTimezone, active = true }: { nodeId: string; cycleTimezone?: string; active?: boolean }) {
  const [selectedState, setSelectedState] = useState<{ nodeId: string; iface: string }>({ nodeId, iface: '' })
  const selected = selectedState.nodeId === nodeId ? selectedState.iface : ''
  const query = useQuery({ queryKey: ['host-interface', nodeId, selected], queryFn: ({ signal }) => api.hostInterface(nodeId, selected || undefined, signal), enabled: active, staleTime: 10_000, refetchInterval: 15_000 })
  const data = query.data
  const tzLabel = cycleTimezone || 'Asia/Singapore'
  return <section className="panel h-full flex flex-col p-4 sm:p-5 space-y-3.5" aria-label="VPS 网卡计量">
    <header>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2>网卡流量</h2>
        {data?.selected_interface && (
          <span className="text-xs text-muted-foreground">
            <strong className="font-mono text-foreground mr-1.5">{data.selected_interface}</strong>
            {states[data.state]}
          </span>
        )}
      </div>
      <p className="text-xs text-muted-foreground mt-1">按宿主机网卡统计，包含该网卡上的其他服务流量。</p>
    </header>
    {query.isPending || (!data && query.error) ? <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} /> : data && <>
      {data.interfaces.length > 1 && (
        <div className="flex justify-end">
          <FilterSelect label="查看 VPS 网卡" value={selected || '@active'} onChange={v => setSelectedState({ nodeId, iface: v === '@active' ? '' : v })} options={[{ value: '@active', label: '当前上报接口' }, ...data.interfaces.map(name => ({ value: name, label: name }))]} />
        </div>
      )}
      {!data.selected_interface ? <p className="text-xs text-muted-foreground">在配套节点的 Compose 中指定 <code>SBCTL_TRAFFIC_INTERFACE</code> 可启用。留空或节点尚未上报时，网卡用量未知。</p> : <>
        <div className="grid gap-2 sm:grid-cols-2 text-xs">
          <div className="rounded-lg bg-muted/25 px-3 py-2 min-w-0">
            <div className="text-[11px] text-muted-foreground">实时速率 RX / TX</div>
            <div className="mt-0.5 font-medium text-foreground tabular-nums whitespace-nowrap">
              {data.state === 'fresh' && data.rx_bps != null && data.tx_bps != null
                ? `↓ ${formatRate(data.rx_bps)} · ↑ ${formatRate(data.tx_bps)}`
                : '未知'}
            </div>
          </div>
          <div className="rounded-lg bg-muted/25 px-3 py-2 min-w-0">
            <div className="text-[11px] text-muted-foreground">{`账期（${tzLabel}）`}</div>
            <div className="mt-0.5 font-medium text-foreground tabular-nums whitespace-nowrap">
              {`${data.cycle_from} ~ ${data.cycle_to}`}
            </div>
          </div>
          <div className="rounded-lg bg-muted/25 px-3 py-2 min-w-0">
            <div className="text-[11px] text-muted-foreground">本期接收 RX / 发送 TX</div>
            <div className="mt-0.5 font-medium text-foreground tabular-nums">
              {`${data.cycle_coverage === 'partial' && data.cycle_rx_bytes != null ? '≥' : ''}${bytes(data.cycle_rx_bytes)} / ${data.cycle_coverage === 'partial' && data.cycle_tx_bytes != null ? '≥' : ''}${bytes(data.cycle_tx_bytes)}`}
            </div>
          </div>
          <div className="rounded-lg bg-muted/25 px-3 py-2 min-w-0">
            <div className="text-[11px] text-muted-foreground">累计 RX / TX</div>
            <div className="mt-0.5 font-medium text-foreground tabular-nums">
              {`${bytes(data.observed_rx_bytes)} / ${bytes(data.observed_tx_bytes)}`}
            </div>
          </div>
          <div className="rounded-lg bg-muted/25 px-3 py-2 min-w-0 sm:col-span-2 flex flex-wrap items-center justify-between gap-2">
            <span className="text-muted-foreground tabular-nums">
              {`记录完整度：${coverageLabels[data.cycle_coverage]}（${Math.floor(data.cycle_covered_seconds / 60).toLocaleString()} / ${Math.floor(data.cycle_elapsed_seconds / 60).toLocaleString()} 分钟）`}
            </span>
            <span className="text-muted-foreground tabular-nums">
              {`更新于 ${formatTime(data.sampled_at, true)}`}
            </span>
          </div>
        </div>
        {data.gap_count > 0 && <p className="text-xs text-muted-foreground">历史缺口 {data.gap_count} 次。最近一次 {formatTime(data.last_gap_at, true)}{data.last_gap_reason && ` · ${gaps[data.last_gap_reason]}`}。</p>}
        <div className="mt-auto">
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
                      <tbody>{data.days.map(day => <tr key={day.day} className="border-t"><td className="py-2 whitespace-nowrap tabular-nums">{day.day}</td><td className="tabular-nums">{bytes(day.rx_bytes)}</td><td className="tabular-nums">{bytes(day.tx_bytes)}</td><td className="tabular-nums">{Math.floor(day.covered_seconds / 60)}</td><td className="tabular-nums">{day.gap_count}</td></tr>)}</tbody>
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
        </div>
      </>}
    </>}
  </section>
}
