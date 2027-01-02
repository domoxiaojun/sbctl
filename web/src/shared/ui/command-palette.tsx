import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { skipToken, useQuery, useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { Modal } from 'antd'
import { StatusBadge } from '@/shared/ui/status'
import {
  IconAlerts, IconDesktop, IconDownload, IconMoon, IconNodes, IconOperations, IconOverview,
  IconPlus, IconPulse, IconSearch, IconSettings, IconShield, IconSun,
  IconTraffic, IconUserPlus, IconUsers,
} from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { useTheme } from '@/shared/lib/theme'
import { toast } from '@/shared/lib/toast'
import { generateIdempotencyKey } from '@/shared/lib/format'
import { fetchAllNodes } from '@/shared/lib/grants'
import { submitBackup } from '@/shared/lib/backup-request'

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
  const { theme, resolvedTheme, setTheme } = useTheme()
  const [search, setSearch] = useState('')
  const [debouncedSearch, setDebouncedSearch] = useState('')
  const [activeIndex, setActiveIndex] = useState(0)
  const inputRef = useRef<HTMLInputElement>(null)
  const listRef = useRef<HTMLDivElement>(null)
  const session = useQuery<Schema['Session']>({ queryKey: ['session'], queryFn: skipToken, enabled: false })

  useEffect(() => {
    if (!open) return
    const timer = window.setTimeout(() => inputRef.current?.focus(), 0)
    return () => window.clearTimeout(timer)
  }, [open])

  useEffect(() => {
    const timer = window.setTimeout(() => setDebouncedSearch(search.trim()), 250)
    return () => window.clearTimeout(timer)
  }, [search])

  const nodesQuery = useQuery({
    queryKey: ['command-palette-nodes', debouncedSearch],
    queryFn: ({ signal }) => api.nodes({ view: 'summary', page: 1, page_size: 50, ...(debouncedSearch ? { q: debouncedSearch } : {}) }, signal),
    enabled: open,
    staleTime: 30_000,
  })
  const usersQuery = useQuery({
    queryKey: ['command-palette-users', debouncedSearch],
    queryFn: ({ signal }) => api.users({ view: 'summary', page: 1, page_size: 50, archived: 'false', ...(debouncedSearch ? { q: debouncedSearch } : {}) }, signal),
    enabled: open,
    staleTime: 30_000,
  })

  const close = () => {
    setSearch('')
    setActiveIndex(0)
    onOpenChange(false)
  }

  const allItems = useMemo<PaletteItem[]>(() => {
    const run = (fn: () => void) => () => {
      setSearch('')
      setActiveIndex(0)
      onOpenChange(false)
      fn()
    }
    const items: PaletteItem[] = [
      { id: 'nav-overview', group: '快速跳转', keywords: '总览 overview dashboard 首页', label: <span className="flex items-center gap-2"><IconOverview size={15} />总览</span>, meta: <span className="text-xs text-muted-foreground">工作台</span>, onSelect: run(() => { void navigate({ to: '/', search: {} }) }) },
      { id: 'nav-nodes', group: '快速跳转', keywords: '节点与协议 nodes servers 节点列表', label: <span className="flex items-center gap-2"><IconNodes size={15} />节点与协议</span>, meta: <span className="text-xs text-muted-foreground">节点目录</span>, onSelect: run(() => { void navigate({ to: '/nodes', search: {} }) }) },
      { id: 'nav-routing', group: '快速跳转', keywords: '分流规则 模板 routing rules 策略组', label: <span className="flex items-center gap-2"><IconNodes size={15} />分流规则</span>, meta: <span className="text-xs text-muted-foreground">节点路由</span>, onSelect: run(() => { void navigate({ to: '/nodes', search: { nodes_view: 'routing' } }) }) },
      { id: 'nav-outbounds', group: '快速跳转', keywords: '外部落地池 outbounds 中转 链式代理', label: <span className="flex items-center gap-2"><IconNodes size={15} />外部落地池</span>, meta: <span className="text-xs text-muted-foreground">节点出站</span>, onSelect: run(() => { void navigate({ to: '/nodes', search: { nodes_view: 'outbounds' } }) }) },
      { id: 'nav-users', group: '快速跳转', keywords: '用户与授权 users subscriptions 订阅', label: <span className="flex items-center gap-2"><IconUsers size={15} />用户与授权</span>, meta: <span className="text-xs text-muted-foreground">用户管理</span>, onSelect: run(() => { void navigate({ to: '/users', search: {} }) }) },
      { id: 'nav-usage-live', group: '快速跳转', keywords: '流量统计 实时监控 traffic live usage', label: <span className="flex items-center gap-2"><IconTraffic size={15} />流量统计 · 实时监控</span>, meta: <span className="text-xs text-muted-foreground">实时监控</span>, onSelect: run(() => { void navigate({ to: '/usage', search: { traffic_view: 'live' } }) }) },
      { id: 'nav-usage-ledger', group: '快速跳转', keywords: '流量统计 用量总览 ledger 历史统计', label: <span className="flex items-center gap-2"><IconPulse size={15} />流量统计 · 用量总览</span>, meta: <span className="text-xs text-muted-foreground">统计报表</span>, onSelect: run(() => { void navigate({ to: '/usage', search: { traffic_view: 'ledger' } }) }) },
      { id: 'nav-usage-connections', group: '快速跳转', keywords: '历史连接 connections ip 域名 拦截', label: <span className="flex items-center gap-2"><IconTraffic size={15} />流量统计 · 历史连接</span>, meta: <span className="text-xs text-muted-foreground">历史连接</span>, onSelect: run(() => { void navigate({ to: '/usage', search: { traffic_view: 'connections' } }) }) },
      { id: 'nav-alerts', group: '快速跳转', keywords: '告警中心 alerts 异常', label: <span className="flex items-center gap-2"><IconAlerts size={15} />告警中心</span>, meta: <span className="text-xs text-muted-foreground">运维</span>, onSelect: run(() => { void navigate({ to: '/alerts', search: {} }) }) },
      { id: 'nav-operations', group: '快速跳转', keywords: '操作记录 operations 任务进度', label: <span className="flex items-center gap-2"><IconOperations size={15} />操作记录</span>, meta: <span className="text-xs text-muted-foreground">运维</span>, onSelect: run(() => { void navigate({ to: '/operations', search: {} }) }) },
      { id: 'nav-audit-log', group: '快速跳转', keywords: '审计日志 audit log 安全记录', label: <span className="flex items-center gap-2"><IconOperations size={15} />审计日志</span>, meta: <span className="text-xs text-muted-foreground">操作记录</span>, onSelect: run(() => { void navigate({ to: '/operations', search: { ops_view: 'audit' } }) }) },
      { id: 'nav-health', group: '快速跳转', keywords: '运行状态 health settings', label: <span className="flex items-center gap-2"><IconSettings size={15} />运行状态</span>, meta: <span className="text-xs text-muted-foreground">系统与安全</span>, onSelect: run(() => { void navigate({ to: '/settings', search: { settings_view: 'health' } }) }) },
      { id: 'nav-backup', group: '快速跳转', keywords: '备份与恢复 backup', label: <span className="flex items-center gap-2"><IconDownload size={15} />备份与恢复</span>, meta: <span className="text-xs text-muted-foreground">系统与安全</span>, onSelect: run(() => { void navigate({ to: '/settings', search: { settings_view: 'backup' } }) }) },
      { id: 'nav-notifications', group: '快速跳转', keywords: '通知与订阅 telegram webhook bark slack 命名', label: <span className="flex items-center gap-2"><IconAlerts size={15} />通知与订阅</span>, meta: <span className="text-xs text-muted-foreground">系统与安全</span>, onSelect: run(() => { void navigate({ to: '/settings', search: { settings_view: 'notifications' } }) }) },
      { id: 'nav-security', group: '快速跳转', keywords: '账号安全 totp 密码 security', label: <span className="flex items-center gap-2"><IconShield size={15} />账号安全</span>, meta: <span className="text-xs text-muted-foreground">系统与安全</span>, onSelect: run(() => { void navigate({ to: '/settings', search: { settings_view: 'security' } }) }) },
      { id: 'nav-preferences', group: '快速跳转', keywords: '界面偏好 主题 语言 时区 preferences theme locale', label: <span className="flex items-center gap-2"><IconDesktop size={15} />界面偏好</span>, meta: <span className="text-xs text-muted-foreground">系统与安全</span>, onSelect: run(() => { void navigate({ to: '/settings', search: { settings_view: 'preferences' } }) }) },
      { id: 'act-add-user', group: '常用操作', keywords: '添加用户 新建用户 create user 订阅', label: <span className="flex items-center gap-2"><IconUserPlus size={15} />添加新用户</span>, meta: <span className="text-xs text-muted-foreground">快捷创建</span>, onSelect: run(() => {
        void navigate({ to: '/users', search: { action: 'create' } })
      }) },
      { id: 'act-add-node', group: '常用操作', keywords: '添加节点 新建节点 enroll node', label: <span className="flex items-center gap-2"><IconPlus size={15} />添加新节点</span>, meta: <span className="text-xs text-muted-foreground">接入引导</span>, onSelect: run(() => { void navigate({ to: '/nodes/new', search: {} }) }) },
      { id: 'act-probe-all', group: '常用操作', keywords: '测试延迟 测延迟 probe latency 节点测速', label: <span className="flex items-center gap-2"><IconPulse size={15} />测试全部在线节点延迟</span>, meta: <span className="text-xs text-muted-foreground">在线节点</span>, onSelect: run(() => {
        void fetchAllNodes().then(allNodes => {
          const onlineNodes = allNodes.filter(n => n.enabled !== false && n.status !== 'offline')
          if (!onlineNodes.length) { toast.info('当前没有可测试的在线节点'); return }
          toast.info(`已开始测试 ${onlineNodes.length} 台在线节点延迟…`)
          void Promise.allSettled(onlineNodes.map(n => api.probeNodeEndpoints(n.id, generateIdempotencyKey()))).then(async results => {
            const ok = results.filter(r => r.status === 'fulfilled').length
            await Promise.all([client.invalidateQueries({ queryKey: ['nodes'] }), ...onlineNodes.map(n => client.invalidateQueries({ queryKey: ['node', n.id] }))])
            if (ok === onlineNodes.length) toast.success(`已完成全部 ${ok} 台节点延迟测试`)
            else toast.warning(`完成 ${ok}/${onlineNodes.length} 台节点延迟测试`)
          })
        }).catch(err => toast.error(err instanceof Error ? err.message : '拉取节点清单失败'))
      }) },
      { id: 'act-backup-now', group: '常用操作', keywords: '立即创建备份 backup 系统备份', label: <span className="flex items-center gap-2"><IconDownload size={15} />立即创建系统备份</span>, meta: <span className="text-xs text-muted-foreground">备份</span>, onSelect: run(() => {
        const adminId = session.data?.admin_id
        if (!adminId) { void navigate({ to: '/settings', search: { settings_view: 'backup' } }); return }
        if (client.isMutating({ mutationKey: ['system-backup', adminId] }) > 0) {
          toast.info('备份任务已在执行中，请稍候…')
          return
        }
        toast.info('正在创建系统备份…')
        void submitBackup(adminId, null).then(async () => {
          toast.success('系统备份创建完成')
          await client.invalidateQueries({ queryKey: ['system-health'] })
        }).catch(err => toast.error(err instanceof Error ? err.message : '备份创建失败'))
      }) },
      { id: 'act-verify-backup', group: '常用操作', keywords: '恢复测试 验证恢复点 verify backup', label: <span className="flex items-center gap-2"><IconShield size={15} />执行备份恢复测试</span>, meta: <span className="text-xs text-muted-foreground">恢复测试</span>, onSelect: run(() => {
        toast.info('正在执行备份恢复测试…')
        void api.verifyBackup({}, generateIdempotencyKey()).then(async res => {
          toast.success(`备份恢复测试通过（${res.snapshot}，${res.duration_millis} ms）`)
          await Promise.all([client.invalidateQueries({ queryKey: ['system-health'] }), client.invalidateQueries({ queryKey: ['overview'] })])
        }).catch(err => toast.error(err instanceof Error ? err.message : '备份恢复测试失败'))
      }) },
      { id: 'act-theme', group: '常用操作', keywords: '切换主题 深色 浅色 dark light theme', label: <span className="flex items-center gap-2">{resolvedTheme === 'dark' ? <IconSun size={15} /> : <IconMoon size={15} />}切换为{resolvedTheme === 'dark' ? '浅色' : '深色'}主题</span>, meta: <span className="text-xs text-muted-foreground">界面外观</span>, onSelect: run(() => setTheme(resolvedTheme === 'dark' ? 'light' : 'dark')) },
      ...(theme !== 'system' ? [{ id: 'act-theme-system', group: '常用操作', keywords: '主题 跟随系统 自动 system auto theme', label: <span className="flex items-center gap-2"><IconDesktop size={15} />主题跟随系统</span>, meta: <span className="text-xs text-muted-foreground">界面外观</span>, onSelect: run(() => setTheme('system')) }] : []),
    ]
    const nodes = nodesQuery.data?.items ?? []
    if (nodes.length > 0) {
      const groupName = `节点（${nodes.length}）`
      for (const node of nodes) {
        items.push({
          id: `node:${node.id}`,
          group: groupName,
          keywords: `node ${node.name} ${node.id} ${node.location} ${node.region}`,
          label: <span className="flex min-w-0 items-center gap-2"><IconNodes size={14} className="shrink-0 text-muted-foreground" /><span className="truncate font-medium">{node.name}</span><code className="truncate text-xs text-muted-foreground">{node.id}</code></span>,
          meta: <StatusBadge status={node.status} />,
          onSelect: run(() => { void navigate({ to: '/nodes/$nodeId', params: { nodeId: node.id }, search: {} }) }),
        })
      }
    }
    const users = usersQuery.data?.items ?? []
    if (users.length > 0) {
      const groupName = `用户（${users.length}）`
      for (const user of users) {
        items.push({
          id: `user:${user.id}`,
          group: groupName,
          keywords: `user ${user.display_name} ${user.note} ${user.id}`,
          label: <span className="flex min-w-0 items-center gap-2"><IconUsers size={14} className="shrink-0 text-muted-foreground" /><span className="truncate font-medium">{user.display_name}</span>{user.note && <span className="truncate text-xs text-muted-foreground">{user.note}</span>}</span>,
          meta: <StatusBadge status={user.status} />,
          onSelect: run(() => { void navigate({ to: '/users/$userId', params: { userId: user.id }, search: {} }) }),
        })
      }
    }
    return items
  }, [navigate, client, session.data?.admin_id, onOpenChange, theme, resolvedTheme, setTheme, nodesQuery.data?.items, usersQuery.data?.items])

  const filtered = useMemo(() => {
    const tokens = search.trim().toLowerCase().split(/\s+/).filter(Boolean)
    return allItems.filter(item => matchesQuery(item.keywords, tokens))
  }, [allItems, search])

  const safeIndex = filtered.length > 0 ? Math.min(activeIndex, filtered.length - 1) : 0
  useEffect(() => {
    const activeEl = listRef.current?.querySelector<HTMLElement>('[data-selected="true"]')
    activeEl?.scrollIntoView({ block: 'nearest' })
  }, [safeIndex, open])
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
    width={580}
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
      <div className="flex items-center gap-2.5 border-b border-[var(--soft-border)] px-4 py-3">
        <IconSearch size={16} className="shrink-0 text-muted-foreground" />
        <input
          ref={inputRef}
          type="text"
          role="combobox"
          aria-expanded="true"
          aria-controls="command-palette-list"
          aria-label="全局快捷命令"
          value={search}
          onChange={e => { setSearch(e.target.value); setActiveIndex(0) }}
          placeholder="搜索页面、节点、用户或快捷操作…"
          className="w-full bg-transparent text-sm text-foreground outline-none placeholder:text-muted-foreground"
        />
        <kbd className="hidden shrink-0 rounded border bg-muted px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground sm:inline-block">ESC</kbd>
      </div>
      <div ref={listRef} id="command-palette-list" role="listbox" className="max-h-96 overflow-y-auto p-2">
        {filtered.length === 0 ? (
          <div className="py-8 text-center text-sm text-muted-foreground">没有找到匹配的页面、节点或用户</div>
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
                className="flex cursor-pointer items-center justify-between gap-3 rounded-lg border border-transparent px-3 py-2 text-sm text-foreground outline-none transition-all data-[selected=true]:border-primary/25 data-[selected=true]:bg-accent data-[selected=true]:text-primary data-[selected=true]:shadow-xs"
              >
                {item.label}
                {item.meta}
              </div>
            ))}
          </div>
        ))}
      </div>
      <div className="flex items-center justify-between border-t bg-muted/25 px-3.5 py-2 text-[11px] text-muted-foreground">
        <span>↑↓ 选择 · Enter 跳转 · Esc 关闭</span>
        <span>⌘K / Ctrl+K</span>
      </div>
    </div>
  </Modal>
}

export default CommandPalette
