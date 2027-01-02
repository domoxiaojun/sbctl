import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import { Link, Outlet, useRouterState } from '@tanstack/react-router'
import { skipToken, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Button, Drawer, Dropdown, Input, Tooltip } from 'antd'
import {
  IconAlerts, IconBrandMark, IconChevronRight, IconDesktop, IconGlobe, IconLogout,
  IconMenu, IconMoon, IconNodes, IconOperations, IconOverview, IconSearch,
  IconSettings, IconSun, IconTraffic, IconUsers,
} from '@/shared/ui/icons'
import { api, ApiError, clearEtagCache, setSessionRefreshedListener } from '@/api/client'
import { useLiveStateEvents } from '@/shared/lib/live-events'
import type { Node, Operation, Schema, User } from '@/api/types'
import { DataState } from '@/shared/ui/data-state'
import { PendingRequestNotice } from '@/shared/ui/pending-request-notice'
import { SlidingPillTrack } from '@/shared/ui/sliding-pill-track'
import { LOCALE_OPTIONS, useI18n } from '@/shared/lib/i18n'
import { useTheme } from '@/shared/lib/theme'
import { clearPendingBackup } from '@/shared/lib/backup-request'
import { clearPendingRequest } from '@/shared/lib/pending-request'
import { clearAllNodeJobs } from '@/shared/lib/node-jobs'
import { useTimezone } from '@/shared/lib/timezone'
import { toast } from '@/shared/lib/toast'
import { useIsMobile } from '@/shared/hooks/use-mobile'

const CommandPalette = lazy(() => import('@/shared/ui/command-palette'))

