import palette from '@/styles/palette.json'
import { useState } from 'react'
import { skipToken, useQuery } from '@tanstack/react-query'
import { Link, useSearch } from '@tanstack/react-router'
import {
  IconAlerts, IconArrowUpRight, IconDesktop, IconDownload, IconMoon,
  IconPulse, IconShield, IconSun,
} from '@/components/ui/icons'
import type { Schema } from '@/api/types'
import { AlertsCenter } from '@/components/business/alerts-center'
import { FilterSelect, KeyValue, PageHeader } from '@/components/business/common'
import { NotificationSettingsPanel } from '@/components/business/settings-notifications'
import { SecuritySettings } from '@/components/business/settings-security'
import { SettingsHeader, SystemMaintenance } from '@/components/business/settings-system'
import { SlidingPillTrack } from '@/components/ui/sliding-pill-track'
import { LOCALE_OPTIONS, useI18n, type Locale } from '@/lib/i18n'
import { useTheme } from '@/lib/theme'
import { TIMEZONE_OPTIONS, useTimezone } from '@/lib/timezone'

export function AlertsPage() {
  return <AlertsCenter />
}

const settingsViews = [
  { id: 'health', key: 'tabHealth', icon: IconPulse },
  { id: 'backup', key: 'tabBackup', icon: IconDownload },
  { id: 'notifications', key: 'tabNotifications', icon: IconAlerts },
  { id: 'security', key: 'tabSecurity', icon: IconShield },
  { id: 'preferences', key: 'tabPreferences', icon: IconDesktop },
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
  const { locale, setLocale, m } = useI18n()
  const { preference, label, setPreference } = useTimezone()
  return <div className="grid items-stretch gap-6 xl:grid-cols-2">
    <section className="panel flex flex-col" aria-label={m.settings.prefAppearanceTitle}>
      <SettingsHeader title={m.settings.prefAppearanceTitle} description={m.settings.prefAppearanceDesc} />
      <div className="flex-1 p-4 sm:p-6">
        <div className="theme-options" role="group" aria-label="主题偏好">
          {([
            { id: 'system', name: m.settings.themeSystem, icon: IconDesktop },
            { id: 'light', name: m.settings.themeLight, icon: IconSun },
            { id: 'dark', name: m.settings.themeDark, icon: IconMoon },
          ] as const).map(({ id, name, icon: Icon }) =>
            <button key={id} type="button" aria-pressed={theme === id} onClick={() => setTheme(id)}>
              <ThemeSample mode={id} />
              <span className="theme-option-label"><Icon size={14} />{name}</span>
            </button>)}
        </div>
        <dl className="mt-5">
          <KeyValue label={m.app.language}>
            <div className="min-w-0 max-w-xs">
              <FilterSelect
                label={m.app.language}
                value={locale}
                onChange={v => setLocale(v as Locale)}
                options={LOCALE_OPTIONS.map(o => ({ value: o.value, label: o.label }))}
              />
            </div>
          </KeyValue>
          <KeyValue label={m.settings.timezone}><div className="min-w-0 max-w-xs"><FilterSelect label={m.settings.timezone} value={preference} onChange={setPreference} options={TIMEZONE_OPTIONS.map(option => ({ value: option.value, label: option.label }))} /></div></KeyValue>
        </dl>
      </div>
    </section>
    <section className="panel flex flex-col" aria-label={m.settings.prefEnvTitle}>
      <SettingsHeader title={m.settings.prefEnvTitle} description={m.settings.prefEnvDesc} />
      <div className="flex flex-1 flex-col p-4 sm:p-6">
        <dl>
          <KeyValue label="数据来源">管理 API</KeyValue>
          <KeyValue label="数据刷新">页面数据自动刷新，无需手动重载</KeyValue>
          <KeyValue label="时间显示">{label}</KeyValue>
        </dl>
        <div className="mt-auto flex flex-wrap gap-x-4 gap-y-2 border-t border-border/50 pt-3.5 text-xs text-primary">
          <Link to="/nodes" search={{}} className="inline-flex items-center gap-1 hover:underline">节点配置与检查<IconArrowUpRight size={13} /></Link>
          <Link to="/usage" search={{}} className="inline-flex items-center gap-1 hover:underline">流量与采样质量<IconArrowUpRight size={13} /></Link>
          <Link to="/operations" search={{}} className="inline-flex items-center gap-1 hover:underline">授权执行进度<IconArrowUpRight size={13} /></Link>
        </div>
      </div>
    </section>
  </div>
}

export function SettingsPage() {
  const { locale, m } = useI18n()
  const { settings_view: view = 'health' } = useSearch({ strict: false })
  const adminId = useQuery<Schema['Session']>({ queryKey: ['session'], queryFn: skipToken, enabled: false }).data?.admin_id ?? ''
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null)

  return <>
    <PageHeader title={m.settings.title} description={m.settings.description} />
    <div className="mobile-scroll-x -mx-1 mb-4 px-1 pb-1 sm:mx-0 sm:mb-6 sm:px-0 sm:pb-0">
      <SlidingPillTrack
        activeKey={`${view}:${locale}`}
        ariaLabel="设置分类"
        className="subnav-pill-track inline-flex min-w-max items-center gap-1 rounded-2xl border border-[var(--glass-border)] bg-[var(--glass-bg)] p-1.5 backdrop-blur-xl sm:inline-grid sm:grid-cols-5"
        pillClassName="dock-nav-pill !rounded-xl"
      >
        {settingsViews.map(({ id, key, icon: Icon }) => {
          const selected = view === id
          return (
            <Link key={id} to="/settings" search={{ settings_view: id }} activeOptions={{ exact: true, includeSearch: true }} resetScroll={false}
              aria-current={selected ? 'page' : false}
              data-pill-active={selected ? 'true' : undefined}
              className={`relative z-10 flex min-h-9 shrink-0 items-center justify-center gap-1.5 whitespace-nowrap rounded-xl px-3 py-1 text-[13px] font-medium transition-colors sm:gap-2 sm:px-4 ${selected ? 'text-foreground font-semibold' : 'text-muted-foreground hover:text-foreground'}`}>
              <Icon size={15} weight={selected ? 'duotone' : 'regular'} className={selected ? 'text-primary' : ''} />
              <span>{m.settings[key]}</span>
            </Link>
          )
        })}
      </SlidingPillTrack>
    </div>
    {view === 'notifications' ? <NotificationSettingsPanel />
      : view === 'security' ? <SecuritySettings recoveryCodes={recoveryCodes} setRecoveryCodes={setRecoveryCodes} />
      : view === 'preferences' ? <PreferencesSettings /> : <SystemMaintenance key={adminId} view={view} adminId={adminId} />}
  </>
}
