import { describe, expect, it } from 'vitest'
import {
  compareProtocolInbounds,
  compareProtocolNames,
  isForwardProtocol,
  protocolInboundTier,
  type SortableProtocolInbound,
} from '@/shared/lib/protocol-sort'

describe('protocol-sort 协议入口排序', () => {
  it('按三层顺序排列：已启用代理(A-Z，同协议可授权优先) → 端口转发(DIRECT) → 已停用/下线中，同协议内按标签自然序', () => {
    const sample: SortableProtocolInbound[] = [
      { tag: 'anytls-in', protocol: 'anytls', port: 5443, enabled: true, manageable: true },
      { tag: 'snell-sg', protocol: 'direct', port: 32331, enabled: true, manageable: false },
      { tag: 'tuic-sg', protocol: 'direct', port: 44431, enabled: true, manageable: false },
      { tag: 'anytls-sg', protocol: 'direct', port: 54431, enabled: true, manageable: false },
      { tag: 'anytls-basg', protocol: 'direct', port: 54432, enabled: true, manageable: false },
      { tag: 'ss', protocol: 'shadowsocks', port: 15313, enabled: true, manageable: false },
      { tag: 'ss2022', protocol: 'shadowsocks', port: 15319, enabled: true, manageable: true },
      { tag: 'tuic', protocol: 'tuic', port: 4443, enabled: true, manageable: true },
      { tag: 'vmess', protocol: 'vmess', port: 23323, enabled: true, manageable: true },
    ]

    const sorted = [...sample].sort(compareProtocolInbounds)
    expect(sorted.map(i => i.tag)).toEqual([
      'anytls-in',
      'ss2022',
      'ss',
      'tuic',
      'vmess',
      'anytls-basg',
      'anytls-sg',
      'snell-sg',
      'tuic-sg',
    ])
  })

  it('已停用与正在下线清理的入口统一沉底，并在底部内保持代理在前、转发在后', () => {
    const sample: SortableProtocolInbound[] = [
      { tag: 'disabled-direct', protocol: 'direct', port: 10001, enabled: false, manageable: false },
      { tag: 'retiring-vless', protocol: 'vless', port: 8443, enabled: true, retiring: true, manageable: false },
      { tag: 'disabled-anytls', protocol: 'anytls', port: 5443, enabled: false, manageable: false },
      { tag: 'active-direct', protocol: 'direct', port: 20001, enabled: true, manageable: false },
      { tag: 'active-vmess', protocol: 'vmess', port: 23323, enabled: true, manageable: true },
    ]

    const sorted = [...sample].sort(compareProtocolInbounds)
    expect(sorted.map(i => i.tag)).toEqual([
      'active-vmess',
      'active-direct',
      'disabled-anytls',
      'retiring-vless',
      'disabled-direct',
    ])
    expect(protocolInboundTier(sorted[0])).toBe(0)
    expect(protocolInboundTier(sorted[1])).toBe(1)
    expect(protocolInboundTier(sorted[2])).toBe(2)
    expect(protocolInboundTier(sorted[4])).toBe(3)
  })

  it('同协议内支持标签自然数字排序与端口兜底，未提供 manageable 时同样稳定', () => {
    const sample: SortableProtocolInbound[] = [
      { tag: 'sg-10', protocol: 'direct', port: 10010, enabled: true },
      { tag: 'sg-2', protocol: 'direct', port: 10002, enabled: true },
      { tag: 'SG-1', protocol: 'direct', port: 10009, enabled: true },
      { tag: 'sg-1', protocol: 'direct', port: 10001, enabled: true },
      { tag: 'sg-2', protocol: 'direct', port: 10001, enabled: true },
    ]

    const sorted = [...sample].sort(compareProtocolInbounds)
    expect(sorted.map(i => `${i.tag}:${i.port}`)).toEqual([
      'sg-1:10001',
      'SG-1:10009',
      'sg-2:10001',
      'sg-2:10002',
      'sg-10:10010',
    ])
  })

  it('协议下拉名排序将代理协议按自然字母序排在前面，DIRECT 排在最后', () => {
    expect(isForwardProtocol('DIRECT')).toBe(true)
    expect(isForwardProtocol('anytls')).toBe(false)

    const protocols = ['vmess', 'direct', 'hysteria2', 'anytls', 'hysteria', 'shadowsocks', 'tuic']
    expect([...protocols].sort(compareProtocolNames)).toEqual([
      'anytls',
      'hysteria',
      'hysteria2',
      'shadowsocks',
      'tuic',
      'vmess',
      'direct',
    ])
  })
})
