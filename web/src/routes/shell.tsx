import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import { Outlet, useNavigate, useRouterState } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Button, Drawer, Input, Modal } from 'antd'
import { FlaskConical, Keyboard, Menu, Moon, PanelLeftClose, PanelLeftOpen, Search, Sun } from 'lucide-react'
import { api, ApiError, isDemo } from '@/api/client'
import { DataState } from '@/components/business/data-state'
import { PendingRequestNotice } from '@/components/business/pending-request-notice'
import { useTheme } from '@/lib/theme'
import { clearPendingBackup } from '@/lib/backup-request'
import { clearPendingRequest } from '@/lib/pending-request'
import { clearAllNodeJobs } from '@/lib/node-jobs'
import { clearRecentItems } from '@/lib/recent-items'
import { useTimezone } from '@/lib/timezone'
import { useIsMobile } from '@/hooks/use-mobile'
import { Brand, Breadcrumb, ConsoleNavigation, type AccountProps } from '@/components/business/console-navigation'

const CommandPalette = lazy(() => import('@/components/business/command-palette'))

function clearSessionWorkspaceState() {
  clearPendingRequest()
  clearPendingBackup()
  clearAllNodeJobs()
  clearRecentItems()
  try {
    for (let i = sessionStorage.length - 1; i >= 0; i--) {
      const k = sessionStorage.key(i)
      if (k?.startsWith('sbctl-node-management:')) sessionStorage.removeItem(k)
    }
  } catch { /* Best effort */ }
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
        <div className="field"><label htmlFor="login-name">管理员账号</label><Input size="large" required autoFocus autoComplete="username" id="login-name" placeholder="输入管理员账号" value={name} onChange={e => setName(e.target.value)} /></div>
        <div className="field"><label htmlFor="password">密码</label><Input.Password size="large" required id="password" autoComplete="current-password" placeholder="输入密码" value={password} onChange={e => setPassword(e.target.value)} /></div>
        {totpRequired && <div className="field">
          <label htmlFor="totp-code">两步验证码 / 备用恢复码</label>
          <Input size="large" required autoFocus id="totp-code" autoComplete="one-time-code" placeholder="输入 6 位动态码或备用恢复码" value={totpCode} onChange={e => setTotpCode(e.target.value)} />
          <p className="text-xs text-muted-foreground">若设备遗失，可输入启用时保存的一次性恢复码（或在主控执行 <code>sbctl reset-totp</code>）。</p>
        </div>}
        {login.error && <p role="alert" className="field-error">{login.error.message}</p>}
        <Button type="primary" htmlType="submit" size="large" block loading={login.isPending}>{login.isPending ? '正在登录…' : '登录'}</Button>
      </form>
      {isDemo && <p className="login-note">演示环境：任意填写即可体验，请勿输入真实密码。</p>}
    </main>
  </div>
}

