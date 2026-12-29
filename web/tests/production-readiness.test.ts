import { afterEach, describe, expect, it, vi } from 'vitest'
import {
byteParts,
exactBytes,
formatBytes,
formatRate,
formatTime,
totalBytes,
usageChartScale,
} from '../src/lib/format'
import {
DEFAULT_TIMEZONE,
formatDateTimeLocalInput,
getActiveTimeZone,
parseDateTimeLocalInput,
setTimeZonePreference,
} from '../src/lib/timezone'


describe('统一时区配置与 DST 往返转换', () => {
  const originalWindow = globalThis.window
  const originalLocalStorage = globalThis.localStorage

  afterEach(() => {
    vi.restoreAllMocks()
    Object.defineProperty(globalThis, 'window', { value: originalWindow, configurable: true })
    Object.defineProperty(globalThis, 'localStorage', { value: originalLocalStorage, configurable: true })
  })

  function installTimezoneEnv() {
    const store = new Map<string, string>()
    const events: string[] = []
    Object.defineProperty(globalThis, 'localStorage', {
      configurable: true,
      value: {
        getItem: (k: string) => store.get(k) ?? null,
        setItem: (k: string, v: string) => store.set(k, v),
        removeItem: (k: string) => store.delete(k),
      },
    })
    Object.defineProperty(globalThis, 'window', {
      configurable: true,
      value: {
        dispatchEvent: (e: Event) => {
          events.push(e.type)
          return true
        },
        addEventListener: () => undefined,
        removeEventListener: () => undefined,
      },
    })
    return { store, events }
  }

  it('校验合法时区保存、非法时区回退默认时区及变更事件通知', () => {
    const { store, events } = installTimezoneEnv()
    expect(getActiveTimeZone()).toBe(DEFAULT_TIMEZONE)

    setTimeZonePreference('America/New_York')
    expect(store.get('sbctl-timezone')).toBe('America/New_York')
    expect(getActiveTimeZone()).toBe('America/New_York')

    setTimeZonePreference('Mars/Olympus_Mons')
    expect(store.get('sbctl-timezone')).toBe(DEFAULT_TIMEZONE)
    expect(getActiveTimeZone()).toBe(DEFAULT_TIMEZONE)
    expect(events).toEqual(['sbctl-timezone-changed', 'sbctl-timezone-changed'])
  })

  it('拒绝跳过或重复的本地时间，并保留已有到期时间的偏移和秒数', () => {
    const zone = 'America/New_York'
    expect(() => parseDateTimeLocalInput('2026-03-08T02:30', zone)).toThrow('不存在')
    expect(() => parseDateTimeLocalInput('2026-11-01T01:30', zone)).toThrow('出现两次')
    for (const iso of ['2026-11-01T05:30:00Z', '2026-11-01T06:30:23Z']) {
      expect(parseDateTimeLocalInput(formatDateTimeLocalInput(iso, zone), zone, iso)).toBe(iso)
    }
    expect(() => parseDateTimeLocalInput('2026-02-30T08:00', 'UTC')).toThrow('不存在')
  })

  it('在 Asia/Singapore 与跨越夏令时 America/New_York 下实现精确往返转换', () => {
    installTimezoneEnv()

    expect(formatDateTimeLocalInput('2026-07-15T00:00:00Z', 'Asia/Singapore')).toBe('2026-07-15T08:00')
    expect(parseDateTimeLocalInput('2026-07-15T08:00', 'Asia/Singapore')).toBe('2026-07-15T00:00:00.000Z')

    // 冬季 EST (UTC-5)
    expect(formatDateTimeLocalInput('2026-01-15T15:30:00Z', 'America/New_York')).toBe('2026-01-15T10:30')
    expect(parseDateTimeLocalInput('2026-01-15T10:30', 'America/New_York')).toBe('2026-01-15T15:30:00.000Z')

    // 夏季 EDT (UTC-4)
    expect(formatDateTimeLocalInput('2026-07-15T15:30:00Z', 'America/New_York')).toBe('2026-07-15T11:30')
    expect(parseDateTimeLocalInput('2026-07-15T11:30', 'America/New_York')).toBe('2026-07-15T15:30:00.000Z')

    expect(formatDateTimeLocalInput('not-a-date', 'UTC')).toBe('')
    expect(parseDateTimeLocalInput('   ', 'UTC')).toBeNull()
  })
})

describe('字节、速率、图表刻度与时间格式化容错', () => {
  it('对异常字符、负数、NaN 与超大整型字符串保持安全兜底', () => {
    expect(totalBytes({ upload_bytes: 'bad', download_bytes: '100' })).toBe('100')
    expect(totalBytes({ upload_bytes: '9007199254740993123', download_bytes: '7' })).toBe('9007199254740993130')

    expect(byteParts('not-int')).toEqual({ value: '—', unit: '' })
    expect(() => byteParts('-1')).toThrow(RangeError)

    expect(formatBytes('-5')).toBe('—')
    expect(formatBytes(null)).toBe('—')
    expect(formatBytes('1536')).toBe('1.50 KiB')

    expect(exactBytes('invalid')).toBe('—')
    expect(exactBytes('-10')).toBe('—')
    expect(exactBytes('1024')).toBe('1,024 字节')

    expect(formatRate(Number.NaN)).toBe('0 B/s')
    expect(formatRate(-10)).toBe('0 B/s')
    expect(formatRate(null)).toBe('0 B/s')
    expect(formatRate(2048)).toBe('2.00 KiB/s')

    const scale = usageChartScale([{ upload_bytes: 'bad', download_bytes: '1024' }])
    expect(scale.unit).toBe('KiB')
    expect(scale.value('bad')).toBe(0)
    expect(scale.value('-5')).toBe(0)
    expect(scale.value('2048')).toBe(2)

    expect(formatTime(undefined)).toBe('尚无记录')
    expect(formatTime('not-iso')).toBe('—')
    expect(formatTime('2026-07-15T00:00:00Z', true, 'Invalid/Timezone')).toBe('—')
    const formattedSG = formatTime('2026-07-15T00:00:00Z', false, 'Asia/Singapore')
    expect(formattedSG).toContain('07')
    expect(formattedSG).toContain('08:00')
  })
})
