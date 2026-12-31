import { useState } from 'react'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Button, Input, Select, Space, Table, Tag } from 'antd'
import { Download, RefreshCw, Search } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { DataState, StaleErrorBanner } from '@/components/business/common'
import { formatTime } from '@/lib/format'

const ACTION_LABELS: Record<string, string> = {
  create_user: '创建用户',
  batch_create_users: '批量创建用户',
  upgrade_inbound_users: '升级入口用户',
  update_grants: '调整用户授权',
  batch_update_grants: '批量调整授权',
  batch_edit_users: '批量编辑用户',
  edit_user: '编辑用户资料',
  disable_user: '禁用用户',
  enable_user: '启用用户',
  archive_users: '归档用户',
  delete_user: '删除用户',
  rotate_credentials: '重置连接密码',
  reset_user_quota: '重置用户流量',
  reset_subscription: '重置订阅链接',
  enroll_node: '添加节点',
  edit_node: '编辑节点信息',
  disable_node: '暂停节点',
  enable_node: '恢复节点',
  delete_node: '移除节点',
  update_agent_access: '更新节点白名单',
  trigger_controller_upgrade: '升级控制面板',
  auto_controller_backup: '定时自动备份',
  create_controller_backup: '手动创建备份',
  verify_controller_backup: '备份恢复演练',
  delete_controller_backup: '删除备份文件',
  retry_operation: '重试未完成任务',
  save_user_plan: '保存套餐模板',
  delete_user_plan: '删除套餐模板',
  update_audit_policy: '更新屏蔽规则',
  purge_traffic_history: '清理历史流量',
  send_ops_digest: '发送运维日报',
  update_failover_policy: '更新故障切换策略',
}

const ACTION_OPTIONS = [
  { value: '', label: '全部操作类型' },
  { value: 'create_user', label: '创建用户' },
  { value: 'update_grants', label: '调整用户授权' },
  { value: 'disable_user', label: '禁用用户' },
  { value: 'enable_user', label: '启用用户' },
  { value: 'rotate_credentials', label: '重置连接密码' },
  { value: 'enroll_node', label: '添加节点' },
  { value: 'edit_node', label: '编辑节点信息' },
  { value: 'update_agent_access', label: '更新节点白名单' },
  { value: 'trigger_controller_upgrade', label: '升级控制面板' },
  { value: 'verify_controller_backup', label: '备份恢复演练' },
  { value: 'delete_controller_backup', label: '删除备份文件' },
  { value: 'retry_operation', label: '重试未完成任务' },
  { value: 'save_user_plan', label: '保存套餐模板' },
]

function csvEscape(v: string): string {
  const safe = /^[=+\-@\t\r]/.test(v) ? `'${v}` : v
  return /[",\n\r]/.test(safe) ? `"${safe.replaceAll('"', '""')}"` : safe
}

export function AuditLogPanel() {
  const [q, setQ] = useState('')
  const [action, setAction] = useState('')
  const [actor, setActor] = useState('')
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(20)

  const query = useQuery({
    queryKey: ['audit-log', { q, action, actor, page, page_size: pageSize }],
    queryFn: ({ signal }) => api.auditLog({ q: q.trim() || undefined, action: action || undefined, actor: actor || undefined, page, page_size: pageSize }, signal),
    placeholderData: keepPreviousData,
  })

  const exportCsv = () => {
    const items = query.data?.items ?? []
    const header = ['序号', '时间', '操作者', '动作', '目标ID', '摘要']
    const rows = items.map(r => [String(r.id), r.created_at, r.actor, r.action, r.target_id, r.summary].map(csvEscape).join(','))
    const blob = new Blob(['\uFEFF' + [header.join(','), ...rows].join('\n')], { type: 'text/csv;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `sbctl-audit-page${page}.csv`
    document.body.appendChild(a)
    a.click()
    a.remove()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  }

  const columns = [
    {
      title: '时间',
      dataIndex: 'created_at',
      key: 'created_at',
      width: 170,
      render: (v: string) => <span className="text-xs tabular-nums text-muted-foreground">{formatTime(v, true)}</span>,
    },
    {
      title: '操作者',
      dataIndex: 'actor',
      key: 'actor',
      width: 110,
      render: (v: string) => <Tag color={v === 'system' ? 'blue' : 'default'} className="!m-0 font-mono text-xs">{v}</Tag>,
    },
    {
      title: '操作类型',
      dataIndex: 'action',
      key: 'action',
      width: 150,
      render: (v: string) => <Tag className="!m-0 text-xs" title={v}>{ACTION_LABELS[v] ?? v}</Tag>,
    },
    {
      title: '目标',
      dataIndex: 'target_id',
      key: 'target_id',
      width: 160,
      render: (v: string) => <code className="text-xs break-all text-muted-foreground">{v}</code>,
    },
    {
      title: '摘要',
      dataIndex: 'summary',
      key: 'summary',
      render: (v: string) => <span className="text-xs text-foreground">{v}</span>,
    },
  ]

  return (
    <section className="panel" aria-label="全局审计日志">
      <div className="flex flex-wrap items-center justify-between gap-2.5 p-4 sm:px-5 border-b">
        <div className="flex flex-wrap items-center gap-2 flex-1 min-w-0">
          <Input
            allowClear
            prefix={<Search size={14} className="text-muted-foreground" />}
            placeholder="搜索动作、目标 ID 或摘要…"
            className="max-w-xs"
            value={q}
            onChange={e => { setQ(e.target.value); setPage(1) }}
          />
          <Select
            className="w-44"
            value={action}
            onChange={v => { setAction(v); setPage(1) }}
            options={ACTION_OPTIONS}
          />
          <Select
            className="w-32"
            value={actor}
            onChange={v => { setActor(v); setPage(1) }}
            options={[
              { value: '', label: '全部来源' },
              { value: 'system', label: '系统自动' },
            ]}
          />
        </div>
        <Space size={8}>
          <Button icon={<Download size={14} />} disabled={!query.data?.items.length} onClick={exportCsv}>导出 CSV</Button>
          <Button icon={<RefreshCw size={14} />} loading={query.isFetching} onClick={() => { void query.refetch() }}>刷新</Button>
        </Space>
      </div>
      {query.data && query.error && <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />}
      {!query.data ? (
        <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} />
      ) : (
        <Table<Schema['AuditEntry']>
          rowKey="id"
          size="small"
          columns={columns}
          dataSource={query.data.items}
          scroll={{ x: 760 }}
          locale={{ emptyText: '没有匹配的审计日志' }}
          pagination={{
            className: '!px-5 !my-3',
            current: query.data.page,
            pageSize: query.data.page_size,
            total: query.data.total,
            showSizeChanger: true,
            pageSizeOptions: ['20', '50', '100'],
            showTotal: total => `共 ${total} 条审计记录`,
            onChange: (nextPage, nextSize) => {
              setPage(nextPage)
              if (nextSize !== pageSize) setPageSize(nextSize)
            },
          }}
        />
      )}
    </section>
  )
}
