import { useEffect, useState, type CSSProperties } from 'react'
import { Link, Outlet, useRouterState } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowDownUp, Bell, Blocks, ChevronRight, FlaskConical, Globe2, LayoutDashboard, ListChecks, LogOut, Moon, Network, Settings2, ShieldCheck, Sun, WifiOff } from 'lucide-react'
import { api, ApiError, isDemo } from '@/api/client'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Avatar, AvatarFallback } from '@/components/ui/avatar'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { Sidebar, SidebarContent, SidebarFooter, SidebarGroup, SidebarGroupLabel, SidebarHeader, SidebarInset, SidebarMenu, SidebarMenuButton, SidebarMenuItem, SidebarProvider, SidebarSeparator, SidebarTrigger, useSidebar } from '@/components/ui/sidebar'
import { DataState } from '@/components/business/common'
import { PendingRequestNotice } from '@/components/business/user-actions'
import { useTheme } from '@/lib/theme'
import { clearPendingRequest } from '@/lib/pending-request'
import { clearAllNodeJobs } from '@/lib/node-jobs'
import { useTimezone } from '@/lib/timezone'

function clearSessionWorkspaceState() {
  clearPendingRequest()
  clearAllNodeJobs()
  try {
    for (let i = sessionStorage.length - 1; i >= 0; i--) {
      const k = sessionStorage.key(i)
      if (k?.startsWith('sbctl-node-management:')) sessionStorage.removeItem(k)
    }
  } catch { /* Best effort */ }
}

const nav = [
  { to: '/', label: '总览', icon: LayoutDashboard, group: '工作空间' },
  { to: '/nodes', label: '节点与协议', icon: Globe2, group: '资源管理' },
  { to: '/users', label: '用户与授权', icon: Network, group: '资源管理' },
  { to: '/usage', label: '流量统计', icon: ArrowDownUp, group: '用量分析' },
  { to: '/operations', label: '操作记录', icon: ListChecks, group: '运维' },
  { to: '/alerts', label: '告警中心', icon: Bell, group: '运维' },
] as const

export function Brand() {
  return <div className="brand"><div className="brand-mark"><Network size={21} strokeWidth={2} /></div><div className="brand-wordmark"><strong>sbctl<span>.</span></strong><small>节点控制台</small></div></div>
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
  return <div className="login-page"><div className="login-panel"><Brand /><div className="login-heading"><h1>登录控制台</h1><p>管理节点，让每一次连接都有序可循。</p></div>{notice && <div role="status" className="notice notice-warning mb-4 text-sm"><p>{notice}</p></div>}<form onSubmit={e => { e.preventDefault(); login.mutate() }} className="space-y-5"><div className="field"><Label htmlFor="login-name">管理员账号</Label><Input required autoComplete="username" id="login-name" placeholder="输入管理员账号" value={name} onChange={e => setName(e.target.value)} /></div><div className="field"><Label htmlFor="password">密码</Label><Input required id="password" type="password" autoComplete="current-password" placeholder="输入密码" value={password} onChange={e => setPassword(e.target.value)} /></div>{totpRequired && <div className="field"><Label htmlFor="totp-code">两步验证码 / 备用恢复码</Label><Input required id="totp-code" autoComplete="one-time-code" placeholder="输入 6 位动态码或备用恢复码" value={totpCode} onChange={e => setTotpCode(e.target.value)} /><p className="text-xs text-muted-foreground">若设备遗失，可输入启用时保存的一次性恢复码（或在主控执行 <code>sbctl reset-totp</code>）。</p></div>}{login.error && <p role="alert" className="field-error">{login.error.message}</p>}<Button type="submit" className="w-full" disabled={login.isPending}>{login.isPending ? '正在登录…' : '登录'}</Button></form>{isDemo && <p className="login-note">演示环境：任意填写即可体验，请勿输入真实密码。</p>}</div></div>
}

