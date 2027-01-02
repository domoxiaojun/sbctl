import { expect, it } from 'vitest'
import { gibToQuotaBytes, quotaBytesToGib } from '@/shared/lib/quota'

it('GiB 输入只在最后一步按字节取整，空值与 0 保持不限语义', () => {
  expect(gibToQuotaBytes('')).toBe('0')
  expect(gibToQuotaBytes('0.00')).toBe('0')
  expect(gibToQuotaBytes('.5')).toBe('536870912')
  expect(gibToQuotaBytes('0.001')).toBe('1073741')
  expect(gibToQuotaBytes(' 5.01 ')).toBe('5379446538')
  for (const invalid of ['-1', '0.0000000001', '1e-10', 'Infinity', '1.2.3', '9'.repeat(30)]) {
    expect(() => gibToQuotaBytes(invalid)).toThrow()
  }
})

it('只改用户名称或备注时不改变任何历史配额，包括单字节和超过安全整数的值', () => {
  expect(quotaBytesToGib('107374182')).toBe('0.1')
  expect(gibToQuotaBytes(quotaBytesToGib('1048576'))).toBe('1048576')
  for (const bytes of ['0', '1', '512', '1024', '12345678', '1073741823', '1073741824', '9007199254740993', '9'.repeat(30)]) {
    expect(gibToQuotaBytes(quotaBytesToGib(bytes))).toBe(bytes)
  }
})
