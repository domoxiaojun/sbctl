import { useMemo, type ReactNode } from 'react'
import { ConfigProvider, theme, type ThemeConfig } from 'antd'
import zhCN from 'antd/locale/zh_CN'
import { useTheme } from '@/lib/theme'
import palette from '@/styles/palette.json'

export function ConsoleTheme({ children }: { children: ReactNode }) {
  const mode = useTheme().resolvedTheme
  const config = useMemo<ThemeConfig>(() => {
    const p = palette[mode]
    const nav = palette.chrome
    return {
      algorithm: mode === 'dark' ? theme.darkAlgorithm : theme.defaultAlgorithm,
      cssVar: { key: 'sbctl-console' },
      token: {
        colorPrimary: p.primary,
        colorPrimaryHover: p.primaryHover,
        colorLink: p.primary,
        colorInfo: p.primary,
        colorWarning: p.warning,
        colorSuccess: p.success,
        colorError: p.destructive,
        colorText: p.foreground,
        colorTextSecondary: p.mutedForeground,
        colorTextPlaceholder: p.mutedForeground,
        colorBgBase: p.background,
        colorBgContainer: p.card,
        colorBgElevated: p.popover,
        colorBorder: p.input,
        colorBorderSecondary: p.border,
        controlOutline: mode === 'dark' ? '#9ac3ff50' : '#2d64c143',
        fontFamily: 'var(--console-font)',
        fontSize: 14,
        borderRadius: 10,
        controlHeight: 40,
        controlHeightSM: 32,
        controlHeightLG: 44,
      },
      components: {
        Table: {
          headerBg: p.muted,
          headerColor: p.mutedForeground,
          rowHoverBg: p.accent,
          headerBorderRadius: 0,
          cellPaddingBlockMD: 12,
          cellPaddingInlineMD: 15,
        },
        Button: {
          defaultShadow: 'none', primaryShadow: 'none', primaryColor: p.primaryForeground,
          defaultBorderColor: p.input, defaultHoverBg: p.muted, defaultHoverColor: p.foreground,
          fontWeight: 530,
        },
        Drawer: {
          padding: 18, colorBgElevated: nav.sidebar, colorText: nav.sidebarTitle,
          colorIcon: nav.sidebarMuted, colorIconHover: nav.sidebarTitle, colorSplit: nav.sidebarLine,
        },
        Tag: { defaultBg: p.muted, defaultColor: p.mutedForeground },
      },
    }
  }, [mode])

  return <ConfigProvider locale={zhCN} button={{ autoInsertSpace: false }} theme={config}>{children}</ConfigProvider>
}
