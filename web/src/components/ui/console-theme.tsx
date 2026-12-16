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
        colorPrimary: dark ? '#bce2b1' : '#2f654c',
        colorLink: dark ? '#bce2b1' : '#2f654c',
        colorInfo: dark ? '#bce2b1' : '#2f654c',
        colorText: dark ? '#f0f2e9' : '#1d2821',
        colorTextSecondary: dark ? '#b3c1b4' : '#58635b',
        colorBgContainer: dark ? '#1e2721' : '#fffefa',
        colorBgElevated: dark ? '#26322a' : '#fffefa',
        colorBorder: dark ? '#4a5b4d' : '#c1c8bc',
        colorBorderSecondary: dark ? '#364339' : '#dfdfd6',
        fontFamily: '"Geist Variable", -apple-system, BlinkMacSystemFont, "PingFang SC", "Microsoft YaHei", sans-serif',
        fontSize: 14,
        borderRadius: 8,
        controlHeight: 38,
      },
      components: {
        Table: {
          headerBg: dark ? '#26342a' : '#eeeee8',
          headerColor: dark ? '#c3d2c6' : '#48574c',
          rowHoverBg: dark ? '#26372a' : '#f2f5ed',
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
