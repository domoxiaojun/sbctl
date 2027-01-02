import { describe, expect, it } from 'vitest'
import { byteParts, totalBytes, usageChartScale } from '@/shared/lib/format'

describe('整数累计与图表刻度', () => {
  it('小于 1 MiB 的真实流量在图表中不能被截断成零', () => {
    const scale = usageChartScale([{ upload_bytes: '854', download_bytes: '3713' }])
    expect(scale.unit).toBe('KiB')
    expect(scale.value('854')).toBeCloseTo(0.833984375)
    expect(scale.value('3713')).toBeGreaterThan(3)
  })

  it('超过 JS 安全整数时仍精确保留字节', () => {
    expect(totalBytes({ upload_bytes: '9007199254740993', download_bytes: '7' })).toBe('9007199254741000')
    expect(byteParts('1025')).toEqual({ value: '1.00', unit: 'KiB' })
    expect(() => byteParts('-1')).toThrow()
  })
})
