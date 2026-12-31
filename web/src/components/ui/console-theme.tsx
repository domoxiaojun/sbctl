import { useEffect, useMemo, useSyncExternalStore, type ReactNode } from 'react'
import { App, ConfigProvider, theme, type ThemeConfig } from 'antd'
import zhCN from 'antd/locale/zh_CN'
import zhTW from 'antd/locale/zh_TW'
import enUS from 'antd/locale/en_US'
import dayjs from 'dayjs'
import 'dayjs/locale/zh-cn'
import 'dayjs/locale/zh-tw'
import 'dayjs/locale/en'
import { useI18n } from '@/lib/i18n'
import { useTheme } from '@/lib/theme'
import { bindAntdMessage } from '@/lib/toast'
import palette from '@/styles/palette.json'

const antdLocales = {
  'zh-CN': zhCN,
  'zh-TW': zhTW,
  'en-US': enUS,
} as const

const dayjsLocales = {
  'zh-CN': 'zh-cn',
  'zh-TW': 'zh-tw',
  'en-US': 'en',
} as const

function subscribeReducedMotion(onChange: () => void) {
  if (typeof window === 'undefined' || !window.matchMedia) return () => {}
  const mq = window.matchMedia('(prefers-reduced-motion: reduce)')
  mq.addEventListener('change', onChange)
  return () => mq.removeEventListener('change', onChange)
}
function getReducedMotion() {
  return typeof window !== 'undefined' && !!window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
}

function ToastRegistrar() {
  const { message } = App.useApp()
  useEffect(() => {
    bindAntdMessage(message)
  }, [message])
  return null
}

export function ConsoleTheme({ children }: { children: ReactNode }) {
  const mode = useTheme().resolvedTheme
  const { locale } = useI18n()
  useEffect(() => {
    dayjs.locale(dayjsLocales[locale])
  }, [locale])
  const reducedMotion = useSyncExternalStore(subscribeReducedMotion, getReducedMotion, () => false)
  const config = useMemo<ThemeConfig>(() => {
    const p = palette[mode]
    return {
      algorithm: mode === 'dark' ? theme.darkAlgorithm : theme.defaultAlgorithm,
      cssVar: { key: 'sbctl-console' },
      token: {
        motion: !reducedMotion,
        colorPrimary: p.primary,
        colorPrimaryHover: p.primaryHover,
        colorLink: p.primary,
        colorInfo: p.primary,
        colorWarning: p.warning,
        colorSuccess: p.success,
        colorError: p.destructive,
        ...(mode === 'light'
          ? {
              colorSuccessBg: '#ecfdf3',
              colorSuccessBorder: '#a7f3d0',
              colorWarningBg: '#fffbeb',
              colorWarningBorder: '#fde68a',
              colorErrorBg: '#fff1f2',
              colorErrorBorder: '#fecdd3',
              colorInfoBg: '#eff6ff',
              colorInfoBorder: '#bfdbfe',
            }
          : {
              colorSuccessBg: '#0d261d',
              colorSuccessBorder: '#1b4d3a',
              colorWarningBg: '#291e0c',
              colorWarningBorder: '#573f14',
              colorErrorBg: '#2c1219',
              colorErrorBorder: '#5e2332',
              colorInfoBg: '#102038',
              colorInfoBorder: '#1f3e6b',
            }),
        colorText: p.foreground,
        colorTextSecondary: p.mutedForeground,
        colorTextPlaceholder: p.mutedForeground,
        colorBgBase: p.background,
        colorBgContainer: p.card,
        colorBgElevated: p.popover,
        colorBorder: p.input,
        colorBorderSecondary: p.border,
        controlOutline: `${p.ring}33`,
        fontFamily: 'var(--console-font)',
        fontFamilyCode: 'var(--console-mono)',
        fontSize: 13,
        borderRadius: 8,
        borderRadiusSM: 6,
        borderRadiusLG: 10,
        controlHeight: 36,
        controlHeightSM: 28,
        controlHeightLG: 40,
        zIndexPopupBase: 1100,
      },
      components: {
        Table: {
          headerBg: mode === 'dark' ? '#131b29' : '#f8fafc',
          headerColor: p.mutedForeground,
          rowHoverBg: mode === 'dark' ? '#152033' : '#f1f5fb',
          headerBorderRadius: 0,
          cellPaddingBlockMD: 11,
          cellPaddingInlineMD: 10,
          borderColor: mode === 'dark' ? 'rgba(255,255,255,0.05)' : 'rgba(15,23,42,0.055)',
        },
        Button: {
          defaultShadow: 'none', primaryShadow: 'none', primaryColor: p.primaryForeground,
          defaultBorderColor: p.input, defaultHoverBg: p.muted, defaultHoverColor: p.foreground,
          fontWeight: 500,
        },
        Drawer: {
          padding: 20, colorBgElevated: p.card, colorText: p.foreground,
          colorIcon: p.mutedForeground, colorIconHover: p.foreground, colorSplit: p.border,
        },
        Modal: {
          contentBg: p.popover, headerBg: p.popover, footerBg: p.popover,
        },
        Collapse: {
          headerBg: p.muted, contentBg: p.card, borderRadiusLG: 8,
        },
        Segmented: {
          trackBg: mode === 'dark' ? '#090f1a' : '#e8eef7',
          itemSelectedBg: mode === 'dark' ? '#1e2e4a' : '#ffffff',
          itemSelectedColor: mode === 'dark' ? '#f8fafc' : '#0f172a',
          itemColor: p.mutedForeground,
          itemHoverColor: p.foreground,
          trackPadding: 3,
        },
        Tag: { defaultBg: p.muted, defaultColor: p.mutedForeground, borderRadiusSM: 6 },
      },
    }
  }, [mode, reducedMotion])

  return <ConfigProvider locale={antdLocales[locale]} button={{ autoInsertSpace: false }} theme={config}>
    <App component={false} message={{ top: 72 }}>
      <ToastRegistrar />
      {children}
    </App>
  </ConfigProvider>
}
