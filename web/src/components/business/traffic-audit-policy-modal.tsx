import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Button, Dropdown, Input, InputNumber, Modal, Space, Switch, Tag, type MenuProps } from 'antd'
import { ShieldAlert, ShieldBan, Send, Save } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { formatTime } from '@/lib/format'
import { toast } from '@/lib/toast'

const syncTag: Record<Schema['TrafficAuditNodeStatus']['sync_state'], { color: string; label: string }> = {
  synced: { color: 'success', label: '已同步' },
  outdated: { color: 'warning', label: '待同步' },
  pending: { color: 'processing', label: '同步中' },
  no_snapshot: { color: 'default', label: '无配置快照' },
}

function parseLines(raw: string): string[] {
  return raw.split(/[\n,\s]+/).map(s => s.trim()).filter(Boolean)
}

function parsePorts(raw: string): number[] {
  return parseLines(raw).map(Number).filter(n => Number.isInteger(n) && n >= 1 && n <= 65535)
}

export function TrafficAuditPolicyModal({
  open,
  onClose,
}: {
  open: boolean
  onClose: () => void
}) {
  const client = useQueryClient()
  const query = useQuery({
    queryKey: ['audit-policy'],
    queryFn: ({ signal }) => api.auditPolicy(signal),
    enabled: open,
  })

  const [draft, setDraft] = useState<{
    block_bittorrent?: boolean
    block_smtp?: boolean
    block_private_ip?: boolean
    block_sensitive_ports?: boolean
    domainsText?: string
    suffixesText?: string
    cidrsText?: string
    portsText?: string
    alert_blocked_threshold?: number
  }>({})
  const [lastJobs, setLastJobs] = useState<Schema['TrafficAuditJobReceipt'][] | null>(null)

  const saveMutation = useMutation({
    mutationFn: (applyScope: 'none' | 'all') => {
      const base = query.data!.policy
      const payload: Schema['TrafficAuditPolicyInput'] = {
        block_bittorrent: draft.block_bittorrent ?? base.block_bittorrent,
        block_smtp: draft.block_smtp ?? base.block_smtp,
        block_private_ip: draft.block_private_ip ?? base.block_private_ip,
        block_sensitive_ports: draft.block_sensitive_ports ?? base.block_sensitive_ports,
        blocked_domains: draft.domainsText !== undefined ? parseLines(draft.domainsText) : base.blocked_domains,
        blocked_domain_suffixes: draft.suffixesText !== undefined ? parseLines(draft.suffixesText) : base.blocked_domain_suffixes,
        blocked_ip_cidrs: draft.cidrsText !== undefined ? parseLines(draft.cidrsText) : base.blocked_ip_cidrs,
        blocked_ports: draft.portsText !== undefined ? parsePorts(draft.portsText) : base.blocked_ports,
        alert_blocked_threshold: draft.alert_blocked_threshold ?? base.alert_blocked_threshold,
        apply_scope: applyScope,
      }
      return api.saveAuditPolicy(payload, crypto.randomUUID())
    },
    onSuccess: (res, scope) => {
      client.setQueryData(['audit-policy'], res)
      setDraft({})
      setLastJobs(res.submitted_jobs ?? null)
      if (scope === 'all') {
        const queued = (res.submitted_jobs ?? []).filter(j => j.status === 'queued').length
        toast.success(`全局审计策略已保存，已向 ${queued} 台节点推送路由热更新`)
      } else {
        toast.success('全局审计封禁策略已保存')
      }
    },
    onError: err => toast.error(err.message),
  })

  const data = query.data
  const p = data?.policy
  const blockBT = draft.block_bittorrent ?? p?.block_bittorrent ?? false
  const blockSMTP = draft.block_smtp ?? p?.block_smtp ?? false
  const blockPriv = draft.block_private_ip ?? p?.block_private_ip ?? false
  const blockSens = draft.block_sensitive_ports ?? p?.block_sensitive_ports ?? false
  const domainsText = draft.domainsText ?? (p?.blocked_domains ?? []).join('\n')
  const suffixesText = draft.suffixesText ?? (p?.blocked_domain_suffixes ?? []).join('\n')
  const cidrsText = draft.cidrsText ?? (p?.blocked_ip_cidrs ?? []).join('\n')
  const portsText = draft.portsText ?? (p?.blocked_ports ?? []).join(', ')
  const alertThreshold = draft.alert_blocked_threshold ?? p?.alert_blocked_threshold ?? 0

  return (
    <Modal
      open={open}
      onCancel={onClose}
      width={720}
      destroyOnHidden
      title={
        <div className="flex items-center gap-2 pr-6">
          <ShieldBan size={16} className="text-primary" />
          <span>全局流量审计与一键封禁策略</span>
          {data && <Tag color="blue" className="!m-0">{data.managed_rules_count} 条路由规则</Tag>}
        </div>
      }
      footer={
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="text-xs text-muted-foreground">
            自动插入到 sniff/DNS 规则之后，保留节点原有自定义分流规则，经 sing-box check 预检后热生效。
          </span>
          <Space>
            <Button onClick={onClose}>关闭</Button>
            <Button
              icon={<Save size={13} />}
              disabled={!data}
              loading={saveMutation.isPending}
              onClick={() => saveMutation.mutate('none')}
            >
              仅保存
            </Button>
            <Button
              type="primary"
              icon={<Send size={13} />}
              disabled={!data}
              loading={saveMutation.isPending}
              onClick={() => saveMutation.mutate('all')}
            >
              保存并热同步全部节点
            </Button>
          </Space>
        </div>
      }
    >
      {!data ? (
        <div className="py-8 text-center text-xs text-muted-foreground">正在加载全局审计封禁策略…</div>
      ) : (
        <div className="space-y-4 pt-1 text-xs">
          <div className="grid gap-2.5 sm:grid-cols-2">
            {[
              { label: '拦截 BT / P2P 协议', desc: '防版权投诉封机（protocol: bittorrent）', checked: blockBT, onChange: (v: boolean) => setDraft(d => ({ ...d, block_bittorrent: v })) },
              { label: '拦截 SMTP 垃圾邮件端口', desc: '封禁 25 / 465 / 587 防 VPS 滥用封号', checked: blockSMTP, onChange: (v: boolean) => setDraft(d => ({ ...d, block_smtp: v })) },
              { label: '拦截私有 / 局域网 IP 回环', desc: '防止经代理探测宿主机或内网资产（ip_is_private）', checked: blockPriv, onChange: (v: boolean) => setDraft(d => ({ ...d, block_private_ip: v })) },
              { label: '拦截高危远程与数据库端口', desc: '封禁 22/23/135/139/445/1433/3306/3389/5432/6379', checked: blockSens, onChange: (v: boolean) => setDraft(d => ({ ...d, block_sensitive_ports: v })) },
            ].map(item => (
              <div key={item.label} className="flex items-start justify-between gap-3 rounded-lg border bg-muted/15 p-3">
                <div>
                  <div className="font-medium text-foreground">{item.label}</div>
                  <div className="text-[11px] text-muted-foreground mt-0.5">{item.desc}</div>
                </div>
                <Switch size="small" checked={item.checked} onChange={item.onChange} aria-label={item.label} />
              </div>
            ))}
          </div>

          <div className="grid gap-3 sm:grid-cols-2">
            <div>
              <div className="mb-1 font-medium text-foreground">精确封禁域名（每行或逗号分隔）</div>
              <Input.TextArea
                rows={3}
                placeholder="例如：tracker.example.com"
                value={domainsText}
                onChange={e => setDraft(d => ({ ...d, domainsText: e.target.value }))}
              />
            </div>
            <div>
              <div className="mb-1 font-medium text-foreground">封禁域名后缀（含子域名）</div>
              <Input.TextArea
                rows={3}
                placeholder="例如：ads.example.com"
                value={suffixesText}
                onChange={e => setDraft(d => ({ ...d, suffixesText: e.target.value }))}
              />
            </div>
            <div>
              <div className="mb-1 font-medium text-foreground">封禁目标 IP / CIDR 网段</div>
              <Input.TextArea
                rows={2}
                placeholder="例如：1.2.3.4 或 203.0.113.0/24"
                value={cidrsText}
                onChange={e => setDraft(d => ({ ...d, cidrsText: e.target.value }))}
              />
            </div>
            <div className="space-y-2.5">
              <div>
                <div className="mb-1 font-medium text-foreground">自定义封禁端口（逗号分隔）</div>
                <Input
                  size="small"
                  placeholder="例如：6881, 6882, 2525"
                  value={portsText}
                  onChange={e => setDraft(d => ({ ...d, portsText: e.target.value }))}
                />
              </div>
              <div className="flex items-center justify-between gap-2 rounded-lg border bg-muted/15 px-3 py-2">
                <span className="inline-flex items-center gap-1.5 text-foreground">
                  <ShieldAlert size={13} className="text-amber-500" />
                  1 小时拦截激增告警阈值（0=关闭）
                </span>
                <InputNumber
                  size="small"
                  min={0}
                  max={100000}
                  style={{ width: 90 }}
                  value={alertThreshold}
                  onChange={v => setDraft(d => ({ ...d, alert_blocked_threshold: Number(v) || 0 }))}
                  aria-label="1 小时拦截激增告警阈值"
                />
              </div>
            </div>
          </div>

          <div className="rounded-lg border bg-muted/10 p-3 space-y-2">
            <div className="font-medium text-foreground">各节点审计规则同步状态（{data.nodes.length} 台启用节点）</div>
            <div className="flex flex-wrap gap-1.5">
              {data.nodes.map(n => {
                const st = syncTag[n.sync_state] ?? syncTag.outdated
                return (
                  <Tag key={n.node_id} color={st.color} className="!m-0 text-[11px]">
                    {n.node_name} · {st.label}{n.applied_at ? ` (${formatTime(n.applied_at, true)})` : ''}
                  </Tag>
                )
              })}
              {data.nodes.length === 0 && <span className="text-muted-foreground">暂无已启用节点</span>}
            </div>
          </div>

          {lastJobs && lastJobs.length > 0 && (
            <Alert
              type="info"
              showIcon
              title="本次规则下发回执"
              description={
                <div className="flex flex-wrap gap-1.5 pt-1">
                  {lastJobs.map(j => (
                    <Tag key={j.node_id} color={j.status === 'queued' ? 'success' : j.status === 'failed' ? 'error' : 'default'} className="!m-0">
                      {j.node_id}: {j.message}
                    </Tag>
                  ))}
                </div>
              }
            />
          )}
        </div>
      )}
    </Modal>
  )
}

