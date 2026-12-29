import { useState } from 'react'
import { Alert, Button as AntButton, Popover, Space } from 'antd'
import { CalendarDays, ChevronDown } from 'lucide-react'
import { Input } from '@/components/ui/input'
import { calendarDate, trafficViewDateError, presetDates } from '@/lib/traffic'

const presets = [['all', '全部累计'], ['today', '今天'], ['yesterday', '昨天'], ['week', '近 7 天'], ['last30', '近 30 天'], ['month', '本月']] as const
export function TrafficDatePicker({ from = '', to = '', mode = 'ledger', onChange }: {
  from?: string; to?: string; mode?: 'ledger' | 'connections' | 'managed-users'; onChange: (dates: { from: string; to: string }) => void
}) {
  const [open, setOpen] = useState(false)
  const [draft, setDraft] = useState({ from, to })
  const selected = presets.find(([key]) => { const dates = presetDates(key); return dates.from === from && dates.to === to })
  const presetLabel = (key: string, text: string) => mode === 'connections' && key === 'all' ? '最近 24 小时' : text
  const label = selected ? presetLabel(selected[0], selected[1]) : from && to ? `${from} 至 ${to}` : '选择日期'
  const error = trafficViewDateError(draft.from, draft.to, mode)
  const apply = (dates: { from: string; to: string }) => { onChange(dates); setOpen(false) }

  const content = <div className="w-[min(23rem,calc(100vw-3rem))] space-y-3">
    <div>
      <div className="text-sm font-semibold">选择统计日期</div>
      <div className="mt-0.5 text-xs text-muted-foreground">UTC+8 · 包含结束日期全天{mode !== 'ledger' && ' · 最多 90 天'}</div>
    </div>
    <Space size={[6, 6]} wrap role="group" aria-label="日期快捷选择">
      {presets.map(([key, text]) => {
        const active = selected?.[0] === key
        return <AntButton key={key} size="small" type={active ? 'primary' : 'default'} ghost={active} aria-pressed={active} onClick={() => apply(presetDates(key))}>
          {presetLabel(key, text)}
        </AntButton>
      })}
    </Space>
    <div className="grid gap-3 sm:grid-cols-2">
      <label className="space-y-1.5 text-sm">开始日期<Input type="date" aria-label="开始日期" className="min-h-10 min-w-0" value={draft.from} max={draft.to || calendarDate()} onChange={e => setDraft({ ...draft, from: e.target.value })} /></label>
      <label className="space-y-1.5 text-sm">结束日期<Input type="date" aria-label="结束日期" className="min-h-10 min-w-0" value={draft.to} min={draft.from} max={calendarDate()} onChange={e => setDraft({ ...draft, to: e.target.value })} /></label>
    </div>
    {error && <Alert type="error" role="alert" showIcon title={error} />}
    <div className="flex justify-end gap-2 pt-1">
      <AntButton onClick={() => setOpen(false)}>取消</AntButton>
      <AntButton type="primary" disabled={!!error || !draft.from || !draft.to} onClick={() => apply(draft)}>应用日期</AntButton>
    </div>
  </div>

  return <Popover
    trigger="click"
    placement="bottomRight"
    open={open}
    destroyOnHidden
    onOpenChange={next => { if (next) setDraft({ from, to }); setOpen(next) }}
    content={content}
  >
    <AntButton className="max-w-full" aria-label={`选择统计日期：${label}`} icon={<CalendarDays size={15} />}>
      <span className="truncate">{label}</span>
      <ChevronDown size={14} />
    </AntButton>
  </Popover>
}
