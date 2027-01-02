import { Link } from '@tanstack/react-router'
import { Select, Tooltip } from 'antd'
import { ArrowUpRight, Server, User } from '@/shared/ui/icons'
import { formatSelectedNodes, parseSelectedNodes } from '@/shared/lib/traffic'

export type NodeRef = { id: string; name: string }
export type UserRef = { id: string; display_name: string; status?: string }

export function TrafficNodeSelector({ nodes, node, onChange }: {
  nodes: NodeRef[]
  node?: string
  onChange: (node?: string) => void
}) {
  const selectedIds = parseSelectedNodes(node)
  const known = new Map(nodes.map(item => [item.id, item.name]))
  const options = [
    ...nodes.map(item => ({ value: item.id, label: item.name })),
    ...selectedIds
      .filter(id => !known.has(id))
      .map(id => ({ value: id, label: id })),
  ]
  const singleNodeId = selectedIds.length === 1 ? selectedIds[0] : undefined
  const singleNodeName = singleNodeId ? (known.get(singleNodeId) ?? singleNodeId) : undefined

  return (
    <div
      className="flex w-full min-w-0 items-center gap-1.5 sm:w-auto"
      data-bwignore="true"
      data-1p-ignore="true"
      data-lpignore="true"
      data-protonpass-ignore="true"
      data-form-type="other"
    >
      <Select
        mode="multiple"
        allowClear
        showSearch
        size="middle"
        maxTagCount="responsive"
        maxTagPlaceholder={omitted => `+${omitted.length} 台`}
        aria-label="筛选流量节点"
        className="w-full min-w-0 sm:min-w-52 sm:max-w-72"
        placeholder={
          <span className="inline-flex items-center gap-1.5 text-xs">
            <Server size={13} className="text-muted-foreground" />
            <span>全部节点（可多选）</span>
          </span>
        }
        value={selectedIds}
        optionFilterProp="label"
        options={options}
        onChange={values => onChange(formatSelectedNodes(values))}
        popupMatchSelectWidth={240}
      />
      {singleNodeId && (
        <Tooltip title={`管理节点：${singleNodeName}`}>
          <Link
            to="/nodes/$nodeId"
            params={{ nodeId: singleNodeId }}
            search={{}}
            aria-label={`管理节点：${singleNodeName}`}
            className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-md border bg-background text-muted-foreground transition-colors hover:border-primary/40 hover:text-primary"
          >
            <ArrowUpRight size={14} />
          </Link>
        </Tooltip>
      )}
    </div>
  )
}

export function TrafficUserSelector({ users, userId, onChange }: {
  users: UserRef[]
  userId?: string
  onChange: (userId?: string) => void
}) {
  const known = new Map(users.map(u => [u.id, u]))
  const options = [
    ...users.map(u => ({
      value: u.id,
      label: u.display_name ? `${u.display_name} (${u.id})` : u.id,
      shortLabel: u.display_name || u.id,
    })),
    ...(userId && !known.has(userId)
      ? [{ value: userId, label: userId, shortLabel: userId }]
      : []),
  ]

  return (
    <div
      className="w-full min-w-0 sm:w-auto"
      data-bwignore="true"
      data-1p-ignore="true"
      data-lpignore="true"
      data-protonpass-ignore="true"
      data-form-type="other"
    >
      <Select
        allowClear
        showSearch
        size="middle"
        aria-label="筛选授权用户"
        className="w-full min-w-0 sm:min-w-44 sm:max-w-56"
        placeholder={
          <span className="inline-flex items-center gap-1.5 text-xs">
            <User size={13} className="text-muted-foreground" />
            <span>全部用户（单用户统计）</span>
          </span>
        }
        value={userId || undefined}
        optionFilterProp="label"
        optionLabelProp="shortLabel"
        options={options}
        onChange={value => onChange(value || undefined)}
        popupMatchSelectWidth={260}
      />
    </div>
  )
}
