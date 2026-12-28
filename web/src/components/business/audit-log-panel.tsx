import { useState } from 'react'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Button, Input, Select, Space, Table, Tag } from 'antd'
import { Download, RefreshCw, Search } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { DataState, StaleErrorBanner } from '@/components/business/common'
import { formatTime } from '@/lib/format'

const ACTION_OPTIONS = [
  { value: '', label: '全部操作类型' },
  { value: 'create_user', label: '创建用户' },
  { value: 'upgrade_inbound_users', label: '本地密码升级为用户级' },
  { value: 'update_grants', label: '调整用户授权' },
  { value: 'disable_user', label: '禁用用户' },
  { value: 'enable_user', label: '启用用户' },
  { value: 'rotate_credentials', label: '轮换凭据' },
  { value: 'enroll_node', label: '登记节点' },
  { value: 'edit_node', label: '编辑节点资料' },
  { value: 'update_agent_access', label: '更新 Agent 白名单' },
  { value: 'trigger_controller_upgrade', label: '主控自动升级' },
  { value: 'verify_controller_backup', label: '备份恢复验证' },
  { value: 'delete_controller_backup', label: '删除备份快照' },
  { value: 'retry_operation', label: '重推未完成任务' },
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
      title: '动作',
      dataIndex: 'action',
      key: 'action',
      width: 190,
      render: (v: string) => <code className="text-xs">{v}</code>,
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
