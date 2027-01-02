import { describe, expect, it } from 'vitest'
import type { Schema } from '../src/api/types'
import {
  buildDailyTrafficBars,
  resolveDailyTotalBytes,
  shouldShowDailyTick,
} from '@/shared/lib/daily-traffic'

type DailyItem = Schema['OverviewDailyTrafficItem']

describe('总览每日流量统计计算', () => {
  it('缺失日期保持 null 并不伪造成零流量，零流量日单独标记为 isZero', () => {
    const items: DailyItem[] = [
      { date: '2026-12-31', upload_bytes: null, download_bytes: null, total_bytes: null, status: 'unavailable' },
      { date: '2027-01-01', upload_bytes: '0', download_bytes: '0', total_bytes: '0', status: 'complete' },
      { date: '2027-01-02', upload_bytes: '200', download_bytes: '800', total_bytes: '1000', status: 'complete' },
    ]
    const bars = buildDailyTrafficBars(items, '2027-01-02', '今日')

    expect(resolveDailyTotalBytes(items[0])).toBeNull()
    expect(bars[0].unavailable).toBe(true)
    expect(bars[0].isZero).toBe(false)
    expect(bars[0].heightPct).toBe(0)
    expect(bars[0].shortDate).toBe('12/31')

    expect(resolveDailyTotalBytes(items[1])).toBe('0')
    expect(bars[1].unavailable).toBe(false)
    expect(bars[1].isZero).toBe(true)
    expect(bars[1].heightPct).toBe(0)

    expect(bars[2].unavailable).toBe(false)
    expect(bars[2].heightPct).toBe(100)
    expect(bars[2].downloadPct).toBe(80)
    expect(bars[2].uploadPct).toBe(20)
    expect(bars[2].shortDate).toBe('今日')
  })

  it('超过 JS 安全整数的字节数仍可安全计算柱高与上下行比例', () => {
    const huge = '90071992547409930000'
    const small = '900719925474099300'
    const items: DailyItem[] = [
      { date: '2027-01-01', upload_bytes: small, download_bytes: '0', total_bytes: small, status: 'partial' },
      { date: '2027-01-02', upload_bytes: small, download_bytes: huge, total_bytes: '90972712472884029300', status: 'complete' },
    ]
    const bars = buildDailyTrafficBars(items, '2027-01-02', '今日')

    // 小非零流量日保底最小高度 8%，避免在极大峰值的柱图里彻底消失
    expect(bars[0].heightPct).toBe(8)
    expect(bars[0].uploadPct).toBe(100)
    expect(bars[0].downloadPct).toBe(0)

    // 极不平衡上下行在双方均非零时各保底 12% 视觉可读性
    expect(bars[1].heightPct).toBe(100)
    expect(bars[1].downloadPct).toBe(88)
    expect(bars[1].uploadPct).toBe(12)
  })

  it('刻度密度在 7/14/30 天下均保留首日与今日', () => {
    for (const count of [7, 14, 30]) {
      expect(shouldShowDailyTick(0, count)).toBe(true)
      expect(shouldShowDailyTick(count - 1, count)).toBe(true)
    }
    const visible7 = Array.from({ length: 7 }, (_, i) => shouldShowDailyTick(i, 7)).filter(Boolean).length
    const visible14 = Array.from({ length: 14 }, (_, i) => shouldShowDailyTick(i, 14)).filter(Boolean).length
    const visible30 = Array.from({ length: 30 }, (_, i) => shouldShowDailyTick(i, 30)).filter(Boolean).length
    expect(visible7).toBe(7)
    expect(visible14).toBeLessThanOrEqual(8)
    expect(visible30).toBe(4)
  })
})
