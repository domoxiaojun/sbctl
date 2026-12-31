import { Alert, Button as AntButton } from 'antd'
import { X } from 'lucide-react'
import { IconChevronLeft, IconChevronRight, IconRefresh, IconSearch, IconTraffic } from '@/components/ui/icons'
import { useQuery } from '@tanstack/react-query'
import { useNavigate, useSearch } from '@tanstack/react-router'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { api } from '@/api/client'
import type { Filters } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { useI18n } from '@/lib/i18n'

export { DataState } from './data-state'

const PAGE_SIZE_KEY = 'sbctl-page-size'
const ALLOWED_PAGE_SIZES = [8, 20, 50] as const

function readStoredPageSize(): number {
  try {
    if (typeof localStorage === 'undefined') return 8
    const n = Number(localStorage.getItem(PAGE_SIZE_KEY))
    return (ALLOWED_PAGE_SIZES as readonly number[]).includes(n) ? n : 8
  } catch {
    return 8
  }
}

function writeStoredPageSize(size: number) {
  try {
    if (typeof localStorage !== 'undefined' && (ALLOWED_PAGE_SIZES as readonly number[]).includes(size)) {
      localStorage.setItem(PAGE_SIZE_KEY, String(size))
    }
  } catch { /* ignore */ }
}

const defaultRegionLabels: Record<string, string> = {
  sg: '新加坡',
  jp: '日本',
  hk: '中国香港',
  us: '美国',
  de: '德国',
  tw: '台湾',
  kr: '韩国',
  uk: '英国',
  fr: '法国',
  nl: '荷兰',
  au: '澳大利亚',
  ca: '加拿大',
}

function RegionFilterSelect({ value, onChange, extraOptions }: { value: string; onChange: (region: string) => void; extraOptions?: { value: string; label: string }[] }) {
  const overview = useQuery({ queryKey: ['overview'], queryFn: ({ signal }) => api.overview(signal), staleTime: 30_000, retry: false })
  const map = new Map<string, string>([['sg', '新加坡'], ['jp', '日本'], ['hk', '中国香港'], ['us', '美国'], ['de', '德国']])
  for (const r of overview.data?.regions ?? []) {
    if (!r.id) continue
    map.set(r.id, (r.name && r.name !== r.id ? r.name : defaultRegionLabels[r.id]) ?? r.id)
  }
  for (const item of extraOptions ?? []) {
    if (!item.value) continue
    map.set(item.value, (item.label && item.label !== item.value ? item.label : defaultRegionLabels[item.value]) ?? item.value)
  }
  if (value && value !== 'all' && !map.has(value)) {
    map.set(value, defaultRegionLabels[value] ?? value)
  }
  const options = [{ value: 'all', label: '全部地区' }, ...[...map.entries()].map(([code, label]) => ({ value: code, label }))]
  return <FilterSelect label="筛选地区" value={value} onChange={onChange} options={options} />
}

export function PageHeader({ title, description, action }: { title: string; description: string; action?: ReactNode; eyebrow?: string }) {
  return <header className="page-heading"><div className="min-w-0"><h1 className="wrap-break-word">{title}</h1>{description && <p>{description}</p>}</div>{action && <div className="page-actions">{action}</div>}</header>
}

export function StaleErrorBanner({ error, onRetry }: { error?: Error | null; onRetry?: () => void }) {
  if (!error) return null
  return (
    <Alert
      type="warning"
      role="alert"
      showIcon
      className="!mb-4"
      title={`后台刷新失败（当前展示最近一次成功快照）：${error.message}`}
      action={onRetry ? <AntButton size="small" icon={<IconRefresh size={13} />} onClick={onRetry}>立即重试</AntButton> : undefined}
    />
  )
}

