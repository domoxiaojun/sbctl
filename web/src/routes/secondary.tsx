import palette from '@/styles/palette.json'
import { lazy, Suspense, useState } from 'react'
import { skipToken, useQuery } from '@tanstack/react-query'
import { Link, useSearch } from '@tanstack/react-router'
import { Activity, ArrowUpRight, BellRing, HardDriveDownload, Monitor, Moon, ShieldCheck, Sun } from 'lucide-react'
import { isDemo } from '@/api/client'
import type { Schema } from '@/api/types'
import { DataState, FilterSelect, KeyValue, PageHeader } from '@/components/business/common'
import { SettingsHeader } from '@/components/business/settings-system'
import { useTheme } from '@/lib/theme'
import { TIMEZONE_OPTIONS, useTimezone } from '@/lib/timezone'

const AlertsCenter = lazy(() => import('@/components/business/alerts-center').then(m => ({ default: m.AlertsCenter })))
const NotificationSettingsPanel = lazy(() => import('@/components/business/settings-notifications').then(m => ({ default: m.NotificationSettingsPanel })))
const SecuritySettings = lazy(() => import('@/components/business/settings-security').then(m => ({ default: m.SecuritySettings })))
const SystemMaintenance = lazy(() => import('@/components/business/settings-system').then(m => ({ default: m.SystemMaintenance })))

export function AlertsPage() {
  return <Suspense fallback={<DataState loading />}><AlertsCenter /></Suspense>
}

const settingsViews = [
  { id: 'health', title: '运行状态', icon: Activity },
  { id: 'backup', title: '备份与恢复', icon: HardDriveDownload },
  { id: 'notifications', title: '通知与订阅', icon: BellRing },
  { id: 'security', title: '账号安全', icon: ShieldCheck },
  { id: 'preferences', title: '界面偏好', icon: Monitor },
] as const

function ThemeSample({ mode }: { mode: 'light' | 'dark' | 'system' }) {
  const variants = mode === 'system' ? ['light', 'dark'] as const : [mode]
  return <span className="theme-sample" aria-hidden="true">
    {variants.map(variant => {
      const p = palette[variant]
      return <span className="theme-sample-window" key={variant} style={{ background: p.background, borderColor: p.border }}>
        <i style={{ background: p.sidebar }} />
        <span><b style={{ background: p.primary }} /><em style={{ background: p.card, borderColor: p.border }} /></span>
      </span>
    })}
  </span>
}

function PreferencesSettings() {
  const { theme, setTheme } = useTheme()
  const { preference, label, setPreference } = useTimezone()
  return <div className="grid items-stretch gap-4 xl:grid-cols-2">
    <section className="panel flex flex-col" aria-label="界面外观与时区">
      <SettingsHeader title="界面外观与时区" description="偏好只存于当前浏览器，不影响节点月账期。" />
      <div className="flex-1 p-4 sm:p-5">
        <div className="theme-options" role="group" aria-label="主题偏好">
          {([{ id: 'light', name: '浅色', icon: Sun }, { id: 'dark', name: '深色', icon: Moon }, { id: 'system', name: '跟随系统', icon: Monitor }] as const).map(({ id, name, icon: Icon }) =>
            <button key={id} type="button" aria-pressed={theme === id} onClick={() => setTheme(id)}>
              <ThemeSample mode={id} />
              <span className="theme-option-label"><Icon aria-hidden="true" size={14} />{name}</span>
            </button>)}
        </div>
        <dl className="mt-4">
          <KeyValue label="界面语言">简体中文</KeyValue>
          <KeyValue label="显示时区"><div className="min-w-0 max-w-xs"><FilterSelect label="界面显示时区" value={preference} onChange={setPreference} options={TIMEZONE_OPTIONS.map(option => ({ value: option.value, label: option.label }))} /></div></KeyValue>
        </dl>
      </div>
    </section>
    <section className="panel flex flex-col" aria-label="当前环境">
      <SettingsHeader title="当前环境" description="这里仅调整显示方式，运行配置在对应业务页面管理。" />
      <div className="flex flex-1 flex-col p-4 sm:p-5">
        <dl>
          <KeyValue label="数据来源">{isDemo ? '本地演示数据' : '管理 API'}</KeyValue>
          <KeyValue label="统计更新">实时流 SSE 推送 · 健康状态每 15 秒刷新</KeyValue>
          <KeyValue label="时间显示">{label}</KeyValue>
        </dl>
        <div className="mt-auto flex flex-wrap gap-x-4 gap-y-2 border-t pt-3.5 text-xs text-primary">
          <Link to="/nodes" search={{}} className="inline-flex items-center gap-1 hover:underline">节点配置与检查<ArrowUpRight size={13} /></Link>
          <Link to="/usage" search={{}} className="inline-flex items-center gap-1 hover:underline">流量与采样质量<ArrowUpRight size={13} /></Link>
          <Link to="/operations" search={{}} className="inline-flex items-center gap-1 hover:underline">授权执行进度<ArrowUpRight size={13} /></Link>
        </div>
      </div>
    </section>
  </div>
}

export function SettingsPage() {
  const { settings_view: view = 'health' } = useSearch({ strict: false })
  const adminId = useQuery<Schema['Session']>({ queryKey: ['session'], queryFn: skipToken, enabled: false }).data?.admin_id ?? ''
  // Only keep one-time recovery codes in the current settings route. They are
  // never written to storage or rendered on other settings views.
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null)

  return <>
    <PageHeader title="系统与安全" description="查看主控状态、通知与订阅策略、备份和管理员账号。" />
    <nav aria-label="设置分类" className="mb-4 grid grid-cols-2 gap-1 rounded-lg border bg-card p-1 sm:inline-grid sm:grid-cols-5">
      {settingsViews.map(({ id, title, icon: Icon }) => <Link key={id} to="/settings" search={{ settings_view: id }} activeOptions={{ exact: true, includeSearch: true }} resetScroll={false}
        aria-current={view === id ? 'page' : false}
        className={`flex min-h-10 items-center justify-center gap-1.5 rounded-md px-3 py-1 text-sm font-medium ${view === id ? 'bg-accent text-primary' : 'text-muted-foreground hover:bg-muted hover:text-foreground'}`}>
        <Icon size={15} aria-hidden />{title}
      </Link>)}
    </nav>
    <Suspense fallback={<DataState loading />}>
      {view === 'notifications' ? <NotificationSettingsPanel />
        : view === 'security' ? <SecuritySettings recoveryCodes={recoveryCodes} setRecoveryCodes={setRecoveryCodes} />
        : view === 'preferences' ? <PreferencesSettings /> : <SystemMaintenance key={adminId} view={view} adminId={adminId} />}
    </Suspense>
  </>
}
