import { useEffect, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { Command } from 'cmdk'
import { Modal, Tag } from 'antd'
import { Activity, ArrowDownUp, Bell, BellRing, HardDriveDownload, LayoutDashboard, ListChecks, Moon, Plus, Search, Server, Settings2, ShieldCheck, Sun, Users } from 'lucide-react'
import { api } from '@/api/client'
import { useTheme } from '@/lib/theme'

export function CommandPalette({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  const navigate = useNavigate()
  const { resolvedTheme, setTheme } = useTheme()
  const [search, setSearch] = useState('')

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
        event.preventDefault()
        onOpenChange(!open)
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [open, onOpenChange])

  const nodesQuery = useQuery({
    queryKey: ['command-palette-nodes'],
    queryFn: ({ signal }) => api.nodes({ page: 1, page_size: 50 }, signal),
    enabled: open,
    staleTime: 30_000,
  })
  const usersQuery = useQuery({
    queryKey: ['command-palette-users'],
    queryFn: ({ signal }) => api.users({ page: 1, page_size: 50, archived: 'false' }, signal),
    enabled: open,
    staleTime: 30_000,
  })

  const run = (fn: () => void) => {
    setSearch('')
    onOpenChange(false)
    fn()
  }

  const itemClass = 'flex cursor-pointer items-center justify-between gap-3 rounded-md px-3 py-2 text-sm text-foreground outline-none transition-colors data-[selected=true]:bg-accent data-[selected=true]:text-primary'
  const groupHeadingClass = '[&_[cmdk-group-heading]]:px-3 [&_[cmdk-group-heading]]:py-1.5 [&_[cmdk-group-heading]]:text-[11px] [&_[cmdk-group-heading]]:font-semibold [&_[cmdk-group-heading]]:text-muted-foreground'

  return <Modal
    open={open}
    footer={null}
    closable={false}
    width={580}
    destroyOnHidden
    styles={{ body: { padding: 0 } }}
    onCancel={() => { setSearch(''); onOpenChange(false) }}
    aria-label="全局快捷命令面板"
  >
    <Command label="全局快捷命令" loop className="overflow-hidden rounded-lg">
      <div className="flex items-center gap-2 border-b px-3.5 py-2.5">
        <Search size={16} className="shrink-0 text-muted-foreground" aria-hidden />
        <Command.Input
          autoFocus
          value={search}
          onValueChange={setSearch}
          placeholder="搜索页面、节点、用户或快捷操作…"
          className="w-full bg-transparent text-sm text-foreground outline-none placeholder:text-muted-foreground"
        />
        <kbd className="hidden shrink-0 rounded border bg-muted px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground sm:inline-block">ESC</kbd>
      </div>
      <Command.List className="max-h-96 overflow-y-auto p-2">
        <Command.Empty className="py-8 text-center text-sm text-muted-foreground">没有找到匹配的页面、节点或用户</Command.Empty>

        <Command.Group heading="快速跳转" className={groupHeadingClass}>
          <Command.Item value="总览 overview dashboard 首页" className={itemClass} onSelect={() => run(() => { void navigate({ to: '/', search: {} }) })}>
            <span className="flex items-center gap-2"><LayoutDashboard size={15} />总览</span>
            <span className="text-xs text-muted-foreground">工作台</span>
          </Command.Item>
          <Command.Item value="节点与协议 nodes servers 节点列表" className={itemClass} onSelect={() => run(() => { void navigate({ to: '/nodes', search: {} }) })}>
            <span className="flex items-center gap-2"><Server size={15} />节点与协议</span>
            <span className="text-xs text-muted-foreground">节点目录</span>
          </Command.Item>
          <Command.Item value="用户与授权 users subscriptions 订阅" className={itemClass} onSelect={() => run(() => { void navigate({ to: '/users', search: {} }) })}>
            <span className="flex items-center gap-2"><Users size={15} />用户与授权</span>
            <span className="text-xs text-muted-foreground">用户管理</span>
          </Command.Item>
          <Command.Item value="流量统计 实时速率 traffic live usage" className={itemClass} onSelect={() => run(() => { void navigate({ to: '/usage', search: { traffic_view: 'live' } }) })}>
            <span className="flex items-center gap-2"><ArrowDownUp size={15} />流量统计 · 实时速率</span>
            <span className="text-xs text-muted-foreground">实时监控</span>
          </Command.Item>
          <Command.Item value="流量统计 用量账本 ledger 历史统计" className={itemClass} onSelect={() => run(() => { void navigate({ to: '/usage', search: { traffic_view: 'ledger' } }) })}>
            <span className="flex items-center gap-2"><Activity size={15} />流量统计 · 用量账本</span>
            <span className="text-xs text-muted-foreground">统计报表</span>
          </Command.Item>
          <Command.Item value="告警中心 alerts 异常" className={itemClass} onSelect={() => run(() => { void navigate({ to: '/alerts', search: {} }) })}>
            <span className="flex items-center gap-2"><Bell size={15} />告警中心</span>
            <span className="text-xs text-muted-foreground">运维</span>
          </Command.Item>
          <Command.Item value="操作记录 operations audit 任务进度" className={itemClass} onSelect={() => run(() => { void navigate({ to: '/operations', search: {} }) })}>
            <span className="flex items-center gap-2"><ListChecks size={15} />操作记录</span>
            <span className="text-xs text-muted-foreground">运维</span>
          </Command.Item>
          <Command.Item value="通知与订阅 telegram webhook bark slack 命名" className={itemClass} onSelect={() => run(() => { void navigate({ to: '/settings', search: { settings_view: 'notifications' } }) })}>
            <span className="flex items-center gap-2"><BellRing size={15} />通知与订阅设置</span>
            <span className="text-xs text-muted-foreground">系统与安全</span>
          </Command.Item>
          <Command.Item value="备份与恢复 backup" className={itemClass} onSelect={() => run(() => { void navigate({ to: '/settings', search: { settings_view: 'backup' } }) })}>
            <span className="flex items-center gap-2"><HardDriveDownload size={15} />备份与恢复</span>
            <span className="text-xs text-muted-foreground">系统与安全</span>
          </Command.Item>
          <Command.Item value="账号安全 totp 密码 security" className={itemClass} onSelect={() => run(() => { void navigate({ to: '/settings', search: { settings_view: 'security' } }) })}>
            <span className="flex items-center gap-2"><ShieldCheck size={15} />账号安全与两步验证</span>
            <span className="text-xs text-muted-foreground">系统与安全</span>
          </Command.Item>
          <Command.Item value="系统运行状态 health settings" className={itemClass} onSelect={() => run(() => { void navigate({ to: '/settings', search: { settings_view: 'health' } }) })}>
            <span className="flex items-center gap-2"><Settings2 size={15} />系统运行状态</span>
            <span className="text-xs text-muted-foreground">系统与安全</span>
          </Command.Item>
        </Command.Group>

        <Command.Group heading="常用操作" className={groupHeadingClass}>
          <Command.Item value="添加节点 新建节点 enroll node" className={itemClass} onSelect={() => run(() => { void navigate({ to: '/nodes/new', search: {} }) })}>
            <span className="flex items-center gap-2"><Plus size={15} />添加新节点</span>
            <span className="text-xs text-muted-foreground">接入引导</span>
          </Command.Item>
          <Command.Item value="切换主题 深色 浅色 dark light theme" className={itemClass} onSelect={() => run(() => setTheme(resolvedTheme === 'dark' ? 'light' : 'dark'))}>
            <span className="flex items-center gap-2">{resolvedTheme === 'dark' ? <Sun size={15} /> : <Moon size={15} />}切换为{resolvedTheme === 'dark' ? '浅色' : '深色'}主题</span>
            <span className="text-xs text-muted-foreground">界面外观</span>
          </Command.Item>
        </Command.Group>

        {!!nodesQuery.data?.items.length && (
          <Command.Group heading={`节点（${nodesQuery.data.items.length}）`} className={groupHeadingClass}>
            {nodesQuery.data.items.map(node => (
              <Command.Item
                key={node.id}
                value={`node ${node.name} ${node.id} ${node.location} ${node.region}`}
                className={itemClass}
                onSelect={() => run(() => { void navigate({ to: '/nodes/$nodeId', params: { nodeId: node.id }, search: {} }) })}
              >
                <span className="flex min-w-0 items-center gap-2">
                  <Server size={14} className="shrink-0 text-muted-foreground" />
                  <span className="truncate font-medium">{node.name}</span>
                  <code className="truncate text-xs text-muted-foreground">{node.id}</code>
                </span>
                <Tag color={node.status === 'online' ? 'success' : node.status === 'degraded' ? 'warning' : 'default'} className="!m-0 shrink-0">
                  {node.status === 'online' ? '在线' : node.status === 'degraded' ? '需关注' : '离线'}
                </Tag>
              </Command.Item>
            ))}
          </Command.Group>
        )}

        {!!usersQuery.data?.items.length && (
          <Command.Group heading={`用户（${usersQuery.data.items.length}）`} className={groupHeadingClass}>
            {usersQuery.data.items.map(user => (
              <Command.Item
                key={user.id}
                value={`user ${user.display_name} ${user.note} ${user.id}`}
                className={itemClass}
                onSelect={() => run(() => { void navigate({ to: '/users/$userId', params: { userId: user.id }, search: {} }) })}
              >
                <span className="flex min-w-0 items-center gap-2">
                  <Users size={14} className="shrink-0 text-muted-foreground" />
                  <span className="truncate font-medium">{user.display_name}</span>
                  {user.note && <span className="truncate text-xs text-muted-foreground">{user.note}</span>}
                </span>
                <Tag color={user.status === 'active' ? 'success' : user.status === 'disabled' ? 'default' : 'processing'} className="!m-0 shrink-0">
                  {user.status === 'active' ? '已启用' : user.status === 'disabled' ? '已禁用' : '配置中'}
                </Tag>
              </Command.Item>
            ))}
          </Command.Group>
        )}
      </Command.List>
      <div className="flex items-center justify-between border-t bg-muted/25 px-3.5 py-2 text-[11px] text-muted-foreground">
        <span>↑↓ 选择 · Enter 跳转 · Esc 关闭</span>
        <span>⌘K / Ctrl+K</span>
      </div>
    </Command>
  </Modal>
}
