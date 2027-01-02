import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Alert, Button as AntButton, Collapse, Space, Tag } from 'antd'
import { Check, Copy, RefreshCw, Settings2, ShieldAlert, ShieldCheck } from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Node, Schema } from '@/api/types'
import { DataTable, type DisplayColumn } from '@/shared/ui/data-table'
import { StaleErrorBanner } from '@/shared/ui/common'
import { StatusBadge } from '@/shared/ui/status'
import { useCopyFeedback } from '@/shared/hooks/use-copy-feedback'
import {
  addressFamilyLabel,
  formatHostPort,
  isIPLiteral,
  isIPv6Literal,
  suggestTlsDomainFromNode,
} from '@/shared/lib/firewall-hint'
import { formatTime, generateIdempotencyKey } from '@/shared/lib/format'

type LedgerStatus = Schema['NodeLedgerStatus']
type CertificateEntry = Schema['NodeTLSCheckEntry']

function renderCertAddress(e: CertificateEntry) {
  const dialHost = e.server || e.sni
  const dialTarget = formatHostPort(dialHost, e.port)
  const fam = addressFamilyLabel(e.server)
  const hasSeparateSni = !!e.sni && !!e.server && e.sni.toLowerCase() !== e.server.toLowerCase()
  return (
    <div className="space-y-0.5">
      <div className="inline-flex flex-wrap items-center gap-1.5">
        <code className="break-all">{dialTarget}</code>
        {fam && fam !== '域名' && <Tag color={fam === 'IPv6' ? 'purple' : 'default'} className="m-0 text-xs leading-4">{fam}</Tag>}
      </div>
      {hasSeparateSni && (
        <div className="text-xs text-muted-foreground break-all">SNI: <code>{e.sni}</code></div>
      )}
    </div>
  )
}

const certColumns: DisplayColumn<CertificateEntry>[] = [
  { id: 'tag', label: '入口', render: e => <code>{e.tag}</code> },
  { id: 'protocol', label: '协议', render: e => <span className="protocol-tag">{e.protocol.toUpperCase()}</span> },
  { id: 'address', label: '拨号地址 / SNI', render: renderCertAddress },
  { id: 'status', label: '状态', render: e => <StatusBadge status={e.status} /> },
  { id: 'days', label: '剩余天数', render: e => e.days_remaining !== undefined ? <span className={e.days_remaining <= 14 ? 'font-semibold text-destructive tabular-nums' : 'tabular-nums'}>{e.days_remaining} 天</span> : '—' },
  { id: 'issuer', label: '签发者 / 说明', render: e => e.error ? <span className="inline-flex items-center gap-1 text-destructive"><ShieldAlert size={13} className="shrink-0" />{e.error}</span> : <span>{e.issuer || '—'}{e.not_after && ` · 到期 ${formatTime(e.not_after, true)}`}</span> },
]

