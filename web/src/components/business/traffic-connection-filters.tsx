import { useState, type FormEvent } from 'react'
import { Filter, Search } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { formatBytes } from '@/lib/format'
import type { TrafficFilters } from '@/lib/traffic'
import { filterDimensions, type FilterDimension, type PortGroup } from '@/lib/connection-analysis'
import { FilterSelect } from './common'

const portGroupLabels: Record<PortGroup, string> = {
  web: 'Web (80/443)',
  dns: 'DNS (53/853)',
  ssh_rdp: '远程管理 (22/3389)',
  mail: '邮件 (25/465/587)',
  sensitive: '敏感/高危端口',
  high_ports: '高位端口 (≥10000)',
}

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
  const [fuzzyDraft, setFuzzyDraft] = useState(search.conn_q ?? '')
  const [externalFuzzy, setExternalFuzzy] = useState(search.conn_q ?? '')
  const [inputError, setInputError] = useState('')

  if (externalFuzzy !== (search.conn_q ?? '')) {
    setExternalFuzzy(search.conn_q ?? '')
    setFuzzyDraft(search.conn_q ?? '')
  }

  const add = (event: FormEvent) => {
    event.preventDefault()
    const value = input.trim()
    if (!value) return
    if (addDimension === 'destination_ports' && (!/^\d+$/.test(value) || Number(value) < 1 || Number(value) > 65535)) {
      setInputError('请输入 1 至 65535 的端口。')
      return
    }
    const normalized = (addDimension === 'source_countries' || addDimension === 'destination_countries')
      ? value.toUpperCase()
      : value
    onChange({ [filterDimensions[addDimension].key]: normalized })
    setInput('')
    setInputError('')
  }

  const submitFuzzy = (event: FormEvent) => {
    event.preventDefault()
    onChange({ conn_q: fuzzyDraft.trim() || undefined })
  }

  const hasAuditChips = Boolean(
    search.conn_q || search.conn_min_bytes || search.conn_min_duration || search.conn_direction || search.conn_port_group || search.conn_exclude_direct,
  )
  const hasAnyChip = activeFilters.length > 0 || hasAuditChips

  const clearAll = () => {
    onChange({
      ...Object.fromEntries(activeFilters.map(d => [d.key, undefined])),
      conn_q: undefined,
      conn_min_bytes: undefined,
      conn_min_duration: undefined,
      conn_direction: undefined,
      conn_port_group: undefined,
      conn_exclude_direct: undefined,
    })
  }

  return (
    <div className="space-y-2.5 rounded-md border bg-muted/20 p-2.5 sm:p-3">
      <div className="grid gap-2 lg:grid-cols-[minmax(0,1fr)_minmax(0,1.35fr)]">
        <form onSubmit={submitFuzzy} className="flex items-center gap-2">
          <div className="relative min-w-0 flex-1">
            <Search size={14} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted-foreground" aria-hidden />
            <Input
              className="h-10 pl-9"
              aria-label="连接关键词模糊搜索"
              placeholder="模糊搜索域名、IP、规则、入站或出站…"
              value={fuzzyDraft}
              maxLength={256}
              onChange={e => setFuzzyDraft(e.target.value)}
            />
          </div>
          <Button type="submit" variant="outline">搜索</Button>
        </form>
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
      </div>
      {inputError && <p role="alert" className="text-sm text-destructive">{inputError}</p>}
      {hasAnyChip && <div className="flex flex-wrap items-center gap-1.5 pt-1" aria-label="当前连接条件">
        {search.conn_q && (
          <Button variant="secondary" className="h-8 max-w-full text-xs" size="sm" onClick={() => onChange({ conn_q: undefined })} aria-label="移除关键词条件">
            <span className="truncate">关键词：{search.conn_q}</span> ×
          </Button>
        )}
        {search.conn_min_bytes && (
          <Button variant="secondary" className="h-8 max-w-full text-xs" size="sm" onClick={() => onChange({ conn_min_bytes: undefined })} aria-label="移除最小流量条件">
            <span>单连接 ≥ {formatBytes(String(search.conn_min_bytes))}</span> ×
          </Button>
        )}
        {search.conn_min_duration && (
          <Button variant="secondary" className="h-8 max-w-full text-xs" size="sm" onClick={() => onChange({ conn_min_duration: undefined })} aria-label="移除最小时长条件">
            <span>时长 ≥ {Math.round(search.conn_min_duration / 60)} 分钟</span> ×
          </Button>
        )}
        {search.conn_direction && (
          <Button variant="secondary" className="h-8 max-w-full text-xs" size="sm" onClick={() => onChange({ conn_direction: undefined })} aria-label="移除流量方向条件">
            <span>{search.conn_direction === 'upload_heavy' ? '上传 > 下载' : '下载 ≥ 上传'}</span> ×
          </Button>
        )}
        {search.conn_port_group && (
          <Button variant="secondary" className="h-8 max-w-full text-xs" size="sm" onClick={() => onChange({ conn_port_group: undefined })} aria-label="移除端口分组条件">
            <span>端口分组：{portGroupLabels[search.conn_port_group]}</span> ×
          </Button>
        )}
        {search.conn_exclude_direct && (
          <Button variant="secondary" className="h-8 max-w-full text-xs" size="sm" onClick={() => onChange({ conn_exclude_direct: undefined })} aria-label="移除隐藏 L4 转发条件">
            <span>已隐藏 L4 转发</span> ×
          </Button>
        )}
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
        <Button size="sm" variant="ghost" className="h-8 text-xs" onClick={clearAll}>
          清除连接条件
        </Button>
      </div>}
    </div>
  )
}
