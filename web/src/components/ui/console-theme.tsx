import type { ReactNode } from 'react'
import { ConfigProvider, theme } from 'antd'
import zhCN from 'antd/locale/zh_CN'
import { useTheme } from '@/lib/theme'

export function ConsoleTheme({ children }: { children: ReactNode }) {
  const dark = useTheme().resolvedTheme === 'dark'
  return <ConfigProvider locale={zhCN} button={{ autoInsertSpace: false }}
    theme={{
      algorithm: [dark ? theme.darkAlgorithm : theme.defaultAlgorithm, theme.compactAlgorithm],
      cssVar: { key: 'sbctl-console' },
      token: {
        colorPrimary: dark ? '#9ab3ff' : '#3058ca',
        colorLink: dark ? '#9ab3ff' : '#3058ca',
        colorInfo: dark ? '#9ab3ff' : '#3058ca',
        colorText: dark ? '#ecf0fa' : '#17223a',
        colorTextSecondary: dark ? '#b1bbd0' : '#526179',
        colorBgContainer: dark ? '#181f2e' : '#ffffff',
        colorBgElevated: dark ? '#222a3c' : '#ffffff',
        colorBorder: dark ? '#3a465f' : '#ccd5e3',
        colorBorderSecondary: dark ? '#2e384e' : '#e1e7f0',
        fontFamily: '"Geist Variable", -apple-system, BlinkMacSystemFont, "PingFang SC", "Microsoft YaHei", sans-serif',
        fontSize: 14,
        borderRadius: 8,
        controlHeight: 38,
      },
      components: {
        Table: {
          headerBg: dark ? '#1c2639' : '#f1f4fa',
          headerColor: dark ? '#bfcae2' : '#455775',
          rowHoverBg: dark ? '#202b40' : '#f5f8ff',
          headerBorderRadius: 0,
          cellPaddingBlockMD: 13,
          cellPaddingInlineMD: 15,
        },
        Button: { defaultShadow: 'none', primaryShadow: 'none' },
        Drawer: { padding: 18 },
      },
    }}>
    {children}
  </ConfigProvider>
}