function clearSessionWorkspaceState() {
  clearEtagCache()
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

const navDefs = [
  { to: '/', key: 'overview', icon: IconOverview, group: 'workspace' },
  { to: '/nodes', key: 'nodes', icon: IconNodes, group: 'workspace' },
  { to: '/users', key: 'users', icon: IconUsers, group: 'workspace' },
  { to: '/usage', key: 'usage', icon: IconTraffic, group: 'workspace' },
  { to: '/alerts', key: 'alerts', icon: IconAlerts, group: 'ops' },
  { to: '/operations', key: 'operations', icon: IconOperations, group: 'ops' },
  { to: '/settings', key: 'settings', icon: IconSettings, group: 'system' },
] as const

function activeRoute(path: string) {
  return navDefs.find(({ to }) => path === to || (to !== '/' && path.startsWith(to + '/')))
}

function Brand() {
  const { m } = useI18n()
  return <Link to="/" search={{}} className="brand" aria-label={m.app.backHome} title={m.app.backHome}>
    <span className="brand-mark" aria-hidden="true">
      <IconBrandMark size={22} />
    </span>
  </Link>
}

function Login({ notice, onClearNotice }: { notice?: string; onClearNotice?: () => void }) {
  const { locale, setLocale, m } = useI18n()
  const { theme, setTheme } = useTheme()
  const [name, setName] = useState(''), [password, setPassword] = useState(''), [totpRequired, setTotpRequired] = useState(false), [totpCode, setTotpCode] = useState(''), client = useQueryClient()
  const currentLocaleShort = LOCALE_OPTIONS.find(o => o.value === locale)?.short ?? '简'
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
      <div className="flex items-center justify-between gap-2">
        <Brand />
        <div className="flex items-center gap-1">
          <Dropdown
            trigger={['click']}
            placement="bottomRight"
            menu={{
              selectedKeys: [locale],
              items: LOCALE_OPTIONS.map(opt => ({
                key: opt.value,
                label: <span data-no-i18n="">{opt.label}</span>,
                onClick: () => setLocale(opt.value),
              })),
            }}
          >
            <button type="button" className="dock-icon-btn" aria-label={m.app.language} title={m.app.language}>
              <IconGlobe size={15} />
              <span className="text-xs font-medium" data-no-i18n="">{currentLocaleShort}</span>
            </button>
          </Dropdown>
          <Dropdown
            trigger={['click']}
            placement="bottomRight"
            menu={{
              selectedKeys: [theme],
              items: [
                { key: 'system', icon: <IconDesktop size={15} />, label: m.settings.themeSystem, onClick: () => setTheme('system') },
                { key: 'light', icon: <IconSun size={15} />, label: m.settings.themeLight, onClick: () => setTheme('light') },
                { key: 'dark', icon: <IconMoon size={15} />, label: m.settings.themeDark, onClick: () => setTheme('dark') },
              ],
            }}
          >
            <button type="button" className="dock-icon-btn" aria-label={m.app.theme} title={m.app.theme}>
              {theme === 'system' ? <IconDesktop size={16} /> : theme === 'dark' ? <IconMoon size={16} /> : <IconSun size={16} />}
            </button>
          </Dropdown>
        </div>
      </div>
      <div className="login-heading"><h1>{m.login.title}</h1><p>{m.login.subtitle}</p></div>
      {notice && <Alert showIcon type="warning" title={notice} className="mb-5" />}
      <form data-allow-password-manager="true" onSubmit={e => { e.preventDefault(); login.mutate() }} className="space-y-5">
        <div className="field"><label htmlFor="login-name">{m.login.username}</label><Input size="large" required autoComplete="username" id="login-name" placeholder={m.login.usernamePlaceholder} value={name} onChange={e => { setName(e.target.value); if (totpRequired) { setTotpRequired(false); setTotpCode('') } }} /></div>
        <div className="field"><label htmlFor="password">{m.login.password}</label><Input.Password size="large" required id="password" autoComplete="current-password" placeholder={m.login.passwordPlaceholder} value={password} onChange={e => setPassword(e.target.value)} /></div>
        {totpRequired && <div className="field">
          <label htmlFor="totp-code">{m.login.totp}</label>
          <Input size="large" required id="totp-code" autoComplete="one-time-code" placeholder={m.login.totpPlaceholder} value={totpCode} onChange={e => setTotpCode(e.target.value.replace(/\s+/g, ''))} />
          <p className="text-xs text-muted-foreground">{m.login.totpHint}</p>
        </div>}
        {login.error && <p role="alert" className="field-error">{login.error.message}</p>}
        <Button type="primary" htmlType="submit" size="large" block loading={login.isPending}>{login.isPending ? m.login.submitting : m.login.submit}</Button>
      </form>
    </main>
  </div>
}

function Breadcrumb({ pathname }: { pathname: string }) {
  const { locale, m } = useI18n()
  const isMobile = useIsMobile()
  const active = activeRoute(pathname)
  const matches = useRouterState({ select: state => state.matches })
  const params = matches.at(-1)?.params as { nodeId?: string; userId?: string; operationId?: string } | undefined
  const { nodeId, userId, operationId } = params ?? {}
  const node = useQuery<Node>({ queryKey: ['node', nodeId], queryFn: skipToken, enabled: false })
  const nodeConfig = useQuery<Schema['NodeConfiguration']>({ queryKey: ['node-config', nodeId], queryFn: skipToken, enabled: false })
  const user = useQuery<User>({ queryKey: ['user', userId], queryFn: skipToken, enabled: false })
  const operation = useQuery<Operation>({ queryKey: ['operation', operationId], queryFn: skipToken, enabled: false })
  if (isMobile) return null
  const create = pathname === '/nodes/new'
  const setup = !!nodeId && pathname.endsWith('/setup')
  const nodeLabel = node.data?.name ?? nodeConfig.data?.draft?.name ?? nodeId
  const objectName = create ? m.nodes.addNode : nodeId ? nodeLabel : userId ? user.data?.display_name ?? userId : operationId ? operation.data?.subject ?? operationId : undefined
  if (!objectName) return null
  const setupLabel = locale === 'en-US' ? 'Setup' : '接入引导'
  const [currentLabel, parentLabel] = setup ? [setupLabel, objectName] : [objectName, undefined]
  return <div className="console-subbar">
    <nav className="console-breadcrumb" aria-label="当前位置"><ol>
      {active && <li><Link to={active.to} activeOptions={{ exact: true }} search={old => ({
        q: old.q, status: old.status, region: old.region, sort: old.sort, archived: old.archived, page: old.page, page_size: old.page_size,
      })}>{m.nav[active.key]}</Link><IconChevronRight size={12} /></li>}
      {parentLabel && nodeId && <li><Link to="/nodes/$nodeId" activeOptions={{ exact: true }} params={{ nodeId }} search={old => ({
        q: old.q, status: old.status, region: old.region, sort: old.sort, page: old.page, page_size: old.page_size, node_view: old.node_view,
      })}>{parentLabel}</Link><IconChevronRight size={12} /></li>}
      <li className="breadcrumb-current" aria-current="page" title={currentLabel}>{currentLabel}</li>
    </ol></nav>
  </div>
}

type AccountProps = { displayName: string; onLogout: () => void; loggingOut: boolean; logoutError: Error | null }

function MobileDrawerNav({ pathname, onNavigate, account, openAlertCount }: {
  pathname: string; onNavigate?: () => void; account: AccountProps; openAlertCount: number
}) {
  const { locale, m } = useI18n()
  const active = activeRoute(pathname)
  const rawName = account.displayName.trim()
  const shownName = rawName === '管理员' ? m.app.admin : rawName
  const monogram = Array.from(shownName)[0]?.toUpperCase() ?? (locale === 'en-US' ? 'A' : '管')
  const groups = [
    { key: 'workspace', label: m.nav.groupWorkspace },
    { key: 'ops', label: m.nav.groupOps },
    { key: 'system', label: m.nav.groupSystem },
  ] as const
  return <div className="console-nav-content pb-[max(14px,env(safe-area-inset-bottom))]">
    <nav className="console-nav" aria-label="移动导航">
      {groups.map(group => <div key={group.key} className="console-nav-group" role="group" aria-label={group.label}>
        <p className="console-nav-label" aria-hidden="true">{group.label}</p>
        <ul>{navDefs.filter(item => item.group === group.key).map(item => {
          const selected = active?.to === item.to
          return <li key={item.to}>
            <Link to={item.to} search={{}} activeOptions={{ exact: true }}
              aria-current={pathname === item.to ? 'page' : selected ? 'location' : undefined}
              className="console-nav-link" data-selected={selected || undefined}
              onClick={event => {
                if (!event.ctrlKey && !event.metaKey && !event.shiftKey && !event.altKey && event.button === 0) onNavigate?.()
              }}>
              <item.icon size={17} weight={selected ? 'duotone' : 'regular'} />
              <span className="flex-1">{m.nav[item.key]}</span>
              {item.key === 'alerts' && openAlertCount > 0 && (
                /* lint-exempt: numeric counter badge without CJK glyphs */
                <span className="rounded-full bg-destructive px-1.5 py-0.5 text-[10px] font-semibold leading-none text-white tabular-nums">
                  {openAlertCount > 99 ? '99+' : openAlertCount}
                </span>
              )}
            </Link>
          </li>
        })}</ul>
      </div>)}
    </nav>
    <div className="console-account">
      <div className="profile">
        <span className="console-account-monogram" aria-hidden="true" data-no-i18n="">{monogram}</span>
        <div className="profile-text"><strong title={shownName} data-no-i18n="">{shownName}</strong></div>
        <Button title={m.app.logout} aria-label={m.app.logout} type="text" icon={<IconLogout size={16} />} loading={account.loggingOut} onClick={account.onLogout} />
      </div>
      {account.logoutError && <p role="alert" className="field-error">{account.logoutError.message}</p>}
    </div>
  </div>
}

function ConsoleLayout(account: AccountProps) {
  const { locale, setLocale, m } = useI18n()
  const pathname = useRouterState({ select: state => state.location.pathname })
  const active = activeRoute(pathname)
  const isMobile = useIsMobile()
  const [menuOpen, setMenuOpen] = useState(false)
  const [paletteOpen, setPaletteOpen] = useState(false)
  const navigateFromMenu = useRef(false)
  const menuTrigger = useRef<HTMLButtonElement>(null)
  const { theme, resolvedTheme, setTheme } = useTheme()
  const { label: tzLabel } = useTimezone()
  const [offline, setOffline] = useState(() => !navigator.onLine)
  useLiveStateEvents(true)
  const alertPulse = useQuery({
    queryKey: ['overview'],
    queryFn: ({ signal }) => api.overview(signal),
    staleTime: 15_000,
    refetchInterval: pathname === '/' ? false : 60_000,
  })
  const openAlertCount = alertPulse.data?.alerts.length ?? 0
  const themeTooltip = theme === 'system'
    ? (locale === 'en-US'
        ? `${m.app.theme}: ${m.settings.themeSystem} (${resolvedTheme === 'dark' ? m.settings.themeDark : m.settings.themeLight})`
        : `${m.app.theme}：${m.settings.themeSystem}（${resolvedTheme === 'dark' ? m.settings.themeDark : m.settings.themeLight}）`)
    : (locale === 'en-US'
        ? `${m.app.theme}: ${theme === 'dark' ? m.settings.themeDark : m.settings.themeLight}`
        : `${m.app.theme}：${theme === 'dark' ? m.settings.themeDark : m.settings.themeLight}`)
  const currentLocaleShort = LOCALE_OPTIONS.find(o => o.value === locale)?.short ?? '简'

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

  return <div className="console-shell">
    <a className="skip-link" href="#main-content">{m.app.skipToMain}</a>

    <div className="console-dock-wrap">
      <header className="console-dock">
        <div className="dock-left">
          <Brand />
          {isMobile && active && (
            <span className="dock-mobile-title">{m.nav[active.key]}</span>
          )}
        </div>

        {!isMobile && (
          <SlidingPillTrack
            activeKey={`${active?.to ?? ''}:${locale}`}
            ariaLabel="主导航"
            className="dock-nav"
            pillClassName="dock-nav-pill"
          >
            {navDefs.map(item => {
              const selected = active?.to === item.to
              return (
                <Link
                  key={item.to}
                  to={item.to}
                  search={{}}
                  activeOptions={{ exact: true }}
                  aria-current={pathname === item.to ? 'page' : selected ? 'location' : undefined}
                  className="dock-nav-link"
                  data-selected={selected || undefined}
                  data-pill-active={selected ? 'true' : undefined}
                >
                  <item.icon size={15} weight={selected ? 'duotone' : 'regular'} />
                  <span>{m.nav[item.key]}</span>
                  {item.key === 'alerts' && openAlertCount > 0 && (
                    /* lint-exempt: numeric counter badge without CJK glyphs */
                    <span className="inline-flex h-4 min-w-4 items-center justify-center rounded-full bg-destructive px-1 text-[10px] font-semibold leading-none text-white tabular-nums">
                      {openAlertCount > 99 ? '99+' : openAlertCount}
                    </span>
                  )}
                </Link>
              )
            })}
          </SlidingPillTrack>
        )}

        <div className="dock-right">
          <button
            type="button"
            className="dock-icon-btn dock-search-btn"
            aria-label={m.app.searchTitle}
            title={m.app.searchTitle}
            onClick={() => setPaletteOpen(true)}
          >
            <IconSearch size={14} />
            <span className="hide-small">{m.app.search}</span>
            {/* lint-exempt: ASCII shortcut keycap without CJK glyphs */}
            <kbd className="hide-small rounded bg-background/80 px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground">⌘K</kbd>
          </button>
          <Dropdown
            trigger={['click']}
            placement="bottomRight"
            menu={{
              selectedKeys: [locale],
              items: LOCALE_OPTIONS.map(opt => ({
                key: opt.value,
                label: <span data-no-i18n="">{opt.label}</span>,
                onClick: () => setLocale(opt.value),
              })),
            }}
          >
            <button
              type="button"
              className="dock-icon-btn"
              aria-label={m.app.language}
              title={m.app.language}
            >
              <IconGlobe size={15} />
              <span className="text-xs font-medium" data-no-i18n="">{currentLocaleShort}</span>
            </button>
          </Dropdown>
          <Dropdown
            trigger={['click']}
            placement="bottomRight"
            menu={{
              selectedKeys: [theme],
              items: [
                {
                  key: 'system',
                  icon: <IconDesktop size={15} />,
                  label: m.settings.themeSystem,
                  onClick: () => setTheme('system'),
                },
                {
                  key: 'light',
                  icon: <IconSun size={15} />,
                  label: m.settings.themeLight,
                  onClick: () => setTheme('light'),
                },
                {
                  key: 'dark',
                  icon: <IconMoon size={15} />,
                  label: m.settings.themeDark,
                  onClick: () => setTheme('dark'),
                },
              ],
            }}
          >
            <button
              type="button"
              className="dock-icon-btn"
              aria-label={m.app.theme}
              title={themeTooltip}
            >
              {theme === 'system' ? <IconDesktop size={16} /> : theme === 'dark' ? <IconMoon size={16} /> : <IconSun size={16} />}
            </button>
          </Dropdown>
          {!isMobile && (() => {
            const rawName = account.displayName.trim()
            const shownName = rawName === '管理员' ? m.app.admin : rawName
            const monogram = Array.from(shownName)[0]?.toUpperCase() ?? (locale === 'en-US' ? 'A' : '管')
            return (
            <div className="dock-account-chip">
              <span className="console-account-monogram" aria-hidden="true" data-no-i18n="">{monogram}</span>
              <span className="hide-small hide-tablet max-w-20 truncate" data-no-i18n="">{shownName}</span>
              <Tooltip title={m.app.logout}>
                <button
                  type="button"
                  className="dock-icon-btn !h-7 !min-w-7 !p-0"
                  aria-label={m.app.logout}
                  disabled={account.loggingOut}
                  onClick={account.onLogout}
                >
                  <IconLogout size={14} />
                </button>
              </Tooltip>
            </div>
            )
          })()}
        </div>
      </header>
    </div>

    {isMobile && <Drawer rootClassName="console-drawer" open={menuOpen} placement="left" size={280}
      title={<Brand />} focusable={{ trap: true, focusTriggerAfterClose: false }} closable={{ 'aria-label': m.app.closeNav }}
      onClose={() => { navigateFromMenu.current = false; setMenuOpen(false) }}
      afterOpenChange={open => {
        if (open) return
        if (navigateFromMenu.current) document.getElementById('main-content')?.focus({ preventScroll: true })
        else menuTrigger.current?.focus({ preventScroll: true })
      }}>
      <MobileDrawerNav pathname={pathname} account={account} openAlertCount={openAlertCount} onNavigate={() => {
        navigateFromMenu.current = true
        setMenuOpen(false)
      }} />
    </Drawer>}

    <div className="console-body">
      <Breadcrumb pathname={pathname} />
      {paletteOpen && <Suspense fallback={null}><CommandPalette open={paletteOpen} onOpenChange={setPaletteOpen} /></Suspense>}
      {offline && <Alert type="warning" title={m.app.offlineBanner} showIcon className="mx-5 mt-4" />}

      <main
        key={active?.to ?? pathname}
        id="main-content"
        tabIndex={-1}
        className="main-content console-page-enter"
      >
        <PendingRequestNotice />
        <Outlet />
      </main>
      <footer className="app-footer"><span>{m.app.footer}</span><span>{tzLabel}</span></footer>
    </div>

    {isMobile && (() => {
      const primaryMobileTabs = navDefs.slice(0, 4)
      const inMoreSection = !!active && !primaryMobileTabs.some(item => item.to === active.to)
      const moreLabel = locale === 'en-US' ? 'More' : '更多'
      return (
        <nav className="mobile-bottom-nav" aria-label="移动端主导航">
          {primaryMobileTabs.map(item => {
            const selected = active?.to === item.to
            return (
              <Link
                key={item.to}
                to={item.to}
                search={{}}
                activeOptions={{ exact: true }}
                aria-current={pathname === item.to ? 'page' : selected ? 'location' : undefined}
                className="mobile-tab-item"
                data-selected={selected || undefined}
              >
                <item.icon size={20} weight={selected ? 'duotone' : 'regular'} />
                <span>{m.nav[item.key]}</span>
              </Link>
            )
          })}
          <button
            ref={menuTrigger}
            type="button"
            className="mobile-tab-item relative"
            data-selected={menuOpen || inMoreSection || undefined}
            aria-label={m.app.openNav}
            aria-expanded={menuOpen}
            onClick={() => { navigateFromMenu.current = false; setMenuOpen(true) }}
          >
            <span className="relative inline-flex">
              <IconMenu size={20} />
              {openAlertCount > 0 && (
                /* lint-exempt: mobile bottom-bar numeric dot without CJK glyphs */
                <span className="absolute -right-2 -top-1 inline-flex h-3.5 min-w-3.5 items-center justify-center rounded-full bg-destructive px-1 text-[9px] font-bold leading-none text-white tabular-nums">
                  {openAlertCount > 99 ? '99+' : openAlertCount}
                </span>
              )}
            </span>
            <span>{moreLabel}</span>
          </button>
        </nav>
      )
    })()}
  </div>
}

export default function Shell() {
  const { m } = useI18n()
  const client = useQueryClient()
  const [expiredNotice, setExpiredNotice] = useState('')
  const session = useQuery({ queryKey: ['session'], queryFn: ({ signal }) => api.session(signal), retry: false, staleTime: 60_000 })
  const logout = useMutation({
    onMutate: async () => {
      await client.cancelQueries()
    },
    mutationFn: () => api.logout(),
    onSuccess: async () => {
      setExpiredNotice('')
      await client.cancelQueries()
      client.removeQueries({ predicate: query => query.queryKey[0] !== 'session' })
      client.getMutationCache().clear()
      clearSessionWorkspaceState()
      client.setQueryData(['session'], null)
    },
    onError: err => {
      toast.error(err instanceof Error ? err.message : '退出登录失败，请稍后重试')
    },
  })
  useEffect(() => {
    setSessionRefreshedListener(next => {
      client.setQueryData(['session'], next)
    })
    return () => setSessionRefreshedListener(null)
  }, [client])
  useEffect(() => {
    const expired = () => {
      setExpiredNotice(m.login.expired)
      void client.cancelQueries().then(() => {
        client.removeQueries({ predicate: query => query.queryKey[0] !== 'session' })
        client.getMutationCache().clear()
        clearSessionWorkspaceState()
        client.setQueryData(['session'], null)
      })
    }
    window.addEventListener('sbctl-session-expired', expired)
    return () => window.removeEventListener('sbctl-session-expired', expired)
  }, [client, m.login.expired])
  if (session.isPending) return <div className="login-page"><DataState loading /></div>
  if (session.error instanceof ApiError && session.error.status === 401) return <Login notice={expiredNotice} onClearNotice={() => setExpiredNotice('')} />
  if (session.error) return <div className="login-page"><div className="login-panel"><Brand /><DataState error={session.error} retry={() => session.refetch()} /></div></div>
  if (!session.data) return <Login notice={expiredNotice} onClearNotice={() => setExpiredNotice('')} />
  return <ConsoleLayout displayName={session.data.display_name} onLogout={() => logout.mutate()} loggingOut={logout.isPending} logoutError={logout.error} />
}
