import { useQuery } from '@tanstack/react-query'
import { Link, useSearch } from '@tanstack/react-router'
import { Collapse } from 'antd'
import { ChevronRight } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Textarea } from '@/components/ui/textarea'
import { KeyValue } from './common'
import { formatTime } from '@/lib/format'
import { nodeListSearch } from '@/lib/node-view'
import {
InstallCommand
} from './node-billing-editor'
import {
asRecord, text,
useNodeJob
} from '@/lib/node-draft'

export function EnrollmentProgress({ enrolled, onAdopt }: { enrolled: Schema['NodeEnrollResult']; onAdopt: (id: string) => void }) {
  const search = useSearch({ strict: false })
  const id = enrolled.node_id
  const node = useQuery({ queryKey: ['node', id], queryFn: ({ signal }) => api.node(id, signal), refetchInterval: 4000 })
  const config = useQuery({ queryKey: ['node-config', id], queryFn: ({ signal }) => api.nodeConfig(id, signal), refetchInterval: q => text(asRecord(q.state.data?.binding).bootstrap_inspection_id) ? false : 4000 })
  const inspectionID = text(asRecord(config.data?.binding).bootstrap_inspection_id)
  const inspection = useNodeJob(inspectionID)
  const agent = node.data?.agent_state
  const inspectReady = inspection.data?.state === 'completed'
  return <section className="panel p-6 space-y-4" aria-label="单容器部署进度"><h2>部署节点 {id}</h2>
    <p className="text-sm text-muted-foreground">在已安装 Docker Compose 的目标 VPS 上，用 root 终端粘贴一次。注册码有效期至 {formatTime(enrolled.expires_at, true)}。</p>
    {enrolled.install_command && <InstallCommand command={enrolled.install_command} />}
    <Collapse
      size="small"
      items={[{
        key: 'compose-yaml',
        label: '查看 compose.yaml',
        children: <Textarea aria-label="compose.yaml" readOnly value={enrolled.compose_yaml} rows={10} className="font-mono text-xs" />,
      }]}
    />
    {node.error || config.error || inspection.error ? <p role="alert" className="field-error">{(node.error ?? config.error ?? inspection.error)?.message}</p> : <dl>
      <KeyValue label="Agent 注册">{!node.data ? '读取中' : agent === 'online' ? '已注册，在线' : agent === 'offline' ? '已注册，当前离线' : '等待容器首次注册'}</KeyValue>
      <KeyValue label="首次检查">{inspectReady ? '已收到检查回执' : inspection.data?.state === 'failed' ? inspection.data.message : inspectionID ? '检查已排队或正在执行' : '等待注册'}</KeyValue>
      <KeyValue label="累计采样">{node.data?.quality.sampled_at ? formatTime(node.data.quality.sampled_at, true) : '等待有效采样'}</KeyValue>
      <KeyValue label="业务入口">{node.data?.protocols.length ? '已登记协议入口，请在节点详情核对授权状态' : '尚未绑定用户入口'}</KeyValue>
    </dl>}
    <div className="flex flex-wrap gap-3"><Link to="/nodes/$nodeId" params={{ nodeId: id }} search={nodeListSearch(search)} className="entity-link">查看节点详情 <ChevronRight size={16} /></Link>{agent === 'online' && <Button type="button" variant="outline" onClick={() => onAdopt(inspectReady ? inspectionID : '')}>{inspectReady ? '查看检查结果并接管' : '检查与接管'}</Button>}</div>
  </section>
}
