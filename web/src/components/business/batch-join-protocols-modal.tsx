import { useEffect, useMemo, useRef, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Button as AntButton, Checkbox as AntCheckbox, Input as AntInput, Modal, Progress, Select, Space, Tag } from 'antd'
import { CheckCircle2, Layers, LoaderCircle, XCircle } from 'lucide-react'
import { api } from '@/api/client'
import type { Node, Schema } from '@/api/types'
import { waitNodeJob } from '@/lib/node-jobs'
import { toast } from '@/lib/toast'

type ProtocolItem = Schema['ProtocolItem']

type StepResult = {
  tag: string
  protocol: string
  port: number
  state: 'pending' | 'running' | 'done' | 'failed'
  message?: string
}

export function BatchJoinProtocolsModal({
  node,
  config,
  items,
  open,
  onClose,
}: {
  node: Node
  config: Schema['NodeConfiguration']
  items: ProtocolItem[]
  open: boolean
  onClose: () => void
}) {
  const client = useQueryClient()
  const [snapshotItems] = useState<ProtocolItem[]>(() => items)
  const defaultHost = config.draft.public_host || config.draft.public_ipv4 || config.draft.connection.address || ''
  const [selectedTags, setSelectedTags] = useState<string[]>(() => items.map(i => i.tag))
  const [subscriptionHost, setSubscriptionHost] = useState(defaultHost)
  const [serverName, setServerName] = useState(config.draft.server_name || '')
  const [extraUserIds, setExtraUserIds] = useState<string[]>([])
  const [running, setRunning] = useState(false)
  const [results, setResults] = useState<StepResult[]>([])
  const abortRef = useRef<AbortController | null>(null)
  useEffect(() => () => { abortRef.current?.abort() }, [])

  const usersQuery = useQuery({
    queryKey: ['users', 'active-for-batch-join'],
    queryFn: ({ signal }) => api.users({ archived: 'false', page: 1, page_size: 50 }, signal),
    enabled: open,
    staleTime: 15_000,
  })
  const activeUsers = useMemo(
    () => (usersQuery.data?.items ?? []).filter(u => u.status !== 'disabled'),
    [usersQuery.data],
  )

  const pickedItems = useMemo(
    () => snapshotItems.filter(i => selectedTags.includes(i.tag)),
    [snapshotItems, selectedTags],
  )

  const handleRun = async () => {
    const host = subscriptionHost.trim()
    if (!host || pickedItems.length === 0) return
    abortRef.current?.abort()
    const controller = new AbortController()
    abortRef.current = controller
    const { signal } = controller
    setRunning(true)
    const initial: StepResult[] = pickedItems.map(i => ({
      tag: i.tag,
      protocol: i.protocol,
      port: i.port,
      state: 'pending',
    }))
    setResults(initial)

    let succeeded = 0
    const joinedInboundIds: string[] = []
    for (let idx = 0; idx < pickedItems.length; idx++) {
      if (signal.aborted) return
      const target = pickedItems[idx]
      setResults(prev => prev.map((r, i) => i === idx ? { ...r, state: 'running', message: '正在下发并校验…' } : r))
      try {
        const latestCfg = await api.nodeConfig(node.id, signal)
        const latestCat = latestCfg.protocol_catalog
        if (!latestCat) throw new Error('节点协议清单暂不可用')
        const freshItem = latestCat.items.find(it => it.tag === target.tag)
        if (!freshItem) throw new Error(`未找到入口 ${target.tag}`)
        if (freshItem.managed) {
          if (freshItem.inbound_id) joinedInboundIds.push(freshItem.inbound_id)
          setResults(prev => prev.map((r, i) => i === idx ? { ...r, state: 'done', message: '已处于订阅托管状态' } : r))
          succeeded++
          continue
        }
        const change: Schema['ProtocolChange'] = {
          action: 'edit',
          tag: freshItem.tag,
          base_hash: latestCat.hash,
          listen: freshItem.listen || '::',
          port: freshItem.port,
          subscription_host: host,
          ...(serverName.trim() ? { server_name: serverName.trim() } : {}),
        }
        const accepted = await api.submitNodeJob(
          { kind: 'protocol_change', draft: latestCfg.draft, expected_version: latestCfg.version, inspection_id: '', protocol_change: change },
          crypto.randomUUID(),
        )
        const doneJob = await waitNodeJob(accepted.job_id, { signal, maxPolls: 180, throwOnFailed: false })
        if (doneJob.state !== 'completed') {
          throw new Error(doneJob.message || doneJob.error_code || '节点执行失败')
        }
        const refreshedCfg = await api.nodeConfig(node.id, signal)
        const updatedItem = refreshedCfg.protocol_catalog?.items.find(it => it.tag === target.tag)
        if (updatedItem?.inbound_id) joinedInboundIds.push(updatedItem.inbound_id)
        setResults(prev => prev.map((r, i) => i === idx ? { ...r, state: 'done', message: '已加入订阅托管' } : r))
        succeeded++
      } catch (err) {
        if (signal.aborted) return
        const msg = err instanceof Error ? err.message : '执行失败'
        setResults(prev => prev.map((r, i) => i === idx ? { ...r, state: 'failed', message: msg } : r))
      }
    }

    if (signal.aborted) return
    if (extraUserIds.length > 0 && joinedInboundIds.length > 0) {
      for (const inboundId of joinedInboundIds) {
        if (signal.aborted) return
        try {
          await api.updateInboundUsers(
            node.id,
            inboundId,
            { add_user_ids: extraUserIds, reason: '批量加入订阅并分配用户' },
            crypto.randomUUID(),
          )
        } catch {
          // Individual user grant errors are non-fatal; operator can adjust per protocol.
        }
      }
    }

    await Promise.all([
      client.invalidateQueries({ queryKey: ['node-config', node.id], refetchType: 'active' }),
      client.invalidateQueries({ queryKey: ['node', node.id], refetchType: 'active' }),
      client.invalidateQueries({ queryKey: ['nodes'], refetchType: 'active' }),
      client.invalidateQueries({ queryKey: ['users'], refetchType: 'active' }),
      client.invalidateQueries({ queryKey: ['user'], refetchType: 'active' }),
      client.invalidateQueries({ queryKey: ['operations'], refetchType: 'active' }),
      client.invalidateQueries({ queryKey: ['overview'], refetchType: 'active' }),
    ])
    setRunning(false)
    if (succeeded === pickedItems.length) {
      toast.success(`已完成 ${succeeded} 个协议入口的批量订阅托管`)
    } else if (succeeded > 0) {
      toast.warning(`完成 ${succeeded}/${pickedItems.length} 个入口，部分失败请查看明细`)
    } else {
      toast.error('批量加入订阅失败，请查看原因后重试')
    }
  }

  const finishedCount = results.filter(r => r.state === 'done' || r.state === 'failed').length
  const pct = results.length > 0 ? Math.round((finishedCount / results.length) * 100) : 0

  return (
    <Modal
      open={open}
      onCancel={() => { if (!running) onClose() }}
      destroyOnHidden
      width={620}
      title={
        <div className="flex items-center gap-2 pr-6">
          <Layers size={16} className="text-primary" />
          <span>批量加入订阅托管（{node.name}）</span>
        </div>
      }
      footer={
        <Space>
          <AntButton disabled={running} onClick={onClose}>
            {results.length > 0 && !running ? '完成并关闭' : '取消'}
          </AntButton>
          <AntButton
            type="primary"
            loading={running}
            disabled={running || !subscriptionHost.trim() || pickedItems.length === 0}
            onClick={() => { void handleRun() }}
          >
            {running ? `正在处理 (${finishedCount}/${results.length})` : `一键纳管所选 ${pickedItems.length} 个入口`}
          </AntButton>
        </Space>
      }
    >
      <div className="space-y-4 pt-1">
        <p className="text-xs leading-relaxed text-muted-foreground">
          依次将勾选的本地协议入口纳入 sbctl 订阅托管；生效后同分组活跃用户会自动收到独立密码，也可以在下方额外指定要立即分配的用户。
        </p>

        <div className="space-y-2">
          <div className="flex items-center justify-between">
            <span className="text-xs font-medium">选择要加入订阅的协议入口（{pickedItems.length}/{snapshotItems.length}）</span>
            <Space size={4}>
              <AntButton size="small" type="link" disabled={running} onClick={() => setSelectedTags(snapshotItems.map(i => i.tag))}>全选</AntButton>
              <AntButton size="small" type="link" disabled={running} onClick={() => setSelectedTags([])}>清空</AntButton>
            </Space>
          </div>
          <div className="max-h-52 divide-y overflow-y-auto rounded-lg border">
            {snapshotItems.map(it => (
              <label key={it.tag} className="flex cursor-pointer items-center justify-between gap-2 px-3 py-2 text-xs hover:bg-muted/40">
                <span className="flex items-center gap-2">
                  <AntCheckbox
                    checked={selectedTags.includes(it.tag)}
                    disabled={running}
                    onChange={e => setSelectedTags(prev => e.target.checked ? [...new Set([...prev, it.tag])] : prev.filter(t => t !== it.tag))}
                  />
                  <Tag color="geekblue" className="!m-0">{it.protocol.toUpperCase()}</Tag>
                  <code className="font-medium">{it.tag}</code>
                </span>
                <span className="tabular-nums text-muted-foreground">{it.listen || '::'}:{it.port}</span>
              </label>
            ))}
          </div>
        </div>

        <div className="grid gap-3 sm:grid-cols-2">
          <div>
            <label htmlFor="batch-join-host" className="mb-1 block text-xs font-medium">订阅连接地址（域名或公网 IP）</label>
            <AntInput
              id="batch-join-host"
              placeholder="hk.example.com"
              value={subscriptionHost}
              disabled={running}
              onChange={e => setSubscriptionHost(e.target.value)}
            />
          </div>
          <div>
            <label htmlFor="batch-join-sni" className="mb-1 block text-xs font-medium">TLS 域名 SNI（可选）</label>
            <AntInput
              id="batch-join-sni"
              placeholder="留空默认跟随连接域名"
              value={serverName}
              disabled={running}
              onChange={e => setServerName(e.target.value)}
            />
          </div>
        </div>

        <div>
          <label className="mb-1 block text-xs font-medium">额外立即分配给用户（可选，同分组用户会自动同步）</label>
          <Select
            mode="multiple"
            allowClear
            className="w-full"
            placeholder="可选：勾选要额外授权的活跃用户"
            disabled={running}
            value={extraUserIds}
            onChange={setExtraUserIds}
            options={activeUsers.map(u => ({ value: u.id, label: `${u.display_name} (${u.id})` }))}
          />
        </div>

        {results.length > 0 && (
          <div className="space-y-2 rounded-lg border bg-muted/20 p-3">
            <div className="flex items-center justify-between text-xs">
              <span className="font-medium">执行进度</span>
              <span className="tabular-nums">{finishedCount}/{results.length}</span>
            </div>
            <Progress percent={pct} size="small" status={results.some(r => r.state === 'failed') && !running ? 'exception' : undefined} />
            <ul className="space-y-1.5 text-xs">
              {results.map(r => (
                <li key={r.tag} className="flex items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-1.5">
                    {r.state === 'running' && <LoaderCircle size={13} className="animate-spin text-primary" />}
                    {r.state === 'done' && <CheckCircle2 size={13} className="text-success" />}
                    {r.state === 'failed' && <XCircle size={13} className="text-destructive" />}
                    <code>{r.tag}</code>
                    <span className="text-muted-foreground">({r.protocol.toUpperCase()}:{r.port})</span>
                  </span>
                  <span className={r.state === 'failed' ? 'text-destructive' : 'text-muted-foreground'}>{r.message ?? '等待中'}</span>
                </li>
              ))}
            </ul>
          </div>
        )}

        {!subscriptionHost.trim() && (
          <Alert type="warning" showIcon title="请填写订阅连接地址（域名或公网 IP）" />
        )}
      </div>
    </Modal>
  )
}
