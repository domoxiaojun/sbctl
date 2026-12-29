import { useEffect } from 'react'
import { Link, useRouterState } from '@tanstack/react-router'
import { skipToken, useQuery } from '@tanstack/react-query'
import { Button, Tooltip } from 'antd'
import { ArrowDownUp, Bell, Blocks, ChevronRight, LayoutDashboard, ListChecks, LogOut, Server, Settings2, Users } from 'lucide-react'
import { isDemo } from '@/api/client'
import type { Node, Operation, Schema, User } from '@/api/types'
import { recordRecentItem } from '@/lib/recent-items'

const nav = [
  { to: '/', label: '总览', icon: LayoutDashboard, group: '工作台' },
  { to: '/nodes', label: '节点与协议', icon: Server, group: '工作台' },
  { to: '/users', label: '用户与授权', icon: Users, group: '工作台' },
  { to: '/usage', label: '流量统计', icon: ArrowDownUp, group: '工作台' },
  { to: '/alerts', label: '告警中心', icon: Bell, group: '运维' },
  { to: '/operations', label: '操作记录', icon: ListChecks, group: '运维' },
  { to: '/settings', label: '系统与安全', icon: Settings2, group: '系统' },
  ...(isDemo ? [{ to: '/components', label: '组件验收', icon: Blocks, group: '系统' } as const] : []),
] as const

function activeRoute(path: string) {
  return nav.find(({ to }) => path === to || (to !== '/' && path.startsWith(to + '/')))
}

export function Brand() {
  return <div className="brand">
    <span className="brand-mark" aria-hidden="true">
      <svg viewBox="0 0 28 28" fill="none" width="26" height="26">
        <path d="M3 16h5l3.1-8 5.1 13 3.2-7H25" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />
        <circle cx="23" cy="8" r="1.5" fill="currentColor" />
      </svg>
    </span>
    <span className="brand-wordmark"><strong>sbctl</strong><small>运维控制台</small></span>
  </div>
}

export function Breadcrumb({ pathname }: { pathname: string }) {
  const active = activeRoute(pathname)
  const matches = useRouterState({ select: state => state.matches })
  // Subscribe to data already fetched by the detail route; never poll or fetch twice for a breadcrumb.
  const params = matches.at(-1)?.params as { nodeId?: string; userId?: string; operationId?: string } | undefined
  const { nodeId, userId, operationId } = params ?? {}
  const node = useQuery<Node>({ queryKey: ['node', nodeId], queryFn: skipToken, enabled: false })
  const user = useQuery<User>({ queryKey: ['user', userId], queryFn: skipToken, enabled: false })
  const operation = useQuery<Operation>({ queryKey: ['operation', operationId], queryFn: skipToken, enabled: false })
  useEffect(() => {
    if (nodeId && node.data?.name) recordRecentItem({ kind: 'node', id: nodeId, label: node.data.name })
  }, [nodeId, node.data?.name])
  useEffect(() => {
    if (userId && user.data?.display_name) recordRecentItem({ kind: 'user', id: userId, label: user.data.display_name })
  }, [userId, user.data?.display_name])
  const create = pathname === '/nodes/new'
  const setup = !!nodeId && pathname.endsWith('/setup')
  const objectName = create ? '添加节点' : nodeId ? node.data?.name ?? nodeId : userId ? user.data?.display_name ?? userId : operationId ? operation.data?.subject ?? operationId : undefined
  const [currentLabel, parentLabel] = setup ? ['更新绑定', objectName] : [objectName ?? active?.label ?? '未知页面', undefined]
  return <nav className="console-breadcrumb" aria-label="当前位置"><ol>
    {active && objectName && <li><Link to={active.to} activeOptions={{ exact: true }} search={old => ({
      q: old.q, status: old.status, region: old.region, sort: old.sort, archived: old.archived, page: old.page, page_size: old.page_size,
    })}>{active.label}</Link><ChevronRight size={13} aria-hidden="true" /></li>}
    {parentLabel && nodeId && <li><Link to="/nodes/$nodeId" activeOptions={{ exact: true }} params={{ nodeId }} search={old => ({
      q: old.q, status: old.status, region: old.region, sort: old.sort, page: old.page, page_size: old.page_size, node_view: old.node_view,
    })}>{parentLabel}</Link><ChevronRight size={13} aria-hidden="true" /></li>}
    <li className="breadcrumb-current" aria-current="page" title={currentLabel}>{currentLabel}</li>
  </ol></nav>
}

export type AccountProps = { displayName: string; onLogout: () => void; loggingOut: boolean; logoutError: Error | null }

export function ConsoleNavigation({ pathname, compact, mobile, onNavigate, account }: {
  pathname: string; compact?: boolean; mobile?: boolean; onNavigate?: () => void; account: AccountProps
}) {
  const active = activeRoute(pathname)
  const overviewCache = useQuery<Schema['Overview']>({ queryKey: ['overview'], queryFn: skipToken, enabled: false })
  const openAlertCount = overviewCache.data?.alerts.filter(a => a.state === 'open').length ?? 0
  const pendingOpCount = overviewCache.data?.pending_count ?? 0
  return <div className="console-nav-content">
    {!mobile && <div className="console-nav-brand"><Brand /></div>}
    <nav className="console-nav" aria-label={mobile ? '移动导航' : '主导航'}>
      {['工作台', '运维', '系统'].map(group => <div key={group} className="console-nav-group" role="group" aria-label={group}>
        <p className="console-nav-label" aria-hidden="true">{group}</p>
        <ul>{nav.filter(item => item.group === group).map(item => {
          const selected = active?.to === item.to
          const badgeCount = item.to === '/alerts' ? openAlertCount : item.to === '/operations' ? pendingOpCount : 0
          const badgeTone = item.to === '/alerts' ? 'bg-destructive/15 text-destructive' : 'bg-primary/15 text-primary'
          const link = <Link to={item.to} search={{}} activeOptions={{ exact: true }}
            aria-current={pathname === item.to ? 'page' : selected ? 'location' : undefined}
            aria-label={item.label} className="console-nav-link" data-selected={selected || undefined}
            onClick={event => {
              if (!event.ctrlKey && !event.metaKey && !event.shiftKey && !event.altKey && event.button === 0) onNavigate?.()
            }}>
            <item.icon size={17} strokeWidth={1.8} aria-hidden="true" /><span>{item.label}</span>
            {badgeCount > 0 && <span className={`nav-pill-badge ${badgeTone}`} aria-hidden="true">{badgeCount > 99 ? '99+' : badgeCount}</span>}
          </Link>
          return <li key={item.to}>{compact
            ? <Tooltip title={item.label} placement="right">{link}</Tooltip>
            : link}</li>
        })}</ul>
      </div>)}
    </nav>
    <div className="console-account">
      <div className="profile">
        <span className="console-account-monogram" aria-hidden="true">{Array.from(account.displayName.trim())[0]?.toUpperCase() ?? '管'}</span>
        <div className="profile-text"><strong title={account.displayName}>{account.displayName}</strong>{account.displayName !== '管理员' && <small>管理员</small>}</div>
        <Button title="退出登录" aria-label="退出登录" type="text" icon={<LogOut size={17} color="var(--sidebar-muted)" />} loading={account.loggingOut} onClick={account.onLogout} />
      </div>
      {account.logoutError && <p role="alert" className="field-error">{account.logoutError.message}</p>}
    </div>
  </div>
}
