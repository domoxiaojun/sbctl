import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import { Link, Outlet, useRouterState } from '@tanstack/react-router'
import { skipToken, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Button, Drawer, Input, Tooltip } from 'antd'
import { ArrowDownUp, Bell, Blocks, ChevronRight, FlaskConical, LayoutDashboard, ListChecks, LogOut, Menu, Moon, PanelLeftClose, PanelLeftOpen, Search, Server, Settings2, Sun, Users } from 'lucide-react'
import { api, ApiError, isDemo } from '@/api/client'
import type { Node, Operation, User } from '@/api/types'
import { DataState } from '@/components/business/data-state'
import { PendingRequestNotice } from '@/components/business/pending-request-notice'
import { useTheme } from '@/lib/theme'
import { clearPendingBackup } from '@/lib/backup-request'
import { clearPendingRequest } from '@/lib/pending-request'
import { clearAllNodeJobs } from '@/lib/node-jobs'
import { useTimezone } from '@/lib/timezone'
import { useIsMobile } from '@/hooks/use-mobile'

const CommandPalette = lazy(() => import('@/components/business/command-palette'))

function clearSessionWorkspaceState() {
  clearPendingRequest()
  clearPendingBackup()
  clearAllNodeJobs()
  try {
    for (let i = sessionStorage.length - 1; i >= 0; i--) {
      const k = sessionStorage.key(i)
      if (k?.startsWith('sbctl-node-management:')) sessionStorage.removeItem(k)
    }
  } catch { /* Best effort */ }
}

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

function Login({ notice, onClearNotice }: { notice?: string; onClearNotice?: () => void }) {
  const [name, setName] = useState(''), [password, setPassword] = useState(''), [totpRequired, setTotpRequired] = useState(false), [totpCode, setTotpCode] = useState(''), client = useQueryClient()
  const login = useMutation({
    mutationFn: () => api.login({ login_name: name, password, ...(totpCode.trim() ? { totp_code: totpCode.trim() } : {}) }),
    onSuccess: session => {
      setPassword('')
      setTotpCode('')
      setTotpRequired(false)
      onClearNotice?.()
      client.setQueryData(['session'], session)
    },
    onError: error => {
      if (error instanceof ApiError && (error.code === 'TOTP_REQUIRED' || error.code === 'TOTP_INVALID')) {
        setTotpRequired(true)
      }
    },
  })
  return <div className="login-page">
    <main className="login-panel">
      <Brand />
      <div className="login-heading"><h1>登录控制台</h1><p>使用管理员账号访问主控。</p></div>
      {notice && <Alert showIcon type="warning" title={notice} className="mb-5" />}
      <form onSubmit={e => { e.preventDefault(); login.mutate() }} className="space-y-5">
        <div className="field"><label htmlFor="login-name">管理员账号</label><Input size="large" required autoComplete="username" id="login-name" placeholder="输入管理员账号" value={name} onChange={e => setName(e.target.value)} /></div>
        <div className="field"><label htmlFor="password">密码</label><Input.Password size="large" required id="password" autoComplete="current-password" placeholder="输入密码" value={password} onChange={e => setPassword(e.target.value)} /></div>
        {totpRequired && <div className="field">
          <label htmlFor="totp-code">两步验证码 / 备用恢复码</label>
          <Input size="large" required id="totp-code" autoComplete="one-time-code" placeholder="输入 6 位动态码或备用恢复码" value={totpCode} onChange={e => setTotpCode(e.target.value)} />
          <p className="text-xs text-muted-foreground">若设备遗失，可输入启用时保存的一次性恢复码（或在主控执行 <code>sbctl reset-totp</code>）。</p>
        </div>}
        {login.error && <p role="alert" className="field-error">{login.error.message}</p>}
        <Button type="primary" htmlType="submit" size="large" block loading={login.isPending}>{login.isPending ? '正在登录…' : '登录'}</Button>
      </form>
      {isDemo && <p className="login-note">演示环境：任意填写即可体验，请勿输入真实密码。</p>}
    </main>
  </div>
}

