import { useCallback, useEffect, useRef, useState } from 'react'
import { useLocation, useNavigate, useSearch } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { Button as AntButton, Dropdown, Segmented } from 'antd'
import { MoreHorizontal, Trash2 } from 'lucide-react'
import { api } from '@/api/client'
import { fetchAllNodes } from '@/lib/grants'
import { TrafficConnections } from '@/components/business/traffic-connections'
import { TrafficNodeSelector, TrafficUserSelector } from '@/components/business/traffic-context'
import { TrafficDatePicker } from '@/components/business/traffic-date-picker'
import { TrafficLedger } from '@/components/business/traffic-explorer'
import { TrafficHistoryPurgeModal } from '@/components/business/traffic-history-purge-modal'
import { TrafficUserScopeView } from '@/components/business/traffic-user-scope'
import { ManagedUserTraffic } from '@/components/business/traffic-managed-users'
import { TrafficLivePanel } from '@/components/business/traffic-live'
import { TrafficMinutes } from '@/components/business/traffic-minutes'
import { WorkspaceTabs } from '@/components/business/workspace-tabs'
import { useI18n } from '@/lib/i18n'
import {
  parseSelectedNodes,
  presetDates,
  resolveTrafficView,
  trafficViewDateError,
  trafficViews,
  updateTrafficSearch,
  type TrafficFilters,
  type TrafficView,
} from '@/lib/traffic'

type PrimaryTab = 'ledger' | 'realtime' | 'connections'

async function trafficNodes(signal: AbortSignal) {
  const nodes = await fetchAllNodes(signal, { sort: 'name' })
  return nodes.map(({ id, name, region, enabled }) => ({ id, name, region, enabled }))
}

async function trafficUsers(signal: AbortSignal) {
  const page = await api.users({ view: 'summary', page: 1, page_size: 200, archived: 'false' }, signal)
  return (page.items ?? []).map(u => ({ id: u.id, display_name: u.display_name, status: u.status }))
}

