import { reportProbe } from '@/lib/probe'
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { Modal, Tag } from 'antd'
import { Activity, ArrowDownUp, Bell, BellRing, Clock3, Copy, HardDriveDownload, LayoutDashboard, ListChecks, Moon, Plus, Radar, Search, Server, Settings2, ShieldCheck, Sun, Users } from 'lucide-react'
import { api } from '@/api/client'
import { copyText } from '@/lib/format'
import { readRecentItems } from '@/lib/recent-items'
import { useTheme } from '@/lib/theme'
import { toast } from '@/lib/toast'
import { useCommandSearch } from '@/hooks/use-command-search'

type PaletteItem = {
  id: string
  group: string
  keywords: string
  label: ReactNode
  meta: ReactNode
  onSelect: () => void
}

function matchesQuery(keywords: string, tokens: string[]): boolean {
  if (tokens.length === 0) return true
  const lower = keywords.toLowerCase()
  return tokens.every(tok => lower.includes(tok))
}

export function CommandPalette({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  const navigate = useNavigate()
  const client = useQueryClient()
  const { resolvedTheme, setTheme } = useTheme()
  const [search, setSearch] = useState('')
  const [debouncedQ, setDebouncedQ] = useState('')
  const [activeIndex, setActiveIndex] = useState(0)
  const inputRef = useRef<HTMLInputElement>(null)
  const listRef = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (!open) return
    const timer = window.setTimeout(() => inputRef.current?.focus(), 0)
    return () => window.clearTimeout(timer)
  }, [open])

  useEffect(() => {
    const trimmed = search.trim()
    const timer = window.setTimeout(() => setDebouncedQ(trimmed), 220)
    return () => window.clearTimeout(timer)
  }, [search])

  const { mergedNodes, mergedUsers, nodesQuery, usersQuery, remoteNodesQuery, remoteUsersQuery } = useCommandSearch(open, debouncedQ)

  const quickCopySub = useMutation({
    mutationFn: (userId: string) => api.subscriptionLink(userId, crypto.randomUUID()),
    onSuccess: async res => {
      const url = res.adaptive_url || res.mihomo_url || res.url || ''
      if (!url) { toast.error('暂无可用订阅链接'); return }
      const ok = await copyText(url)
      if (ok) toast.success('已复制自适应订阅链接')
      else toast.error('复制失败，请进入用户详情复制')
    },
    onError: err => toast.error(err.message),
  })

  const quickProbeNode = useMutation({
    mutationFn: (nodeId: string) => api.probeNodeEndpoints(nodeId, crypto.randomUUID()),
    onSuccess: async (res, nodeId) => {
      reportProbe(res)
      await Promise.all([
        client.invalidateQueries({ queryKey: ['node-probe-history', nodeId] }),
        client.invalidateQueries({ queryKey: ['nodes'] }),
        client.invalidateQueries({ queryKey: ['node', nodeId] }),
      ])
    },
    onError: err => toast.error(err.message),
  })

  const close = useCallback(() => {
    setSearch('')
    setDebouncedQ('')
    setActiveIndex(0)
    onOpenChange(false)
  }, [onOpenChange])

  const allItems = useMemo<PaletteItem[]>(() => {
    const run = (fn: () => void) => () => {
      setSearch('')
      setDebouncedQ('')
      setActiveIndex(0)
      onOpenChange(false)
      fn()
    }
    const items: PaletteItem[] = []
    const recents = open ? readRecentItems() : []
    for (const recent of recents) {
      items.push({
        id: `recent:${recent.kind}:${recent.id}`,
        group: '最近访问',
        keywords: `recent 最近 ${recent.label} ${recent.id}`,
        label: <span className="flex min-w-0 items-center gap-2"><Clock3 size={14} className="shrink-0 text-primary" /><span className="truncate font-medium">{recent.label}</span><code className="truncate text-xs text-muted-foreground">{recent.id}</code></span>,
        meta: <span className="text-xs text-muted-foreground">{recent.kind === 'node' ? '节点' : '用户'}</span>,
        onSelect: run(() => {
          if (recent.kind === 'node') void navigate({ to: '/nodes/$nodeId', params: { nodeId: recent.id }, search: {} })
          else void navigate({ to: '/users/$userId', params: { userId: recent.id }, search: {} })
        }),
      })
    }
    items.push(
      { id: 'nav-overview', group: '快速跳转', keywords: '总览 overview dashboard 首页', label: <span className="flex items-center gap-2"><LayoutDashboard size={15} />总览</span>, meta: <span className="text-xs text-muted-foreground">G O</span>, onSelect: run(() => { void navigate({ to: '/', search: {} }) }) },
      { id: 'nav-nodes', group: '快速跳转', keywords: '节点与协议 nodes servers 节点列表', label: <span className="flex items-center gap-2"><Server size={15} />节点与协议</span>, meta: <span className="text-xs text-muted-foreground">G N</span>, onSelect: run(() => { void navigate({ to: '/nodes', search: {} }) }) },
      { id: 'nav-nodes-matrix', group: '快速跳转', keywords: '舰队健康矩阵 matrix fleet 节点状态', label: <span className="flex items-center gap-2"><Server size={15} />节点与协议 · 舰队健康矩阵</span>, meta: <span className="text-xs text-muted-foreground">全景矩阵</span>, onSelect: run(() => { void navigate({ to: '/nodes', search: { node_list_mode: 'matrix' } }) }) },
      { id: 'nav-users', group: '快速跳转', keywords: '用户与授权 users subscriptions 订阅', label: <span className="flex items-center gap-2"><Users size={15} />用户与授权</span>, meta: <span className="text-xs text-muted-foreground">G U</span>, onSelect: run(() => { void navigate({ to: '/users', search: {} }) }) },
      { id: 'nav-usage-live', group: '快速跳转', keywords: '流量统计 实时速率 traffic live usage', label: <span className="flex items-center gap-2"><ArrowDownUp size={15} />流量统计 · 实时速率</span>, meta: <span className="text-xs text-muted-foreground">G T</span>, onSelect: run(() => { void navigate({ to: '/usage', search: { traffic_view: 'live' } }) }) },
      { id: 'nav-usage-ledger', group: '快速跳转', keywords: '流量统计 用量账本 ledger 历史统计', label: <span className="flex items-center gap-2"><Activity size={15} />流量统计 · 用量账本</span>, meta: <span className="text-xs text-muted-foreground">统计报表</span>, onSelect: run(() => { void navigate({ to: '/usage', search: { traffic_view: 'ledger' } }) }) },
      { id: 'nav-alerts', group: '快速跳转', keywords: '告警中心 alerts 异常 待处理', label: <span className="flex items-center gap-2"><Bell size={15} />告警中心 · 待处理告警</span>, meta: <span className="text-xs text-muted-foreground">G A</span>, onSelect: run(() => { void navigate({ to: '/alerts', search: { status: 'open' } }) }) },
      { id: 'nav-operations', group: '快速跳转', keywords: '操作记录 operations audit 任务进度', label: <span className="flex items-center gap-2"><ListChecks size={15} />操作记录</span>, meta: <span className="text-xs text-muted-foreground">G L</span>, onSelect: run(() => { void navigate({ to: '/operations', search: {} }) }) },
      { id: 'nav-notifications', group: '快速跳转', keywords: '通知与订阅 telegram webhook bark slack 命名', label: <span className="flex items-center gap-2"><BellRing size={15} />通知与订阅设置</span>, meta: <span className="text-xs text-muted-foreground">系统与安全</span>, onSelect: run(() => { void navigate({ to: '/settings', search: { settings_view: 'notifications' } }) }) },
      { id: 'nav-backup', group: '快速跳转', keywords: '备份与恢复 backup 立即备份', label: <span className="flex items-center gap-2"><HardDriveDownload size={15} />备份与恢复</span>, meta: <span className="text-xs text-muted-foreground">系统与安全</span>, onSelect: run(() => { void navigate({ to: '/settings', search: { settings_view: 'backup' } }) }) },
      { id: 'nav-security', group: '快速跳转', keywords: '账号安全 totp 密码 security', label: <span className="flex items-center gap-2"><ShieldCheck size={15} />账号安全与两步验证</span>, meta: <span className="text-xs text-muted-foreground">系统与安全</span>, onSelect: run(() => { void navigate({ to: '/settings', search: { settings_view: 'security' } }) }) },
      { id: 'nav-health', group: '快速跳转', keywords: '系统运行状态 health settings', label: <span className="flex items-center gap-2"><Settings2 size={15} />系统运行状态</span>, meta: <span className="text-xs text-muted-foreground">G S</span>, onSelect: run(() => { void navigate({ to: '/settings', search: { settings_view: 'health' } }) }) },
      { id: 'act-add-node', group: '常用操作', keywords: '添加节点 新建节点 enroll node', label: <span className="flex items-center gap-2"><Plus size={15} />添加新节点</span>, meta: <span className="text-xs text-muted-foreground">接入引导</span>, onSelect: run(() => { void navigate({ to: '/nodes/new', search: {} }) }) },
      { id: 'act-refresh-all', group: '常用操作', keywords: '刷新数据 refresh reload 同步', label: <span className="flex items-center gap-2"><Activity size={15} />刷新当前控制台数据</span>, meta: <span className="text-xs text-muted-foreground">快捷键 R</span>, onSelect: run(() => { void client.invalidateQueries(); toast.success('正在同步最新数据') }) },
      { id: 'act-theme', group: '常用操作', keywords: '切换主题 深色 浅色 dark light theme', label: <span className="flex items-center gap-2">{resolvedTheme === 'dark' ? <Sun size={15} /> : <Moon size={15} />}切换为{resolvedTheme === 'dark' ? '浅色' : '深色'}主题</span>, meta: <span className="text-xs text-muted-foreground">界面外观</span>, onSelect: run(() => setTheme(resolvedTheme === 'dark' ? 'light' : 'dark')) },
    )
    if (mergedNodes.length > 0) {
      const total = nodesQuery.data?.total ?? mergedNodes.length
      const groupName = `节点（${total}）`
      for (const node of mergedNodes) {
        items.push({
          id: `node:${node.id}`,
          group: groupName,
          keywords: `node ${node.name} ${node.id} ${node.location} ${node.region} ${node.public_host}`,
          label: <span className="flex min-w-0 items-center gap-2"><Server size={14} className="shrink-0 text-muted-foreground" /><span className="truncate font-medium">{node.name}</span><code className="truncate text-xs text-muted-foreground">{node.id}</code></span>,
          meta: <span className="flex shrink-0 items-center gap-1.5">
            <button
              type="button"
              title="立即测延迟"
              aria-label={`探测节点 ${node.name} 延迟`}
              className="inline-flex h-6 items-center gap-1 rounded border border-border bg-card px-1.5 text-[11px] text-muted-foreground hover:border-primary hover:text-primary"
              onClick={e => { e.stopPropagation(); quickProbeNode.mutate(node.id); close() }}
            ><Radar size={11} />测延迟</button>
            <Tag color={node.status === 'online' ? 'success' : node.status === 'degraded' ? 'warning' : 'default'} className="!m-0 shrink-0">{node.status === 'online' ? '在线' : node.status === 'degraded' ? '需关注' : '离线'}</Tag>
          </span>,
          onSelect: run(() => { void navigate({ to: '/nodes/$nodeId', params: { nodeId: node.id }, search: {} }) }),
        })
      }
    }
    if (mergedUsers.length > 0) {
      const total = usersQuery.data?.total ?? mergedUsers.length
      const groupName = `用户（${total}）`
      for (const user of mergedUsers) {
        items.push({
          id: `user:${user.id}`,
          group: groupName,
          keywords: `user ${user.display_name} ${user.note} ${user.id}`,
          label: <span className="flex min-w-0 items-center gap-2"><Users size={14} className="shrink-0 text-muted-foreground" /><span className="truncate font-medium">{user.display_name}</span>{user.note && <span className="truncate text-xs text-muted-foreground">{user.note}</span>}</span>,
          meta: <span className="flex shrink-0 items-center gap-1.5">
            {user.status === 'active' && user.subscription_state === 'published' && (
              <button
                type="button"
                title="一键复制自适应订阅链接"
                aria-label={`复制 ${user.display_name} 订阅链接`}
                className="inline-flex h-6 items-center gap-1 rounded border border-border bg-card px-1.5 text-[11px] text-muted-foreground hover:border-primary hover:text-primary"
                onClick={e => { e.stopPropagation(); quickCopySub.mutate(user.id); close() }}
              ><Copy size={11} />复制订阅</button>
            )}
            <Tag color={user.status === 'active' ? 'success' : user.status === 'disabled' ? 'default' : 'processing'} className="!m-0 shrink-0">{user.status === 'active' ? '已启用' : user.status === 'disabled' ? '已禁用' : '配置中'}</Tag>
          </span>,
          onSelect: run(() => { void navigate({ to: '/users/$userId', params: { userId: user.id }, search: {} }) }),
        })
      }
    }
    return items
  }, [open, navigate, onOpenChange, close, resolvedTheme, setTheme, client, mergedNodes, mergedUsers, nodesQuery.data?.total, usersQuery.data?.total, quickCopySub, quickProbeNode])

  const filtered = useMemo(() => {
    const tokens = search.trim().toLowerCase().split(/\s+/).filter(Boolean)
    return allItems.filter(item => matchesQuery(item.keywords, tokens))
  }, [allItems, search])

  const safeIndex = filtered.length > 0 ? Math.min(activeIndex, filtered.length - 1) : 0

  useEffect(() => {
    if (!open) return
    const selectedEl = listRef.current?.querySelector<HTMLElement>('[data-selected="true"]')
    selectedEl?.scrollIntoView({ block: 'nearest' })
  }, [open, safeIndex, filtered.length])

  const grouped = useMemo(() => {
    const map = new Map<string, Array<{ item: PaletteItem; index: number }>>()
    filtered.forEach((item, index) => {
      const list = map.get(item.group) ?? []
      list.push({ item, index })
      map.set(item.group, list)
    })
    return [...map.entries()]
  }, [filtered])

  return <Modal
    open={open}
    footer={null}
    closable={false}
    width={600}
    destroyOnHidden
    styles={{ body: { padding: 0 } }}
    onCancel={close}
    aria-label="全局快捷命令面板"
  >
    <div
      className="overflow-hidden rounded-lg"
      onKeyDown={event => {
        if (!filtered.length) return
        if (event.key === 'ArrowDown') {
          event.preventDefault()
          setActiveIndex((safeIndex + 1) % filtered.length)
        } else if (event.key === 'ArrowUp') {
          event.preventDefault()
          setActiveIndex((safeIndex - 1 + filtered.length) % filtered.length)
        } else if (event.key === 'Enter') {
          event.preventDefault()
          filtered[safeIndex]?.onSelect()
        }
      }}
    >
      <div className="flex items-center gap-2 border-b px-3.5 py-2.5">
        <Search size={16} className="shrink-0 text-muted-foreground" aria-hidden />
        <input
          ref={inputRef}
          type="text"
          role="combobox"
          aria-expanded="true"
          aria-controls="command-palette-list"
          aria-label="全局快捷命令"
          value={search}
          onChange={e => { setSearch(e.target.value); setActiveIndex(0) }}
          placeholder="搜索页面、节点、用户，或直接测延迟 / 复制订阅…"
          className="w-full bg-transparent text-sm text-foreground outline-none placeholder:text-muted-foreground"
        />
        <kbd className="hidden shrink-0 rounded border bg-muted px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground sm:inline-block">ESC</kbd>
      </div>
      <div ref={listRef} id="command-palette-list" role="listbox" className="max-h-96 overflow-y-auto p-2">
        {filtered.length === 0 ? (
          <div className="py-8 text-center text-sm text-muted-foreground">
            {(remoteNodesQuery.isFetching || remoteUsersQuery.isFetching) ? '正在全库检索…' : '没有找到匹配的页面、节点或用户'}
          </div>
        ) : grouped.map(([group, entries]) => (
          <div key={group} role="group" aria-label={group}>
            <div className="px-3 py-1.5 text-[11px] font-semibold text-muted-foreground">{group}</div>
            {entries.map(({ item, index }) => (
              <div
                key={item.id}
                role="option"
                aria-selected={index === safeIndex}
                data-selected={index === safeIndex ? 'true' : undefined}
                onMouseEnter={() => setActiveIndex(index)}
                onClick={item.onSelect}
                className="flex cursor-pointer items-center justify-between gap-3 rounded-md px-3 py-2 text-sm text-foreground outline-none transition-colors data-[selected=true]:bg-accent data-[selected=true]:text-primary"
              >
                {item.label}
                {item.meta}
              </div>
            ))}
          </div>
        ))}
      </div>
      <div className="flex items-center justify-between border-t bg-muted/25 px-3.5 py-2 text-[11px] text-muted-foreground">
        <span>↑↓ 选择 · Enter 跳转 · / 搜索当前页 · R 刷新</span>
        <span>⌘K / Ctrl+K</span>
      </div>
    </div>
  </Modal>
}

export default CommandPalette
