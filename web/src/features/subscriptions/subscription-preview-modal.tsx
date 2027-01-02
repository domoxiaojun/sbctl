import { useEffect, useMemo, useRef, useState } from 'react'
import { useMutation } from '@tanstack/react-query'
import { Alert, Button as AntButton, Input as AntInput, Modal, Select, Space, Switch, Tag } from 'antd'
import { Check, Copy, FileCode2, Filter, LoaderCircle, RefreshCw } from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Schema, User } from '@/api/types'
import { useCopyFeedback } from '@/shared/hooks/use-copy-feedback'
import { generateIdempotencyKey } from '@/shared/lib/format'

type SubFormat = NonNullable<Schema['SubscriptionPreviewInput']['format']>
type StackOption = '' | NonNullable<Schema['SubscriptionPreviewInput']['stack']>

const FORMAT_OPTIONS: { value: SubFormat; label: string }[] = [
  { value: 'clash.yaml', label: 'Clash & Mihomo 完整配置 (clash.yaml)' },
  { value: 'sing-box-profile.json', label: 'sing-box 完整配置 (sing-box-profile.json)' },
  { value: 'surge-profile.conf', label: 'Surge 完整配置 (surge-profile.conf)' },
  { value: 'v2ray.txt', label: 'V2Ray / Shadowrocket URI (v2ray.txt)' },
  { value: 'mihomo.yaml', label: 'Mihomo 纯节点列表 (mihomo.yaml)' },
  { value: 'proxies.yaml', label: 'Sub-Store Proxies (proxies.yaml)' },
  { value: 'sing-box.json', label: 'sing-box 纯出站片段 (sing-box.json)' },
  { value: 'surge.conf', label: 'Surge Proxy List (surge.conf)' },
]

const PROTOCOL_OPTIONS = [
  { value: 'anytls', label: 'AnyTLS' },
  { value: 'tuic', label: 'TUIC' },
  { value: 'vless', label: 'VLESS' },
  { value: 'vmess', label: 'VMess' },
  { value: 'trojan', label: 'Trojan' },
  { value: 'hysteria2', label: 'Hysteria2' },
  { value: 'shadowsocks', label: 'Shadowsocks' },
]

const STACK_OPTIONS: { value: StackOption; label: string }[] = [
  { value: '', label: '全部协议栈' },
  { value: 'ipv4', label: '仅 IPv4' },
  { value: 'ipv6', label: '仅 IPv6' },
]

function baseUrlForFormat(links: Schema['SubscriptionLink'] | null, format: string): string {
  if (!links) return ''
  switch (format) {
    case 'clash.yaml': return links.clash_url || (links.adaptive_url ? `${links.adaptive_url}/clash.yaml` : '')
    case 'sing-box-profile.json': return links.singbox_profile_url || (links.adaptive_url ? `${links.adaptive_url}/sing-box-profile.json` : '')
    case 'surge-profile.conf': return links.surge_profile_url || (links.adaptive_url ? `${links.adaptive_url}/surge-profile.conf` : '')
    case 'mihomo.yaml': return links.mihomo_url || ''
    case 'proxies.yaml': return links.proxies_url || ''
    case 'sing-box.json': return links.singbox_url || ''
    case 'surge.conf': return links.url || ''
    case 'v2ray.txt': return links.v2ray_url || ''
    default: return ''
  }
}