function ConsoleLayout(account: AccountProps) {
  const client = useQueryClient()
  const navigate = useNavigate()
  const pathname = useRouterState({ select: state => state.location.pathname })
  const isMobile = useIsMobile()
  const [menuOpen, setMenuOpen] = useState(false)
  const [paletteOpen, setPaletteOpen] = useState(false)
  const [shortcutsOpen, setShortcutsOpen] = useState(false)
  const chordRef = useRef<{ key: string; at: number } | null>(null)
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
        return
      }
      if (event.metaKey || event.ctrlKey || event.altKey) return
      const target = event.target as HTMLElement | null
      const inEditable = !!target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.tagName === 'SELECT' || target.isContentEditable)
      if (inEditable || document.querySelector('[role="dialog"][aria-modal="true"]')) return
      if (event.key === '/') {
        const searchInput = document.querySelector<HTMLInputElement>('#main-content .search-field input, #main-content input[type="search"]')
        if (searchInput) {
          event.preventDefault()
          searchInput.focus()
          searchInput.select()
        }
        return
      }
      if (event.key === '?') {
        event.preventDefault()
        setShortcutsOpen(prev => !prev)
        return
      }
      const lower = event.key.toLowerCase()
      const nowMs = Date.now()
      if (chordRef.current && chordRef.current.key === 'g' && nowMs - chordRef.current.at <= 900) {
        chordRef.current = null
        const routes: Record<string, () => void> = {
          o: () => { void navigate({ to: '/', search: {} }) },
          n: () => { void navigate({ to: '/nodes', search: {} }) },
          u: () => { void navigate({ to: '/users', search: {} }) },
          t: () => { void navigate({ to: '/usage', search: {} }) },
          a: () => { void navigate({ to: '/alerts', search: {} }) },
          l: () => { void navigate({ to: '/operations', search: {} }) },
          s: () => { void navigate({ to: '/settings', search: {} }) },
        }
        if (routes[lower]) {
          event.preventDefault()
          routes[lower]()
          return
        }
      }
      if (lower === 'g') {
        chordRef.current = { key: 'g', at: nowMs }
        return
      }
      if (lower === 'r') {
        event.preventDefault()
        void client.invalidateQueries({ predicate: q => q.queryKey[0] !== 'session' })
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
  }, [client, navigate])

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
          <Button type="text" className="!h-9 !w-9 hide-small" aria-label="快捷键速查" title="快捷键速查 (?)"
            onClick={() => setShortcutsOpen(true)}
            icon={<Keyboard size={17} />} />
          <Button type="text" className="!h-9 !w-9" aria-label={themeLabel} title={themeLabel}
            onClick={() => setTheme(resolvedTheme === 'dark' ? 'light' : 'dark')}
            icon={resolvedTheme === 'dark' ? <Sun size={18} /> : <Moon size={18} />} />
        </div>
      </header>
      {paletteOpen && <Suspense fallback={null}><CommandPalette open={paletteOpen} onOpenChange={setPaletteOpen} /></Suspense>}
      <Modal
        open={shortcutsOpen}
        onCancel={() => setShortcutsOpen(false)}
        footer={null}
        width={460}
        destroyOnHidden
        title="控制台快捷键"
      >
        <div className="space-y-4 text-sm">
          <div>
            <div className="mb-2 text-xs font-semibold text-muted-foreground">全局操作</div>
            <dl className="divide-y rounded-lg border">
              {[
                ['打开命令面板（搜索 / 测延迟 / 复制订阅）', '⌘K / Ctrl+K'],
                ['聚焦当前页面搜索框', '/'],
                ['刷新当前控制台数据', 'R'],
                ['显示快捷键速查', '?'],
              ].map(([desc, keys]) => (
                <div key={desc} className="flex items-center justify-between gap-3 px-3 py-2 text-xs">
                  <span className="text-foreground">{desc}</span>
                  <kbd className="rounded border bg-muted px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground">{keys}</kbd>
                </div>
              ))}
            </dl>
          </div>
          <div>
            <div className="mb-2 text-xs font-semibold text-muted-foreground">极速跳转（先按 G 再按目标键）</div>
            <dl className="grid grid-cols-2 gap-1.5">
              {[
                ['G O', '全局总览'],
                ['G N', '节点与协议'],
                ['G U', '用户与授权'],
                ['G T', '流量统计'],
                ['G A', '告警中心'],
                ['G L', '操作记录'],
                ['G S', '系统与安全'],
              ].map(([keys, label]) => (
                <div key={keys} className="flex items-center justify-between rounded-md border bg-muted/20 px-2.5 py-1.5 text-xs">
                  <span>{label}</span>
                  <kbd className="rounded border bg-card px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground">{keys}</kbd>
                </div>
              ))}
            </dl>
          </div>
        </div>
      </Modal>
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
  if (session.isPending) return <div className="console-boot" role="status" aria-label="正在加载控制台"><div className="console-boot-card"><Brand /><span className="inline-flex items-center gap-2 text-xs text-muted-foreground"><span className="status-dot text-primary" data-pulse="true" aria-hidden="true" />正在校验管理员会话…</span></div></div>
  if (session.error instanceof ApiError && session.error.status === 401) return <Login notice={expiredNotice} onClearNotice={() => setExpiredNotice('')} />
  if (session.error) return <div className="login-page"><div className="login-panel"><Brand /><DataState error={session.error} retry={() => session.refetch()} /></div></div>
  if (!session.data) return <Login notice={expiredNotice} onClearNotice={() => setExpiredNotice('')} />
  return <ConsoleLayout displayName={session.data.display_name} onLogout={() => logout.mutate()} loggingOut={logout.isPending} logoutError={logout.error} />
}
