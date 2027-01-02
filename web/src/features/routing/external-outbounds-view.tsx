import { useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Button as AntButton, Empty, Input as AntInput, Modal, Popconfirm, Popover, Select, Space, Table, Tag } from 'antd'
import { Activity, Edit3, Globe, Info, Plus, RefreshCw, Send, Trash2, Upload } from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { formatTime, generateIdempotencyKey } from '@/shared/lib/format'
import { fetchAllNodes } from '@/shared/lib/grants'
import { toast } from '@/shared/lib/toast'

type ExternalOutboundItem = Schema['ExternalOutboundItem']
type NodeItem = Schema['Node']

function probeBadge(item: ExternalOutboundItem) {
  if (!item.last_probe_status) return <Tag className="m-0">未探测</Tag>
  if (item.last_probe_status === 'ok') {
    return <Tag color="success" className="m-0">{item.last_probe_latency_ms != null ? `${item.last_probe_latency_ms} ms` : '可达'}</Tag>
  }
  if (item.last_probe_status === 'udp_skipped') {
    return <Tag color="warning" className="m-0" title={item.last_probe_error || undefined}>跳过探测</Tag>
  }
  return <Tag color="error" className="m-0" title={item.last_probe_error || undefined}>不可达</Tag>
}

export function ExternalOutboundsView({ nodes: initialNodes }: { nodes: NodeItem[] }) {
  const client = useQueryClient()
  const [search, setSearch] = useState('')
  const [importOpen, setImportOpen] = useState(false)
  const [rawText, setRawText] = useState('')
  const [remark, setRemark] = useState('')
  const [parsed, setParsed] = useState<Schema['ExternalOutboundParseResponse'] | null>(null)
  const [pushTarget, setPushTarget] = useState<ExternalOutboundItem | null>(null)
  const [pushNodeIds, setPushNodeIds] = useState<string[]>([])
  const [pushTagOverride, setPushTagOverride] = useState('')
  const [editTarget, setEditTarget] = useState<ExternalOutboundItem | null>(null)
  const [editName, setEditName] = useState('')
  const [editTag, setEditTag] = useState('')
  const [editRemark, setEditRemark] = useState('')

  const allNodesQuery = useQuery({
    queryKey: ['nodes', 'external-outbounds-all'],
    queryFn: ({ signal }) => fetchAllNodes(signal),
    staleTime: 30_000,
  })
  const nodes = useMemo(() => (allNodesQuery.data && allNodesQuery.data.length > 0 ? allNodesQuery.data : initialNodes), [allNodesQuery.data, initialNodes])

  const listQuery = useQuery({
    queryKey: ['external-outbounds'],
    queryFn: ({ signal }) => api.externalOutbounds(signal),
  })

  const parseMutation = useMutation({
    mutationFn: () => api.parseExternalOutbounds(rawText),
    onSuccess: res => {
      setParsed(res)
      if (res.items.length === 0) {
        toast.warning('未能解析出有效节点，请检查格式')
      } else {
        toast.success(`已识别 ${res.source_type} 格式，解析出 ${res.items.length} 个落地节点`)
      }
    },
    onError: err => toast.error(err.message),
  })

  const importMutation = useMutation({
    mutationFn: () => api.createExternalOutbounds(
      parsed ? { items: parsed.items.map(it => ({ name: it.name, tag: it.tag, remark: remark.trim(), outbound: it.outbound })) } : { raw: rawText, remark: remark.trim() },
      generateIdempotencyKey(),
    ),
    onSuccess: async res => {
      const skippedCount = res.skipped?.length ?? 0
      if (skippedCount > 0) {
        toast.warning(`已导入 ${res.count} 个外部落地节点，跳过 ${skippedCount} 条无效或重复项`)
      } else {
        toast.success(`已成功导入 ${res.count} 个外部落地节点`)
      }
      setImportOpen(false)
      setRawText('')
      setRemark('')
      setParsed(null)
      await client.invalidateQueries({ queryKey: ['external-outbounds'] })
    },
    onError: err => toast.error(err.message),
  })

  const probeOneMutation = useMutation({
    mutationFn: (id: string) => api.probeExternalOutbound(id),
    onSuccess: async item => {
      toast.info(`${item.name}：${item.last_probe_status === 'ok' ? `可达 (${item.last_probe_latency_ms} ms)` : item.last_probe_error || item.last_probe_status}`)
      await client.invalidateQueries({ queryKey: ['external-outbounds'] })
    },
    onError: err => toast.error(err.message),
  })

  const probeAllMutation = useMutation({
    mutationFn: () => api.probeAllExternalOutbounds(),
    onSuccess: async res => {
      const okCount = res.items.filter(i => i.last_probe_status === 'ok').length
      const udpSkipped = res.items.filter(i => i.last_probe_status === 'udp_skipped').length
      toast.success(`批量探测完成：${okCount} / ${res.total} 个可达${udpSkipped > 0 ? `（${udpSkipped} 个 UDP 协议跳过 TCP 探测）` : ''}`)
      await client.invalidateQueries({ queryKey: ['external-outbounds'] })
    },
    onError: err => toast.error(err.message),
  })

  const updateMutation = useMutation({
    mutationFn: () => {
      if (!editTarget) throw new Error('未选择节点')
      return api.updateExternalOutbound(
        editTarget.id,
        { name: editName.trim(), tag: editTag.trim(), remark: editRemark.trim() },
        generateIdempotencyKey(),
      )
    },
    onSuccess: async () => {
      toast.success('外部落地节点信息已更新')
      setEditTarget(null)
      await client.invalidateQueries({ queryKey: ['external-outbounds'] })
    },
    onError: err => toast.error(err.message),
  })

  const deleteMutation = useMutation({
    mutationFn: (id: string) => api.deleteExternalOutbound(id, generateIdempotencyKey()),
    onSuccess: async () => {
      toast.success('已从外部落地池删除')
      await client.invalidateQueries({ queryKey: ['external-outbounds'] })
    },
    onError: err => toast.error(err.message),
  })

  const pushMutation = useMutation({
    mutationFn: () => {
      if (!pushTarget) throw new Error('未选择外部节点')
      return api.pushExternalOutbound(
        pushTarget.id,
        { node_ids: pushNodeIds, ...(pushTagOverride.trim() ? { tag: pushTagOverride.trim() } : {}) },
        generateIdempotencyKey(),
      )
    },
    onSuccess: res => {
      if (res.submitted.length > 0) {
        toast.success(`已向 ${res.submitted.length} 台节点提交出站「${res.tag}」下发任务`)
      }
      if (res.skipped.length > 0) {
        toast.warning(`${res.skipped.length} 台节点跳过：${res.skipped.map(s => `${s.node_id}(${s.error})`).join('；')}`)
      }
      setPushTarget(null)
      setPushNodeIds([])
      setPushTagOverride('')
    },
    onError: err => toast.error(err.message),
  })

  const items = useMemo(() => {
    const q = search.trim().toLowerCase()
    const raw = listQuery.data?.items ?? []
    if (!q) return raw
    return raw.filter(it =>
      it.name.toLowerCase().includes(q)
      || it.tag.toLowerCase().includes(q)
      || it.protocol.toLowerCase().includes(q)
      || it.server.toLowerCase().includes(q)
      || it.remark.toLowerCase().includes(q),
    )
  }, [listQuery.data, search])

  return (
    <section className="panel" aria-label="外部落地节点池">
      <header className="panel-header-band flex flex-wrap items-center justify-between gap-3 px-4 py-3.5 sm:px-5 sm:py-4">
        <div>
          <h2 className="flex items-center gap-2 text-base font-semibold">
            <Globe size={17} className="text-primary" />
            <span>全局外部落地节点池（{listQuery.data?.total ?? 0}）</span>
          </h2>
          <p className="mt-0.5 text-xs text-muted-foreground">
            集中管理第三方落地出站（支持 URI / Base64 / Clash YAML / sing-box JSON 批量导入），凭据经 AES-GCM 加密入库，支持测速与下发至受管节点。
          </p>
        </div>
        <Space wrap size={8}>
          <AntInput.Search
            allowClear
            size="middle"
            placeholder="搜索名称 / 标签 / 协议 / 地址"
            className="w-full sm:w-56"
            value={search}
            onChange={e => setSearch(e.target.value)}
          />
          <AntButton
            icon={<Activity size={14} />}
            loading={probeAllMutation.isPending}
            disabled={(listQuery.data?.total ?? 0) === 0}
            onClick={() => probeAllMutation.mutate()}
          >
            全部测速
          </AntButton>
          <AntButton
            icon={<RefreshCw size={14} />}
            loading={listQuery.isFetching}
            onClick={() => { void listQuery.refetch() }}
          >
            刷新
          </AntButton>
          <AntButton type="primary" icon={<Plus size={14} />} onClick={() => setImportOpen(true)}>
            导入外部节点
          </AntButton>
        </Space>
      </header>

      <div className="p-4 sm:p-5">
      {items.length === 0 && !listQuery.isPending ? (
        <div className="rounded-lg border py-10">
          <Empty
            image={Empty.PRESENTED_IMAGE_SIMPLE}
            description={
              (listQuery.data?.total ?? 0) > 0 && search.trim()
                ? `没有匹配「${search.trim()}」的外部落地节点`
                : '外部落地池为空。点击「导入外部节点」，可直接粘贴分享链接、Base64 订阅、Clash YAML 或 sing-box JSON。'
            }
          />
        </div>
      ) : (
        <Table<ExternalOutboundItem>
          rowKey="id"
          size="small"
          loading={listQuery.isPending}
          dataSource={items}
          pagination={{ pageSize: 20, hideOnSinglePage: true }}
          scroll={{ x: 820 }}
          columns={[
            {
              title: '名称 / 出站标签',
              key: 'name',
              render: (_, it) => (
                <div className="space-y-0.5">
                  <div className="font-medium text-foreground">{it.name}</div>
                  <div className="font-mono text-xs text-muted-foreground">tag: {it.tag}</div>
                </div>
              ),
            },
            {
              title: '协议',
              dataIndex: 'protocol',
              width: 110,
              render: (v: string) => <Tag color="geekblue" className="m-0 uppercase">{v}</Tag>,
            },
            {
              title: '落地地址',
              key: 'addr',
              render: (_, it) => <span className="font-mono text-xs">{it.server}:{it.port}</span>,
            },
            {
              title: '健康探测',
              key: 'probe',
              width: 150,
              render: (_, it) => (
                <div className="space-y-0.5">
                  {probeBadge(it)}
                  {it.last_probe_at && <div className="text-xs text-muted-foreground">{formatTime(it.last_probe_at, true)}</div>}
                </div>
              ),
            },
            {
              title: '备注',
              dataIndex: 'remark',
              render: (v: string) => <span className="text-xs text-muted-foreground">{v || '—'}</span>,
            },
            {
              title: '操作',
              key: 'actions',
              width: 220,
              render: (_, it) => (
                <Space size={4}>
                  <AntButton
                    size="small"
                    icon={<Activity size={12} />}
                    loading={probeOneMutation.isPending && probeOneMutation.variables === it.id}
                    onClick={() => probeOneMutation.mutate(it.id)}
                  >
                    测速
                  </AntButton>
                  <AntButton
                    size="small"
                    type="primary"
                    ghost
                    icon={<Send size={12} />}
                    onClick={() => {
                      setPushTarget(it)
                      setPushTagOverride(it.tag)
                      setPushNodeIds([])
                    }}
                  >
                    推送到节点
                  </AntButton>
                  <AntButton
                    size="small"
                    type="text"
                    icon={<Edit3 size={12} />}
                    aria-label={`编辑 ${it.name}`}
                    onClick={() => {
                      setEditTarget(it)
                      setEditName(it.name)
                      setEditTag(it.tag)
                      setEditRemark(it.remark || '')
                    }}
                  />
                  <Popconfirm
                    title={`删除外部落地节点「${it.name}」？`}
                    description="不会影响已推送至各节点配置中的出站，仅从全局落地池移除。"
                    okText="确认删除"
                    cancelText="取消"
                    onConfirm={() => deleteMutation.mutate(it.id)}
                  >
                    <AntButton size="small" danger type="text" icon={<Trash2 size={13} />} aria-label={`删除 ${it.name}`} />
                  </Popconfirm>
                </Space>
              ),
            },
          ]}
        />
      )}
      </div>

      <Modal
        open={importOpen}
        title="多格式解析导入外部节点"
        width={720}
        onCancel={() => { setImportOpen(false); setParsed(null) }}
        footer={
          <Space>
            <AntButton onClick={() => { setImportOpen(false); setParsed(null) }}>取消</AntButton>
            <AntButton icon={<Upload size={13} />} loading={parseMutation.isPending} disabled={!rawText.trim()} onClick={() => parseMutation.mutate()}>
              解析预览
            </AntButton>
            <AntButton
              type="primary"
              loading={importMutation.isPending}
              disabled={!rawText.trim() || (parsed !== null && parsed.items.length === 0)}
              onClick={() => importMutation.mutate()}
            >
              {parsed ? `确认导入 ${parsed.items.length} 个节点` : '直接解析并导入'}
            </AntButton>
          </Space>
        }
      >
        <div className="space-y-3 text-xs">
          <div className="flex items-center justify-between gap-2 text-muted-foreground">
            <span>粘贴节点链接、订阅或配置文本（纯本地解析，不发起外部请求）</span>
            <Popover
              placement="bottomRight"
              title="支持的输入格式"
              content={
                <div className="max-w-xs text-xs leading-5 text-muted-foreground">
                  单条或多条分享链接（<code>vless / vmess / trojan / ss / hysteria2 / tuic / anytls / socks5 / http</code>）、Base64 订阅文本、Clash/Mihomo YAML（<code>proxies</code> 段）或 sing-box JSON（<code>outbounds</code> 段）。
                </div>
              }
            >
              <button type="button" className="inline-flex items-center gap-1 text-primary hover:underline">
                <Info size={13} />支持格式
              </button>
            </Popover>
          </div>
          <AntInput.TextArea
            rows={7}
            className="font-mono text-xs"
            placeholder="粘贴 vless://...、Base64 订阅文本、Clash YAML 或 sing-box JSON..."
            value={rawText}
            onChange={e => { setRawText(e.target.value); setParsed(null) }}
          />
          <AntInput
            placeholder="统一备注（可选），例如：HK 家宽落地 / AI 解锁池"
            value={remark}
            onChange={e => setRemark(e.target.value)}
          />
          {parsed && (
            <div className="space-y-2 rounded-lg border bg-muted/20 p-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="font-medium">识别格式：<Tag color="blue" className="m-0">{parsed.source_type}</Tag> · 成功解析 {parsed.items.length} 项{parsed.skipped.length > 0 ? ` · 跳过 ${parsed.skipped.length} 项` : ''}</span>
              </div>
              {parsed.items.length > 0 && (
                <ul className="max-h-44 space-y-1 overflow-auto font-mono text-xs">
                  {parsed.items.map((it, idx) => (
                    <li key={idx} className="flex flex-wrap items-center gap-2 rounded bg-background px-2 py-1">
                      <Tag color="geekblue" className="m-0 uppercase">{it.protocol}</Tag>
                      <span className="font-medium">{it.name}</span>
                      <span className="text-muted-foreground">tag={it.tag}</span>
                      <span className="text-muted-foreground">{it.server}:{it.port}</span>
                    </li>
                  ))}
                </ul>
              )}
              {parsed.skipped.length > 0 && (
                <div className="text-xs text-amber-600 dark:text-amber-400">
                  跳过条目：{parsed.skipped.slice(0, 5).map(s => `${s.input}（${s.error}）`).join('；')}
                </div>
              )}
            </div>
          )}
        </div>
      </Modal>

      <Modal
        open={!!pushTarget}
        title={pushTarget ? `推送「${pushTarget.name}」至受管节点出站` : '推送外部节点'}
        onCancel={() => setPushTarget(null)}
        okText="下发至所选节点"
        cancelText="取消"
        confirmLoading={pushMutation.isPending}
        okButtonProps={{ disabled: pushNodeIds.length === 0 }}
        onOk={() => pushMutation.mutate()}
      >
        {pushTarget && (
          <div className="space-y-3 text-xs">
            <div className="rounded-md border bg-muted/20 p-2.5 font-mono">
              {pushTarget.protocol.toUpperCase()} · {pushTarget.server}:{pushTarget.port}
            </div>
            <div className="space-y-1">
              <div className="text-muted-foreground">选择目标受管节点（可多选，下发后即可在该节点分流规则中引用）</div>
              <Select
                mode="multiple"
                className="w-full"
                placeholder="选择 1 台或多台在线受管节点"
                value={pushNodeIds}
                onChange={setPushNodeIds}
                options={nodes.map(n => {
                  const tag = !n.enabled
                    ? ' [已暂停]'
                    : n.agent_state !== 'online'
                      ? ' [Agent 离线]'
                      : n.status === 'degraded'
                        ? ' [需关注]'
                        : ''
                  return {
                    value: n.id,
                    label: `${n.name} (${n.region || n.id})${tag}`,
                  }
                })}
              />
            </div>
            <div className="space-y-1">
              <div className="text-muted-foreground">目标节点出站标签 (tag)</div>
              <AntInput value={pushTagOverride} onChange={e => setPushTagOverride(e.target.value)} placeholder={pushTarget.tag} />
            </div>
          </div>
        )}
      </Modal>

      <Modal
        open={!!editTarget}
        title={editTarget ? `编辑外部落地节点：${editTarget.name}` : '编辑外部落地节点'}
        onCancel={() => setEditTarget(null)}
        okText="保存修改"
        cancelText="取消"
        confirmLoading={updateMutation.isPending}
        okButtonProps={{ disabled: !editName.trim() || !editTag.trim() }}
        onOk={() => updateMutation.mutate()}
      >
        <div className="space-y-3 pt-1 text-xs">
          <div className="space-y-1">
            <div className="text-muted-foreground">显示名称</div>
            <AntInput value={editName} onChange={e => setEditName(e.target.value)} placeholder="例如：美国住宅落地 01" />
          </div>
          <div className="space-y-1">
            <div className="text-muted-foreground">默认出站标签 (tag)</div>
            <AntInput value={editTag} onChange={e => setEditTag(e.target.value)} placeholder="us-home-01" />
          </div>
          <div className="space-y-1">
            <div className="text-muted-foreground">备注（可选）</div>
            <AntInput value={editRemark} onChange={e => setEditRemark(e.target.value)} placeholder="记录供应商/到期日/用途" />
          </div>
        </div>
      </Modal>
    </section>
  )
}
