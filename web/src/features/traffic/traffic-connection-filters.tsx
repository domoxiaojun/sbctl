import { useMemo, useState, type FormEvent, type ReactNode } from 'react'
import { AutoComplete, Button as AntButton, Popover, Select } from 'antd'
import { Clock, Laptop, Plus, RotateCcw, Search, SlidersHorizontal, User, X } from '@/shared/ui/icons'
import type { Schema } from '@/api/types'
import { Input } from '@/shared/ui/input'
import { useIsMobile } from '@/shared/hooks/use-mobile'
import { formatBytes, formatSliceRange, totalBytes } from '@/shared/lib/format'
import { isIPLiteral } from '@/shared/lib/firewall-hint'
import { formatGeoLocation, formatGeoNetwork, normalizeIpLiteral } from '@/shared/lib/ip-geo'
import type { TrafficFilters } from '@/shared/lib/traffic'
import { filterDimensions, formatUserRefsCompact, formatUserRefsFull, type FilterDimension, type PortGroup } from '@/shared/lib/connection-analysis'
import type { NodeRef, UserRef } from './traffic-context'
import { FilterSelect } from '@/shared/ui/common'

const portGroupLabels: Record<PortGroup, string> = {
  web: 'Web (80/443)',
  dns: 'DNS (53/853)',
  ssh_rdp: '远程管理 (22/3389)',
  mail: '邮件 (25/465/587)',
  sensitive: '敏感/高危端口',
  high_ports: '高位端口 (≥10000)',
}

export type DimensionCandidate = {
  value: string
  label: string
  sub?: string
}

export type AuditPresetItem = {
  id: string
  label: string
  count?: number
  active: boolean
  tone?: 'danger' | 'warning' | 'default'
  apply: () => void
}