export default function UsagePage() {
  const { m } = useI18n()
  const search = useSearch({ strict: false })
  const hash = useLocation({ select: location => location.hash })
  const navigate = useNavigate()
  const [purgeOpen, setPurgeOpen] = useState(false)
  const view = resolveTrafficView(search, hash)
  const isRealtime = view === 'live' || view === 'minutes'
  const primaryTab: PrimaryTab = isRealtime ? 'realtime' : view === 'connections' ? 'connections' : 'ledger'
  const viewContainer = useRef<HTMLElement>(null)
  const followDrill = useRef(false)

  const update = useCallback((next: TrafficFilters) => {
    void navigate({
      to: '/usage',
      hash: '',
      search: old => updateTrafficSearch(old, next, view),
      resetScroll: false,
    })
  }, [navigate, view])

  const drill = (target: 'domains' | 'destination_ips' | 'source_ips', name: string) => {
    followDrill.current = true
    update({
      traffic_view: 'connections',
      conn_domain: target === 'domains' ? name : undefined,
      conn_ip: target === 'destination_ips' ? name : undefined,
      conn_source_ip: target === 'source_ips' ? name : undefined,
      conn_dimension: target,
      conn_page: undefined,
    })
  }

  useEffect(() => {
    if (view === 'connections' && followDrill.current) {
      followDrill.current = false
      viewContainer.current?.focus()
    }
  }, [view])

  const inventory = useQuery({
    queryKey: ['traffic-node-options'],
    queryFn: ({ signal }) => trafficNodes(signal),
    staleTime: 60_000,
  })
  const userInventory = useQuery({
    queryKey: ['traffic-user-options'],
    queryFn: ({ signal }) => trafficUsers(signal),
    staleTime: 60_000,
  })
  const missingSelectedUser = Boolean(
    search.user_id && userInventory.data && !userInventory.data.some(u => u.id === search.user_id),
  )
  const fallbackUserQuery = useQuery({
    queryKey: ['user', search.user_id ?? ''],
    queryFn: ({ signal }) => api.user(search.user_id!, signal),
    enabled: missingSelectedUser,
    staleTime: 60_000,
  })
  const mergedUsers = (() => {
    const base = userInventory.data ?? []
    if (!search.user_id || base.some(u => u.id === search.user_id)) return base
    const extra = fallbackUserQuery.data
    if (!extra) return base
    return [{ id: extra.id, display_name: extra.display_name, status: extra.status }, ...base]
  })()

  const dated = view === 'ledger' || view === 'connections' || view === 'managed-users'
  const error = dated ? trafficViewDateError(search.from, search.to, view === 'ledger' && search.user_id ? 'managed-users' : view) : ''

  const primaryTabs: ReadonlyArray<{ value: PrimaryTab; label: string }> = [
    { value: 'ledger', label: m.usage.ledger },
    { value: 'realtime', label: m.usage.tabRealtime },
    { value: 'connections', label: m.usage.connections },
  ]

  const switchPrimaryTab = (next: PrimaryTab) => {
    if (next === primaryTab && view !== 'managed-users') return
    if (next === 'realtime') {
      update({ traffic_view: 'live' })
      return
    }
    if (next === 'ledger' && !search.from && !search.to) {
      const week = presetDates('week')
      update({ traffic_view: 'ledger', from: week.from, to: week.to })
      return
    }
    update({ traffic_view: next })
  }

  const selectedNodeIds = parseSelectedNodes(search.node)
  const defaultPurgeNode = selectedNodeIds.length === 1 ? selectedNodeIds[0] : undefined

  return (
    <div className="min-w-0">
      {/* 第 1 层：标题 + 全局多选节点 + 单用户选择器 + 更多运维操作 */}
      <header className="mb-3 flex flex-col gap-2.5 sm:flex-row sm:flex-wrap sm:items-center sm:justify-between sm:gap-3">
        <div className="flex items-center justify-between gap-2">
          <h1 className="text-xl font-semibold tracking-tight sm:text-2xl">{m.usage.title}</h1>
          <div className="sm:hidden">
            <Dropdown
              trigger={['click']}
              placement="bottomRight"
              menu={{
                items: [
                  {
                    key: 'purge',
                    danger: true,
                    icon: <Trash2 size={14} />,
                    label: m.usage.purgeHistory,
                    onClick: () => setPurgeOpen(true),
                  },
                ],
              }}
            >
              <AntButton
                aria-label="更多流量操作"
                icon={<MoreHorizontal size={16} />}
              />
            </Dropdown>
          </div>
        </div>
        <div className="grid w-full grid-cols-2 items-center gap-2 sm:flex sm:w-auto sm:flex-wrap">
          <TrafficNodeSelector
            nodes={inventory.data ?? []}
            node={search.node}
            onChange={node => {
              if (node !== search.node) {
                update({ node, protocol: undefined, outbound: undefined, local_user: undefined })
              }
            }}
          />
          <TrafficUserSelector
            users={mergedUsers}
            userId={search.user_id}
            onChange={user_id => {
              if (user_id !== search.user_id) {
                update({
                  user_id,
                  ...(user_id && view === 'managed-users' ? { traffic_view: 'ledger' } : {}),
                  conn_from_ts: undefined,
                  conn_to_ts: undefined,
                })
              }
            }}
          />
          <div className="hidden sm:block">
            <Dropdown
              trigger={['click']}
              placement="bottomRight"
              menu={{
                items: [
                  {
                    key: 'purge',
                    danger: true,
                    icon: <Trash2 size={14} />,
                    label: m.usage.purgeHistory,
                    onClick: () => setPurgeOpen(true),
                  },
                ],
              }}
            >
              <AntButton
                aria-label="更多流量操作"
                icon={<MoreHorizontal size={16} />}
              />
            </Dropdown>
          </div>
        </div>
      </header>

      {/* 第 2 层：3 个场景 Tab + 一键时间范围分段条（同行紧凑，消除多层工具栏） */}
      <div className="mb-4 flex flex-col gap-2 border-b border-[var(--soft-border)] pb-2.5 sm:flex-row sm:flex-wrap sm:items-center sm:justify-between sm:gap-2.5 sm:pb-2">
        <WorkspaceTabs
          label="流量视图"
          className="!mb-0 !border-b-0"
          value={primaryTab}
          options={primaryTabs}
          onChange={switchPrimaryTab}
        />
        {dated ? (
          <TrafficDatePicker
            mode={view === 'ledger' && search.user_id ? 'user-scope' : view}
            from={search.from}
            to={search.to}
            onChange={dates => update({ from: dates.from || undefined, to: dates.to || undefined, conn_from_ts: undefined, conn_to_ts: undefined })}
          />
        ) : (
          <div className="flex flex-wrap items-center gap-2.5">
            <Segmented
              size="small"
              aria-label="实时模式"
              value={view}
              onChange={next => {
                if (view !== next) update({ traffic_view: next as TrafficView })
              }}
              options={[
                { label: m.usage.live, value: 'live' },
                { label: m.usage.minutes, value: 'minutes' },
              ]}
            />
            <span className="hidden text-xs text-muted-foreground sm:inline">
              {view === 'live' ? '最近 5 分钟 · 实时采样' : '最近 7 天 · 每分钟留存'}
            </span>
          </div>
        )}
      </div>

      {inventory.isError && (
        <p className="mb-3 text-xs text-muted-foreground">
          节点列表暂不可用，当前选择仍然有效。
          <button
            type="button"
            className="ml-1 text-primary hover:underline"
            onClick={() => { void inventory.refetch() }}
          >
            重试
          </button>
        </p>
      )}

      <section
        ref={viewContainer}
        className="min-w-0 space-y-4 rounded-md focus-visible:outline-2 focus-visible:outline-ring scroll-mt-20"
        tabIndex={-1}
        aria-label={trafficViews.find(option => option.value === view)?.label}
      >
        {error && <p className="notice notice-warning" role="alert">{error}</p>}

        {view === 'live' && (
          <TrafficLivePanel
            key={`${search.node ?? ''}|${search.user_id ?? ''}`}
            node={search.node}
            userId={search.user_id}
            nodes={inventory.data ?? []}
            users={mergedUsers}
            search={search}
            update={update}
            onDrill={drill}
          />
        )}
        {view === 'minutes' && (
          <>
            {search.user_id && (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-border/75 bg-muted/30 px-3.5 py-2 text-xs text-muted-foreground">
                <span>分钟级回看按节点记录实时速率，不支持按单用户拆分；如需查看该用户明细，请切换到「历史连接」。</span>
                <button
                  type="button"
                  className="font-medium text-primary hover:underline"
                  onClick={() => update({ traffic_view: 'connections' })}
                >
                  前往历史连接
                </button>
              </div>
            )}
            <TrafficMinutes node={search.node} search={search} update={update} />
          </>
        )}
        {view === 'connections' && !error && <TrafficConnections search={search} update={update} nodes={inventory.data ?? []} users={mergedUsers} />}
        {view === 'managed-users' && !error && (
          search.user_id ? (
            <TrafficUserScopeView userId={search.user_id} search={search} nodes={inventory.data ?? []} update={update} />
          ) : (
            <ManagedUserTraffic
              node={search.node}
              from={search.from}
              to={search.to}
              onSelectUser={user_id => update({ user_id, traffic_view: 'ledger' })}
              onBackToLedger={() => update({ traffic_view: 'ledger' })}
            />
          )
        )}
        {view === 'ledger' && !error && (
          search.user_id
            ? <TrafficUserScopeView userId={search.user_id} search={search} nodes={inventory.data ?? []} update={update} />
            : <TrafficLedger search={search} update={update} />
        )}
      </section>

      <TrafficHistoryPurgeModal
        open={purgeOpen}
        onClose={() => setPurgeOpen(false)}
        nodes={inventory.data ?? []}
        defaultNode={defaultPurgeNode}
        multiSelectedCount={selectedNodeIds.length}
      />
    </div>
  )
}
