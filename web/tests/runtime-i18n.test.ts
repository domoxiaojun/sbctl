import { describe, expect, it } from 'vitest'
import { toTraditionalChinese, translateRuntimeText } from '@/locales/runtime-i18n'

describe('runtime-i18n trilingual engine', () => {
  it('keeps zh-CN strings byte-identical', () => {
    const sample = '通用分流规则模板'
    expect(translateRuntimeText(sample, 'zh-CN')).toBe(sample)
  })

  it('converts zh-CN technical UI labels to natural zh-TW', () => {
    expect(toTraditionalChinese('通用分流规则模板')).toBe('通用分流規則範本')
    expect(toTraditionalChinese('用户服务器配置与异地容灾备份')).toBe('使用者伺服器設定與異地災備備份')
    expect(toTraditionalChinese('并发在线 IP 上限')).toBe('並發線上 IP 上限')
  })

  it('translates static and dynamic UI strings to en-US', () => {
    expect(translateRuntimeText('同步前 Diff 预览', 'en-US')).toBe('Preview Sync Diff')
    expect(translateRuntimeText('通用分流规则模板', 'en-US')).toBe('Shared Routing Templates')
    expect(translateRuntimeText('拉回并校验', 'en-US')).toBe('Pull & Verify')
    expect(translateRuntimeText('共 12 条记录', 'en-US')).toBe('12 records')
    expect(translateRuntimeText('同步全部待更新 (3)', 'en-US')).toBe('Sync All Pending (3)')
    expect(translateRuntimeText('在线 IP 2 / 3', 'en-US')).toBe('Online IPs 2 / 3')
    expect(translateRuntimeText('每月 15 日重置', 'en-US')).toBe('Resets day 15')
    expect(translateRuntimeText('剩余 66 天', 'en-US')).toBe('66d left')
  })
})
