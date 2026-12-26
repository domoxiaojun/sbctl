import { useEffect, useMemo, useSyncExternalStore, type ReactNode } from 'react'
import { App, ConfigProvider, theme, type ThemeConfig } from 'antd'
import zhCN from 'antd/locale/zh_CN'
import dayjs from 'dayjs'
import 'dayjs/locale/zh-cn'
import { useTheme } from '@/lib/theme'
import { bindAntdMessage } from '@/lib/toast'
import palette from '@/styles/palette.json'

dayjs.locale('zh-cn')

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
              colorSuccessBg: '#edf7f1',
              colorSuccessBorder: '#b7dfc8',
              colorWarningBg: '#fef6eb',
              colorWarningBorder: '#f2d3a2',
              colorErrorBg: '#fdf0f3',
              colorErrorBorder: '#f0bcc8',
              colorInfoBg: '#f1effe',
              colorInfoBorder: '#cdc6f7',
            }
          : {
              colorSuccessBg: '#172821',
              colorSuccessBorder: '#284a3b',
              colorWarningBg: '#2b2216',
              colorWarningBorder: '#523e22',
              colorErrorBg: '#2c1720',
              colorErrorBorder: '#59293b',
              colorInfoBg: '#1f1e38',
              colorInfoBorder: '#3b3766',
            }),
        colorText: p.foreground,
        colorTextSecondary: p.mutedForeground,
        colorTextPlaceholder: p.mutedForeground,
        colorBgBase: p.background,
        colorBgContainer: p.card,
        colorBgElevated: p.popover,
        colorBorder: p.input,
        colorBorderSecondary: p.border,
        controlOutline: `${p.ring}44`,
        fontFamily: 'var(--console-font)',
        fontSize: 14,
        borderRadius: 10,
        controlHeight: 40,
        controlHeightSM: 32,
        controlHeightLG: 44,
        zIndexPopupBase: 1100,
      },
      components: {
        Table: {
          headerBg: p.muted,
          headerColor: p.mutedForeground,
          rowHoverBg: p.accent,
          headerBorderRadius: 0,
          cellPaddingBlockMD: 14,
          cellPaddingInlineMD: 16,
        },
        Button: {
          defaultShadow: 'none', primaryShadow: 'none', primaryColor: p.primaryForeground,
          defaultBorderColor: p.input, defaultHoverBg: p.muted, defaultHoverColor: p.foreground,
          fontWeight: 530,
        },
        Drawer: {
          padding: 20, colorBgElevated: p.card, colorText: p.foreground,
          colorIcon: p.mutedForeground, colorIconHover: p.foreground, colorSplit: p.border,
        },
        Modal: {
          contentBg: p.popover, headerBg: p.popover, footerBg: p.popover,
        },
        Collapse: {
          headerBg: p.muted, contentBg: p.card, borderRadiusLG: 10,
        },
        Segmented: {
          trackBg: p.muted, itemSelectedBg: p.card, itemSelectedColor: p.primary,
        },
        Tag: { defaultBg: p.muted, defaultColor: p.mutedForeground },
      },
    }
  }, [mode, reducedMotion])

  return <ConfigProvider locale={zhCN} button={{ autoInsertSpace: false }} theme={config}>
    <App component={false}>
      <ToastRegistrar />
      {children}
    </App>
  </ConfigProvider>
}
