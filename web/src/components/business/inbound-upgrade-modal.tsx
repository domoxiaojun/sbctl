import { useEffect, useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Button as AntButton, Checkbox, Input as AntInput, Modal, Select, Space, Tag } from 'antd'
import { ArrowUpRight, CheckCircle2, Copy, Download, LoaderCircle, Sparkles } from 'lucide-react'
import { api } from '@/api/client'
import type { Node, Schema } from '@/api/types'
import { copyText, formatBytes } from '@/lib/format'
import { gibToQuotaBytes } from '@/lib/quota'
import { parseDateTimeLocalInput } from '@/lib/timezone'
import { toast } from '@/lib/toast'
import { UserPlanPresetBar, type AppliedUserPlan } from './user-plan-presets'

type LocalRowDraft = {
  selected: boolean
  local_name: string
  kind: Schema['ProtocolLocalEntry']['kind']
  action: 'create_user' | 'attach_user'
  display_name: string
  target_user_id: string
  note: string
}

type DeliveredRow = {
  id: string
  display_name: string
  kind: 'created' | 'attached'
  portal_url: string
  adaptive_url: string
  mihomo_url: string
  error?: string
}

function csvCell(v: string): string {
  const safe = /^[=+\-@\t\r]/.test(v) ? `'${v}` : v
  return /[",\n\r]/.test(safe) ? `"${safe.replaceAll('"', '""')}"` : safe
}

export function InboundUpgradeModal({
  node,
  config,
  item,
  open,
  onClose,
}: {
  node: Node
  config: Schema['NodeConfiguration']
  item: Schema['ProtocolItem']
  open: boolean
  onClose: () => void
}) {
  const client = useQueryClient()
  const groupsQuery = useQuery({ queryKey: ['groups'], queryFn: ({ signal }) => api.groups(signal), enabled: open })
  const usersQuery = useQuery({ queryKey: ['users', 'upgrade-picker'], queryFn: ({ signal }) => api.users({ page: 1, page_size: 50, archived: 'false' }, signal), enabled: open })

  const localEntries = useMemo<Schema['ProtocolLocalEntry'][]>(() => {
    if (item.local_entries && item.local_entries.length > 0) return item.local_entries
    return (item.local_users ?? []).map((name, index) => ({
      index,
      name,
      kind: name.startsWith('未命名') ? 'unnamed' : name === '单密码入口' ? 'single_password' : 'named',
      has_password: true,
      has_uuid: false,
    }))
  }, [item])

  const initialRows = useMemo<LocalRowDraft[]>(() => {
    const entries = localEntries.length > 0
      ? localEntries
      : [{ index: 0, name: '单密码入口', kind: 'single_password' as const, has_password: true, has_uuid: false }]
    return entries.map((e, idx) => ({
      selected: true,
      local_name: e.name,
      kind: e.kind,
      action: 'create_user',
      display_name: e.kind === 'named' ? e.name : `${node.name}-${item.tag}-用户${idx + 1}`,
      target_user_id: '',
      note: `升级自 ${node.name}/${item.tag} (${e.name})`,
    }))
  }, [localEntries, node.name, item.tag])

  const [rows, setRows] = useState<LocalRowDraft[]>(initialRows)
  const [extraGroupIds, setExtraGroupIds] = useState<string[]>([])
  const [expiresLocal, setExpiresLocal] = useState('')
  const [quotaGib, setQuotaGib] = useState('0')
  const [quotaResetDay, setQuotaResetDay] = useState(0)
  const [joinJobId, setJoinJobId] = useState('')
  const [promotedResult, setPromotedResult] = useState<Schema['UpgradeInboundUsersResult'] | null>(null)
  const [deliveries, setDeliveries] = useState<DeliveredRow[]>([])
  const [loadingLinks, setLoadingLinks] = useState(false)

  const joinJobQuery = useQuery({
    queryKey: ['node-job', joinJobId],
    queryFn: ({ signal }) => api.nodeJob(joinJobId, signal),
    enabled: open && !!joinJobId,
    refetchInterval: q => ['queued', 'running'].includes(q.state.data?.state ?? '') ? 700 : false,
  })

  useEffect(() => {
    if (joinJobQuery.data?.state === 'completed') {
      void Promise.all([
        client.invalidateQueries({ queryKey: ['node-config', node.id] }),
        client.invalidateQueries({ queryKey: ['node', node.id] }),
        client.invalidateQueries({ queryKey: ['nodes'] }),
      ])
    }
  }, [joinJobQuery.data?.state, client, node.id])

  const autoJoinMutation = useMutation({
    mutationFn: () => {
      const host = node.public_host || node.public_ipv4 || node.management_address
      return api.submitNodeJob({
        kind: 'protocol_change',
        draft: config.draft,
        expected_version: config.version,
        inspection_id: '',
        protocol_change: {
          action: 'edit',
          base_hash: config.protocol_catalog!.hash,
          tag: item.tag,
          listen: item.listen || '::',
          port: item.port,
          subscription_host: host,
        },
      }, crypto.randomUUID())
    },
    onSuccess: res => {
      setJoinJobId(res.job_id)
      toast.info('已提交自动加入订阅托管任务，完成后可立即升级本地用户')
    },
    onError: err => toast.error(err.message),
  })

  const upgradeMutation = useMutation({
    mutationFn: async () => {
      const chosen = rows.filter(r => r.selected)
      if (chosen.length === 0) throw new Error('请至少勾选一条需要升级的本地密码')
      const expires_at = parseDateTimeLocalInput(expiresLocal) ?? undefined
      const quota_limit_bytes = gibToQuotaBytes(quotaGib)
      const items: Schema['UpgradeInboundUserItem'][] = chosen.map(r => (
        r.action === 'create_user'
          ? {
              local_name: r.local_name,
              action: 'create_user',
              display_name: r.display_name.trim(),
              note: r.note.trim(),
              ...(extraGroupIds.length > 0 ? { group_ids: extraGroupIds } : {}),
              ...(expires_at ? { expires_at } : {}),
              ...(quota_limit_bytes !== '0' ? { quota_limit_bytes } : {}),
              ...(quotaResetDay > 0 ? { quota_reset_day: quotaResetDay } : {}),
            }
          : {
              local_name: r.local_name,
              action: 'attach_user',
              target_user_id: r.target_user_id,
            }
      ))
      return api.upgradeInboundUsers(node.id, item.inbound_id!, {
        items,
        reason: `将节点 ${node.name} 入口 ${item.tag} 本地密码升级为用户级托管`,
      }, crypto.randomUUID())
    },
    onSuccess: async res => {
      setPromotedResult(res)
      toast.success(`已完成用户级升级：新建 ${res.created_users.length} 位、绑定 ${res.attached_users.length} 位`)
      await Promise.all([
        client.invalidateQueries({ queryKey: ['node-config', node.id] }),
        client.invalidateQueries({ queryKey: ['node', node.id] }),
        client.invalidateQueries({ queryKey: ['nodes'] }),
        client.invalidateQueries({ queryKey: ['users'] }),
        client.invalidateQueries({ queryKey: ['operations'] }),
        client.invalidateQueries({ queryKey: ['overview'] }),
      ])
      // Best-effort fetch subscription links once credentials settle (retry once after brief delay).
      const targets: Array<{ id: string; display_name: string; kind: 'created' | 'attached' }> = [
        ...res.created_users.map(u => ({ id: u.id, display_name: u.display_name, kind: 'created' as const })),
        ...res.attached_users.map(u => ({ id: u.id, display_name: u.display_name, kind: 'attached' as const })),
      ]
      setLoadingLinks(true)
      const fetched: DeliveredRow[] = []
      for (const t of targets) {
        let link: Schema['SubscriptionLink'] | null = null
        let errMsg = ''
        for (let attempt = 0; attempt < 3; attempt++) {
          try {
            link = await api.subscriptionLink(t.id, crypto.randomUUID())
            break
          } catch (e) {
            errMsg = e instanceof Error ? e.message : '订阅仍在发布中，请稍后在用户详情页获取'
            if (attempt < 2) await new Promise(r => setTimeout(r, 900))
          }
        }
        fetched.push({
          id: t.id,
          display_name: t.display_name,
          kind: t.kind,
          portal_url: link?.portal_url ?? '',
          adaptive_url: link?.adaptive_url ?? link?.url ?? '',
          mihomo_url: link?.mihomo_url ?? '',
          ...(link ? {} : { error: errMsg }),
        })
      }
      setDeliveries(fetched)
      setLoadingLinks(false)
    },
    onError: err => toast.error(err.message),
  })

  const capability = item.upgrade_capability ?? (item.managed ? 'ready_to_promote' : 'auto_join_and_promote')
  const needsAutoJoin = !item.managed && capability === 'auto_join_and_promote'
  const needsMultiuserMigration = !item.managed && capability === 'needs_multiuser_config'
  const joinRunning = joinJobQuery.data && ['queued', 'running'].includes(joinJobQuery.data.state)

  const activeUsers = (usersQuery.data?.items ?? []).filter(u => u.status !== 'disabled')
  const selectedRows = rows.filter(r => r.selected)
  const canSubmit = selectedRows.length > 0 && selectedRows.every(r =>
    r.action === 'create_user' ? r.display_name.trim().length > 0 : r.target_user_id.length > 0,
  )

  const handleApplyPlan = (plan: AppliedUserPlan) => {
    setExtraGroupIds(plan.group_ids)
    setExpiresLocal(plan.expires_local)
    setQuotaGib(plan.quota_gib)
    setQuotaResetDay(plan.quota_reset_day)
  }

  const copyAllDeliveries = async () => {
    const text = deliveries
      .map(d => `${d.display_name}\n自助门户: ${d.portal_url || '待就绪'}\n订阅链接: ${d.adaptive_url || d.error || '待就绪'}`)
      .join('\n\n')
    const ok = await copyText(text)
    if (ok) toast.success('已复制全部升级用户的订阅与门户链接')
  }

  const exportCsv = () => {
    const header = ['用户名称', '用户ID', '方式', '自助门户', '自适应节点列表', 'Mihomo Nodelist']
    const body = deliveries.map(d => [d.display_name, d.id, d.kind === 'created' ? '新建升级' : '绑定现有', d.portal_url, d.adaptive_url, d.mihomo_url].map(csvCell).join(','))
    const blob = new Blob(['\uFEFF' + [header.join(','), ...body].join('\n')], { type: 'text/csv;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `sbctl-upgraded-${node.id}-${item.tag}.csv`
    document.body.appendChild(a)
    a.click()
    a.remove()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  }

  const ss2022Snippet = JSON.stringify({
    type: 'shadowsocks',
    tag: `${item.tag}-2022`,
    listen: item.listen || '::',
    listen_port: item.port,
    method: '2022-blake3-aes-128-gcm',
    password: '<运行 openssl rand -base64 16 生成服务端主密钥>',
    users: [],
  }, null, 2)

  return (
    <Modal
      open={open}
      onCancel={onClose}
      title={`将入口「${item.tag}」本地密码升级为用户级托管`}
      width={720}
      footer={
        promotedResult ? (
          <Space>
            {deliveries.some(d => d.adaptive_url || d.portal_url) && (
              <>
                <AntButton icon={<Copy size={14} />} onClick={() => { void copyAllDeliveries() }}>复制全部链接</AntButton>
                <AntButton icon={<Download size={14} />} onClick={exportCsv}>导出 CSV</AntButton>
              </>
            )}
            <AntButton type="primary" onClick={onClose}>完成</AntButton>
          </Space>
        ) : needsMultiuserMigration ? (
          <AntButton type="primary" onClick={onClose}>知道了</AntButton>
        ) : needsAutoJoin ? (
          <Space>
            <AntButton onClick={onClose}>取消</AntButton>
            <AntButton type="primary" loading={autoJoinMutation.isPending || !!joinRunning} disabled={!config.protocol_catalog} onClick={() => autoJoinMutation.mutate()}>
              第一步：自动加入订阅托管
            </AntButton>
          </Space>
        ) : (
          <Space>
            <AntButton onClick={onClose} disabled={upgradeMutation.isPending}>取消</AntButton>
            <AntButton type="primary" icon={<Sparkles size={14} />} loading={upgradeMutation.isPending} disabled={!canSubmit || !item.inbound_id} onClick={() => upgradeMutation.mutate()}>
              确认升级 {selectedRows.length} 项为用户级
            </AntButton>
          </Space>
        )
      }
    >
      <div className="space-y-4 pt-2">
        <div className="flex flex-wrap items-center gap-2 text-xs">
          <Tag color="blue" className="!m-0">{item.protocol.toUpperCase()}</Tag>
          <Tag className="!m-0">端口 {item.port}</Tag>
          <Tag color={item.managed ? 'success' : 'warning'} className="!m-0">{item.managed ? '已加入订阅托管' : '尚未加入订阅托管'}</Tag>
          <span className="text-muted-foreground">检测到 {localEntries.length} 条本地密码 / 凭据条目</span>
        </div>

        {promotedResult ? (
          <div className="space-y-3">
            <Alert
              type="success"
              showIcon
              title={`升级已提交：新建 ${promotedResult.created_users.length} 位用户，绑定 ${promotedResult.attached_users.length} 位已有用户`}
              description="每位升级后的用户均获得独立密码、按用户实时流量统计、配额/有效期控制及自助订阅门户。原有节点本地密码不会发生冲突；待所有客户端切换至新订阅链接后，可随时清理原 config.json 中的旧本地密码。"
            />
            {loadingLinks ? (
              <div className="flex items-center gap-2 py-3 text-sm text-muted-foreground">
                <LoaderCircle size={16} className="animate-spin" />正在等待节点回执并拉取升级用户的订阅与门户链接…
              </div>
            ) : (
              <ul className="divide-y rounded-lg border">
                {deliveries.map(d => (
                  <li key={d.id} className="p-3 space-y-1.5 text-xs">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <span className="font-medium text-sm text-foreground">
                        {d.display_name} <code className="font-normal text-muted-foreground">{d.id}</code>
                      </span>
                      <Tag color={d.kind === 'created' ? 'success' : 'blue'} className="!m-0">
                        {d.kind === 'created' ? '新建面板用户' : '绑定已有用户'}
                      </Tag>
                    </div>
                    {d.error ? (
                      <p className="text-muted-foreground">{d.error}</p>
                    ) : (
                      <div className="flex flex-wrap gap-2">
                        {d.portal_url && (
                          <AntButton size="small" icon={<Copy size={12} />} onClick={() => { void copyText(d.portal_url).then(ok => ok && toast.success('已复制自助门户链接')) }}>
                            复制自助门户
                          </AntButton>
                        )}
                        {d.adaptive_url && (
                          <AntButton size="small" icon={<Copy size={12} />} onClick={() => { void copyText(d.adaptive_url).then(ok => ok && toast.success('已复制自适应订阅链接')) }}>
                            复制订阅链接
                          </AntButton>
                        )}
                        {d.mihomo_url && (
                          <AntButton size="small" icon={<Copy size={12} />} onClick={() => { void copyText(d.mihomo_url).then(ok => ok && toast.success('已复制 Mihomo 节点列表链接')) }}>
                            复制 Mihomo Nodelist
                          </AntButton>
                        )}
                      </div>
                    )}
                  </li>
                ))}
              </ul>
            )}
          </div>
        ) : needsMultiuserMigration ? (
          <div className="space-y-3">
            <Alert
              type="warning"
              showIcon
              title="当前协议配置不支持多用户独立密码"
              description={
                item.protocol === 'shadowsocks'
                  ? `当前 Shadowsocks 入口使用传统单密码加密方式（${item.method || '非 2022 系列'}），sing-box 仅对 Shadowsocks 2022 系列（如 2022-blake3-aes-128-gcm）支持多用户 users[] 独立密码与分用户流量统计。`
                  : '当前协议入口未开启 TLS 或未配置多用户结构，请先通过「新增协议入口」或「高级配置」开启 TLS / 多用户支持。'
              }
            />
            {item.protocol === 'shadowsocks' && (
              <div className="space-y-2">
                <div className="flex items-center justify-between">
                  <span className="text-xs font-medium">推荐升级为 Shadowsocks 2022 多用户入口配置：</span>
                  <AntButton size="small" icon={<Copy size={12} />} onClick={() => { void copyText(ss2022Snippet).then(ok => ok && toast.success('已复制 SS-2022 配置片段')) }}>复制配置片段</AntButton>
                </div>
                <pre className="rounded-lg border bg-muted/35 p-3 font-mono text-xs overflow-x-auto">{ss2022Snippet}</pre>
              </div>
            )}
          </div>
        ) : needsAutoJoin ? (
          <div className="space-y-3">
            <Alert
              type="info"
              showIcon
              title="该协议支持多用户级托管，需先开启订阅托管"
              description="点击下方按钮后，主控会自动将该入口加入托管清单（无需修改现有本地密码、不断线）。任务完成后（约 1~2 秒）即可直接在此为每条本地密码创建或绑定面板用户。"
            />
            {joinJobQuery.data && (
              <Alert
                type={joinJobQuery.data.state === 'failed' ? 'error' : joinJobQuery.data.state === 'completed' ? 'success' : 'info'}
                showIcon
                icon={joinRunning ? <LoaderCircle size={15} className="animate-spin" /> : joinJobQuery.data.state === 'completed' ? <CheckCircle2 size={15} /> : undefined}
                title={joinJobQuery.data.state === 'completed' ? '已加入订阅托管！列表正在刷新…' : joinJobQuery.data.message || '正在向节点提交加入托管任务…'}
              />
            )}
          </div>
        ) : (
          <div className="space-y-4">
            <Alert
              type="info"
              showIcon
              title="平滑无断线升级为用户级账号"
              description="为每条旧本地密码新建独立面板用户（或绑定已有用户）并签发专属随机密码，立刻解锁按用户流量统计、流量配额、到期自动停用与自助订阅门户。原有本地密码暂不删除，客户端平滑切换零中断。"
            />

            <UserPlanPresetBar groups={groupsQuery.data ?? []} onApply={handleApplyPlan} />

            <div className="space-y-2">
              <div className="flex items-center justify-between">
                <span className="text-xs font-medium text-foreground">本地密码条目映射（勾选需要升级的项）</span>
                <span className="text-xs text-muted-foreground">已选 {selectedRows.length} / {rows.length}</span>
              </div>
              <div className="divide-y rounded-lg border">
                {rows.map((row, idx) => (
                  <div key={`${row.local_name}-${idx}`} className="p-3 space-y-2">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <Checkbox
                        checked={row.selected}
                        onChange={e => setRows(prev => prev.map((r, i) => i === idx ? { ...r, selected: e.target.checked } : r))}
                      >
                        <code className="text-xs font-medium">{row.local_name}</code>
                        <Tag className="!ml-2 !m-0" color={row.kind === 'single_password' ? 'orange' : row.kind === 'unnamed' ? 'default' : 'blue'}>
                          {row.kind === 'single_password' ? '单密码入口' : row.kind === 'unnamed' ? '未命名本地密码' : '具名本地用户'}
                        </Tag>
                        {localEntries[idx]?.activity_state === 'active' && (
                          <Tag className="!ml-1.5 !m-0" color="processing">近 24h {formatBytes(localEntries[idx].bytes_24h ?? '0')}</Tag>
                        )}
                        {localEntries[idx]?.activity_state === 'idle' && (
                          <Tag className="!ml-1.5 !m-0" color="success">近 7 天无流量</Tag>
                        )}
                      </Checkbox>
                      <Select
                        size="small"
                        className="w-36"
                        disabled={!row.selected}
                        value={row.action}
                        onChange={v => setRows(prev => prev.map((r, i) => i === idx ? { ...r, action: v } : r))}
                        options={[
                          { value: 'create_user', label: '新建面板用户' },
                          { value: 'attach_user', label: '绑定已有用户' },
                        ]}
                      />
                    </div>
                    {row.selected && (
                      row.action === 'create_user' ? (
                        <div className="grid gap-2 sm:grid-cols-2 pl-6">
                          <AntInput
                            size="small"
                            placeholder="新用户显示名称 *"
                            maxLength={40}
                            value={row.display_name}
                            onChange={e => setRows(prev => prev.map((r, i) => i === idx ? { ...r, display_name: e.target.value } : r))}
                          />
                          <AntInput
                            size="small"
                            placeholder="备注（可选）"
                            maxLength={120}
                            value={row.note}
                            onChange={e => setRows(prev => prev.map((r, i) => i === idx ? { ...r, note: e.target.value } : r))}
                          />
                        </div>
                      ) : (
                        <div className="pl-6">
                          <Select
                            size="small"
                            showSearch
                            optionFilterProp="label"
                            className="w-full"
                            placeholder="选择要绑定此协议入口的已有面板用户"
                            value={row.target_user_id || undefined}
                            onChange={v => setRows(prev => prev.map((r, i) => i === idx ? { ...r, target_user_id: v } : r))}
                            options={activeUsers.map(u => ({ value: u.id, label: `${u.display_name} (${u.id})` }))}
                          />
                        </div>
                      )
                    )}
                  </div>
                ))}
              </div>
            </div>

            {selectedRows.some(r => r.action === 'create_user') && (
              <div className="rounded-lg border bg-muted/15 p-3 space-y-2.5 text-xs">
                <div className="font-medium text-foreground inline-flex items-center gap-1">
                  <ArrowUpRight size={13} className="text-primary" />新建用户公共附加配置（可选）
                </div>
                <div className="grid gap-2.5 sm:grid-cols-2">
                  <div className="space-y-1">
                    <span className="text-muted-foreground">同时授予其他节点组</span>
                    <Select
                      mode="multiple"
                      size="small"
                      allowClear
                      className="w-full"
                      placeholder="仅授当前入口，或叠加节点组"
                      value={extraGroupIds}
                      onChange={setExtraGroupIds}
                      options={(groupsQuery.data ?? []).map(g => ({ value: g.id, label: g.name }))}
                    />
                  </div>
                  <div className="space-y-1">
                    <span className="text-muted-foreground">统一流量配额 GiB（0=不限）</span>
                    <AntInput size="small" value={quotaGib} onChange={e => setQuotaGib(e.target.value)} placeholder="0" />
                  </div>
                </div>
                {expiresLocal && (
                  <p className="text-muted-foreground">已套用套餐有效期：<code>{expiresLocal}</code>{quotaResetDay > 0 ? ` · 每月 ${quotaResetDay} 日重置流量` : ''}</p>
                )}
              </div>
            )}

            {upgradeMutation.error && <Alert type="error" showIcon title={upgradeMutation.error.message} />}
          </div>
        )}
      </div>
    </Modal>
  )
}
