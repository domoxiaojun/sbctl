import { useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Button, Checkbox, Dropdown, Input, InputNumber, Modal, Space, Switch, Tag, Tooltip, type MenuProps } from 'antd'
import { CheckSquare, ChevronDown, ChevronUp, Plus, Save, Search, Send, ShieldAlert, ShieldBan, Trash2 } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { DataState } from '@/components/business/common'
import { formatTime, generateIdempotencyKey } from '@/lib/format'
import { toast } from '@/lib/toast'

const syncTag: Record<Schema['TrafficAuditNodeStatus']['sync_state'], { color: string; label: string }> = {
  synced: { color: 'success', label: '已同步' },
  outdated: { color: 'warning', label: '待同步' },
  pending: { color: 'processing', label: '同步中' },
  no_snapshot: { color: 'default', label: '无配置快照' },
}

const SENSITIVE_PORT_DEFS = [
  { port: 22, label: '22 SSH', group: 'remote' },
  { port: 23, label: '23 Telnet', group: 'remote' },
  { port: 3389, label: '3389 RDP', group: 'remote' },
  { port: 135, label: '135 RPC', group: 'smb' },
  { port: 139, label: '139 NetBIOS', group: 'smb' },
  { port: 445, label: '445 SMB', group: 'smb' },
  { port: 1433, label: '1433 MSSQL', group: 'db' },
  { port: 3306, label: '3306 MySQL', group: 'db' },
  { port: 5432, label: '5432 PostgreSQL', group: 'db' },
  { port: 6379, label: '6379 Redis', group: 'db' },
] as const

const ALL_SENSITIVE_PORTS: number[] = SENSITIVE_PORT_DEFS.map(d => d.port)
const SENSITIVE_PORT_SET = new Set<number>(ALL_SENSITIVE_PORTS)

function parseTokens(raw: string): string[] {
  return [...new Set(raw.split(/[\n,\s]+/).map(s => s.trim()).filter(Boolean))]
}

function parsePortTokens(raw: string): number[] {
  return [...new Set(parseTokens(raw).map(Number).filter(n => Number.isInteger(n) && n >= 1 && n <= 65535))].sort((a, b) => a - b)
}

function EditableRuleList({
  title,
  placeholder,
  items,
  onChange,
  validate,
}: {
  title: string
  placeholder: string
  items: string[]
  onChange: (next: string[]) => void
  validate?: (token: string) => boolean
}) {
  const [inputVal, setInputVal] = useState('')
  const [selected, setSelected] = useState<string[]>([])
  const validSelected = selected.filter(item => items.includes(item))
  const allChecked = items.length > 0 && validSelected.length === items.length
  const indeterminate = validSelected.length > 0 && validSelected.length < items.length

  const addItems = () => {
    const tokens = parseTokens(inputVal).filter(t => !validate || validate(t))
    if (!tokens.length) return
    const next = [...new Set([...items, ...tokens])]
    onChange(next)
    setInputVal('')
  }

  const removeSelected = () => {
    if (!validSelected.length) return
    const drop = new Set(validSelected)
    onChange(items.filter(item => !drop.has(item)))
    setSelected([])
  }

  return (
    <div className="space-y-2 rounded-lg border bg-card p-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-1.5">
          <span className="font-medium text-foreground">{title}</span>
          <Tag className="!m-0 !text-[10px]">{items.length}</Tag>
        </div>
        {items.length > 0 && (
          <div className="flex items-center gap-2 text-[11px]">
            <Checkbox
              checked={allChecked}
              indeterminate={indeterminate}
              onChange={e => setSelected(e.target.checked ? [...items] : [])}
            >
              <span className="text-[11px]">全选</span>
            </Checkbox>
            <button
              type="button"
              disabled={!validSelected.length}
              onClick={removeSelected}
              className="inline-flex items-center gap-0.5 text-destructive disabled:opacity-40 hover:underline"
            >
              <Trash2 size={11} />
              删除所选 ({validSelected.length})
            </button>
          </div>
        )}
      </div>

      <div className="flex gap-1.5">
        <Input
          size="small"
          placeholder={placeholder}
          value={inputVal}
          onChange={e => setInputVal(e.target.value)}
          onPressEnter={e => {
            e.preventDefault()
            addItems()
          }}
        />
        <Button size="small" icon={<Plus size={12} />} disabled={!inputVal.trim()} onClick={addItems}>
          添加
        </Button>
      </div>

      {items.length > 0 ? (
        <div className="flex max-h-24 flex-wrap gap-1.5 overflow-auto pt-0.5">
          {items.map(item => {
            const checked = validSelected.includes(item)
            return (
              <label
                key={item}
                className={`inline-flex cursor-pointer items-center gap-1 rounded-md border px-2 py-0.5 font-mono text-[11px] transition-colors ${
                  checked ? 'border-primary/50 bg-primary/10 text-primary' : 'bg-muted/25 text-foreground hover:bg-muted/45'
                }`}
              >
                <Checkbox
                  checked={checked}
                  onChange={e => setSelected(prev => e.target.checked ? [...new Set([...prev, item])] : prev.filter(x => x !== item))}
                />
                <span className="max-w-44 truncate" title={item}>{item}</span>
                <button
                  type="button"
                  aria-label={`移除 ${item}`}
                  onClick={e => {
                    e.preventDefault()
                    onChange(items.filter(x => x !== item))
                    setSelected(prev => prev.filter(x => x !== item))
                  }}
                  className="ml-0.5 text-muted-foreground hover:text-destructive"
                >
                  ×
                </button>
              </label>
            )
          })}
        </div>
      ) : (
        <div className="text-[11px] text-muted-foreground">暂无自定义条目，支持逗号/空格/换行批量粘贴添加。</div>
      )}
    </div>
  )
}

