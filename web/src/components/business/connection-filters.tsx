import { useState, type FormEvent } from 'react'
import { Filter } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { type TrafficFilters } from '@/lib/traffic'
import { filterDimensions, type FilterDimension } from '@/lib/connection-analysis'
import { FilterSelect } from './common'

export function ConnectionFilterBar({
  defaultDimension,
  search,
  activeFilters,
  onChange,
}: {
  defaultDimension: FilterDimension
  search: TrafficFilters
  activeFilters: (typeof filterDimensions)[FilterDimension][]
  onChange: (next: TrafficFilters) => void
}) {
  const [addDimension, setAddDimension] = useState<FilterDimension>(defaultDimension)
  const [input, setInput] = useState('')
  const [inputError, setInputError] = useState('')

  const add = (event: FormEvent) => {
    event.preventDefault()
    const value = input.trim()
    if (!value) return
    if (addDimension === 'destination_ports' && (!/^\d+$/.test(value) || Number(value) < 1 || Number(value) > 65535)) {
      setInputError('请输入 1 至 65535 的端口。')
      return
    }
    onChange({ [filterDimensions[addDimension].key]: value })
    setInput('')
    setInputError('')
  }

  return (
    <div className="space-y-2 rounded-md border bg-muted/20 p-2.5 sm:p-3">
      <form onSubmit={add} className="flex flex-wrap items-center gap-2">
        <Filter size={14} className="hidden text-muted-foreground sm:block" aria-hidden />
        <FilterSelect
          label="连接筛选维度"
          value={addDimension}
          onChange={v => { setAddDimension(v as FilterDimension); setInputError('') }}
          options={Object.entries(filterDimensions).map(([value, d]) => ({ value, label: d.label }))}
        />
        <Input
          className="h-10 min-w-0 basis-36 grow sm:max-w-72"
          aria-label="精确筛选值"
          placeholder={`输入${filterDimensions[addDimension].label}精确值`}
          value={input}
          maxLength={512}
          onChange={e => setInput(e.target.value)}
        />
        <Button type="submit" variant="outline" disabled={!input.trim()}>添加条件</Button>
      </form>
      {inputError && <p role="alert" className="text-sm text-destructive">{inputError}</p>}
      {activeFilters.length > 0 && <div className="flex flex-wrap items-center gap-1.5 pt-1" aria-label="当前连接条件">
        {activeFilters.map(d => (
          <Button
            variant="secondary"
            className="h-8 max-w-full text-xs"
            size="sm"
            key={d.key}
            onClick={() => onChange({ [d.key]: undefined })}
            aria-label={`移除${d.label}条件`}
          >
            <span className="truncate">{d.label}：{search[d.key]}</span> ×
          </Button>
        ))}
        <Button size="sm" variant="ghost" className="h-8 text-xs" onClick={() => onChange(Object.fromEntries(activeFilters.map(d => [d.key, undefined])))}>
          清除连接条件
        </Button>
      </div>}
    </div>
  )
}