function ConsoleLayout({ displayName, onLogout, loggingOut, logoutError }: { displayName: string; onLogout: () => void; loggingOut: boolean; logoutError: Error | null }) {
  const pathname = useRouterState({ select: state => state.location.pathname })
  const { isMobile, setOpenMobile, state } = useSidebar()
  const { resolvedTheme, setTheme } = useTheme()
  const { label: tzLabel } = useTimezone()
  const [offline, setOffline] = useState(() => typeof navigator !== 'undefined' && navigator.onLine === false)
  const active = nav.find(item => item.to === '/' ? pathname === '/' : pathname.startsWith(item.to))
  const title = active?.label ?? (isDemo && pathname === '/components' ? '组件验收' : '系统与安全')
  const themeLabel = resolvedTheme === 'dark' ? '切换浅色主题' : '切换深色主题'
  useEffect(() => { document.getElementById('main-content')?.focus({ preventScroll: true }); window.scrollTo({ top: 0 }) }, [pathname])
  useEffect(() => {
    const onOffline = () => setOffline(true)
    const onOnline = () => setOffline(false)
    window.addEventListener('offline', onOffline)
    window.addEventListener('online', onOnline)
    return () => {
      window.removeEventListener('offline', onOffline)
      window.removeEventListener('online', onOnline)
    }
  }, [])

  return <>
    <a className="skip-link" href="#main-content">跳到主要内容</a>
    <Sidebar collapsible="icon" className="app-sidebar">
      <SidebarHeader><Brand /></SidebarHeader>
      <SidebarContent>
        <nav aria-label={isMobile ? '移动导航' : '主导航'}>
        {['工作空间', '资源管理', '用量分析', '运维'].map(group => <SidebarGroup key={group}>
          <SidebarGroupLabel>{group}</SidebarGroupLabel>
          <SidebarMenu>
            {nav.filter(item => item.group === group).map(item => <SidebarMenuItem key={item.to}>
              <SidebarMenuButton isActive={active?.to === item.to} tooltip={item.label} render={<Link to={item.to} search={{}} aria-current={active?.to === item.to ? 'page' : undefined} onClick={() => setOpenMobile(false)} />}>
                <item.icon /><span>{item.label}</span>{active?.to === item.to && <ChevronRight className="nav-active-arrow" />}
              </SidebarMenuButton>
            </SidebarMenuItem>)}
          </SidebarMenu>
        </SidebarGroup>)}
        </nav>
        <SidebarGroup className="mt-auto">
          <SidebarGroupLabel>系统</SidebarGroupLabel>
          <SidebarMenu>
            <SidebarMenuItem><SidebarMenuButton isActive={pathname === '/settings'} tooltip="系统与安全" render={<Link to="/settings" search={{}} aria-current={pathname === '/settings' ? 'page' : undefined} onClick={() => setOpenMobile(false)} />}><Settings2 /><span>系统与安全</span></SidebarMenuButton></SidebarMenuItem>
            {isDemo && <SidebarMenuItem><SidebarMenuButton isActive={pathname === '/components'} tooltip="组件验收" render={<Link to="/components" onClick={() => setOpenMobile(false)} />}><Blocks /><span>组件验收</span></SidebarMenuButton></SidebarMenuItem>}
          </SidebarMenu>
        </SidebarGroup>
        <div className="workspace-card"><div className="workspace-card-icon"><ShieldCheck size={19} /></div><div><strong>你的私有工作空间</strong><p>统一管理，清晰掌控。</p></div></div>
      </SidebarContent>
      <SidebarSeparator />
      <SidebarFooter>
        <div className="profile"><Avatar className="size-9"><AvatarFallback>管</AvatarFallback></Avatar><div className="profile-text"><strong>{displayName}</strong><small>工作空间管理员</small></div><Tooltip><TooltipTrigger render={<Button aria-label="退出登录" variant="ghost" size="icon" disabled={loggingOut} onClick={onLogout} />}><LogOut /></TooltipTrigger><TooltipContent>退出登录</TooltipContent></Tooltip></div>
        {logoutError && <p role="alert" className="field-error">{logoutError.message}</p>}
      </SidebarFooter>
    </Sidebar>
    <SidebarInset className="main-column">
      <header className="topbar"><div className="topbar-location"><SidebarTrigger aria-label={isMobile ? '打开导航' : state === 'collapsed' ? '展开侧栏' : '收起侧栏'} /><span className="header-divider" /><div className="breadcrumb"><span>工作空间</span><ChevronRight size={14} /><strong>{title}</strong></div></div><div className="topbar-actions"><span className="topbar-environment"><span className="online-dot" />{isDemo ? '演示环境' : '管理控制台'}</span><Tooltip><TooltipTrigger render={<Button variant="ghost" size="icon" aria-label={themeLabel} onClick={() => setTheme(resolvedTheme === 'dark' ? 'light' : 'dark')} />}>{resolvedTheme === 'dark' ? <Sun /> : <Moon />}</TooltipTrigger><TooltipContent>{themeLabel}</TooltipContent></Tooltip><Tooltip><TooltipTrigger render={<Link className="icon-link" to="/alerts" aria-label="查看告警" />}><Bell size={18} /></TooltipTrigger><TooltipContent>查看告警</TooltipContent></Tooltip><Avatar className="header-avatar size-8"><AvatarFallback>管</AvatarFallback></Avatar></div></header>
      {offline && <div role="alert" className="notice notice-warning mx-5 mt-4 flex items-center gap-2 text-sm"><WifiOff size={15} /><span>当前浏览器已离线，数据与实时监控已暂停更新，恢复联网后将自动同步。</span></div>}
      {isDemo && <div className="demo-banner"><FlaskConical size={14} /><span><strong>演示模式</strong><span className="demo-separator">/</span>数据与操作仅用于体验，不会连接服务器。</span><Link to="/components">探索组件 <ChevronRight size={14} /></Link></div>}
      <div id="main-content" tabIndex={-1} className="main-content"><PendingRequestNotice /><Outlet /></div>
      <footer className="app-footer"><span>sbctl<span className="footer-divider">/</span>节点与访问管理</span><span>时间显示：{tzLabel}</span></footer>
    </SidebarInset>
  </>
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
  return <SidebarProvider style={{ '--sidebar-width': '15.5rem', '--sidebar-width-icon': '4.5rem' } as CSSProperties}><ConsoleLayout displayName={session.data.display_name} onLogout={() => logout.mutate()} loggingOut={logout.isPending} logoutError={logout.error} /></SidebarProvider>
}