export function NodeTlsPanel({ node, ledger, ledgerError, retryLedger, onConfigure }: {
  node: Node
  ledger?: LedgerStatus
  ledgerError: Error | null
  retryLedger: () => void
  onConfigure?: () => void
}) {
  const client = useQueryClient()
  const { copiedKey, copy } = useCopyFeedback()
  const [guideOpen, setGuideOpen] = useState(false)
  const check = useMutation({
    mutationFn: () => api.checkNodeTls(node.id, generateIdempotencyKey()),
    onSuccess: async () => {
      await Promise.all([['node-ledger', node.id], ['alerts'], ['overview']].map(queryKey => client.invalidateQueries({ queryKey })))
    },
  })
  const latest = ledger?.tls_check
  const result = check.data && (!latest || Date.parse(check.data.checked_at) > Date.parse(latest.checked_at)) ? check.data : latest
  const hasIssue = result && ['error', 'expired', 'expiring'].includes(result.status)
  const isIPHost = isIPLiteral(node.public_host)
  const isIPv6Host = isIPv6Literal(node.public_host ?? '')
  const suggestedDomain = suggestTlsDomainFromNode(node, result?.entries)
  const rawDomain = (node.public_host && !isIPHost ? node.public_host : (suggestedDomain || `${node.id}.example.com`)).trim()
  const domain = /^[a-zA-Z0-9._-]+$/.test(rawDomain) ? rawDomain : `${node.id}.example.com`
  const qDomain = `'${domain.replace(/'/g, "'\\''")}'`
  const showIPHostWarning = isIPHost && (hasIssue || !!suggestedDomain)

  const acmeShellCmd = [
    `# 在节点宿主机安装/使用 acme.sh 为 ${domain} 签发或续签证书，并自动重载 sing-box`,
    `~/.acme.sh/acme.sh --issue -d ${qDomain} --standalone --keylength ec-256 --force`,
    `~/.acme.sh/acme.sh --install-cert -d ${qDomain} --ecc \\`,
    `  --fullchain-file /etc/sing-box/fullchain.pem \\`,
    `  --key-file /etc/sing-box/privkey.pem \\`,
    `  --reloadcmd "docker restart sing-box"`,
  ].join('\n')

  const singBoxAcmeSnippet = JSON.stringify({
    tls: {
      enabled: true,
      server_name: domain,
      acme: {
        domain: [domain],
        data_directory: '/etc/sing-box/acme',
      },
    },
  }, null, 2)

  return <section id="node-certificates" className="panel h-full flex flex-col min-w-0 overflow-hidden scroll-mt-20" aria-label="TLS 证书到期检测">
    <div className="p-4 sm:p-5 space-y-3 flex-1 flex flex-col">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <div className="flex flex-wrap items-center gap-2"><h2>TLS 证书</h2>{result && <StatusBadge status={result.status} />}</div>
          <p className="text-xs text-muted-foreground mt-1">自动检查域名与证书有效期，到期前 14 天告警。</p>
        </div>
        <Space wrap size={6}>
          <AntButton size="small" icon={<ShieldCheck size={13} />} onClick={() => setGuideOpen(v => !v)}>
            {guideOpen ? '收起续签指南' : '续签指南'}
          </AntButton>
          <AntButton size="small" loading={check.isPending} icon={<RefreshCw size={13} />} onClick={() => check.mutate()}>立即检测</AntButton>
        </Space>
      </div>
      {ledgerError && (result ? <StaleErrorBanner error={ledgerError} onRetry={retryLedger} /> : <Alert type="warning" showIcon title="暂时无法读取检测记录"
        description={ledgerError.message} action={<AntButton onClick={retryLedger}>重试</AntButton>} />)}
      {check.error && <p role="alert" className="field-error">{check.error.message}</p>}
      {(hasIssue || showIPHostWarning) && (
        <Alert
          type={hasIssue && (result.status === 'expired' || result.status === 'error') ? 'error' : 'warning'}
          showIcon
          title={isIPHost
            ? `当前节点公网地址为纯 ${isIPv6Host ? 'IPv6' : 'IPv4'}（${node.public_host}）${suggestedDomain ? `，检测到证书域名 ${suggestedDomain}` : ''}`
            : '检测到证书临期、过期或域名不匹配'}
          description={isIPHost
            ? (suggestedDomain
              ? `探测与订阅当前实际拨号的是 ${node.public_host} 而非 ${suggestedDomain}；建议在「配置与协议 → 编辑信息」中将公网主域名改为 ${suggestedDomain}。`
              : '请在「配置与协议 → 编辑信息」中将公网主域名改为证书绑定的域名，或查看「续签指南」重新签发。')
            : '打开「续签指南」复制 acme.sh 续签命令或切换 sing-box 原生自动续签配置。'}
          action={
            <Space size={6}>
              {onConfigure && isIPHost && (
                <AntButton size="small" type="primary" icon={<Settings2 size={13} />} onClick={onConfigure}>去改主域名</AntButton>
              )}
              <AntButton size="small" onClick={() => setGuideOpen(true)}>查看修复方案</AntButton>
            </Space>
          }
        />
      )}
      {guideOpen && (
        <Collapse
          size="small"
          defaultActiveKey={['acme-sh', 'sb-acme']}
          items={[
            {
              key: 'acme-sh',
              label: `方案一：宿主机 acme.sh 签发/续签并写入 /etc/sing-box（${domain}）`,
              children: <div className="space-y-2">
                <pre className="overflow-auto rounded-md border bg-muted/35 p-3 font-mono text-xs leading-5">{acmeShellCmd}</pre>
                <AntButton size="small" icon={copiedKey === 'acme-sh' ? <Check size={12} /> : <Copy size={12} />} onClick={() => copy(acmeShellCmd, '已复制 acme.sh 续签命令')}>
                  {copiedKey === 'acme-sh' ? '已复制' : '复制续签命令'}
                </AntButton>
              </div>,
            },
            {
              key: 'sb-acme',
              label: '方案二：启用 sing-box 原生 tls.acme 自动申请与自动续签（免外部 cron）',
              children: <div className="space-y-2">
                <p className="text-xs text-muted-foreground">将对应入站的 <code>certificate_path</code> / <code>key_path</code> 替换为如下片段，sing-box 会自动完成 Let&apos;s Encrypt 签发与到期续签：</p>
                <pre className="overflow-auto rounded-md border bg-muted/35 p-3 font-mono text-xs leading-5">{singBoxAcmeSnippet}</pre>
                <AntButton size="small" icon={copiedKey === 'sb-acme' ? <Check size={12} /> : <Copy size={12} />} onClick={() => copy(singBoxAcmeSnippet, '已复制 sing-box ACME 配置片段')}>
                  {copiedKey === 'sb-acme' ? '已复制' : '复制 ACME 配置'}
                </AntButton>
              </div>,
            },
          ]}
        />
      )}
      {result
        ? <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-muted-foreground">
          <span>最近检测：{formatTime(result.checked_at, true)}</span>
          {ledger?.current_ledger_id && <span>当前账本：<code className="wrap-anywhere">{ledger.current_ledger_id}</code></span>}
          {!result.entries.length && <p className="basis-full">暂无需要单独检测证书的入口，例如仅启用了 Reality 的配置。</p>}
        </div>
        : !ledgerError && <p className="text-sm text-muted-foreground">{ledger ? '尚未执行 TLS 证书检测。' : '正在读取证书检测记录…'}</p>}
    </div>
    {!!result?.entries.length && <>
      <div className="desktop-table"><DataTable data={result.entries} columns={certColumns} rowId={e => e.inbound_id || `${e.tag}:${e.port}`} /></div>
      <div className="mobile-cards">
        {result.entries.map(e => <article key={e.inbound_id || `${e.tag}:${e.port}`} className="mobile-record space-y-1 border-t">
          <div className="flex items-center justify-between gap-2"><strong className="wrap-anywhere">{e.tag}</strong><StatusBadge status={e.status} /></div>
          <p className="text-xs text-muted-foreground wrap-anywhere">
            {e.protocol.toUpperCase()} · {formatHostPort(e.server || e.sni, e.port)}
            {e.sni && e.server && e.sni.toLowerCase() !== e.server.toLowerCase() ? ` (SNI: ${e.sni})` : ''}
          </p>
          {e.error ? <p className="text-xs text-destructive">{e.error}</p> : <p className="text-xs text-muted-foreground">{e.days_remaining !== undefined && `剩余 ${e.days_remaining} 天`}{e.not_after && ` · ${formatTime(e.not_after, true)} 到期`}{e.issuer && ` · ${e.issuer}`}</p>}
        </article>)}
      </div>
    </>}
  </section>
}
