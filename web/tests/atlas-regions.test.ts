import { describe, expect, it } from 'vitest'
import { formatRegionName, isUnknownRegionCode, regionView } from '../src/components/atlas/regions'

describe('atlas regions coordinates and labels', () => {
  it('provides coordinates for common VPS datacenter regions', () => {
    for (const code of ['hk', 'HK', 'sg', 'jp', 'tw', 'kr', 'us', 'ca', 'uk', 'gb', 'de', 'fr', 'nl', 'ch', 'se', 'pl', 'tr', 'ru', 'au', 'nz', 'ae', 'za', 'br']) {
      expect(regionView(code), `missing coordinate for ${code}`).toBeDefined()
    }
    expect(regionView('zz')).toBeUndefined()
    expect(regionView('unassigned')).toBeUndefined()
  })

  it('detects unknown region codes case-insensitively', () => {
    expect(isUnknownRegionCode('')).toBe(true)
    expect(isUnknownRegionCode('zz')).toBe(true)
    expect(isUnknownRegionCode('ZZ')).toBe(true)
    expect(isUnknownRegionCode('unassigned')).toBe(true)
    expect(isUnknownRegionCode('unknown')).toBe(true)
    expect(isUnknownRegionCode('hk')).toBe(false)
  })

  it('formats region names consistently across locales', () => {
    expect(formatRegionName('hk', 'zh-CN')).toBe('中国香港')
    expect(formatRegionName('HK', 'zh-TW')).toBe('香港')
    expect(formatRegionName('uk', 'zh-CN')).toBe('英国')
    expect(formatRegionName('uk', 'en-US')).toBe('United Kingdom')
    expect(formatRegionName('zz', 'zh-CN', '自动接入')).toBe('待识别地区')
    expect(formatRegionName('zz', 'en-US', '自动接入')).toBe('Unassigned Region')
    expect(formatRegionName('jp', 'zh-CN', 'Tokyo')).toBe('日本')
  })
})