function SubscriptionPreviewBody({
  user,
  links,
}: {
  user: User
  links: Schema['SubscriptionLink'] | null
}) {
  const [format, setFormat] = useState<SubFormat>('clash.yaml')
  const [region, setRegion] = useState('')
  const [protocols, setProtocols] = useState<string[]>([])
  const [stack, setStack] = useState<StackOption>('')
  const [keyword, setKeyword] = useState('')
  const [redact, setRedact] = useState(true)
  const [latestData, setLatestData] = useState<Schema['SubscriptionPreview'] | null>(null)
  const reqSeqRef = useRef(0)
  const mountedRef = useRef(true)
  const { copied: copiedUrl, copy: copyUrl } = useCopyFeedback()
  const { copied: copiedContent, copy: copyContent } = useCopyFeedback()

  const preview = useMutation({
    gcTime: 0,
    mutationFn: async (vars: { payload: Schema['SubscriptionPreviewInput']; seq: number }) => {
      const result = await api.previewSubscription(user.id, vars.payload, generateIdempotencyKey())
      return { result, seq: vars.seq }
    },
    onSuccess: ({ result, seq }) => {
      if (seq !== reqSeqRef.current || !mountedRef.current) return
      setLatestData(result)
    },
  })

  const buildPayload = (override?: Partial<Schema['SubscriptionPreviewInput']>): Schema['SubscriptionPreviewInput'] => ({
    format,
    ...(region.trim() ? { region: region.trim() } : {}),
    ...(protocols.length ? { protocol: protocols.join(',') } : {}),
    ...(stack ? { stack } : {}),
    ...(keyword.trim() ? { q: keyword.trim() } : {}),
    redact,
    ...override,
  })

  const runPreview = (payload: Schema['SubscriptionPreviewInput']) => {
    const seq = ++reqSeqRef.current
    preview.mutate({ payload, seq })
  }

  useEffect(() => {
    mountedRef.current = true
    runPreview({ format: 'clash.yaml', redact: true })
    return () => {
      mountedRef.current = false
      preview.reset()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [user.id])

  const data = latestData
  const subUrl = useMemo(() => {
    const base = baseUrlForFormat(links, data?.format ?? format)
    if (!base) return ''
    return `${base}${data?.query_string ?? ''}`
  }, [links, data?.format, data?.query_string, format])

  const triggerPreview = () => runPreview(buildPayload())

  return (
    <div className="space-y-4 pt-2">
        <div className="grid gap-3 md:grid-cols-2">
          <div className="space-y-1">
            <label className="text-xs font-medium text-muted-foreground">目标客户端格式</label>
            <Select
              className="w-full"
              aria-label="预览订阅格式"
              value={format}
              onChange={v => {
                const next = v as SubFormat
                setFormat(next)
                runPreview(buildPayload({ format: next }))
              }}
              options={FORMAT_OPTIONS}
            />
          </div>
          <div className="space-y-1">
            <label className="text-xs font-medium text-muted-foreground">协议栈筛选</label>
            <Select
              className="w-full"
              aria-label="协议栈筛选"
              value={stack}
              onChange={v => {
                const next = v as StackOption
                setStack(next)
                runPreview(buildPayload({ stack: next || undefined }))
              }}
              options={STACK_OPTIONS}
            />
          </div>
        </div>

        <div className="rounded-lg border bg-muted/20 p-3 space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="inline-flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
              <Filter size={13} />子订阅无状态筛选条件（追加 URL 参数即可分发按地区 / 协议切分的子订阅）
            </span>
            <label className="inline-flex cursor-pointer items-center gap-1.5 text-xs text-muted-foreground">
              <Switch
                size="small"
                checked={redact}
                onChange={checked => {
                  setRedact(checked)
                  runPreview(buildPayload({ redact: checked }))
                }}
              />
              <span>脱敏密码与 UUID</span>
            </label>
          </div>
          <div className="grid gap-2.5 sm:grid-cols-3">
            <AntInput
              size="small"
              aria-label="按地区代码筛选"
              placeholder={data?.regions?.length ? `可选地区：${data.regions.join(',')}` : '地区代码，如 hk,jp'}
              value={region}
              onChange={e => setRegion(e.target.value)}
              allowClear
            />
            <Select
              size="small"
              mode="multiple"
              maxTagCount="responsive"
              aria-label="按协议筛选"
              placeholder="筛选协议（可多选）"
              value={protocols}
              onChange={setProtocols}
              options={PROTOCOL_OPTIONS}
              allowClear
            />
            <AntInput
              size="small"
              aria-label="关键词筛选"
              placeholder="节点名关键词，如 香港"
              value={keyword}
              onChange={e => setKeyword(e.target.value)}
              allowClear
            />
          </div>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <Space size={6} wrap>
              <AntButton size="small" type="primary" icon={<RefreshCw size={12} />} loading={preview.isPending} onClick={triggerPreview}>
                生成预览与子订阅链接
              </AntButton>
              {(region || protocols.length > 0 || stack || keyword) && (
                <AntButton
                  size="small"
                  onClick={() => {
                    setRegion('')
                    setProtocols([])
                    setStack('')
                    setKeyword('')
                    runPreview({ format, redact })
                  }}
                >
                  重置筛选
                </AntButton>
              )}
            </Space>
            {data && (
              <Space size={6} wrap>
                <Tag color={data.syntax_ok ? 'success' : 'warning'} className="m-0">
                  {data.syntax_ok ? '语法校验通过' : '当前筛选无匹配节点'}
                </Tag>
                <Tag className="m-0 tabular-nums">
                  匹配 {data.node_count} / {data.total_node_count} 条入口
                </Tag>
                {data.redacted && <Tag color="blue" className="m-0">已脱敏</Tag>}
              </Space>
            )}
          </div>
        </div>

        {subUrl && (
          <div className="rounded-lg border bg-card px-3 py-2.5 space-y-1.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs font-medium text-muted-foreground">
                {data?.query_string ? '当前筛选对应的子订阅 URL（直接发给客户端即可）' : '对应格式的订阅 URL'}
              </span>
              <AntButton
                size="small"
                icon={copiedUrl ? <Check size={12} /> : <Copy size={12} />}
                onClick={() => copyUrl(subUrl, '已复制子订阅链接')}
              >
                {copiedUrl ? '已复制链接' : '复制子订阅链接'}
              </AntButton>
            </div>
            <code className="block break-all text-xs text-foreground">{subUrl}</code>
          </div>
        )}

        {preview.error && <Alert type="error" showIcon title={preview.error.message} />}

        {preview.isPending && !data ? (
          <div className="flex items-center gap-2 py-8 justify-center text-sm text-muted-foreground">
            <LoaderCircle size={16} className="animate-spin" />
            <span>正在渲染并校验订阅内容…</span>
          </div>
        ) : data && (
          <div className="space-y-2">
            <div className="flex items-center justify-between gap-2">
              <span className="text-xs text-muted-foreground">渲染结果（{data.format}）</span>
              <AntButton
                size="small"
                icon={copiedContent ? <Check size={12} /> : <Copy size={12} />}
                onClick={() => copyContent(data.content, '已复制预览配置内容')}
              >
                {copiedContent ? '已复制内容' : '复制配置文本'}
              </AntButton>
            </div>
            <pre
              aria-label="订阅预览内容"
              className="max-h-[380px] overflow-auto rounded-lg border bg-muted/20 p-3 font-mono text-xs leading-5 whitespace-pre-wrap break-all"
            >
              {data.content}
            </pre>
          </div>
        )}
      </div>
  )
}

export function SubscriptionPreviewModal({
  open,
  onClose,
  user,
  links,
}: {
  open: boolean
  onClose: () => void
  user: User
  links: Schema['SubscriptionLink'] | null
}) {
  return (
    <Modal
      open={open}
      onCancel={onClose}
      footer={null}
      destroyOnHidden
      width={860}
      title={
        <div className="flex items-center gap-2">
          <FileCode2 size={16} className="text-primary" />
          <span>在线订阅预览与子订阅筛选 · {user.display_name}</span>
        </div>
      }
    >
      {open && <SubscriptionPreviewBody key={user.id} user={user} links={links} />}
    </Modal>
  )
}
