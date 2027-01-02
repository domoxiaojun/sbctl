import { useState } from 'react'
import { Alert, Button as AntButton, Popover } from 'antd'
import { CalendarDays } from '@/shared/ui/icons'
import { Input } from '@/shared/ui/input'
import { calendarDate, presetDates, trafficViewDateError } from '@/shared/lib/traffic'

const quickPresets = [
  ['today', '今天'],
  ['week', '近 7 天'],
  ['month30', '近 30 天'],
  ['month', '本月'],
  ['all', '全部累计'],
] as const

const allPresets = [
  ['today', '今天'],
  ['yesterday', '昨天'],
  ['week', '近 7 天'],
  ['month30', '近 30 天'],
  ['month', '本月'],
  ['all', '全部累计'],
] as const

export function TrafficDatePicker({ from = '', to = '', mode = 'ledger', onChange }: {
  from?: string
  to?: string
  mode?: 'ledger' | 'connections' | 'managed-users' | 'user-scope'
  onChange: (dates: { from: string; to: string }) => void
}) {
  const [open, setOpen] = useState(false)
  const [draft, setDraft] = useState({ from, to })
  const validationMode = mode === 'user-scope' ? 'managed-users' : mode
  const presetLabel = (key: string, text: string) => mode === 'connections' && key === 'all' ? '近 24 小时' : text
  const visibleQuickPresets = mode === 'user-scope'
    ? quickPresets.filter(([key]) => key !== 'all')
    : quickPresets
  const visibleAllPresets = mode === 'user-scope'
    ? allPresets.filter(([key]) => key !== 'all')
    : allPresets
  const selected = (mode === 'user-scope' && !from && !to)
    ? (['month30', '近 30 天'] as const)
    : visibleAllPresets.find(([key]) => {
      const dates = presetDates(key)
      return dates.from === from && dates.to === to
    })
  const isCustom = !selected && Boolean(from && to)
  const isYesterday = selected?.[0] === 'yesterday'
  const label = selected ? presetLabel(selected[0], selected[1]) : isCustom ? `${from} 至 ${to}` : '自定义'
  const shortCustom = isYesterday ? '昨天' : isCustom ? `${from.slice(5)} ~ ${to.slice(5)}` : '自定义'
  const error = trafficViewDateError(draft.from, draft.to, validationMode)
  const apply = (dates: { from: string; to: string }) => {
    onChange(dates)
    setOpen(false)
  }

  const content = (
    <div className="w-[min(22rem,calc(100vw-3rem))] space-y-3">
      <div>
        <div className="text-sm font-semibold">自定义统计区间</div>
        <div className="mt-0.5 text-xs text-muted-foreground">UTC+8 · 包含结束日期全天{mode !== 'ledger' && ' · 最多 90 天'}</div>
      </div>
      <div className="flex flex-wrap gap-1.5" role="group" aria-label="快捷日期">
        {visibleAllPresets.map(([key, text]) => {
          const active = selected?.[0] === key
          return (
            <AntButton
              key={key}
              size="small"
              type={active ? 'primary' : 'default'}
              ghost={active}
              onClick={() => apply(presetDates(key))}
            >
              {presetLabel(key, text)}
            </AntButton>
          )
        })}
      </div>
      <div className="grid gap-2.5 sm:grid-cols-2">
        <label className="space-y-1 text-xs text-muted-foreground">
          <span>开始日期</span>
          <Input
            type="date"
            aria-label="开始日期"
            className="h-9 min-w-0"
            value={draft.from}
            max={draft.to || calendarDate()}
            onChange={e => setDraft({ ...draft, from: e.target.value })}
          />
        </label>
        <label className="space-y-1 text-xs text-muted-foreground">
          <span>结束日期</span>
          <Input
            type="date"
            aria-label="结束日期"
            className="h-9 min-w-0"
            value={draft.to}
            min={draft.from}
            max={calendarDate()}
            onChange={e => setDraft({ ...draft, to: e.target.value })}
          />
        </label>
      </div>
      {error && <Alert type="error" role="alert" showIcon title={error} />}
      <div className="flex justify-end gap-2 pt-1">
        <AntButton size="small" onClick={() => setOpen(false)}>取消</AntButton>
        <AntButton size="small" type="primary" disabled={!!error || !draft.from || !draft.to} onClick={() => apply(draft)}>应用日期</AntButton>
      </div>
    </div>
  )

  return (
    <div className="flex w-full items-center gap-1.5 sm:w-auto sm:flex-wrap sm:gap-1" role="group" aria-label="日期快捷选择">
      <div className="mobile-scroll-x min-w-0 flex-1 sm:flex-none">
        <div className="inline-flex flex-nowrap items-center gap-0.5 rounded-lg border bg-muted/35 p-0.5">
          {visibleQuickPresets.map(([key, text]) => {
            const active = selected?.[0] === key
            const display = presetLabel(key, text)
            return (
              <button
                key={key}
                type="button"
                aria-pressed={active}
                onClick={() => apply(presetDates(key))}
                className={`h-7 shrink-0 rounded-md px-2.5 text-xs font-medium transition-colors whitespace-nowrap focus-visible:outline-2 focus-visible:outline-ring ${
                  active
                    ? 'bg-background text-primary shadow-xs'
                    : 'text-muted-foreground hover:text-foreground'
                }`}
              >
                {display}
              </button>
            )
          })}
        </div>
      </div>
      <Popover
        trigger="click"
        placement="bottomRight"
        open={open}
        destroyOnHidden
        onOpenChange={next => {
          if (next) setDraft({ from, to })
          setOpen(next)
        }}
        content={content}
      >
        <AntButton
          size="small"
          type={isCustom || isYesterday ? 'primary' : 'default'}
          ghost={isCustom || isYesterday}
          className="!h-8 shrink-0 !rounded-lg !px-2.5 !text-xs"
          aria-label={`选择统计日期：${label}`}
          icon={<CalendarDays size={14} />}
        >
          <span className="truncate">{shortCustom}</span>
        </AntButton>
      </Popover>
    </div>
  )
}