function Breadcrumb({ pathname }: { pathname: string }) {
  const active = activeRoute(pathname)
  const matches = useRouterState({ select: state => state.matches })
  // Subscribe to data already fetched by the detail route; never poll or fetch twice for a breadcrumb.
  const params = matches.at(-1)?.params as { nodeId?: string; userId?: string; operationId?: string } | undefined
  const { nodeId, userId, operationId } = params ?? {}
  const node = useQuery<Node>({ queryKey: ['node', nodeId], queryFn: skipToken, enabled: false })
  const user = useQuery<User>({ queryKey: ['user', userId], queryFn: skipToken, enabled: false })
  const operation = useQuery<Operation>({ queryKey: ['operation', operationId], queryFn: skipToken, enabled: false })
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

type AccountProps = { displayName: string; onLogout: () => void; loggingOut: boolean; logoutError: Error | null }

function ConsoleNavigation({ pathname, compact, mobile, onNavigate, account }: {
  pathname: string; compact?: boolean; mobile?: boolean; onNavigate?: () => void; account: AccountProps
}) {
  const active = activeRoute(pathname)
  return <div className="console-nav-content">
    {!mobile && <div className="console-nav-brand"><Brand /></div>}
    <nav className="console-nav" aria-label={mobile ? '移动导航' : '主导航'}>
      {['工作台', '运维', '系统'].map(group => <div key={group} className="console-nav-group" role="group" aria-label={group}>
        <p className="console-nav-label" aria-hidden="true">{group}</p>
        <ul>{nav.filter(item => item.group === group).map(item => {
          const selected = active?.to === item.to
          const link = <Link to={item.to} search={{}} activeOptions={{ exact: true }}
            aria-current={pathname === item.to ? 'page' : selected ? 'location' : undefined}
            aria-label={item.label} className="console-nav-link" data-selected={selected || undefined}
            onClick={event => {
              if (!event.ctrlKey && !event.metaKey && !event.shiftKey && !event.altKey && event.button === 0) onNavigate?.()
            }}>
            <item.icon size={17} strokeWidth={1.8} aria-hidden="true" /><span>{item.label}</span>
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

function ConsoleLayout(account: AccountProps) {
  const pathname = useRouterState({ select: state => state.location.pathname })
  const isMobile = useIsMobile()
  const [menuOpen, setMenuOpen] = useState(false)
  const [paletteOpen, setPaletteOpen] = useState(false)
  const [compact, setCompact] = useState(() => {
    try { return localStorage.getItem('sbctl-nav-compact') === '1' } catch { return false }
  })
  const navigateFromMenu = useRef(false)
  const menuTrigger = useRef<HTMLButtonElement | HTMLAnchorElement>(null)
  const { resolvedTheme, setTheme } = useTheme()
  const { label: tzLabel } = useTimezone()
  const [offline, setOffline] = useState(() => !navigator.onLine)
  const themeLabel = resolvedTheme === 'dark' ? '切换浅色主题' : '切换深色主题'
  const navLabel = isMobile ? '打开导航' : compact ? '展开侧栏' : '收起侧栏'
  const NavIcon = isMobile ? Menu : compact ? PanelLeftOpen : PanelLeftClose
  useEffect(() => {
    if (!document.querySelector('[role="dialog"][aria-modal="true"]')) {
      document.getElementById('main-content')?.focus({ preventScroll: true })
    }
  }, [pathname])
  useEffect(() => {
    const onOffline = () => setOffline(true)
    const onOnline = () => setOffline(false)
    const onKeyDown = (event: KeyboardEvent) => {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
        event.preventDefault()
        setPaletteOpen(prev => !prev)
      }
    }
    window.addEventListener('offline', onOffline)
    window.addEventListener('online', onOnline)
    window.addEventListener('keydown', onKeyDown)
    return () => {
      window.removeEventListener('offline', onOffline)
      window.removeEventListener('online', onOnline)
      window.removeEventListener('keydown', onKeyDown)
    }
  }, [])

  return <div className="console-shell" data-compact={compact || undefined}>
    <a className="skip-link" href="#main-content">跳到主要内容</a>
    {!isMobile && <aside className="console-sidebar"><ConsoleNavigation pathname={pathname} compact={compact} account={account} /></aside>}
    {isMobile && <Drawer rootClassName="console-drawer" open={menuOpen} placement="left" size={280}
      title={<Brand />} focusable={{ trap: true, focusTriggerAfterClose: false }} closable={{ 'aria-label': '关闭导航' }}
      onClose={() => { navigateFromMenu.current = false; setMenuOpen(false) }}
      afterOpenChange={open => {
        if (open) return
        if (navigateFromMenu.current) document.getElementById('main-content')?.focus({ preventScroll: true })
        else menuTrigger.current?.focus({ preventScroll: true })
      }}>
      <ConsoleNavigation pathname={pathname} mobile account={account} onNavigate={() => {
        navigateFromMenu.current = true
        setMenuOpen(false)
      }} />
    </Drawer>}
    <div className="console-body">
      <header className="topbar">
        <div className="topbar-location">
          <Button ref={menuTrigger} type="text" aria-label={navLabel} title={navLabel}
            aria-expanded={isMobile ? menuOpen : !compact} icon={<NavIcon size={19} />}
            onClick={() => {
              if (isMobile) { navigateFromMenu.current = false; setMenuOpen(true); return }
              const next = !compact
              setCompact(next)
              try { localStorage.setItem('sbctl-nav-compact', next ? '1' : '0') } catch { /* Optional preference. */ }
            }} />
          <Breadcrumb pathname={pathname} />
        </div>
        <div className="topbar-actions">
          <Button
            size="small"
            aria-label="快捷搜索命令面板"
            title="快捷搜索 (⌘K / Ctrl+K)"
            icon={<Search size={14} />}
            onClick={() => setPaletteOpen(true)}
            className="text-muted-foreground"
          >
            <span className="hide-small">快捷搜索</span>
            <kbd className="hide-small ml-1 rounded border bg-muted px-1 font-mono text-[10px] text-muted-foreground">⌘K</kbd>
          </Button>
          {isDemo && <span className="console-preview-badge" title="数据与操作仅供演示，不连接服务器"><FlaskConical size={13} />演示环境<span className="sr-only">，数据与操作仅供演示，不连接服务器</span></span>}
          <Button type="text" className="!h-9 !w-9" aria-label={themeLabel} title={themeLabel}
            onClick={() => setTheme(resolvedTheme === 'dark' ? 'light' : 'dark')}
            icon={resolvedTheme === 'dark' ? <Sun size={18} /> : <Moon size={18} />} />
        </div>
      </header>
      {paletteOpen && <Suspense fallback={null}><CommandPalette open={paletteOpen} onOpenChange={setPaletteOpen} /></Suspense>}
      {offline && <Alert type="warning" title="浏览器已离线。恢复联网后将自动同步。" showIcon className="mx-5 mt-4" />}

      <main id="main-content" tabIndex={-1} className="main-content"><PendingRequestNotice /><Outlet /></main>
      <footer className="app-footer"><span>sbctl <span className="footer-divider">/</span> 运维控制台</span><span>显示时区：{tzLabel}</span></footer>
    </div>
  </div>
}

export default function Shell() {
  const client = useQueryClient()
  const [expiredNotice, setExpiredNotice] = useState('')
  const session = useQuery({ queryKey: ['session'], queryFn: ({ signal }) => api.session(signal), retry: false, staleTime: 60_000 })
  const logout = useMutation({ mutationFn: () => api.logout(), onSuccess: async () => { setExpiredNotice(''); await client.cancelQueries(); client.removeQueries({ predicate: query => query.queryKey[0] !== 'session' }); client.getMutationCache().clear(); clearSessionWorkspaceState(); client.setQueryData(['session'], null) } })
  useEffect(() => {
    const expired = () => {
      setExpiredNotice('登录状态已过期，请重新登录。')
      void client.cancelQueries().then(() => {
        client.removeQueries({ predicate: query => query.queryKey[0] !== 'session' })
        client.getMutationCache().clear()
        clearSessionWorkspaceState()
        client.setQueryData(['session'], null)
      })
    }
    window.addEventListener('sbctl-session-expired', expired)
    return () => window.removeEventListener('sbctl-session-expired', expired)
  }, [client])
  if (session.isPending) return <div className="login-page"><DataState loading /></div>
  if (session.error instanceof ApiError && session.error.status === 401) return <Login notice={expiredNotice} onClearNotice={() => setExpiredNotice('')} />
  if (session.error) return <div className="login-page"><div className="login-panel"><Brand /><DataState error={session.error} retry={() => session.refetch()} /></div></div>
  if (!session.data) return <Login notice={expiredNotice} onClearNotice={() => setExpiredNotice('')} />
  return <ConsoleLayout displayName={session.data.display_name} onLogout={() => logout.mutate()} loggingOut={logout.isPending} logoutError={logout.error} />
}
