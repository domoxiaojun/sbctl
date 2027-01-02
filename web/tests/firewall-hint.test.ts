import { expect, it } from 'vitest'
import {
  addressFamilyLabel,
  buildFirewallCommand,
  collectFirewallRules,
  formatHostPort,
  isIPLiteral,
  isIPv4Literal,
  isIPv6Literal,
  suggestTlsDomainFromNode,
} from '@/shared/lib/firewall-hint'

it('准确识别 IPv4 与含十六进制字母的 IPv6 字面量', () => {
  expect(isIPv4Literal('198.51.100.29')).toBe(true)
  expect(isIPv4Literal('256.0.0.1')).toBe(false)
  expect(isIPv6Literal('2001:db8:100::1bd')).toBe(true)
  expect(isIPv6Literal('[2001:db8:100::1bd]')).toBe(true)
  expect(isIPv6Literal('::1')).toBe(true)
  expect(isIPv6Literal('::ffff:198.51.100.29')).toBe(true)
  expect(isIPv6Literal('au.example.com')).toBe(false)
  expect(isIPv6Literal('au.example.com:5443')).toBe(false)

  expect(isIPLiteral('2001:db8:100::1bd')).toBe(true)
  expect(isIPLiteral('198.51.100.29')).toBe(true)
  expect(isIPLiteral('au.example.com')).toBe(false)

  expect(addressFamilyLabel('2001:db8:100::1bd')).toBe('IPv6')
  expect(addressFamilyLabel('198.51.100.29')).toBe('IPv4')
  expect(addressFamilyLabel('au.example.com')).toBe('域名')
  expect(formatHostPort('2001:db8:100::1bd', 5443)).toBe('[2001:db8:100::1bd]:5443')
  expect(formatHostPort('au.example.com', 5443)).toBe('au.example.com:5443')
})

it('只从自有 TLS 证书入口提取建议域名，排除 Reality 伪装域名与纯 IP', () => {
  const domain = suggestTlsDomainFromNode({
    managed_endpoints: [
      { protocol: 'vless', sni: 'www.microsoft.com' },
      { protocol: 'anytls', sni: 'au.example.com' },
      { protocol: 'tuic', sni: 'au.example.com' },
    ],
  })
  expect(domain).toBe('au.example.com')

  const realityOnly = suggestTlsDomainFromNode({
    managed_endpoints: [
      { protocol: 'vless', sni: 'www.microsoft.com' },
    ],
  })
  expect(realityOnly).toBe('')

  const ipSni = suggestTlsDomainFromNode({
    managed_endpoints: [
      { protocol: 'anytls', sni: '2001:db8:100::1bd' },
    ],
  })
  expect(ipSni).toBe('')
})

it('按端口合并传输层与监听栈并生成四类防火墙放行命令', () => {
  const rules = collectFirewallRules([
    { protocol: 'anytls', port: 5443, listen: '::', tag: 'anytls-in' },
    { protocol: 'tuic', port: 4443, listen: '::', tag: 'tuic-in' },
    { protocol: 'vless_reality', port: 15319, listen: '0.0.0.0', tag: 'reality-in' },
    { protocol: 'shadowsocks_2022', port: 15313, listen: '::', tag: 'ss-in' },
    { protocol: 'tuic', port: 5443, listen: '::', tag: 'same-port-udp' },
    { protocol: 'anytls', port: 0, listen: '::', tag: 'invalid-port' },
  ])

  expect(rules.map(r => r.port)).toEqual([4443, 5443, 15313, 15319])
  expect(rules.find(r => r.port === 4443)?.transports).toEqual(['udp'])
  expect(rules.find(r => r.port === 5443)?.transports).toEqual(['tcp', 'udp'])
  expect(rules.find(r => r.port === 15319)?.stack).toBe('ipv4')

  const ufw = buildFirewallCommand('ufw', rules)
  expect(ufw.needsIPv6).toBe(true)
  expect(ufw.command).toContain('ufw allow 4443/udp')
  expect(ufw.command).toContain('ufw allow 5443/tcp')
  expect(ufw.command).toContain('ufw allow 5443/udp')
  expect(ufw.command).toContain('ufw allow 15313/tcp')
  expect(ufw.command).toContain('ufw allow 15313/udp')
  expect(ufw.command).toContain('ufw allow 15319/tcp')
  expect(ufw.command).toContain('ufw reload')
  expect(ufw.notes.some(n => n.includes('IPV6=yes'))).toBe(true)

  const fw = buildFirewallCommand('firewalld', rules)
  expect(fw.command).toContain('firewall-cmd --permanent --add-port=4443/udp')
  expect(fw.command).toContain('firewall-cmd --reload')

  const ipt = buildFirewallCommand('iptables', rules)
  expect(ipt.command).toContain('iptables -I INPUT -p tcp --dport 15319 -j ACCEPT')
  expect(ipt.command).not.toContain('ip6tables -I INPUT -p tcp --dport 15319 -j ACCEPT')
  expect(ipt.command).toContain('ip6tables -I INPUT -p tcp --dport 5443 -j ACCEPT')

  const nft = buildFirewallCommand('nftables', rules)
  expect(nft.command).toContain('nft add rule inet filter input udp dport 4443 accept')
})