// eslint-disable-next-line react-refresh/only-export-components
export function useFilters() {
  const search = useSearch({ strict: false }), navigate = useNavigate()
  const effectivePageSize = search.page_size ?? readStoredPageSize()
  const filters: Filters = {
    archived: search.archived,
    q: search.q,
    status: search.status,
    region: search.region,
    group_id: search.group_id,
    subscription_state: search.subscription_state,
    attention: search.attention,
    sort: search.sort,
    page: search.page ?? 1,
    page_size: effectivePageSize,
  }
  const update = (next: Partial<Filters>) => {
    if (next.page_size !== undefined) writeStoredPageSize(next.page_size)
    const mergedArchived = 'archived' in next ? next.archived : filters.archived
    const mergedGroup = 'group_id' in next ? next.group_id : filters.group_id
    const mergedSub = 'subscription_state' in next ? next.subscription_state : filters.subscription_state
    const mergedAttention = 'attention' in next ? next.attention : filters.attention
    const nextSearch: Filters = {
      q: next.q !== undefined ? next.q : filters.q,
      status: next.status !== undefined ? next.status : filters.status,
      region: next.region !== undefined ? next.region : filters.region,
      sort: next.sort !== undefined ? next.sort : filters.sort,
      page: next.page ?? 1,
      page_size: next.page_size !== undefined ? next.page_size : search.page_size,
      archived: mergedArchived,
      group_id: mergedGroup,
      subscription_state: mergedSub,
      attention: mergedAttention,
    }
    return navigate({
      to: '.',
      search: prev => ({ ...prev, ...nextSearch }),
      resetScroll: false,
    })
  }
  return { filters, update }
}

export function FilterSelect({ label, value, onChange, options, icon, triggerClassName }: { label: string; value: string; onChange: (value: string) => void; options: { value: string; label: string }[]; icon?: ReactNode; triggerClassName?: string }) {
  return <div className="filter-select-field"><Select value={value} onValueChange={next => { if (next !== null) onChange(next) }} items={options}>
    <SelectTrigger aria-label={label} className={`filter-select w-full${triggerClassName ? ` ${triggerClassName}` : ''}`}>{icon}<SelectValue /></SelectTrigger>
    <SelectContent align="start" alignItemWithTrigger={false}>{options.map(option => <SelectItem key={option.value} value={option.value}>{option.label}</SelectItem>)}</SelectContent>
  </Select></div>
}

export function FilterBar({ placeholder, filters, onChange, statuses = [], regions = false, sort = true, archive = false, extra, hasExtraFilters = false, onResetExtra }: { placeholder: string; filters: Filters; onChange: (filters: Partial<Filters>) => void; statuses?: [string, string][]; regions?: boolean | { value: string; label: string }[]; sort?: boolean; archive?: boolean; extra?: ReactNode; hasExtraFilters?: boolean; onResetExtra?: () => void }) {
  const { m } = useI18n()
  const externalQ = filters.q ?? ''
  const [prevExternalQ, setPrevExternalQ] = useState(externalQ)
  const [draftQ, setDraftQ] = useState(externalQ)
  if (prevExternalQ !== externalQ) {
    setPrevExternalQ(externalQ)
    setDraftQ(externalQ)
  }

  const composingRef = useRef(false)
  const timerRef = useRef<number | undefined>(undefined)
  const onChangeRef = useRef(onChange)

  useEffect(() => {
    onChangeRef.current = onChange
  }, [onChange])

  useEffect(() => () => { window.clearTimeout(timerRef.current) }, [])

  const commitQuery = (val: string) => {
    window.clearTimeout(timerRef.current)
    onChangeRef.current({ q: val })
  }

  const scheduleQuery = (val: string) => {
    window.clearTimeout(timerRef.current)
    timerRef.current = window.setTimeout(() => {
      onChangeRef.current({ q: val })
    }, 300)
  }

  const hasFilters = !!(draftQ || filters.q || filters.status || filters.region || (sort && filters.sort && filters.sort !== 'created') || (archive && filters.archived && filters.archived !== 'false') || hasExtraFilters)
  const applyFilter = (next: Partial<Filters>) => {
    window.clearTimeout(timerRef.current)
    onChange({ q: composingRef.current ? externalQ : draftQ, ...next })
  }
  return <div role="search" aria-label="列表筛选" className="filter-bar"><div className="search-field"><IconSearch size={15} /><Input
    className="pl-10 pr-9"
    aria-label={placeholder}
    value={draftQ}
    placeholder={placeholder}
    onCompositionStart={() => { composingRef.current = true }}
    onCompositionEnd={e => {
      composingRef.current = false
      const val = e.currentTarget.value
      setDraftQ(val)
      scheduleQuery(val)
    }}
    onKeyDown={e => {
      if (e.key === 'Enter' && !composingRef.current) commitQuery(draftQ)
    }}
    onChange={event => {
      const val = event.target.value
      setDraftQ(val)
      if (!composingRef.current) scheduleQuery(val)
    }}
  />{draftQ && <button type="button" aria-label="清空搜索" onClick={() => { setDraftQ(''); commitQuery('') }}><X size={14} /></button>}</div><div className="filter-options">
    {statuses.length > 0 && <FilterSelect label="筛选状态" value={filters.status || 'all'} onChange={status => applyFilter({ status: status === 'all' ? '' : status })} options={[{ value: 'all', label: m.common.allStatus }, ...statuses.map(([value, label]) => ({ value, label }))]} />}
    {regions && <RegionFilterSelect value={filters.region || 'all'} onChange={region => applyFilter({ region: region === 'all' ? '' : region })} extraOptions={Array.isArray(regions) ? regions : undefined} />}
    {sort && <FilterSelect label="排序方式" icon={<IconTraffic size={14} />} value={filters.sort ?? 'created'} onChange={sort => applyFilter({ sort: sort as Filters['sort'] })} options={[{ value: 'created', label: m.common.sortCreated }, { value: 'name', label: m.common.sortName }, { value: 'bytes', label: m.common.sortBytes }]} />}
    {archive && <FilterSelect label="用户归档范围" value={filters.archived ?? 'false'}
      onChange={value => applyFilter({ archived: value as Filters['archived'] })}
      options={[{ value: 'false', label: '未归档用户' }, { value: 'true', label: '已归档用户' }, { value: 'all', label: '全部用户' }]} />}
    {extra}
    {hasFilters && <Button variant="ghost" className="filter-reset" onClick={() => {
      window.clearTimeout(timerRef.current)
      setDraftQ('')
      onResetExtra?.()
      onChange({
        q: '',
        status: '',
        region: '',
        group_id: undefined,
        subscription_state: undefined,
        attention: undefined,
        ...(sort ? { sort: 'created' as const } : {}),
        ...(archive ? { archived: undefined } : {}),
      })
    }}><X />{m.common.reset}</Button>}
  </div></div>
}

