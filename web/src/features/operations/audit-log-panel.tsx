import { useEffect, useState } from 'react'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Button, Input, Select, Space, Table, Tag } from 'antd'
import { Download, RefreshCw, Search } from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { DataState, StaleErrorBanner } from '@/shared/ui/common'
import { formatTime } from '@/shared/lib/format'

const ACTION_LABELS: Record<string, string> = {
  create_user: '创建用户',
  batch_create_users: '批量创建用户',
  update_inbound_users: '调整入口授权用户',
  upgrade_inbound_users: '调整入口授权用户',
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
  auto_reset_user_quota: '月度自动重置流量',
  auto_enable_quota_user: '配额重置自动恢复',
  quota_exceeded_user: '配额耗尽自动停用',
  reset_subscription: '重置订阅链接',
  reconcile_grants: '同步节点授权',
  save_group: '保存节点组',
  delete_group: '删除节点组',
  enroll_node: '添加节点',
  edit_node: '编辑节点信息',
  disable_node: '暂停节点',
  enable_node: '恢复节点',
  delete_node: '移除节点',
  configure_node: '更新节点配置',
  save_node_routes: '更新节点分流规则',
  save_routing_template: '保存分流模板',
  delete_routing_template: '删除分流模板',
  rollback_routing_template: '回滚分流模板',
  update_node_routing_binding: '更新节点分流绑定',
  probe_node_endpoints: '节点延迟巡检',
  check_node_tls: '检测节点证书',
  discover_inbounds: '探测节点入站',
  auto_adopt_node: '自动纳管节点',
  agent_register: '节点 Agent 登记',
  agent_join: '节点集群加入',
  agent_join_reconnect: '节点集群重连',
  create_agent_registration: '签发节点注册码',
  update_cluster_join: '更新集群接入码',
  update_agent_access: '更新节点白名单',
  node_failover_isolate: '故障节点自动隔离',
  node_failover_recover: '故障节点自动恢复',
  clear_node_failover: '解除节点隔离状态',
  update_failover_policy: '更新故障切换策略',
  change_password: '修改管理员密码',
  reset_password: '重置管理员密码',
  enable_totp: '开启两步验证',
  disable_totp: '关闭两步验证',
  reset_totp: '重置两步验证',
  totp_recovery_used: '使用 2FA 恢复码',
  revoke_other_sessions: '注销其他会话',
  rotate_master_key: '轮换主控主密钥',
  trigger_controller_upgrade: '升级控制面板',
  update_upgrade_policy: '更新自动升级策略',
  controller_backup: '创建主控备份',
  create_controller_backup: '创建主控备份',
  auto_controller_backup: '定时自动备份',
  update_backup_policy: '更新定时备份策略',
  verify_controller_backup: '执行备份恢复测试',
  delete_controller_backup: '删除备份文件',
  update_remote_backup: '更新异地备份配置',
  sync_remote_backup: '推送异地备份',
  pull_remote_backup: '拉回异地备份',
  update_storage_retention: '调整连接留存周期',
  compact_storage: '数据库空间压缩',
  update_ip_geo_config: '更新离线 IP 库配置',
  update_ip_geo_db: '更新离线 IP 库',
  reload_ip_geo: '热重载离线 IP 库',
  update_notification_settings: '更新通知与订阅设置',
  test_notification_settings: '测试通知推送',
  send_daily_digest: '发送每日运维简报',
  send_ops_digest: '发送运维日报',
  retry_operation: '重试未完成任务',
  retry_node_job: '重试节点配置任务',
  acknowledge: '确认单条告警',
  acknowledge_batch: '批量确认告警',
  ack_all_alerts: '确认全部告警',
  save_user_plan: '保存套餐模板',
  delete_user_plan: '删除套餐模板',
  update_audit_policy: '更新屏蔽规则',
  quick_block_traffic: '快捷流量封禁',
  ack_connection_gaps: '忽略连接采集缺口',
  config_rebased: '节点配置自动续接',
  purge_traffic_history: '清理历史流量',
}

const ACTION_OPTIONS = [
  { value: '', label: '全部操作类型' },
  { value: 'change_password', label: '修改管理员密码' },
  { value: 'enable_totp', label: '开启两步验证' },
  { value: 'disable_totp', label: '关闭两步验证' },
  { value: 'revoke_other_sessions', label: '注销其他会话' },
  { value: 'create_user', label: '创建用户' },
  { value: 'update_grants', label: '调整用户授权' },
  { value: 'disable_user', label: '禁用用户' },
  { value: 'enable_user', label: '启用用户' },
  { value: 'rotate_credentials', label: '重置连接密码' },
  { value: 'enroll_node', label: '添加节点' },
  { value: 'edit_node', label: '编辑节点信息' },
  { value: 'configure_node', label: '更新节点配置' },
  { value: 'update_agent_access', label: '更新节点白名单' },
  { value: 'node_failover_isolate', label: '故障节点自动隔离' },
  { value: 'quick_block_traffic', label: '快捷流量封禁' },
  { value: 'ack_connection_gaps', label: '忽略连接采集缺口' },
  { value: 'update_audit_policy', label: '更新屏蔽规则' },
  { value: 'purge_traffic_history', label: '清理历史流量' },
  { value: 'controller_backup', label: '创建主控备份' },
  { value: 'verify_controller_backup', label: '执行备份恢复测试' },
  { value: 'delete_controller_backup', label: '删除备份文件' },
  { value: 'trigger_controller_upgrade', label: '升级控制面板' },
  { value: 'retry_operation', label: '重试未完成任务' },
]

