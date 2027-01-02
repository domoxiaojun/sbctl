import { describe, expect, it } from 'vitest'
import { toTraditionalChinese, translateRuntimeText } from '@/shared/locales/runtime-i18n'

describe('runtime-i18n trilingual engine', () => {
  it('keeps zh-CN strings byte-identical', () => {
    const sample = '通用分流规则模板'
    expect(translateRuntimeText(sample, 'zh-CN')).toBe(sample)
  })

  it('converts zh-CN technical UI labels to natural zh-TW', () => {
    expect(toTraditionalChinese('通用分流规则模板')).toBe('通用分流規則範本')
    expect(toTraditionalChinese('用户服务器配置与异地容灾备份')).toBe('使用者伺服器設定與異地災備備份')
    expect(toTraditionalChinese('并发在线 IP 上限')).toBe('並發線上 IP 上限')
    expect(toTraditionalChinese('运维控制台')).toBe('維運控制台')
    expect(toTraditionalChinese('权限撤销待核对')).toBe('權限撤銷待核對')
    expect(toTraditionalChinese('40 条统计对象 · 采样采集')).toBe('40 條統計對象 · 採樣採集')
    expect(toTraditionalChinese('复制配置并限制并发')).toBe('複製設定並限制並發')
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
    expect(translateRuntimeText('7 天记录不完整', 'en-US')).toBe('7d partial data')
    expect(translateRuntimeText('2 入口 · 2 出站', 'en-US')).toBe('2 in · 2 out')
    expect(translateRuntimeText('1日重置 · 双向合计', 'en-US')).toBe('Resets day 1 · Up+Down')
    expect(translateRuntimeText('4/5 个节点已验证', 'en-US')).toBe('4/5 nodes verified')
    expect(translateRuntimeText('采样覆盖 14/20 台 · 最近采样 2026/12/31 14:30:00', 'en-US')).toBe('Samples 14/20 nodes · Updated 2026/12/31 14:30:00')
    expect(translateRuntimeText('节点费用与续费', 'en-US')).toBe('Node Costs & Renewals')
    expect(translateRuntimeText('快捷关注：', 'en-US')).toBe('Quick Focus:')
  })
})
