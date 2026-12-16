import { Link } from '@tanstack/react-router'
import { ArrowUpRight } from 'lucide-react'
import { FilterSelect } from './common'

type NodeRef = { id: string; name: string }

export function TrafficNodeSelector({ nodes, node, onChange }: {
  nodes: NodeRef[]
  node?: string
  onChange: (node?: string) => void
}) {
  const choices = [...nodes]
  const selected = choices.find(item => item.id === node)
  if (node && !selected) choices.push({ id: node, name: node })

  return <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1.5">
    <div className="w-44 max-w-full">
      <FilterSelect label="筛选流量节点" value={node ?? 'all'} onChange={value => onChange(value === 'all' ? undefined : value)} options={[
        { value: 'all', label: '全部节点' },
        ...choices.map(item => ({ value: item.id, label: item.name })),
      ]} />
    </div>
    {node && <Link to="/nodes/$nodeId" params={{ nodeId: node }} search={{}} className="inline-flex min-h-10 max-w-full items-center gap-1.5 rounded px-1.5 text-xs font-medium text-primary hover:underline">
      <span className="truncate">管理节点：{selected?.name ?? node}</span><ArrowUpRight size={13} className="shrink-0" />
    </Link>}
  </div>
}
