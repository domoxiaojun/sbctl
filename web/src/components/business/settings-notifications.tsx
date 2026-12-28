import { useState } from 'react'
import { Alert, Button, Checkbox, Input as AntInput, Segmented, Select, Space, Switch, Tag } from 'antd'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { CalendarClock, Send } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { Label } from '@/components/ui/label'
import { DataState, StaleErrorBanner } from '@/components/business/common'
import { SettingsHeader } from '@/components/business/settings-system'
import { formatTime } from '@/lib/format'
import { toast } from '@/lib/toast'

type RulePreset = NonNullable<Schema['NotificationSettings']['subscription_rule_preset']>
type NodeOrder = NonNullable<Schema['NotificationSettings']['subscription_node_order']>

const DEFAULT_EVENTS: Schema['NotificationEventPreferences'] = {
  alerts: true,
  failover: true,
  backups: true,
  upgrades: true,
  digest: false,
}

const HOUR_OPTIONS = Array.from({ length: 24 }, (_, h) => ({
  value: h,
  label: `${String(h).padStart(2, '0')}:00`,
}))

const RULE_PRESET_DESCS: Record<RulePreset, string> = {
  balanced: '推荐默认：局域网 / 本地域名 / 中国大陆 IP 直连，其余流量走自动测速与节点选择策略组，内置防 DNS 污染配置。',
  global: '全局代理：所有非私有流量均经代理策略组转发，适合需要完全走海外出口的场景。',
  minimal: '极简模式：仅私有网段（RFC1918 / 回环）直连，其余流量统一代理，配置最精简、兼容老旧客户端。',
}