function parentDomainSuffix(domain: string): string {
  const parts = domain.toLowerCase().trim().replace(/\.$/, '').split('.').filter(Boolean)
  if (parts.length <= 2) return parts.join('.')
  return parts.slice(-2).join('.')
}

export function QuickBlockTrigger({
  domain,
  destinationIp,
  destinationPort,
  nodeId,
}: {
  domain?: string
  destinationIp?: string
  destinationPort?: number
  nodeId?: string
}) {
  const client = useQueryClient()
  const blockMutation = useMutation({
    mutationFn: (input: Schema['TrafficQuickBlockInput']) => api.quickBlockTraffic(input, crypto.randomUUID()),
    onSuccess: res => {
      client.setQueryData(['audit-policy'], res)
      const queued = (res.submitted_jobs ?? []).filter(j => j.status === 'queued').length
      toast.success(`已将 ${res.blocked_value} 加入审计封禁并热同步至 ${queued} 台节点`)
    },
    onError: err => toast.error(err.message),
  })

  const items: NonNullable<MenuProps['items']> = []
  const cleanDom = (domain || '').trim()
  const cleanIp = (destinationIp || '').trim()
  if (cleanDom) {
    items.push({
      key: 'dom-all',
      label: `全网屏蔽域名 ${cleanDom}`,
      onClick: () => blockMutation.mutate({ kind: 'domain', value: cleanDom, scope: 'all' }),
    })
    const suffix = parentDomainSuffix(cleanDom)
    if (suffix && suffix !== cleanDom) {
      items.push({
        key: 'suf-all',
        label: `全网屏蔽主域后缀 *.${suffix}`,
        onClick: () => blockMutation.mutate({ kind: 'domain_suffix', value: suffix, scope: 'all' }),
      })
    }
    if (nodeId) {
      items.push({
        key: 'dom-node',
        label: `仅本节点屏蔽域名 ${cleanDom}`,
        onClick: () => blockMutation.mutate({ kind: 'domain', value: cleanDom, scope: 'node', node_id: nodeId }),
      })
    }
  }
  if (cleanIp) {
    items.push({
      key: 'ip-all',
      label: `全网屏蔽目标 IP ${cleanIp}`,
      onClick: () => blockMutation.mutate({ kind: 'ip_cidr', value: cleanIp, scope: 'all' }),
    })
  }
  if (destinationPort && destinationPort > 0) {
    items.push({
      key: 'port-all',
      label: `全网屏蔽目标端口 :${destinationPort}`,
      onClick: () => blockMutation.mutate({ kind: 'port', value: String(destinationPort), scope: 'all' }),
    })
  }
  if (!items.length) return null

  return (
    <Dropdown menu={{ items }} trigger={['click']}>
      <Button
        size="small"
        type="text"
        danger
        loading={blockMutation.isPending}
        icon={<ShieldBan size={12} />}
        className="!h-6 !px-1.5 text-[11px]"
        aria-label={`一键屏蔽 ${cleanDom || cleanIp}`}
      >
        屏蔽
      </Button>
    </Dropdown>
  )
}