export function ConnectionFilterBar({
  defaultDimension,
  search,
  activeFilters,
  users = [],
  userNames,
  nodes = [],
  sourceIpOptions = [],
  dimensionCandidates,
  auditPresets = [],
  onChange,
}: {
  defaultDimension: FilterDimension
  search: TrafficFilters
  activeFilters: (typeof filterDimensions)[FilterDimension][]
  users?: UserRef[]
  userNames?: ReadonlyMap<string, string>
  nodes?: NodeRef[]
  sourceIpOptions?: Schema['TrafficConnectionSummary'][]
  dimensionCandidates?: Partial<Record<FilterDimension, DimensionCandidate[]>>
  auditPresets?: AuditPresetItem[]
  onChange: (next: TrafficFilters) => void
}) {
  const isMobile = useIsMobile()
  const [addDimension, setAddDimension] = useState<FilterDimension>(defaultDimension === 'source_ips' ? 'domains' : defaultDimension)
  const [input, setInput] = useState('')
  const [sourceSearch, setSourceSearch] = useState('')
  const externalFuzzy = search.conn_q ?? ''
  const [fuzzyState, setFuzzyState] = useState<{ base: string; value: string } | null>(null)
  const fuzzyDraft = fuzzyState && fuzzyState.base === externalFuzzy ? fuzzyState.value : externalFuzzy
  const setFuzzyDraft = (value: string) => setFuzzyState({ base: externalFuzzy, value })
  const [inputError, setInputError] = useState('')
  const [popoverOpen, setPopoverOpen] = useState(false)

  const baseSourceIpOptions = useMemo(() => {
    const seen = new Set<string>()
    const opts: Array<{ value: string; searchText: string; shortLabel: string; label: ReactNode }> = []
    for (const row of sourceIpOptions) {
      if (!row.name || seen.has(row.name)) continue
      seen.add(row.name)
      const geoLoc = row.geo ? formatGeoLocation(row.geo) : ''
      const geoNet = row.geo ? formatGeoNetwork(row.geo, true) : ''
      const geoLine = [geoLoc, geoNet].filter(Boolean).join(' · ')
      const userCompact = formatUserRefsCompact(row.users, row.user_count, userNames)
      const userFull = formatUserRefsFull(row.users, row.user_count, userNames)
      const userIdsText = row.users?.map(u => u.id).join(' ') ?? ''
      const bytesStr = formatBytes(totalBytes(row))
      opts.push({
        value: row.name,
        searchText: `${row.name} ${userFull} ${userIdsText} ${geoLine}`.toLowerCase(),
        shortLabel: userCompact ? `${row.name} (${userCompact})` : row.name,
        label: (
          <div className="py-0.5 text-xs">
            <div className="flex items-center justify-between gap-2">
              <div className="flex min-w-0 items-center gap-1.5">
                <code className="truncate font-mono font-medium text-foreground">{row.name}</code>
                {userCompact && (
                  <span className="inline-flex max-w-28 shrink-0 items-center gap-0.5 truncate rounded bg-primary/10 px-1.5 py-0 text-xs font-medium text-primary" title={userFull}>
                    <User size={9} className="shrink-0" aria-hidden />
                    <span className="truncate">{userCompact}</span>
                  </span>
                )}
              </div>
              <span className="shrink-0 text-xs text-muted-foreground tabular-nums">
                {bytesStr} · {row.connections.toLocaleString()} 条
              </span>
            </div>
            {geoLine && (
              <div className="mt-0.5 truncate text-xs text-muted-foreground">{geoLine}</div>
            )}
          </div>
        ),
      })
    }
    if (search.conn_source_ip && !seen.has(search.conn_source_ip)) {
      seen.add(search.conn_source_ip)
      opts.unshift({
        value: search.conn_source_ip,
        searchText: search.conn_source_ip.toLowerCase(),
        shortLabel: search.conn_source_ip,
        label: <code className="font-mono text-xs text-foreground">{search.conn_source_ip}</code>,
      })
    }
    return { opts, seen }
  }, [sourceIpOptions, search.conn_source_ip, userNames])

  const sourceIpSelectOptions = useMemo(() => {
    const trimmedQuery = sourceSearch.trim()
    const candidateIp = trimmedQuery ? normalizeIpLiteral(trimmedQuery) : undefined
    const validTypedIp = candidateIp && isIPLiteral(candidateIp) ? candidateIp : undefined
    if (!validTypedIp || baseSourceIpOptions.seen.has(validTypedIp)) {
      return baseSourceIpOptions.opts
    }
    return [
      {
        value: validTypedIp,
        searchText: `${trimmedQuery} ${validTypedIp}`.toLowerCase(),
        shortLabel: validTypedIp,
        label: (
          <div className="flex items-center justify-between gap-2 py-0.5 text-xs">
            <span className="text-primary">精确筛选来源 IP：</span>
            <code className="font-mono font-semibold text-foreground">{validTypedIp}</code>
          </div>
        ),
      },
      ...baseSourceIpOptions.opts,
    ]
  }, [baseSourceIpOptions, sourceSearch])

  const autoCompleteOptions = useMemo<Array<{ value: string; searchText: string; label: ReactNode }>>(() => {
    if (addDimension === 'users') {
      const seen = new Set<string>()
      const out: Array<{ value: string; searchText: string; label: ReactNode }> = []
      for (const c of dimensionCandidates?.users ?? []) {
        seen.add(c.value)
        const display = userNames?.get(c.value)
        const title = display && display !== c.value ? display : c.label
        out.push({
          value: c.value,
          searchText: `${c.value} ${title} ${c.label}`.toLowerCase(),
          label: (
            <div className="flex items-center justify-between gap-2 text-xs">
              <div className="min-w-0 truncate">
                <span className="font-medium text-foreground">{title}</span>
                {title !== c.value && <code className="ml-1.5 font-mono text-xs text-muted-foreground">{c.value}</code>}
              </div>
              {c.sub && <span className="shrink-0 text-xs text-muted-foreground tabular-nums">{c.sub}</span>}
            </div>
          ),
        })
      }
      for (const u of users) {
        if (seen.has(u.id)) continue
        seen.add(u.id)
        const title = u.display_name || u.id
        out.push({
          value: u.id,
          searchText: `${u.id} ${title}`.toLowerCase(),
          label: (
            <div className="flex items-center justify-between gap-2 text-xs">
              <span className="truncate font-medium text-foreground">{title}</span>
              {title !== u.id && <code className="shrink-0 font-mono text-xs text-muted-foreground">{u.id}</code>}
            </div>
          ),
        })
      }
      return out
    }
    if (addDimension === 'nodes') {
      return nodes.map(n => ({
        value: n.id,
        searchText: `${n.id} ${n.name}`.toLowerCase(),
        label: (
          <div className="flex items-center justify-between gap-2 text-xs">
            <span className="truncate font-medium">{n.name}</span>
            <code className="shrink-0 font-mono text-xs text-muted-foreground">{n.id}</code>
          </div>
        ),
      }))
    }
    if (addDimension === 'networks') {
      return [
        { value: 'tcp', searchText: 'tcp', label: 'TCP' },
        { value: 'udp', searchText: 'udp', label: 'UDP' },
      ]
    }
    if (addDimension === 'ip_versions') {
      return [
        { value: 'ipv4', searchText: 'ipv4 v4', label: 'IPv4' },
        { value: 'ipv6', searchText: 'ipv6 v6', label: 'IPv6' },
      ]
    }
    const candidates = dimensionCandidates?.[addDimension] ?? []
    return candidates.map(c => ({
      value: c.value,
      searchText: `${c.value} ${c.label}`.toLowerCase(),
      label: (
        <div className="flex items-center justify-between gap-3 text-xs">
          <span className="truncate font-mono">{c.label}</span>
          {c.sub && <span className="shrink-0 text-xs text-muted-foreground tabular-nums">{c.sub}</span>}
        </div>
      ),
    }))
  }, [addDimension, nodes, users, userNames, dimensionCandidates])

  const commitDimensionValue = (raw: string) => {
    const value = raw.trim()
    if (!value) return
    if (addDimension === 'destination_ports' && (!/^\d+$/.test(value) || Number(value) < 1 || Number(value) > 65535)) {
      setInputError('请输入 1 至 65535 的端口。')
      return
    }
    if (addDimension === 'source_ips' || addDimension === 'destination_ips') {
      const validIp = normalizeIpLiteral(value)
      if (!validIp) {
        setInputError('请输入合法的 IPv4 或 IPv6 地址。')
        return
      }
      onChange({ [filterDimensions[addDimension].key]: validIp })
      setInput('')
      setInputError('')
      setPopoverOpen(false)
      return
    }
    const normalized = (addDimension === 'source_countries' || addDimension === 'destination_countries')
      ? value.toUpperCase()
      : value
    onChange({ [filterDimensions[addDimension].key]: normalized })
    setInput('')
    setInputError('')
    setPopoverOpen(false)
  }

  const add = (event: FormEvent) => {
    event.preventDefault()
    commitDimensionValue(input)
  }

  const submitFuzzy = (event: FormEvent) => {
    event.preventDefault()
    onChange({ conn_q: fuzzyDraft.trim() || undefined })
  }

  const activeUserName = search.user_id
    ? (userNames?.get(search.user_id) || users.find(u => u.id === search.user_id)?.display_name || search.user_id)
    : undefined
  const nodeNameMap = useMemo(() => new Map(nodes.map(n => [n.id, n.name])), [nodes])
  const formatFilterValue = (d: (typeof filterDimensions)[FilterDimension], rawVal?: string) => {
    if (!rawVal) return ''
    if (d.key === 'node') {
      return rawVal.split(',').map(id => id.trim()).filter(Boolean).map(id => nodeNameMap.get(id) ?? id).join('、')
    }
    if (d.key === 'user_id') {
      return activeUserName || rawVal
    }
    return rawVal
  }

  const localFilters = activeFilters.filter(d => d.key !== 'node' && d.key !== 'user_id')
  const excludedSourceIps = useMemo(
    () => (search.conn_exclude_source_ips ?? '').split(',').map(s => s.trim()).filter(Boolean),
    [search.conn_exclude_source_ips],
  )
  const hasTimeSlice = Boolean(search.conn_from_ts && search.conn_to_ts)
  const hasLocalAuditChips = Boolean(
    localFilters.length > 0 ||
    hasTimeSlice ||
    search.conn_q ||
    search.conn_min_bytes ||
    search.conn_min_duration ||
    search.conn_direction ||
    search.conn_port_group ||
    search.conn_exclude_direct ||
    search.conn_exclude_relay ||
    excludedSourceIps.length > 0,
  )
  const hasAnyChip = activeFilters.length > 0 || hasLocalAuditChips || Boolean(search.user_id)

  const clearLocalFilters = () => {
    onChange({
      ...Object.fromEntries(localFilters.map(d => [d.key, undefined])),
      conn_from_ts: undefined,
      conn_to_ts: undefined,
      conn_q: undefined,
      conn_min_bytes: undefined,
      conn_min_duration: undefined,
      conn_direction: undefined,
      conn_port_group: undefined,
      conn_exclude_direct: undefined,
      conn_exclude_relay: undefined,
      conn_exclude_source_ips: undefined,
    })
  }

  const exactPopoverContent = (
    <form onSubmit={add} className="w-[min(22rem,calc(100vw-3rem))] space-y-2.5">
      <div className="text-xs font-semibold text-foreground">添加精确过滤条件</div>
      <div className="space-y-2">
        <FilterSelect
          label="连接筛选维度"
          triggerClassName="h-9 min-h-9 w-full text-xs"
          value={addDimension}
          onChange={v => {
            setAddDimension(v as FilterDimension)
            setInput('')
            setInputError('')
          }}
          options={Object.entries(filterDimensions).map(([value, d]) => ({ value, label: d.label }))}
        />
        <AutoComplete
          className="w-full"
          value={input}
          options={autoCompleteOptions}
          filterOption={(q, opt) => {
            const needle = q.trim().toLowerCase()
            if (!needle) return true
            const hay = (opt as { searchText?: string; value?: string } | undefined)?.searchText ?? String(opt?.value ?? '').toLowerCase()
            return hay.includes(needle)
          }}
          onChange={val => {
            setInput(val)
            if (inputError) setInputError('')
          }}
          onSelect={val => commitDimensionValue(String(val))}
          popupMatchSelectWidth={isMobile ? true : 310}
        >
          <Input
            className="h-9 text-xs"
            aria-label="精确筛选值"
            placeholder={`选择或输入${filterDimensions[addDimension].label}…`}
            maxLength={512}
          />
        </AutoComplete>
        {inputError && <p role="alert" className="text-xs text-destructive">{inputError}</p>}
      </div>
      <div className="flex justify-end gap-2 pt-1">
        <AntButton size="small" onClick={() => setPopoverOpen(false)}>取消</AntButton>
        <AntButton size="small" type="primary" htmlType="submit" disabled={!input.trim()}>应用条件</AntButton>
      </div>
    </form>
  )

  return (
    <div className="space-y-2.5">
      {/* Row 1: 单行紧凑控制栏 — 发起连接 IP + 全局模糊搜索 + 精确条件 Popover */}
      <div className="flex flex-wrap items-center gap-2">
        <Select
          allowClear
          showSearch
          size="middle"
          aria-label="按来源 IP 筛选"
          className="w-full sm:w-64"
          placeholder={
            <span className="inline-flex items-center gap-1.5 text-xs">
              <Laptop size={13} className="text-primary" />
              <span>筛选来源 IP（全部）</span>
            </span>
          }
          value={search.conn_source_ip || undefined}
          optionLabelProp="shortLabel"
          searchValue={sourceSearch}
          onSearch={setSourceSearch}
          filterOption={(q, opt) => (opt?.searchText ?? '').includes(q.trim().toLowerCase())}
          options={sourceIpSelectOptions}
          onChange={val => {
            setSourceSearch('')
            onChange({ conn_source_ip: val || undefined })
          }}
          popupMatchSelectWidth={isMobile ? true : 340}
          notFoundContent={<div className="py-2 text-center text-xs text-muted-foreground">可直接输入任意 IP 回车筛选</div>}
        />

        <form onSubmit={submitFuzzy} className="flex w-full min-w-0 flex-1 items-center gap-1.5 sm:w-auto sm:min-w-52">
          <div className="relative min-w-0 flex-1">
            <Search size={13} className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-muted-foreground" aria-hidden />
            <Input
              className="h-8 pl-8 pr-7 text-xs"
              aria-label="连接关键词模糊搜索"
              placeholder="搜索用户、域名、目标 IP、规则、入站或出站，回车查询…"
              value={fuzzyDraft}
              maxLength={256}
              onChange={e => setFuzzyDraft(e.target.value)}
            />
            {fuzzyDraft && (
              <button
                type="button"
                aria-label="清空搜索"
                onClick={() => {
                  setFuzzyDraft('')
                  if (search.conn_q) onChange({ conn_q: undefined })
                }}
                className="absolute right-2 top-1/2 -translate-y-1/2 text-muted-foreground hover:text-foreground"
              >
                <X size={12} />
              </button>
            )}
          </div>
          <AntButton htmlType="submit" size="middle" className="text-xs">搜索</AntButton>
        </form>

        <Popover
          trigger="click"
          placement="bottomRight"
          open={popoverOpen}
          onOpenChange={setPopoverOpen}
          content={exactPopoverContent}
        >
          <AntButton size="middle" icon={<Plus size={13} />} className="text-xs">
            精确条件
          </AntButton>
        </Popover>
      </div>

      {/* Row 2: 紧凑快捷场景胶囊（高信噪比，有异常命中或已激活才突出） */}
      {auditPresets.length > 0 && (
        <div className="mobile-scroll-x flex flex-nowrap items-center gap-1.5 sm:flex-wrap" role="group" aria-label="连接快捷筛选">
          <span className="inline-flex shrink-0 items-center gap-1 text-xs text-muted-foreground">
            <SlidersHorizontal size={11} aria-hidden />
            快筛
          </span>
          {auditPresets.map(preset => {
            const hasHits = (preset.count ?? 0) > 0
            const activeClass = 'border-primary/60 bg-primary text-primary-foreground shadow-xs'
            const toneClass = preset.tone === 'danger' && hasHits
              ? 'border-destructive/35 bg-destructive/8 text-destructive hover:border-destructive/60'
              : preset.tone === 'warning' && hasHits
                ? 'border-amber-500/35 bg-amber-500/8 text-amber-600 dark:text-amber-300 hover:border-amber-500/60'
                : 'border-border/75 bg-card/60 text-muted-foreground hover:border-primary/40 hover:text-foreground'
            return (
              <button
                key={preset.id}
                type="button"
                aria-pressed={preset.active}
                onClick={preset.apply}
                className={`inline-flex h-7 shrink-0 items-center gap-1 whitespace-nowrap rounded-full border px-2.5 text-xs font-medium transition-colors sm:h-6 ${
                  preset.active ? activeClass : toneClass
                }`}
              >
                <span>{preset.label}</span>
                {hasHits && (
                  <span className={`rounded-full px-1 text-xs tabular-nums ${
                    preset.active ? 'bg-primary-foreground/20 text-primary-foreground' : 'bg-muted/80 text-foreground/85'
                  }`}>
                    {preset.count!.toLocaleString()}
                  </span>
                )}
              </button>
            )
          })}
        </div>
      )}

      {/* Row 3: 当前生效的筛选 Token Chips（含时段切片锁定） */}
      {hasAnyChip && (
        <div className="flex flex-wrap items-center gap-1.5 rounded-xl border border-primary/20 bg-primary/[0.04] px-2.5 py-1.5" aria-label="当前连接条件">
          {hasTimeSlice && (
            <button
              type="button"
              onClick={() => onChange({ conn_from_ts: undefined, conn_to_ts: undefined })}
              aria-label="解除时段筛选"
              className="inline-flex h-6 items-center gap-1 rounded-full border border-primary/45 bg-primary/15 px-2.5 text-xs font-medium text-primary hover:bg-primary/20"
            >
              <Clock size={11} />
              <span className="tabular-nums">
                {`时段：${formatSliceRange(search.conn_from_ts!, search.conn_to_ts!)}`}
              </span>
              <X size={11} />
            </button>
          )}
          {search.conn_q && (
            <FilterToken label={`关键词：${search.conn_q}`} onRemove={() => onChange({ conn_q: undefined })} />
          )}
          {search.conn_min_bytes && (
            <FilterToken label={`≥ ${formatBytes(String(search.conn_min_bytes))}`} onRemove={() => onChange({ conn_min_bytes: undefined })} />
          )}
          {search.conn_min_duration && (
            <FilterToken label={`时长 ≥ ${Math.round(search.conn_min_duration / 60)}m`} onRemove={() => onChange({ conn_min_duration: undefined })} />
          )}
          {search.conn_direction && (
            <FilterToken
              label={search.conn_direction === 'upload_heavy' ? '上传 > 下载' : '下载 ≥ 上传'}
              onRemove={() => onChange({ conn_direction: undefined })}
            />
          )}
          {search.conn_port_group && (
            <FilterToken label={portGroupLabels[search.conn_port_group]} onRemove={() => onChange({ conn_port_group: undefined })} />
          )}
          {search.conn_exclude_direct && (
            <FilterToken label="已隐藏端口转发" onRemove={() => onChange({ conn_exclude_direct: undefined })} />
          )}
          {search.conn_exclude_relay && (
            <FilterToken label="已隐藏节点中转" onRemove={() => onChange({ conn_exclude_relay: undefined })} />
          )}
          {excludedSourceIps.map(ip => (
            <FilterToken
              key={`ex:${ip}`}
              label={`排除来源 IP：${ip}`}
              onRemove={() => {
                const rest = excludedSourceIps.filter(item => item !== ip)
                onChange({ conn_exclude_source_ips: rest.length ? rest.join(',') : undefined })
              }}
            />
          ))}
          {activeFilters.map(d => (
            <FilterToken
              key={d.key}
              label={`${d.label}：${formatFilterValue(d, search[d.key])}`}
              onRemove={() => onChange({ [d.key]: undefined })}
            />
          ))}
          {hasLocalAuditChips && (
            <button
              type="button"
              onClick={clearLocalFilters}
              className="ml-auto inline-flex items-center gap-1 text-xs font-medium text-muted-foreground hover:text-primary"
            >
              <RotateCcw size={11} />
              清除连接筛选
            </button>
          )}
        </div>
      )}
    </div>
  )
}

function FilterToken({ label, onRemove }: { label: string; onRemove: () => void }) {
  return (
    <button
      type="button"
      onClick={onRemove}
      aria-label={`移除 ${label}`}
      className="inline-flex h-6 max-w-full items-center gap-1 rounded-full border border-border/80 bg-card px-2.5 text-xs font-medium text-foreground transition-colors hover:border-destructive/50 hover:text-destructive"
    >
      <span className="truncate">{label}</span>
      <X size={11} className="shrink-0 opacity-70" />
    </button>
  )
}
