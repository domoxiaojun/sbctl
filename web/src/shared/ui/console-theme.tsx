import { useEffect, useMemo, useState, useSyncExternalStore, type ReactNode } from 'react'
import { App, ConfigProvider, theme, type ThemeConfig } from 'antd'
import type { Locale as AntdLocale } from 'antd/es/locale'
import zhCN from 'antd/locale/zh_CN'
import dayjs from 'dayjs'
import 'dayjs/locale/zh-cn'
import { useI18n, type Locale } from '@/shared/lib/i18n'
import { useTheme } from '@/shared/lib/theme'
import { bindAntdMessage } from '@/shared/lib/toast'
import palette from '@/styles/palette.json'

const antdLocaleCache: Partial<Record<Locale, AntdLocale>> = {
  'zh-CN': zhCN,
}

async function loadVendorLocale(locale: Locale): Promise<AntdLocale> {
  if (antdLocaleCache[locale]) {
    dayjs.locale(locale === 'zh-CN' ? 'zh-cn' : locale === 'zh-TW' ? 'zh-tw' : 'en')
    return antdLocaleCache[locale]!
  }
  if (locale === 'zh-TW') {
    const [antdMod] = await Promise.all([import('antd/locale/zh_TW'), import('dayjs/locale/zh-tw')])
    antdLocaleCache['zh-TW'] = antdMod.default
    dayjs.locale('zh-tw')
    return antdMod.default
  }
  const [antdMod] = await Promise.all([import('antd/locale/en_US'), import('dayjs/locale/en')])
  antdLocaleCache['en-US'] = antdMod.default
  dayjs.locale('en')
  return antdMod.default
}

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
  const [loadedLocales, setLoadedLocales] = useState<Partial<Record<Locale, AntdLocale>>>(() => ({ ...antdLocaleCache }))
  const antdLocale = loadedLocales[locale] ?? zhCN
  useEffect(() => {
    if (locale === 'zh-CN') {
      dayjs.locale('zh-cn')
      return
    }
    let cancelled = false
    void loadVendorLocale(locale).then(loaded => {
      if (!cancelled) setLoadedLocales(prev => (prev[locale] === loaded ? prev : { ...prev, [locale]: loaded }))
    })
    return () => { cancelled = true }
  }, [locale])
  const reducedMotion = useSyncExternalStore(subscribeReducedMotion, getReducedMotion, () => false)
  const config = useMemo<ThemeConfig>(() => {
    const p = palette[mode]
    const s = palette.scale
    return {
      algorithm: mode === 'dark' ? theme.darkAlgorithm : theme.defaultAlgorithm,
      cssVar: { key: 'sbctl-console' },
      token: {
        motion: !reducedMotion,
        colorPrimary: p.primary,
        colorPrimaryHover: p.primaryHover,
        colorLink: p.link,
        colorInfo: p.link,
        colorWarning: p.warning,
        colorSuccess: p.success,
        colorError: p.destructive,
        colorSuccessBg: p.successBg,
        colorSuccessBorder: p.successBorder,
        colorWarningBg: p.warningBg,
        colorWarningBorder: p.warningBorder,
        colorErrorBg: p.destructiveBg,
        colorErrorBorder: p.destructiveBorder,
        colorInfoBg: p.infoBg,
        colorInfoBorder: p.infoBorder,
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
        fontSizeSM: 12,
        fontSizeLG: 15,
        fontSizeXL: 18,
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
          headerBg: p.tableHeaderBg,
          headerColor: p.mutedForeground,
          headerSplitColor: 'transparent',
          rowHoverBg: p.tableRowHoverBg,
          headerBorderRadius: 0,
          cellPaddingBlockMD: s.tableCellBlock,
          cellPaddingInlineMD: s.tableCellInline,
          cellFontSizeMD: 13,
          borderColor: p.borderSubtle,
        },
        Button: {
          defaultShadow: 'none',
          primaryShadow: 'none',
          dangerShadow: 'none',
          primaryColor: p.primaryForeground,
          defaultBorderColor: p.input,
          defaultHoverBg: p.muted,
          defaultHoverColor: p.foreground,
          fontWeight: 500,
        },
        Drawer: {
          padding: 20,
          colorBgElevated: p.card,
          colorText: p.foreground,
          colorIcon: p.mutedForeground,
          colorIconHover: p.foreground,
          colorSplit: p.border,
        },
        Modal: {
          contentBg: p.popover,
          headerBg: p.popover,
          footerBg: p.popover,
          borderRadiusLG: 12,
        },
        Collapse: {
          headerBg: p.surfaceHead,
          contentBg: p.card,
          borderRadiusLG: 8,
        },
        Segmented: {
          trackBg: p.segmentedTrackBg,
          itemSelectedBg: p.segmentedSelectedBg,
          itemSelectedColor: p.segmentedSelectedInk,
          itemColor: p.mutedForeground,
          itemHoverColor: p.foreground,
          trackPadding: 3,
        },
        Tag: {
          defaultBg: p.muted,
          defaultColor: p.mutedForeground,
          borderRadiusSM: 6,
        },
      },
    }
  }, [mode, reducedMotion])

  return <ConfigProvider locale={antdLocale} button={{ autoInsertSpace: false }} tag={{ style: { marginInlineEnd: 0 } }} theme={config}>
    <App component={false} message={{ top: 72 }}>
      <ToastRegistrar />
      {children}
    </App>
  </ConfigProvider>
}
