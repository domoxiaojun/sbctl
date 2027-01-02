import { describe, expect, it } from 'vitest'
import { defaultBilling, emptyDraft } from '@/shared/lib/node-draft'
import {
  billingToFormInputs,
  computeNodeEditImpact,
  firstErrorTab,
  isValidUnicastIP,
  tabErrorCounts,
  validateBillingInputs,
  validateNodeDraft,
} from '@/shared/lib/node-edit-validation'

describe('node-edit-validation (aligned with Go backend)', () => {
  it('validates unicast IPv4/IPv6 management addresses and rejects loopback/multicast/hostnames', () => {
    expect(isValidUnicastIP('203.0.113.10')).toBe(true)
    expect(isValidUnicastIP('2001:db8::10')).toBe(true)
    expect(isValidUnicastIP('[2001:0db8:85a3:0000:0000:8a2e:0370:7334]')).toBe(true)
    expect(isValidUnicastIP('127.0.0.1')).toBe(false)
    expect(isValidUnicastIP('::1')).toBe(false)
    expect(isValidUnicastIP('0.0.0.0')).toBe(false)
    expect(isValidUnicastIP('fe80::1')).toBe(false)
    expect(isValidUnicastIP('224.0.0.1')).toBe(false)
    expect(isValidUnicastIP('hk.example.com')).toBe(false)
  })

  it('enforces subscription_address_mode cross-field requirements matching Go normalizeAndValidateNodeAddresses', () => {
    const base = {
      ...emptyDraft(),
      id: 'hk-01',
      name: '香港 01',
      region: 'hk',
      location: '香港',
      group_id: 'grp_hk',
      group_name: '香港组',
      public_host: 'hk.example.test',
    }

    expect(validateNodeDraft({ ...base, subscription_address_mode: 'dual_stack' })).toEqual({})

    const v4Missing = validateNodeDraft({ ...base, subscription_address_mode: 'ipv4_only', public_ipv4: '' })
    expect(v4Missing.public_ipv4).toContain('仅 IPv4')

    const v6Missing = validateNodeDraft({ ...base, subscription_address_mode: 'ipv6_only', public_ipv6: '' })
    expect(v6Missing.public_ipv6).toContain('仅 IPv6')

    const splitMissing = validateNodeDraft({ ...base, subscription_address_mode: 'split_v4_v6', public_ipv4: '', public_ipv6: '' })
    expect(splitMissing.public_ipv4).toContain('至少需要填写')
    expect(splitMissing.public_ipv6).toContain('至少需要填写')

    const splitWithV4 = validateNodeDraft({ ...base, subscription_address_mode: 'split_v4_v6', public_ipv4: '203.0.113.10', public_ipv6: '' })
    expect(splitWithV4).toEqual({})

    const wrongFamily = validateNodeDraft({ ...base, public_ipv4: '2001:db8::1', public_ipv6: '203.0.113.10' })
    expect(wrongFamily.public_ipv4).toContain('不能填写 IPv6')
    expect(wrongFamily.public_ipv6).toContain('不能填写 IPv4')
  })

  it('rejects invalid group_id when creating new group and skips when group is locked', () => {
    const base = {
      ...emptyDraft(),
      id: 'hk-01',
      name: '香港 01',
      region: 'hk',
      location: '香港',
      group_id: 'Bad Group!',
      group_name: '新组',
    }
    expect(validateNodeDraft(base, { checkGroupFields: true }).group_id).toContain('小写字母开头')
    expect(validateNodeDraft(base, { checkGroupFields: false }).group_id).toBeUndefined()
  })

  it('rejects out-of-range auto_drain_percent (1-49) without silent clamping', () => {
    const inputs = {
      ...billingToFormInputs(defaultBilling()),
      quotaEnabled: true,
      quotaGib: '1024',
      drainEnabled: true,
      autoDrainPercent: '30',
    }
    const errs = validateBillingInputs(inputs)
    expect(errs.auto_drain_percent).toContain('50 到 100')

    const okInputs = { ...inputs, autoDrainPercent: '95' }
    expect(validateBillingInputs(okInputs)).toEqual({})
  })

  it('computes accurate dirty impact flags and maps errors to tabs', () => {
    const d1 = {
      ...emptyDraft(),
      id: 'hk-01',
      name: '香港 01',
      region: 'hk',
      location: '香港',
      group_id: 'grp_hk',
      group_name: '香港',
      connection: { address: '203.0.113.10', version: '1.14.4' },
      public_host: 'hk.example.test',
    }
    const b1 = defaultBilling()

    expect(computeNodeEditImpact(d1, d1, b1, b1).isDirty).toBe(false)

    const withSub = computeNodeEditImpact(d1, { ...d1, subscription_address_mode: 'ipv4_only' }, b1, b1)
    expect(withSub.isDirty).toBe(true)
    expect(withSub.subscriptionChanged).toBe(true)
    expect(withSub.mgmtIpChanged).toBe(false)

    const withMgmt = computeNodeEditImpact(d1, { ...d1, connection: { ...d1.connection, address: '198.51.100.20' } }, b1, b1)
    expect(withMgmt.mgmtIpChanged).toBe(true)

    const errs = { public_ipv4: '必填', auto_drain_percent: '超范围' }
    expect(tabErrorCounts(errs)).toEqual({ basic: 0, network: 1, billing: 1 })
    expect(firstErrorTab(errs)).toBe('network')
  })
})