function NotificationSettingsEditor({ data }: { data: Schema['NotificationSettings'] }) {
  const client = useQueryClient()
  const [enabled, setEnabled] = useState(data.enabled)
  const [format, setFormat] = useState<Schema['NotificationSettings']['format']>(data.format)
  const [botTokenInput, setBotTokenInput] = useState('')
  const [urlInput, setUrlInput] = useState('')
  const [clearUrl, setClearUrl] = useState(false)
  const [chatId, setChatId] = useState(data.chat_id)
  const [secretInput, setSecretInput] = useState('')
  const [clearSecret, setClearSecret] = useState(false)
  const [events, setEvents] = useState<Schema['NotificationEventPreferences']>(data.notify_events ?? DEFAULT_EVENTS)
  const [digestHour, setDigestHour] = useState<number>(data.digest_hour ?? 9)
  const [telegramBotEnabled, setTelegramBotEnabled] = useState<boolean>(data.telegram_bot_enabled ?? false)
  const [naming, setNaming] = useState<Schema['NotificationSettings']['subscription_naming']>(data.subscription_naming)
  const [rulePreset, setRulePreset] = useState<RulePreset>(data.subscription_rule_preset ?? 'balanced')
  const [nodeOrder, setNodeOrder] = useState<NodeOrder>(data.subscription_node_order ?? 'default')
  const [customRules, setCustomRules] = useState(data.subscription_custom_rules ?? '')
  const [saveNotice, setSaveNotice] = useState('')
  const [testResult, setTestResult] = useState<Schema['NotificationTestResult'] | null>(null)

  const saveMutation = useMutation({
    mutationFn: () => api.saveNotificationSettings({
      enabled,
      format,
      ...(clearUrl ? { clear_url: true } : urlInput.trim() ? { url: urlInput.trim() } : botTokenInput.trim() ? { bot_token: botTokenInput.trim() } : {}),
      chat_id: chatId.trim(),
      ...(clearSecret ? { clear_secret: true } : secretInput ? { secret: secretInput } : {}),
      notify_events: events,
      digest_hour: digestHour,
      telegram_bot_enabled: telegramBotEnabled,
      subscription_naming: naming,
      subscription_rule_preset: rulePreset,
      subscription_node_order: nodeOrder,
      subscription_custom_rules: customRules,
    }, crypto.randomUUID()),
    onSuccess: async saved => {
      setBotTokenInput('')
      setUrlInput('')
      setClearUrl(false)
      setSecretInput('')
      setClearSecret(false)
      setEnabled(saved.enabled)
      setFormat(saved.format)
      setChatId(saved.chat_id)
      setEvents(saved.notify_events ?? DEFAULT_EVENTS)
      setDigestHour(saved.digest_hour ?? 9)
      setTelegramBotEnabled(saved.telegram_bot_enabled ?? false)
      setNaming(saved.subscription_naming)
      setRulePreset(saved.subscription_rule_preset ?? 'balanced')
      setNodeOrder(saved.subscription_node_order ?? 'default')
      setCustomRules(saved.subscription_custom_rules ?? '')
      setSaveNotice('设置已保存；若更改了订阅节点命名、排序或分流策略，活跃用户订阅已在后台自动刷新。')
      toast.success('通知与订阅设置已保存')
      setTestResult(null)
      await Promise.all([
        client.invalidateQueries({ queryKey: ['notification-settings'] }),
        client.invalidateQueries({ queryKey: ['system-health'] }),
      ])
    },
  })

  const testMutation = useMutation({
    mutationFn: () => api.testNotificationSettings(crypto.randomUUID()),
    onSuccess: res => {
      setTestResult(res)
      if (res.delivered) toast.success(res.message)
      else toast.warning(res.message)
    },
  })

  const digestMutation = useMutation({
    mutationFn: () => api.sendNotificationDigest(crypto.randomUUID()),
    onSuccess: async res => {
      setTestResult(res)
      if (res.delivered) toast.success(`每日运维简报已推送：${res.message}`)
      else toast.warning(res.message)
      await client.invalidateQueries({ queryKey: ['notification-settings'] })
    },
  })

  const urlPlaceholder = format === 'telegram'
    ? 'https://api.telegram.org/bot<TOKEN>/sendMessage'
    : format === 'bark'
      ? 'https://api.day.app/<YOUR_KEY>/'
      : format === 'slack'
        ? 'https://hooks.slack.com/services/...'
        : 'https://example.com/webhook/sbctl'

  const sourceLabel = data.source === 'panel' ? '控制台加密保存' : data.source === 'config' ? '来自配置文件' : '尚未配置'
  const busy = saveMutation.isPending || testMutation.isPending || digestMutation.isPending
  const canTest = data.enabled && data.has_url && !urlInput.trim() && !botTokenInput.trim() && !clearUrl
  const subSettingsChanged = naming !== data.subscription_naming || rulePreset !== (data.subscription_rule_preset ?? 'balanced') || nodeOrder !== (data.subscription_node_order ?? 'default') || customRules.trim() !== (data.subscription_custom_rules ?? '').trim()
  const appendCustomSnippet = (snippet: string) => {
    setSaveNotice('')
    setCustomRules(prev => {
      const base = prev.trim()
      return base ? `${base}\n${snippet}` : snippet
    })
  }
  const customRuleCount = customRules.split('\n').map(l => l.trim()).filter(l => l && !l.startsWith('#')).length

  return <div className="grid items-stretch gap-5 xl:grid-cols-2">
    <section className="panel flex flex-col" aria-label="告警推送通道">
      <SettingsHeader
        title="告警推送通道"
        description="节点离线、证书临期、入口不可达等告警实时推送，凭据均加密存储。"
        action={<Tag color={data.enabled ? 'success' : 'default'} className="!m-0 whitespace-nowrap">{data.enabled ? '已开启' : '未开启'} · {sourceLabel}</Tag>}
      />
      <form className="flex-1 space-y-4 p-5 sm:p-6" onSubmit={e => { e.preventDefault(); setSaveNotice(''); saveMutation.mutate() }}>
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border bg-muted/20 px-3.5 py-2.5">
          <div>
            <div className="text-sm font-medium">启用告警推送</div>
            <p className="text-xs text-muted-foreground">关闭后暂停发送告警，但保留已填写的推送地址配置。</p>
          </div>
          <Switch aria-label="启用告警推送" checked={enabled} disabled={busy} onChange={checked => { setEnabled(checked); setSaveNotice('') }} />
        </div>

        <div className="field">
          <Label>通知格式</Label>
          <Segmented
            block
            disabled={busy}
            value={format}
            onChange={v => { setFormat(v as Schema['NotificationSettings']['format']); setSaveNotice('') }}
            options={[
              { label: 'Telegram', value: 'telegram' },
              { label: 'Bark', value: 'bark' },
              { label: 'Slack', value: 'slack' },
              { label: 'JSON Webhook', value: 'json' },
            ]}
          />
        </div>

        {format === 'telegram' && (
          <div className="field">
            <Label htmlFor="notif-tg-token">Telegram Bot Token <span className="font-normal text-muted-foreground">推荐直接粘贴</span></Label>
            <AntInput.Password
              id="notif-tg-token"
              autoComplete="off"
              disabled={busy || clearUrl}
              placeholder={data.has_url && !clearUrl ? '已加密保存（留空保持不变；输入新 Token 自动更新地址）' : '从 @BotFather 获取，例如：123456789:AAH...'}
              value={botTokenInput}
              onChange={e => { setBotTokenInput(e.target.value); setUrlInput(''); setSaveNotice('') }}
            />
          </div>
        )}

        <div className="field">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <Label htmlFor="notif-url">HTTPS 接收地址 {format === 'telegram' && <span className="font-normal text-muted-foreground">可选 · 自建反代用</span>}</Label>
            {data.has_url && !clearUrl && (
              <Space size={6}>
                <code className="text-xs text-muted-foreground">{data.url_masked}</code>
                <Button size="small" type="link" danger disabled={busy} onClick={() => { setClearUrl(true); setEnabled(false); setUrlInput(''); setBotTokenInput('') }}>清空地址</Button>
              </Space>
            )}
            {clearUrl && <Button size="small" type="link" disabled={busy} onClick={() => setClearUrl(false)}>撤销清空</Button>}
          </div>
          <AntInput
            id="notif-url"
            type="url"
            autoComplete="off"
            disabled={busy || clearUrl}
            placeholder={data.has_url && !clearUrl ? '留空保持已保存地址；输入新 HTTPS 地址以替换' : urlPlaceholder}
            value={urlInput}
            onChange={e => { setUrlInput(e.target.value); if (e.target.value.trim()) setBotTokenInput(''); setSaveNotice('') }}
          />
          {format === 'telegram' && <p className="text-xs text-muted-foreground">填入上方 Bot Token 后此处可留空；如需走自建 Telegram 反代再填完整 <code>https://.../bot&lt;TOKEN&gt;/sendMessage</code>。</p>}
        </div>

        {format === 'telegram' && (
          <div className="field">
            <Label htmlFor="notif-chat-id">Telegram Chat ID</Label>
            <AntInput
              id="notif-chat-id"
              autoComplete="off"
              disabled={busy}
              placeholder="例如：123456789 或群组 -1001234567890"
              value={chatId}
              onChange={e => { setChatId(e.target.value); setSaveNotice('') }}
            />
          </div>
        )}

        {format === 'telegram' && (
          <div className="rounded-lg border bg-muted/15 p-3.5 space-y-2">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div>
                <div className="text-xs font-medium text-foreground">Telegram 双向运维机器人（长轮询）</div>
                <p className="text-[11px] text-muted-foreground">免开放任何公网端口，严格仅响应上方已绑定的 Chat ID 指令。</p>
              </div>
              <Switch
                size="small"
                aria-label="启用 Telegram 双向运维机器人"
                checked={telegramBotEnabled}
                disabled={busy || !enabled}
                onChange={checked => { setTelegramBotEnabled(checked); setSaveNotice('') }}
              />
            </div>
            <div className="flex flex-wrap gap-1.5 pt-0.5 text-[11px]">
              {['/status', '/nodes', '/users', '/alerts', '/ackall', '/probe', '/backup', '/ip <地址>'].map(c => (
                <Tag key={c} className="!m-0 font-mono text-[10px]">{c}</Tag>
              ))}
            </div>
          </div>
        )}

        <div className="rounded-lg border bg-muted/15 p-3.5 space-y-2.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-xs font-medium text-foreground">推送事件与每日运维简报</span>
            {data.last_digest_at && <span className="text-[11px] text-muted-foreground">上次简报：{formatTime(data.last_digest_at, true)}</span>}
          </div>
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-2 text-xs">
            <Checkbox checked={events.alerts} disabled={busy} onChange={e => { setEvents(prev => ({ ...prev, alerts: e.target.checked })); setSaveNotice('') }}>故障告警与恢复（含详情）</Checkbox>
            <Checkbox checked={events.failover} disabled={busy} onChange={e => { setEvents(prev => ({ ...prev, failover: e.target.checked })); setSaveNotice('') }}>故障节点自动摘除与自愈</Checkbox>
            <Checkbox checked={events.upgrades} disabled={busy} onChange={e => { setEvents(prev => ({ ...prev, upgrades: e.target.checked })); setSaveNotice('') }}>新版本雷达提醒与升级回执</Checkbox>
            <Checkbox checked={events.backups} disabled={busy} onChange={e => { setEvents(prev => ({ ...prev, backups: e.target.checked })); setSaveNotice('') }}>异地容灾备份完成通知</Checkbox>
          </div>
          <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-2.5 text-xs">
            <Checkbox checked={events.digest} disabled={busy} onChange={e => { setEvents(prev => ({ ...prev, digest: e.target.checked })); setSaveNotice('') }}>
              每日定时发送舰队运维简报（Asia/Shanghai）
            </Checkbox>
            <Select
              size="small"
              className="w-24"
              aria-label="每日简报推送时间"
              disabled={busy || !events.digest}
              value={digestHour}
              onChange={v => { setDigestHour(v); setSaveNotice('') }}
              options={HOUR_OPTIONS}
            />
          </div>
        </div>

        <div className="field">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <Label htmlFor="notif-secret">HMAC-SHA256 签名密钥 <span className="font-normal text-muted-foreground">可选</span></Label>
            {data.has_secret && !clearSecret && (
              <Space size={6}>
                <Tag className="!m-0">已设置密钥</Tag>
                <Button size="small" type="link" danger disabled={busy} onClick={() => { setClearSecret(true); setSecretInput('') }}>清除</Button>
              </Space>
            )}
            {clearSecret && <Button size="small" type="link" disabled={busy} onClick={() => setClearSecret(false)}>撤销清除</Button>}
          </div>
          <AntInput.Password
            id="notif-secret"
            autoComplete="new-password"
            disabled={busy || clearSecret}
            placeholder={data.has_secret && !clearSecret ? '留空保持已保存密钥' : '可选，发送时附加 X-Sbctl-Signature 请求头'}
            value={secretInput}
            onChange={e => { setSecretInput(e.target.value); setSaveNotice('') }}
          />
        </div>

        {saveMutation.error && <Alert type="error" showIcon title={saveMutation.error.message} />}
        {saveNotice && <Alert type="success" role="status" showIcon title={saveNotice} />}
        {(testMutation.error || digestMutation.error) && <Alert type="error" showIcon title={(testMutation.error ?? digestMutation.error)?.message} />}
        {testResult && <Alert type={testResult.delivered ? 'success' : 'warning'} role="status" showIcon title={testResult.message} />}

        <Space wrap>
          <Button htmlType="submit" type="primary" loading={saveMutation.isPending} disabled={busy}>保存配置</Button>
          <Button
            icon={<Send size={14} />}
            loading={testMutation.isPending}
            disabled={busy || !canTest}
            title={!canTest ? '请先启用并保存配置后再发送测试通知' : undefined}
            onClick={() => { setTestResult(null); testMutation.reset(); testMutation.mutate() }}
          >发送测试通知</Button>
          <Button
            icon={<CalendarClock size={14} />}
            loading={digestMutation.isPending}
            disabled={busy || !canTest}
            title={!canTest ? '请先启用并保存配置后再推送简报' : undefined}
            onClick={() => { setTestResult(null); digestMutation.reset(); digestMutation.mutate() }}
          >立即推送运维简报</Button>
        </Space>
      </form>
    </section>

    <section className="panel flex flex-col" aria-label="订阅节点命名方式">
      <SettingsHeader
        title="订阅交付与分流策略"
        description="控制订阅节点命名与完整配置（clash.yaml / sing-box）分流规则。"
      />
      <div className="flex-1 space-y-5 p-5 sm:p-6">
        <div className="space-y-2.5">
          <Label>订阅节点命名方式</Label>
          <Segmented
            block
            disabled={busy}
            value={naming}
            onChange={v => { setNaming(v as Schema['NotificationSettings']['subscription_naming']); setSaveNotice('') }}
            options={[
              { label: '按节点 ID（兼容默认）', value: 'node_id' },
              { label: '按友好节点名称', value: 'node_name' },
            ]}
          />
          <div className="rounded-lg border bg-muted/20 p-3 space-y-2 text-xs">
            <div className="font-medium text-foreground">客户端显示效果预览</div>
            <Space wrap size={[8, 8]}>
              <Tag color="blue" className="!m-0">{naming === 'node_name' ? '香港 01 · AnyTLS' : 'node_hk-ANYTLS'}</Tag>
              <Tag color="cyan" className="!m-0">{naming === 'node_name' ? '东京 02 · VLESS-IPv4' : 'node_jp-VLESS-IPv4'}</Tag>
              <Tag color="geekblue" className="!m-0">{naming === 'node_name' ? '东京 02 · VLESS-IPv6' : 'node_jp-VLESS-IPv6'}</Tag>
            </Space>
          </div>
        </div>

        <div className="space-y-2.5 border-t pt-4">
          <Label>订阅节点排序</Label>
          <Segmented
            block
            aria-label="订阅节点排序"
            disabled={busy}
            value={nodeOrder}
            onChange={v => { setNodeOrder(v as NodeOrder); setSaveNotice('') }}
            options={[
              { label: '默认顺序', value: 'default' },
              { label: '按地区分组', value: 'region' },
              { label: '按实时延迟优先', value: 'latency' },
            ]}
          />
          <p className="text-xs text-muted-foreground">影响客户端订阅节点顺序，自助门户同步展示每台节点的参考延迟（ms）。</p>
        </div>

        <div className="space-y-2.5 border-t pt-4">
          <Label>完整订阅分流策略（Clash / Mihomo &amp; sing-box 完整配置）</Label>
          <Segmented
            block
            aria-label="完整订阅分流策略"
            disabled={busy}
            value={rulePreset}
            onChange={v => { setRulePreset(v as RulePreset); setSaveNotice('') }}
            options={[
              { label: '均衡分流（推荐）', value: 'balanced' },
              { label: '全局代理', value: 'global' },
              { label: '极简模式', value: 'minimal' },
            ]}
          />
          <p className="rounded-lg border bg-muted/20 p-3 text-xs leading-5 text-muted-foreground">
            {RULE_PRESET_DESCS[rulePreset]}
          </p>
        </div>

        <div className="space-y-2.5 border-t pt-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <Label htmlFor="sub-custom-rules">自定义分流规则模板 <span className="font-normal text-muted-foreground">（优先匹配 · 同步生效于 Clash &amp; sing-box）</span></Label>
            <Tag className="!m-0 tabular-nums">{customRuleCount} 条规则</Tag>
          </div>
          <Space wrap size={6}>
            <Button size="small" disabled={busy} onClick={() => appendCustomSnippet('# AI 服务走代理\nDOMAIN-SUFFIX,openai.com,PROXY\nDOMAIN-SUFFIX,chatgpt.com,PROXY\nDOMAIN-SUFFIX,claude.ai,PROXY\nDOMAIN-SUFFIX,anthropic.com,PROXY')}>+ AI 服务走代理</Button>
            <Button size="small" disabled={busy} onClick={() => appendCustomSnippet('# 流媒体走代理\nDOMAIN-SUFFIX,netflix.com,PROXY\nDOMAIN-SUFFIX,youtube.com,PROXY')}>+ 流媒体走代理</Button>
            <Button size="small" disabled={busy} onClick={() => appendCustomSnippet('# 内网域名直连\nDOMAIN-SUFFIX,internal,DIRECT')}>+ 内网直连</Button>
            <Button size="small" disabled={busy} onClick={() => appendCustomSnippet('# 拦截广告追踪\nDOMAIN-KEYWORD,adservice,REJECT')}>+ 广告拦截</Button>
          </Space>
          <AntInput.TextArea
            id="sub-custom-rules"
            aria-label="自定义分流规则模板"
            rows={4}
            disabled={busy}
            className="font-mono text-xs"
            placeholder={'每行一条规则（# 开头为注释），支持 DOMAIN / DOMAIN-SUFFIX / DOMAIN-KEYWORD / IP-CIDR / GEOIP\n例如：DOMAIN-SUFFIX,openai.com,PROXY'}
            value={customRules}
            onChange={e => { setCustomRules(e.target.value); setSaveNotice('') }}
          />
        </div>

        <p className="text-xs leading-5 text-muted-foreground">
          更改并保存后，系统将自动重新生成所有活跃用户的完整配置（<code>clash.yaml</code> / <code>sing-box-profile.json</code>）与节点列表订阅文件。
        </p>

        <Button type="primary" loading={saveMutation.isPending} disabled={busy || !subSettingsChanged} onClick={() => { setSaveNotice(''); saveMutation.mutate() }}>
          应用订阅命名方式
        </Button>
        {data.updated_at && <p className="text-xs text-muted-foreground">最近保存：{formatTime(data.updated_at, true)}</p>}
      </div>
    </section>
  </div>
}

export function NotificationSettingsPanel() {
  const query = useQuery({ queryKey: ['notification-settings'], queryFn: ({ signal }) => api.notificationSettings(signal) })
  if (!query.data) return <section className="panel"><DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} /></section>
  return <>
    {query.error && <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />}
    <NotificationSettingsEditor data={query.data} />
  </>
}
