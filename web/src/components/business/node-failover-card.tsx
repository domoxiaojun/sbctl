import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Alert, Button, Segmented, Switch, Tag } from 'antd'
import { Activity, RotateCcw, Save } from 'lucide-react'
import { api } from '@/api/client'
import { SettingsHeader } from '@/components/business/settings-system'
import { formatTime } from '@/lib/format'
import { toast } from '@/lib/toast'

export function NodeFailoverCard() {
  const client = useQueryClient()
  const query = useQuery({
    queryKey: ['node-failover-policy'],
    queryFn: ({ signal }) => api.failoverPolicy(signal),
  })
  const [enabledDraft, setEnabledDraft] = useState<boolean | null>(null)
  const [probeDraft, setProbeDraft] = useState<number | null>(null)
  const [offlineDraft, setOfflineDraft] = useState<number | null>(null)

  const data = query.data
  const effectiveEnabled = enabledDraft ?? (data?.enabled ?? false)
  const effectiveProbe = probeDraft ?? (data?.probe_fail_threshold ?? 2)
  const effectiveOffline = offlineDraft ?? (data?.agent_offline_minutes ?? 10)
  const dirty = !!data && (
    effectiveEnabled !== data.enabled ||
    effectiveProbe !== data.probe_fail_threshold ||
    effectiveOffline !== data.agent_offline_minutes
  )

  const saveMutation = useMutation({
    mutationFn: () => api.saveFailoverPolicy({
      enabled: effectiveEnabled,
      probe_fail_threshold: effectiveProbe,
      agent_offline_minutes: effectiveOffline,
    }, crypto.randomUUID()),
    onSuccess: async res => {
      toast.success('故障节点自动订阅自愈策略已保存')
      setEnabledDraft(null)
      setProbeDraft(null)
      setOfflineDraft(null)
      client.setQueryData(['node-failover-policy'], res)
      await client.invalidateQueries({ queryKey: ['nodes'] })
    },
    onError: err => toast.error(err.message),
  })

  const clearMutation = useMutation({
    mutationFn: (nodeId: string) => api.clearNodeFailover(nodeId, crypto.randomUUID()),
    onSuccess: async res => {
      toast.success(`已将节点放回订阅（刷新 ${res.refreshed_users} 位用户）`)
      await Promise.all([
        client.invalidateQueries({ queryKey: ['node-failover-policy'] }),
        client.invalidateQueries({ queryKey: ['nodes'] }),
        client.invalidateQueries({ queryKey: ['node', res.node_id] }),
      ])
    },
    onError: err => toast.error(err.message),
  })

  if (!data) return null

  return (
    <section className="panel mt-4" aria-label="故障节点自动订阅隔离与自愈">
      <SettingsHeader
        title="故障节点自动订阅摘除与自愈"
        description="节点连续巡检不可达或 Agent 长时间失联时，自动从用户订阅暂摘该节点（保留原凭据不吊销），恢复后自动放回并推送 Telegram 通知。"
        action={
          <Button
            size="small"
            type="primary"
            icon={<Save size={13} />}
            loading={saveMutation.isPending}
            disabled={!dirty}
            onClick={() => saveMutation.mutate()}
          >
            保存策略
          </Button>
        }
      />
      <div className="space-y-4 p-4 sm:p-5 text-xs">
        <div className="flex flex-wrap items-center gap-x-5 gap-y-2.5 rounded-lg border bg-muted/15 px-3.5 py-3">
          <label className="inline-flex items-center gap-2 cursor-pointer">
            <Switch size="small" checked={effectiveEnabled} onChange={setEnabledDraft} aria-label="启用故障节点自动隔离" />
            <span className="font-medium text-foreground">启用自动故障隔离与自愈</span>
          </label>
          <div className="inline-flex items-center gap-2">
            <span className="text-muted-foreground">连续巡检失败阈值</span>
            <Segmented
              size="small"
              value={effectiveProbe}
              onChange={v => setProbeDraft(Number(v))}
              options={[
                { label: '2 次', value: 2 },
                { label: '3 次', value: 3 },
                { label: '4 次', value: 4 },
                { label: '5 次', value: 5 },
              ]}
            />
          </div>
          <div className="inline-flex items-center gap-2">
            <span className="text-muted-foreground">Agent 心跳离线超时</span>
            <Segmented
              size="small"
              value={effectiveOffline}
              onChange={v => setOfflineDraft(Number(v))}
              options={[
                { label: '关闭', value: 0 },
                { label: '5 分', value: 5 },
                { label: '10 分', value: 10 },
                { label: '30 分', value: 30 },
              ]}
            />
          </div>
        </div>

        {data.isolated_nodes.length > 0 ? (
          <div className="space-y-2">
            <div className="flex items-center gap-1.5 font-medium text-warning">
              <Activity size={14} />
              <span>当前处于订阅隔离中的节点（{data.isolated_nodes.length}）</span>
            </div>
            <ul className="divide-y rounded-lg border">
              {data.isolated_nodes.map(item => (
                <li key={item.node_id} className="flex flex-wrap items-center justify-between gap-2 px-3 py-2.5">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <Link to="/nodes/$nodeId" params={{ nodeId: item.node_id }} search={{}} className="font-medium text-foreground hover:text-primary hover:underline">
                        {item.node_name}
                      </Link>
                      <Tag color="warning" className="!m-0">已暂摘订阅</Tag>
                      <span className="text-muted-foreground">{formatTime(item.isolated_at, true)}</span>
                    </div>
                    <p className="mt-0.5 text-muted-foreground">{item.reason}</p>
                  </div>
                  <Button
                    size="small"
                    icon={<RotateCcw size={12} />}
                    loading={clearMutation.isPending && clearMutation.variables === item.node_id}
                    onClick={() => clearMutation.mutate(item.node_id)}
                  >
                    手动放回订阅
                  </Button>
                </li>
              ))}
            </ul>
          </div>
        ) : (
          <p className="text-muted-foreground">当前没有被自动隔离的故障节点，全部启用节点均正常参与订阅发布。</p>
        )}

        {saveMutation.error && <Alert type="error" showIcon title={saveMutation.error.message} />}
      </div>
    </section>
  )
}