function AuditPolicyEditor({
  data,
  onClose,
}: {
  data: Schema['TrafficAuditPolicyView']
  onClose: () => void
}) {
  const client = useQueryClient()
  const p = data.policy

  const [blockBT, setBlockBT] = useState(p.block_bittorrent)
  const [blockSMTP, setBlockSMTP] = useState(p.block_smtp)
  const [blockPriv, setBlockPriv] = useState(p.block_private_ip)
  const [selectedSensPorts, setSelectedSensPorts] = useState<number[]>(() =>
    p.block_sensitive_ports
      ? [...ALL_SENSITIVE_PORTS]
      : p.blocked_ports.filter(port => SENSITIVE_PORT_SET.has(port)),
  )
  const [showPortMatrix, setShowPortMatrix] = useState(
    !p.block_sensitive_ports && p.blocked_ports.some(port => SENSITIVE_PORT_SET.has(port)),
  )
  const [domains, setDomains] = useState<string[]>(() => [...p.blocked_domains])
  const [suffixes, setSuffixes] = useState<string[]>(() => [...p.blocked_domain_suffixes])
  const [cidrs, setCidrs] = useState<string[]>(() => [...p.blocked_ip_cidrs])
  const [customPorts, setCustomPorts] = useState<string[]>(() =>
    p.blocked_ports.filter(port => !SENSITIVE_PORT_SET.has(port)).map(String),
  )
  const [alertThreshold, setAlertThreshold] = useState<number>(p.alert_blocked_threshold)

  // 目标下发节点多选（默认全选所有有配置快照的启用节点，若无快照也允许全选展示）
  const [selectedNodeIds, setSelectedNodeIds] = useState<string[]>(() =>
    data.nodes.map(n => n.node_id),
  )
  const [nodeSearch, setNodeSearch] = useState('')
  const [lastJobs, setLastJobs] = useState<Schema['TrafficAuditJobReceipt'][] | null>(null)

  const allSensChecked = selectedSensPorts.length === ALL_SENSITIVE_PORTS.length
  const anySensChecked = selectedSensPorts.length > 0

  const allBuiltinsOn = blockBT && blockSMTP && blockPriv && allSensChecked
  const toggleAllBuiltins = (enabled: boolean) => {
    setBlockBT(enabled)
    setBlockSMTP(enabled)
    setBlockPriv(enabled)
    setSelectedSensPorts(enabled ? [...ALL_SENSITIVE_PORTS] : [])
  }

  const toggleSensPort = (port: number) => {
    setSelectedSensPorts(prev => prev.includes(port) ? prev.filter(x => x !== port) : [...prev, port].sort((a, b) => a - b))
  }

  const filteredNodes = useMemo(() => {
    const q = nodeSearch.trim().toLowerCase()
    if (!q) return data.nodes
    return data.nodes.filter(n => n.node_name.toLowerCase().includes(q) || n.node_id.toLowerCase().includes(q))
  }, [data.nodes, nodeSearch])

  const validSelectedNodeIds = selectedNodeIds.filter(id => data.nodes.some(n => n.node_id === id))
  const allNodesChecked = data.nodes.length > 0 && validSelectedNodeIds.length === data.nodes.length
  const someNodesChecked = validSelectedNodeIds.length > 0 && !allNodesChecked

  const saveMutation = useMutation({
    mutationFn: (mode: 'none' | 'sync') => {
      const mergedCustomPorts = parsePortTokens(customPorts.join(','))
      const extraSensPorts = allSensChecked ? [] : selectedSensPorts
      const finalPorts = [...new Set([...mergedCustomPorts, ...extraSensPorts])].sort((a, b) => a - b)
      const applyScope: 'none' | 'all' | 'selected' = mode === 'none'
        ? 'none'
        : allNodesChecked
          ? 'all'
          : 'selected'
      const payload: Schema['TrafficAuditPolicyInput'] = {
        block_bittorrent: blockBT,
        block_smtp: blockSMTP,
        block_private_ip: blockPriv,
        block_sensitive_ports: allSensChecked,
        blocked_domains: domains,
        blocked_domain_suffixes: suffixes,
        blocked_ip_cidrs: cidrs,
        blocked_ports: finalPorts,
        alert_blocked_threshold: alertThreshold,
        apply_scope: applyScope,
        ...(applyScope === 'selected' ? { node_ids: validSelectedNodeIds } : {}),
      }
      return api.saveAuditPolicy(payload, generateIdempotencyKey())
    },
    onSuccess: (res, mode) => {
      client.setQueryData(['audit-policy'], res)
      setLastJobs(res.submitted_jobs ?? null)
      if (mode === 'sync') {
        const queued = (res.submitted_jobs ?? []).filter(j => j.status === 'queued').length
        toast.success(`审计规则已保存，已向 ${queued} 台服务端节点推送 sing-box 路由热更新`)
      } else {
        toast.success('全局审计屏蔽策略已保存（尚未推送节点）')
      }
    },
    onError: err => toast.error(err.message),
  })

  return (
    <div className="space-y-4 pt-1 text-xs">
      {/* 1. 内置防护策略（支持一键全选/关闭 + 高危端口复选矩阵） */}
      <div className="space-y-2.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="font-medium text-foreground">内置防护规则（服务端节点拦截）</span>
          <div className="flex items-center gap-2 text-[11px]">
            <button
              type="button"
              onClick={() => toggleAllBuiltins(!allBuiltinsOn)}
              className="inline-flex items-center gap-1 font-medium text-primary hover:underline"
            >
              <CheckSquare size={12} />
              {allBuiltinsOn ? '全部关闭' : '一键全选内置规则'}
            </button>
          </div>
        </div>

        <div className="grid gap-2.5 sm:grid-cols-2">
          {[
            { label: '拦截 BT / P2P 协议', desc: '防版权投诉封机（protocol: bittorrent）', checked: blockBT, onChange: setBlockBT },
            { label: '拦截 SMTP 垃圾邮件端口', desc: '封禁 25 / 465 / 587 防 VPS 滥用封号', checked: blockSMTP, onChange: setBlockSMTP },
            { label: '拦截私有 / 局域网 IP 回环', desc: '防止经代理探测宿主机或内网资产（ip_is_private）', checked: blockPriv, onChange: setBlockPriv },
          ].map(item => (
            <div key={item.label} className="flex items-start justify-between gap-3 rounded-lg border bg-muted/15 p-3">
              <div>
                <div className="font-medium text-foreground">{item.label}</div>
                <div className="mt-0.5 text-[11px] text-muted-foreground">{item.desc}</div>
              </div>
              <Switch size="small" checked={item.checked} onChange={item.onChange} aria-label={item.label} />
            </div>
          ))}

          {/* 高危端口总控卡：支持全选或展开逐个复选 */}
          <div className="rounded-lg border bg-muted/15 p-3">
            <div className="flex items-start justify-between gap-3">
              <div>
                <div className="flex items-center gap-1.5 font-medium text-foreground">
                  <span>拦截高危远程与数据库端口</span>
                  {anySensChecked && (
                    <Tag color={allSensChecked ? 'red' : 'orange'} className="!m-0 !text-[10px]">
                      已选 {selectedSensPorts.length}/{ALL_SENSITIVE_PORTS.length}
                    </Tag>
                  )}
                </div>
                <div className="mt-0.5 text-[11px] text-muted-foreground">
                  可一键全封，或展开按需勾选（例如保留 SSH 22 / RDP 3389）
                </div>
              </div>
              <Switch
                size="small"
                checked={anySensChecked}
                onChange={checked => setSelectedSensPorts(checked ? [...ALL_SENSITIVE_PORTS] : [])}
                aria-label="拦截高危远程与数据库端口"
              />
            </div>
            <button
              type="button"
              onClick={() => setShowPortMatrix(prev => !prev)}
              className="mt-2 inline-flex items-center gap-1 text-[11px] font-medium text-primary hover:underline"
            >
              {showPortMatrix ? <><ChevronUp size={12} />收起端口复选</> : <><ChevronDown size={12} />展开逐个端口复选</>}
            </button>
          </div>
        </div>

        {showPortMatrix && (
          <div className="space-y-2 rounded-lg border border-primary/25 bg-primary/[0.03] p-3">
            <div className="flex flex-wrap items-center justify-between gap-2 text-[11px]">
              <span className="font-medium text-foreground">按需复选高危端口（可单独放行 SSH / RDP）</span>
              <div className="flex flex-wrap items-center gap-2">
                <button type="button" onClick={() => setSelectedSensPorts([...ALL_SENSITIVE_PORTS])} className="text-primary hover:underline">
                  全选
                </button>
                <button
                  type="button"
                  onClick={() => setSelectedSensPorts(SENSITIVE_PORT_DEFS.filter(d => d.group !== 'remote').map(d => d.port))}
                  className="text-primary hover:underline"
                >
                  仅封 SMB+数据库（保留 SSH/RDP）
                </button>
                <button type="button" onClick={() => setSelectedSensPorts([])} className="text-muted-foreground hover:text-foreground">
                  清空
                </button>
              </div>
            </div>
            <div className="flex flex-wrap gap-1.5">
              {SENSITIVE_PORT_DEFS.map(def => {
                const checked = selectedSensPorts.includes(def.port)
                return (
                  <label
                    key={def.port}
                    className={`inline-flex cursor-pointer items-center gap-1.5 rounded-md border px-2 py-1 text-[11px] transition-colors ${
                      checked ? 'border-destructive/50 bg-destructive/10 font-medium text-destructive' : 'bg-background text-muted-foreground hover:text-foreground'
                    }`}
                  >
                    <Checkbox checked={checked} onChange={() => toggleSensPort(def.port)} />
                    <span className="font-mono">{def.label}</span>
                  </label>
                )
              })}
            </div>
          </div>
        )}
      </div>

      {/* 2. 自定义封禁规则（支持标签化复选、全选与批量删除） */}
      <div className="grid gap-3 sm:grid-cols-2">
        <EditableRuleList
          title="精确封禁域名"
          placeholder="输入或粘贴域名，如 tracker.example.com"
          items={domains}
          onChange={setDomains}
        />
        <EditableRuleList
          title="封禁域名后缀（含子域名）"
          placeholder="输入主域后缀，如 ads.example.com"
          items={suffixes}
          onChange={setSuffixes}
        />
        <EditableRuleList
          title="封禁目标 IP / CIDR 网段"
          placeholder="如 1.2.3.4 或 203.0.113.0/24"
          items={cidrs}
          onChange={setCidrs}
        />
        <div className="space-y-2.5">
          <EditableRuleList
            title="其他自定义封禁端口"
            placeholder="如 6881, 6882, 2525"
            items={customPorts}
            onChange={next => setCustomPorts(parsePortTokens(next.join(',')).filter(pt => !SENSITIVE_PORT_SET.has(pt)).map(String))}
            validate={token => {
              const n = Number(token)
              return Number.isInteger(n) && n >= 1 && n <= 65535
            }}
          />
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
              onChange={v => setAlertThreshold(Number(v) || 0)}
              aria-label="1 小时拦截激增告警阈值"
            />
          </div>
        </div>
      </div>

      {/* 3. 目标服务端节点多选热同步面板（全选 / 反选 / 按状态快选 / 搜索过滤） */}
      <div className="space-y-2.5 rounded-lg border bg-muted/10 p-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-2">
            <Checkbox
              checked={allNodesChecked}
              indeterminate={someNodesChecked}
              onChange={e => setSelectedNodeIds(e.target.checked ? data.nodes.map(n => n.node_id) : [])}
            >
              <span className="font-medium text-foreground">
                选择热同步目标节点（已选 {validSelectedNodeIds.length} / {data.nodes.length} 台）
              </span>
            </Checkbox>
          </div>
          <div className="flex flex-wrap items-center gap-2 text-[11px]">
            <button
              type="button"
              onClick={() => setSelectedNodeIds(data.nodes.map(n => n.node_id))}
              className="text-primary hover:underline"
            >
              全选
            </button>
            <button
              type="button"
              onClick={() => setSelectedNodeIds(data.nodes.filter(n => !validSelectedNodeIds.includes(n.node_id)).map(n => n.node_id))}
              className="text-primary hover:underline"
            >
              反选
            </button>
            <button
              type="button"
              onClick={() => setSelectedNodeIds(data.nodes.filter(n => n.sync_state !== 'synced').map(n => n.node_id))}
              className="text-primary hover:underline"
            >
              仅选待同步
            </button>
            <button
              type="button"
              onClick={() => setSelectedNodeIds(data.nodes.filter(n => n.online).map(n => n.node_id))}
              className="text-primary hover:underline"
            >
              仅选在线
            </button>
            <button
              type="button"
              onClick={() => setSelectedNodeIds([])}
              className="text-muted-foreground hover:text-foreground"
            >
              清空
            </button>
          </div>
        </div>

        {data.nodes.length > 6 && (
          <Input
            size="small"
            allowClear
            prefix={<Search size={12} className="text-muted-foreground" />}
            placeholder="搜索节点名称或 ID…"
            value={nodeSearch}
            onChange={e => setNodeSearch(e.target.value)}
          />
        )}

        {filteredNodes.length > 0 ? (
          <div className="grid max-h-48 gap-1.5 overflow-auto pr-0.5 sm:grid-cols-2 lg:grid-cols-3">
            {filteredNodes.map(n => {
              const st = syncTag[n.sync_state] ?? syncTag.outdated
              const checked = validSelectedNodeIds.includes(n.node_id)
              return (
                <Tooltip
                  key={n.node_id}
                  title={n.applied_at ? `上次热同步：${formatTime(n.applied_at, true)}` : '尚未同步过审计规则'}
                >
                  <label
                    className={`flex cursor-pointer items-center justify-between gap-2 rounded-md border px-2.5 py-1.5 transition-colors ${
                      checked ? 'border-primary/45 bg-primary/5' : 'bg-background hover:bg-muted/35'
                    }`}
                  >
                    <div className="flex min-w-0 items-center gap-1.5">
                      <Checkbox
                        checked={checked}
                        onChange={e => setSelectedNodeIds(prev =>
                          e.target.checked
                            ? [...new Set([...prev, n.node_id])]
                            : prev.filter(id => id !== n.node_id),
                        )}
                      />
                      <span
                        className={`h-1.5 w-1.5 shrink-0 rounded-full ${n.online ? 'bg-emerald-500' : 'bg-muted-foreground/40'}`}
                        aria-hidden
                      />
                      <span className="truncate font-medium text-foreground">{n.node_name}</span>
                    </div>
                    <Tag color={st.color} className="!m-0 shrink-0 !text-[10px]">
                      {st.label}
                    </Tag>
                  </label>
                </Tooltip>
              )
            })}
          </div>
        ) : (
          <div className="py-2 text-center text-muted-foreground">
            {data.nodes.length === 0 ? '暂无已启用节点' : '没有匹配的节点'}
          </div>
        )}
      </div>

      {lastJobs && lastJobs.length > 0 && (
        <Alert
          type="info"
          showIcon
          title="本次节点同步结果"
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

      {/* 底部操作栏 */}
      <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-3">
        <span className="text-[11px] text-muted-foreground">
          下发至所选<strong>服务端节点</strong>的 sing-box 路由规则（sniff/DNS 之后），经 sing-box check 预检后热重载生效，不影响客户端订阅。
        </span>
        <Space>
          <Button onClick={onClose}>关闭</Button>
          <Button
            icon={<Save size={13} />}
            loading={saveMutation.isPending}
            onClick={() => saveMutation.mutate('none')}
          >
            仅保存
          </Button>
          <Button
            type="primary"
            icon={<Send size={13} />}
            disabled={validSelectedNodeIds.length === 0}
            loading={saveMutation.isPending}
            onClick={() => saveMutation.mutate('sync')}
          >
            {allNodesChecked
              ? `保存并热同步全部 (${data.nodes.length} 台)`
              : `保存并热同步已选 (${validSelectedNodeIds.length} 台)`}
          </Button>
        </Space>
      </div>
    </div>
  )
}

export function TrafficAuditPolicyModal({
  open,
  onClose,
}: {
  open: boolean
  onClose: () => void
}) {
  const query = useQuery({
    queryKey: ['audit-policy'],
    queryFn: ({ signal }) => api.auditPolicy(signal),
    enabled: open,
  })
  const data = query.data

  return (
    <Modal
      open={open}
      onCancel={onClose}
      width={780}
      footer={null}
      destroyOnHidden
      title={
        <div className="flex items-center gap-2 pr-6">
          <ShieldBan size={16} className="text-primary" />
          <span>流量审计与屏蔽规则</span>
          {data && <Tag color="blue" className="!m-0">{data.managed_rules_count} 条路由规则</Tag>}
        </div>
      }
    >
      {!data ? (
        <div className="py-4">
          <DataState loading={query.isPending} error={query.error} retry={() => { void query.refetch() }} />
        </div>
      ) : (
        <AuditPolicyEditor key={data.policy_hash + ':' + data.nodes.length} data={data} onClose={onClose} />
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
    mutationFn: (input: Schema['TrafficQuickBlockInput']) => api.quickBlockTraffic(input, generateIdempotencyKey()),
    onSuccess: res => {
      client.setQueryData(['audit-policy'], res)
      const queued = (res.submitted_jobs ?? []).filter(j => j.status === 'queued').length
      toast.success(`已将 ${res.blocked_value} 加入审计封禁并热同步至 ${queued} 台节点`)
    },
    onError: err => toast.error(err.message),
  })

  const confirmAndBlock = (label: string, input: Schema['TrafficQuickBlockInput']) => {
    Modal.confirm({
      title: `确认执行「${label}」？`,
      content: input.scope === 'all'
        ? '该规则将写入全局流量审计策略，并向所有已启用服务端节点推送路由热更新。'
        : `该规则将仅对节点 ${input.node_id} 生效并触发路由热更新。`,
      okText: '确认封禁',
      okType: 'danger',
      cancelText: '取消',
      onOk: () => blockMutation.mutateAsync(input),
    })
  }

  const items: NonNullable<MenuProps['items']> = []
  const cleanDom = (domain || '').trim()
  const cleanIp = (destinationIp || '').trim()
  if (cleanDom) {
    items.push({
      key: 'dom-all',
      label: `全网屏蔽域名 ${cleanDom}`,
      onClick: () => confirmAndBlock(`全网屏蔽域名 ${cleanDom}`, { kind: 'domain', value: cleanDom, scope: 'all' }),
    })
    const suffix = parentDomainSuffix(cleanDom)
    if (suffix && suffix !== cleanDom) {
      items.push({
        key: 'suf-all',
        label: `全网屏蔽主域后缀 *.${suffix}`,
        onClick: () => confirmAndBlock(`全网屏蔽主域后缀 *.${suffix}`, { kind: 'domain_suffix', value: suffix, scope: 'all' }),
      })
    }
    if (nodeId) {
      items.push({
        key: 'dom-node',
        label: `仅本节点屏蔽域名 ${cleanDom}`,
        onClick: () => confirmAndBlock(`仅本节点屏蔽域名 ${cleanDom}`, { kind: 'domain', value: cleanDom, scope: 'node', node_id: nodeId }),
      })
    }
  }
  if (cleanIp) {
    items.push({
      key: 'ip-all',
      label: `全网屏蔽目标 IP ${cleanIp}`,
      onClick: () => confirmAndBlock(`全网屏蔽目标 IP ${cleanIp}`, { kind: 'ip_cidr', value: cleanIp, scope: 'all' }),
    })
  }
  if (destinationPort && destinationPort > 0) {
    items.push({
      key: 'port-all',
      label: `全网屏蔽目标端口 :${destinationPort}`,
      onClick: () => confirmAndBlock(`全网屏蔽目标端口 :${destinationPort}`, { kind: 'port', value: String(destinationPort), scope: 'all' }),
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