const NODE_ACTIONS = new Set([
  'enroll_node', 'edit_node', 'disable_node', 'enable_node', 'configure_node',
  'save_node_routes', 'update_node_routing_binding', 'probe_node_endpoints',
  'check_node_tls', 'discover_inbounds', 'auto_adopt_node', 'agent_register',
  'agent_join', 'agent_join_reconnect', 'node_failover_isolate', 'node_failover_recover',
  'clear_node_failover', 'update_inbound_users',
])

function csvEscape(v: string): string {
  const safe = /^[=+\-@\t\r]/.test(v) ? `'${v}` : v
  return /[",\n\r]/.test(safe) ? `"${safe.replaceAll('"', '""')}"` : safe
}

function AuditTargetCell({ entry }: { entry: Schema['AuditEntry'] }) {
  const target = entry.target_id
  if (!target) return <span className="text-xs text-muted-foreground">—</span>
  if (target.startsWith('usr_')) {
    return (
      <Link to="/users/$userId" params={{ userId: target }} search={{}} className="font-mono text-xs break-all text-primary hover:underline">
        {target}
      </Link>
    )
  }
  if (target.startsWith('op_')) {
    return (
      <Link to="/operations/$operationId" params={{ operationId: target }} search={{}} className="font-mono text-xs break-all text-primary hover:underline">
        {target}
      </Link>
    )
  }
  if (NODE_ACTIONS.has(entry.action) && !target.includes(',') && !target.includes(' ')) {
    return (
      <Link to="/nodes/$nodeId" params={{ nodeId: target }} search={{}} className="font-mono text-xs break-all text-primary hover:underline">
        {target}
      </Link>
    )
  }
  return <code className="text-xs break-all text-muted-foreground">{target}</code>
}

export function AuditLogPanel() {
  const [q, setQ] = useState('')
  const [debouncedQ, setDebouncedQ] = useState('')
  const [action, setAction] = useState('')
  const [actor, setActor] = useState('')
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(20)

  useEffect(() => {
    const timer = window.setTimeout(() => setDebouncedQ(q.trim()), 300)
    return () => window.clearTimeout(timer)
  }, [q])

  const query = useQuery({
    queryKey: ['audit-log', { q: debouncedQ, action, actor, page, page_size: pageSize }],
    queryFn: ({ signal }) => api.auditLog({ q: debouncedQ || undefined, action: action || undefined, actor: actor || undefined, page, page_size: pageSize }, signal),
    placeholderData: keepPreviousData,
  })

  const exportCsv = () => {
    const items = query.data?.items ?? []
    const header = ['序号', '时间', '操作者', '操作类型', '原始动作码', '目标ID', '摘要']
    const rows = items.map(r => [
      String(r.id),
      formatTime(r.created_at, true),
      r.actor,
      ACTION_LABELS[r.action] ?? r.action,
      r.action,
      r.target_id,
      r.summary,
    ].map(csvEscape).join(','))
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
      width: 120,
      render: (v: string) => (
        <Tag color={['system', 'worker', 'maintenance'].includes(v) ? 'blue' : v === 'agent' ? 'cyan' : v === 'telegram-bot' ? 'geekblue' : 'default'} className="!m-0 font-mono text-xs">
          {v}
        </Tag>
      ),
    },
    {
      title: '操作类型',
      dataIndex: 'action',
      key: 'action',
      width: 155,
      render: (v: string) => <Tag className="!m-0 text-xs" title={v}>{ACTION_LABELS[v] ?? v}</Tag>,
    },
    {
      title: '目标',
      dataIndex: 'target_id',
      key: 'target_id',
      width: 165,
      render: (_: string, record: Schema['AuditEntry']) => <AuditTargetCell entry={record} />,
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
        <div className="flex w-full min-w-0 flex-wrap items-center gap-2 sm:w-auto sm:flex-1">
          <Input
            allowClear
            prefix={<Search size={14} className="text-muted-foreground" />}
            placeholder="搜索动作、目标 ID 或摘要…"
            className="w-full sm:max-w-xs"
            value={q}
            onChange={e => { setQ(e.target.value); setPage(1) }}
          />
          <Select
            showSearch
            optionFilterProp="label"
            className="min-w-0 flex-1 sm:w-44 sm:flex-none"
            value={action}
            onChange={v => { setAction(v); setPage(1) }}
            options={ACTION_OPTIONS}
          />
          <Select
            className="min-w-0 flex-1 sm:w-36 sm:flex-none"
            value={actor}
            onChange={v => { setActor(v); setPage(1) }}
            options={[
              { value: '', label: '全部来源' },
              { value: 'system', label: '系统自动 (system)' },
              { value: 'worker', label: '后台任务 (worker)' },
              { value: 'agent', label: '节点 Agent' },
              { value: 'telegram-bot', label: 'Telegram 机器人' },
              { value: 'maintenance', label: '维护任务' },
            ]}
          />
        </div>
        <Space size={8} wrap>
          <Button icon={<Download size={14} />} disabled={!query.data?.items.length} onClick={exportCsv}>导出本页 CSV</Button>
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
