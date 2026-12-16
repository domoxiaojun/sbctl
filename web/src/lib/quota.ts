const GIB = 1n << 30n

// The API accepts up to 30 decimal digits in bytes. Never turn an invalid
// value or a positive fraction smaller than a byte into unlimited access.
export function gibToQuotaBytes(raw: string): string {
  const value = raw.trim()
  if (!value) return '0'
  if (value.length > 64 || !/^(?:\d+(?:\.\d*)?|\.\d+)$/.test(value)) {
    throw new Error('配额须为非负十进制数字，0 表示不限。')
  }
  const [whole, fraction = ''] = value.split('.')
  const units = BigInt(whole + fraction)
  const bytes = units * GIB / 10n ** BigInt(fraction.length)
  if (units > 0n && bytes === 0n) throw new Error('配额不能小于 1 字节。若要不限，请明确输入 0。')
  if (bytes.toString().length > 30) throw new Error('配额过大，请降低配额。')
  return bytes.toString()
}

// Shortest decimal that rounds down to the exact original bytes. Ten decimal
// places always suffice: one step is then less than a byte (2^30 / 10^10).
export function quotaBytesToGib(bytes: string): string {
  const n = BigInt(bytes)
  let scale = 1n
  for (let digits = 0; digits <= 10; digits++, scale *= 10n) {
    const units = (n * scale + GIB - 1n) / GIB
    if (units * GIB / scale === n) {
      if (!digits) return units.toString()
      return `${units / scale}.${String(units % scale).padStart(digits, '0')}`
    }
  }
  throw new Error('无法读取流量配额，请刷新用户资料。')
}