export function Pagination({ data, onChange, showPageSize = false }: { data: { page: number; page_size: number; total: number }; onChange: (filters: Partial<Filters>) => void; showPageSize?: boolean }) {
  const { m, t } = useI18n()
  const pages = Math.max(1, Math.ceil(data.total / data.page_size))
  const outOfRange = data.page > pages && data.total > 0
  const [jumpInput, setJumpInput] = useState('')

  const handleJump = () => {
    const n = /^\d+$/.test(jumpInput.trim()) ? Number(jumpInput) : NaN
    if (Number.isSafeInteger(n)) {
      const target = Math.max(1, Math.min(pages, n))
      onChange({ page: target })
    }
    setJumpInput('')
  }

  return <nav aria-label="分页" className="pagination"><span>{t(m.common.totalRecords, { total: data.total })}</span><div className="pagination-actions flex-wrap">
    {showPageSize && (
      <div className="w-28">
        <FilterSelect
          label="每页条数"
          value={String(data.page_size)}
          onChange={v => onChange({ page: 1, page_size: Number(v) })}
          options={[
            { value: '8', label: t(m.common.perPage, { n: 8 }) },
            { value: '20', label: t(m.common.perPage, { n: 20 }) },
            { value: '50', label: t(m.common.perPage, { n: 50 }) },
          ]}
        />
      </div>
    )}
    <span>{t(m.common.pageOf, { page: data.page, pages })}</span>
    {showPageSize && pages > 1 && (
      <Input
        aria-label="跳转页码"
        className="h-9 w-16 px-2 text-center text-xs tabular-nums"
        inputMode="numeric"
        placeholder={m.common.pagePlaceholder}
        value={jumpInput}
        onChange={e => setJumpInput(e.target.value)}
        onKeyDown={e => { if (e.key === 'Enter') { e.preventDefault(); handleJump() } }}
        onBlur={handleJump}
      />
    )}
    <div className="pagination-step"><Button aria-label={m.common.prevPage} variant="outline" size="icon" disabled={data.page <= 1} onClick={() => onChange({ page: outOfRange ? pages : data.page - 1 })}><IconChevronLeft size={14} /></Button><Button aria-label={m.common.nextPage} variant="outline" size="icon" disabled={data.page >= pages} onClick={() => onChange({ page: data.page + 1 })}><IconChevronRight size={14} /></Button></div>
  </div></nav>
}

export function KeyValue({ label, children }: { label: string; children: ReactNode }) { return <div className="key-value"><dt>{label}</dt><dd>{children}</dd></div> }
