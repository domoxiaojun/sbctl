import { useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Button, Input, InputNumber, Select, Space, Switch, Tag } from 'antd'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { DataState } from '@/components/business/common'
import { SettingsHeader } from '@/components/business/settings-system'
import { IPGeoBadge } from '@/components/business/ip-geo-badge'
import { IconDownload, IconGlobe, IconRefresh, IconSave, IconSearch } from '@/components/ui/icons'
import { geoLoadLabel, geoPrecisionLabel } from '@/lib/ip-geo'
import { formatBytes, formatTime, generateIdempotencyKey } from '@/lib/format'
import { useI18n } from '@/lib/i18n'
import { toast } from '@/lib/toast'

const statusTone: Record<Schema['IPGeolocationStatus']['world'], 'ok' | 'idle' | 'error' | 'warn'> = {
  ready: 'ok',
  not_configured: 'idle',
  unavailable: 'error',
  unsupported: 'warn',
}

type PresetKey = Schema['IPGeoUpdaterConfig']['preset']
type MaxMindEdition = Schema['IPGeoUpdaterConfig']['maxmind_edition']

interface PresetMeta {
  value: PresetKey
  title: string
  badges: Array<{ label: string; color?: string }>
  stack: string
  features: string
  diff: string
  bestFor: string
  cadence: string
}

const PRESET_OPTIONS: PresetMeta[] = [
  {
    value: 'high_precision_bundle',
    title: '四库融合（默认推荐）',
    badges: [
      { label: '推荐', color: 'cyan' },
      { label: '免 Key' },
    ],
    stack: 'GeoLite2-City + GeoLite2-ASN + QQWry + GeoCN',
    features: '国内 IPv4/IPv6 自动字段级融合 GeoCN（省市区县 / 宽带基站）与 QQWry（日更 / 云厂商与机房）；海外采用 GeoLite2 中文城市 + ASN。',
    diff: '与 DB-IP 相比，海外更新更频繁（每周多次）、中文地名更完整、总下载更轻（约 108 MB），综合准确率与零配置体验最均衡。',
    bestFor: '绝大多数自建集群默认首选，开箱即获国内区县级 + 全球主流城市高精度。',
    cadence: '高频更新 · ~108 MB',
  },
  {
    value: 'dbip_high_precision',
    title: 'DB-IP 海外增强 + 国内双库融合',
    badges: [
      { label: '海外细分', color: 'geekblue' },
      { label: '免 Key' },
    ],
    stack: 'DB-IP City Lite + GeoLite2-ASN + QQWry + GeoCN',
    features: '国内段同样启用 GeoCN + QQWry 字段级融合；海外城市库替换为 DB-IP City Lite（约 119 MB）。',
    diff: '与默认方案的差异仅在海外库：DB-IP 对欧美/东南亚部分长尾小城市划分有时更细，但按月更新、体积更大，部分海外城市无中文译名。',
    bestFor: '需要重点细分海外二三线小城市来源，或希望与 GeoLite2 交叉对比海外归属时使用。',
    cadence: '按月更新 · ~179 MB',
  },
  {
    value: 'maxmind_official',
    title: 'MaxMind 官方直连源',
    badges: [
      { label: '商业最高精度', color: 'blue' },
      { label: '需凭据' },
    ],
    stack: 'MaxMind 官方 GeoIP2 / GeoLite2 + QQWry + GeoCN',
    features: '凭自有 Account ID 与 License Key 直连 download.maxmind.com 下载官方归档，国内段自动继续搭配 GeoCN + QQWry 融合。',
    diff: '与免 Key 方案不同：可接入付费 GeoIP2-City / Enterprise 商业库，海外城市与 ISP 准确度显著高于全部免费库，且不依赖第三方镜像。',
    bestFor: '已购买 MaxMind GeoIP2 商业授权追求全球极限精度，或需官方直连合规源的场景。',
    cadence: '官方周更 · 需账号 Key',
  },
  {
    value: 'custom_urls',
    title: '自定义 HTTPS 直链',
    badges: [
      { label: '完全自控', color: 'purple' },
      { label: '支持鉴权头' },
    ],
    stack: '4 槽位独立配置（.mmdb / .xdb / .ipdb / .gz / .tar.gz）',
    features: '每个槽位按需填写自有 HTTPS 链接并支持统一 Authorization 鉴权头；国内双槽位加载后同样自动启用字段级融合。',
    diff: '完全脱离内置公共源，可接入 IPIP.net / IPinfo / 商业纯真 / 埃文等付费库，或指向内网同步镜像站，填哪个槽位更新哪个槽位。',
    bestFor: '已有第三方商业 IP 库订阅，或主控服务器不便直连 GitHub / jsDelivr 需走私有镜像时使用。',
    cadence: '随自定义源 · 自主可控',
  },
]

const EDITION_OPTIONS: Array<{ value: MaxMindEdition; label: string }> = [
  { value: 'geoip2_enterprise', label: 'GeoIP2-Enterprise（商业旗舰单库：最高海外城市精度 + ISP/ASN/连接类型）' },
  { value: 'geoip2_city', label: 'GeoIP2-City + GeoIP2-ISP（商业双库：付费高精度海外城市 + 运营商）' },
  { value: 'geolite2', label: 'GeoLite2-City + GeoLite2-ASN（官方免费直连：无第三方镜像依赖）' },
]

export function IpGeoSettingsCard() {
  const { m } = useI18n()
  const client = useQueryClient()
  const query = useQuery({
    queryKey: ['ip-geo-settings'],
    queryFn: ({ signal }) => api.ipGeoSettings(signal),
  })
  const [ipInput, setIpInput] = useState('')
  const [lookupResult, setLookupResult] = useState<Schema['IPGeoLookupResult'] | null>(null)
  const [lastUpdateResults, setLastUpdateResults] = useState<Schema['IPGeoUpdateSlotResult'][] | null>(null)

  const [draft, setDraft] = useState<{
    preset?: PresetKey
    maxmind_edition?: MaxMindEdition
    maxmind_account_id?: string
    maxmind_license_key?: string
    clear_maxmind_key?: boolean
    world_url?: string
    asn_url?: string
    china_ipv4_url?: string
    china_ipv6_url?: string
    auth_header?: string
    clear_auth_header?: boolean
    auto_update?: boolean
    update_interval_days?: number | null
  }>({})

  const invalidateGeoConsumers = async () => {
    await Promise.all([
      client.invalidateQueries({ queryKey: ['nodes'] }),
      client.invalidateQueries({ queryKey: ['traffic-connections'] }),
      client.invalidateQueries({ queryKey: ['traffic-live'] }),
    ])
  }

  const reloadMutation = useMutation({
    mutationFn: () => api.reloadIpGeo(generateIdempotencyKey()),
    onSuccess: async res => {
      client.setQueryData(['ip-geo-settings'], res)
      toast.success(res.enabled ? '离线 IP 库已热重载' : '已重新检测，当前无可用库文件')
      await invalidateGeoConsumers()
    },
    onError: err => toast.error(err.message),
  })

  const saveConfigMutation = useMutation({
    mutationFn: (body: Schema['IPGeoUpdaterConfigInput']) => api.saveIpGeoConfig(body, generateIdempotencyKey()),
    onSuccess: res => {
      client.setQueryData(['ip-geo-settings'], res)
      setDraft({})
      toast.success('离线 IP 库配置已保存')
    },
    onError: err => toast.error(err.message),
  })

  const updateNowMutation = useMutation({
    mutationFn: async () => {
      if (Object.keys(draft).length > 0 && query.data) {
        const saved = await api.saveIpGeoConfig(buildPayload(query.data.updater), generateIdempotencyKey())
        client.setQueryData(['ip-geo-settings'], saved)
        setDraft({})
      }
      return api.updateIpGeoNow(generateIdempotencyKey())
    },
    onSuccess: async res => {
      client.setQueryData(['ip-geo-settings'], res.settings)
      setLastUpdateResults(res.results)
      if (res.status === 'ok') {
        toast.success('离线 IP 库已更新并热重载')
      } else if (res.status === 'partial') {
        toast.warning('部分离线库更新成功，失败项保留旧版本')
      } else {
        toast.error('离线 IP 库更新失败，现有库未受影响')
      }
      await invalidateGeoConsumers()
    },
    onError: err => toast.error(err.message),
  })

  const lookupMutation = useMutation({
    mutationFn: (ip: string) => api.lookupIpGeo(ip, generateIdempotencyKey()),
    onSuccess: res => setLookupResult(res),
    onError: err => {
      setLookupResult(null)
      toast.error(err.message)
    },
  })

  const data = query.data
  if (!data) {
    return (
      <section className="panel mt-6" aria-label={m.settings.ipGeoTitle}>
        <SettingsHeader title={m.settings.ipGeoTitle} description={m.settings.ipGeoDesc} />
        <div className="p-6">
          <DataState loading={query.isPending} error={query.error} retry={() => { void query.refetch() }} />
        </div>
      </section>
    )
  }

  const u = data.updater
  const preset: PresetKey = draft.preset ?? u.preset
  const maxmindEdition: MaxMindEdition = draft.maxmind_edition ?? u.maxmind_edition
  const maxmindAccountId = draft.maxmind_account_id ?? u.maxmind_account_id
  const worldUrl = draft.world_url ?? u.world_url
  const asnUrl = draft.asn_url ?? u.asn_url
  const china4Url = draft.china_ipv4_url ?? u.china_ipv4_url
  const china6Url = draft.china_ipv6_url ?? u.china_ipv6_url
  const autoUpdate = draft.auto_update ?? u.auto_update
  const intervalDays: number | null = draft.update_interval_days !== undefined ? draft.update_interval_days : u.update_interval_days
  const effectiveIntervalDays = intervalDays && intervalDays >= 1 ? intervalDays : 7
  const hasUnsavedChanges =
    preset !== u.preset ||
    maxmindEdition !== u.maxmind_edition ||
    maxmindAccountId !== u.maxmind_account_id ||
    Boolean(draft.maxmind_license_key) ||
    Boolean(draft.clear_maxmind_key) ||
    worldUrl !== u.world_url ||
    asnUrl !== u.asn_url ||
    china4Url !== u.china_ipv4_url ||
    china6Url !== u.china_ipv6_url ||
    Boolean(draft.auth_header) ||
    Boolean(draft.clear_auth_header) ||
    autoUpdate !== u.auto_update ||
    effectiveIntervalDays !== u.update_interval_days
  const geoBusy = reloadMutation.isPending || saveConfigMutation.isPending || updateNowMutation.isPending

  const buildPayload = (base: Schema['IPGeoUpdaterConfig']): Schema['IPGeoUpdaterConfigInput'] => {
    const payload: Schema['IPGeoUpdaterConfigInput'] = {
      preset: draft.preset ?? base.preset,
      maxmind_edition: draft.maxmind_edition ?? base.maxmind_edition,
      auto_update: draft.auto_update ?? base.auto_update,
      update_interval_days: (draft.update_interval_days && draft.update_interval_days >= 1) ? draft.update_interval_days : base.update_interval_days,
    }
    if (draft.maxmind_account_id !== undefined) payload.maxmind_account_id = draft.maxmind_account_id
    if (draft.maxmind_license_key) payload.maxmind_license_key = draft.maxmind_license_key
    if (draft.clear_maxmind_key) payload.clear_maxmind_key = true
    if (draft.world_url !== undefined) payload.world_url = draft.world_url
    if (draft.asn_url !== undefined) payload.asn_url = draft.asn_url
    if (draft.china_ipv4_url !== undefined) payload.china_ipv4_url = draft.china_ipv4_url
    if (draft.china_ipv6_url !== undefined) payload.china_ipv6_url = draft.china_ipv6_url
    if (draft.auth_header) payload.auth_header = draft.auth_header
    if (draft.clear_auth_header) payload.clear_auth_header = true
    return payload
  }

  const onLookup = (e: FormEvent) => {
    e.preventDefault()
    const val = ipInput.trim()
    if (!val) return
    lookupMutation.mutate(val)
  }

  const dbs: Array<{ key: string; label: string; role: string; info: Schema['IPGeoDatabaseInfo'] }> = [
    { key: 'world', label: '全球城市库', role: '海外国家 / 省州 / 城市', info: data.world },
    { key: 'asn', label: '全球 ASN 库', role: '运营商与自治系统编号', info: data.asn },
    { key: 'cn4', label: '国内日更补全库', role: 'IPv4 日更与云机房归属', info: data.china_ipv4 },
    { key: 'cn6', label: '国内双栈区县库', role: 'IPv4/IPv6 省市区县与宽带基站', info: data.china_ipv6 },
  ]

  return (
    <section className="panel mt-6" aria-label={m.settings.ipGeoTitle}>
      <SettingsHeader
        title={m.settings.ipGeoTitle}
        description={m.settings.ipGeoDesc}
        action={
          <Space size={8} align="center">
            <Button
              size="small"
              icon={<IconRefresh size={13} />}
              disabled={geoBusy}
              loading={reloadMutation.isPending}
              onClick={() => reloadMutation.mutate()}
            >
              热重载
            </Button>
            <Button
              size="small"
              type="primary"
              icon={<IconDownload size={13} />}
              disabled={geoBusy}
              loading={updateNowMutation.isPending}
              onClick={() => updateNowMutation.mutate()}
            >
              {hasUnsavedChanges ? '保存并更新离线库' : '一键更新离线库'}
            </Button>
          </Space>
        }
      />

      <div className="surface-well border-b border-[var(--soft-border)] px-4 py-3.5 sm:px-6 sm:py-4 text-xs">
        <div className="grid grid-cols-2 gap-2.5 sm:gap-3 xl:grid-cols-4">
          {dbs.map(db => {
            const prec = geoPrecisionLabel[db.info.precision] ?? geoPrecisionLabel.none
            const metaParts = [
              db.info.database_type || null,
              db.info.status === 'ready' ? prec.text : null,
              db.info.managed ? '托管' : null,
            ].filter(Boolean)
            const accent = db.info.status === 'ready'
              ? 'emerald'
              : db.info.status === 'unavailable'
                ? 'danger'
                : db.info.status === 'unsupported'
                  ? 'amber'
                  : 'slate'
            return (
              <div key={db.key} className="kpi-tile px-3.5 py-3 space-y-1.5 min-w-0" data-accent={accent}>
                <div className="flex items-center justify-between gap-2">
                  <span className="font-medium text-foreground truncate">{db.label}</span>
                  <span className="inline-flex items-center gap-1.5 shrink-0 text-[11px] text-muted-foreground">
                    <span className="status-dot" data-tone={statusTone[db.info.status]} />
                    <span>{geoLoadLabel[db.info.status]}</span>
                  </span>
                </div>
                <div className="text-[11px] text-muted-foreground truncate">
                  {metaParts.length > 0 ? metaParts.join(' · ') : db.role}
                </div>
                <div className="text-[11px] text-muted-foreground tabular-nums">
                  {db.info.database_date
                    ? `${db.info.database_date}${db.info.file_size_bytes > 0 ? ` · ${formatBytes(String(db.info.file_size_bytes))}` : ''}`
                    : db.info.configured
                      ? '等待有效库文件'
                      : '未加载'}
                </div>
              </div>
            )
          })}
        </div>
      </div>

      <div className="divide-y text-xs">
        {data.world.status === 'ready' && data.world.precision === 'country_only' && (
          <div className="px-4 py-3.5 sm:px-6 sm:py-4">
            <Alert
              type="warning"
              showIcon
              title="当前全球库仅包含国家级别信息"
              description="可在下方选择任一城市级方案后点击「一键更新离线库」，以补充海外城市与 ASN 信息。"
            />
          </div>
        )}

        <div className="px-4 py-4 sm:px-6 sm:py-5 space-y-4">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-0 space-y-1">
              <div className="font-medium text-foreground">数据源方案与自动更新</div>
              <div className="text-[11px] text-muted-foreground leading-relaxed">
                内置方案国内段均自动启用 <strong>GeoCN + QQWry 字段级双向融合</strong>（直达省·市·区县与宽带/基站/云机房），主要区别在于海外城市库来源、更新频率与授权模式。
              </div>
            </div>

            <Space size={12} wrap align="center">
              <label className="inline-flex items-center gap-1.5 text-muted-foreground cursor-pointer">
                <Switch
                  size="small"
                  checked={autoUpdate}
                  onChange={checked => setDraft(d => ({ ...d, auto_update: checked }))}
                  aria-label="开启定时自动更新离线 IP 库"
                />
                <span>自动更新</span>
              </label>
              {autoUpdate && (
                <span className="inline-flex items-center gap-1.5 text-muted-foreground">
                  每
                  <InputNumber
                    size="small"
                    min={1}
                    max={30}
                    style={{ width: 60 }}
                    disabled={geoBusy}
                    value={intervalDays}
                    onChange={val => setDraft(d => ({ ...d, update_interval_days: val == null ? null : Number(val) }))}
                    aria-label="自动更新周期（天）"
                  />
                  天
                </span>
              )}
              <Button
                size="small"
                type={hasUnsavedChanges ? 'primary' : 'default'}
                icon={<IconSave size={12} />}
                disabled={geoBusy || !hasUnsavedChanges}
                loading={saveConfigMutation.isPending}
                onClick={() => saveConfigMutation.mutate(buildPayload(u))}
              >
                {hasUnsavedChanges ? '保存变更' : '保存配置'}
              </Button>
            </Space>
          </div>

          <div
            role="radiogroup"
            aria-label="选择离线 IP 数据库方案"
            className="grid gap-3 md:grid-cols-2"
          >
            {PRESET_OPTIONS.map(option => {
              const selected = preset === option.value
              const isSavedCurrent = u.preset === option.value
              return (
                <button
                  key={option.value}
                  type="button"
                  role="radio"
                  aria-checked={selected}
                  onClick={() => setDraft(d => ({ ...d, preset: option.value }))}
                  className={`group text-left rounded-xl border p-3.5 transition-all flex flex-col gap-2 cursor-pointer ${
                    selected
                      ? 'border-primary/70 bg-primary/[0.06] shadow-[0_0_0_1px_color-mix(in_srgb,var(--primary)_22%,transparent)]'
                      : 'border-border/70 bg-muted/15 hover:border-border hover:bg-muted/30'
                  }`}
                >
                  <div className="flex items-start justify-between gap-2">
                    <div className="flex items-center gap-2 min-w-0">
                      <span
                        aria-hidden="true"
                        className={`mt-0.5 inline-flex h-3.5 w-3.5 shrink-0 items-center justify-center rounded-full border transition-colors ${
                          selected ? 'border-primary bg-primary' : 'border-muted-foreground/45 bg-transparent'
                        }`}
                      >
                        {selected && <span className="h-1.5 w-1.5 rounded-full bg-white" />}
                      </span>
                      <span className="font-medium text-foreground truncate">{option.title}</span>
                    </div>
                    <div className="flex flex-wrap items-center justify-end gap-1 shrink-0">
                      {option.badges.map(b => (
                        <Tag key={b.label} color={b.color} className="!m-0 !text-[10px] !leading-[16px] !px-1.5">
                          {b.label}
                        </Tag>
                      ))}
                      {isSavedCurrent && (
                        <Tag color="success" className="!m-0 !text-[10px] !leading-[16px] !px-1.5">
                          当前生效
                        </Tag>
                      )}
                    </div>
                  </div>

                  <div className="flex flex-wrap items-center justify-between gap-2 rounded-md bg-background/60 border border-border/50 px-2 py-1 text-[11px]">
                    <span className="font-mono text-foreground/85 truncate">{option.stack}</span>
                    <span className="text-muted-foreground shrink-0 tabular-nums">{option.cadence}</span>
                  </div>

                  <div className="space-y-1 text-[11px] leading-relaxed text-muted-foreground">
                    <div>
                      <span className="font-medium text-foreground/85">特征：</span>
                      {option.features}
                    </div>
                    <div>
                      <span className="font-medium text-foreground/85">不同：</span>
                      {option.diff}
                    </div>
                    <div>
                      <span className="font-medium text-foreground/85">适用：</span>
                      {option.bestFor}
                    </div>
                  </div>
                </button>
              )
            })}
          </div>

          {preset === 'maxmind_official' && (
            <div className="rounded-xl border border-border/70 bg-muted/20 p-4 space-y-3">
              <div className="text-[11px] font-medium text-foreground">MaxMind 官方授权参数</div>
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="sm:col-span-2">
                  <div className="mb-1.5 text-[11px] text-muted-foreground">MaxMind 版本（国内段自动继续融合 GeoCN + QQWry）</div>
                  <Select
                    size="small"
                    style={{ width: '100%' }}
                    value={maxmindEdition}
                    options={EDITION_OPTIONS}
                    onChange={val => setDraft(d => ({ ...d, maxmind_edition: val }))}
                    aria-label="选择 MaxMind 版本"
                  />
                </div>
                <div>
                  <div className="mb-1.5 text-[11px] text-muted-foreground">Account ID</div>
                  <Input
                    size="small"
                    placeholder="例如 123456"
                    value={maxmindAccountId}
                    onChange={e => setDraft(d => ({ ...d, maxmind_account_id: e.target.value }))}
                  />
                </div>
                <div>
                  <div className="mb-1.5 flex items-center justify-between gap-2 text-[11px] text-muted-foreground">
                    <span>
                      License Key {u.has_maxmind_license_key && !draft.clear_maxmind_key && <span className="ml-1.5 text-success">· 已保存</span>}
                      {draft.clear_maxmind_key && <span className="ml-1.5 text-warning">· 保存后清除</span>}
                    </span>
                    {u.has_maxmind_license_key && (
                      <button
                        type="button"
                        className="text-primary hover:underline"
                        onClick={() => setDraft(d => ({ ...d, maxmind_license_key: '', clear_maxmind_key: !d.clear_maxmind_key }))}
                      >
                        {draft.clear_maxmind_key ? '取消清除' : '清除已保存密钥'}
                      </button>
                    )}
                  </div>
                  <Input.Password
                    size="small"
                    disabled={!!draft.clear_maxmind_key}
                    placeholder={draft.clear_maxmind_key ? '保存配置后将清除旧密钥' : u.has_maxmind_license_key ? '留空保持已保存密钥' : '粘贴 License Key'}
                    value={draft.maxmind_license_key ?? ''}
                    onChange={e => setDraft(d => ({ ...d, maxmind_license_key: e.target.value, clear_maxmind_key: false }))}
                  />
                </div>
              </div>
            </div>
          )}

          {preset === 'custom_urls' && (
            <div className="rounded-xl border border-border/70 bg-muted/20 p-4 space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-[11px] font-medium text-foreground">自定义 HTTPS 下载地址（至少填写一项）</span>
                <span className="text-[11px] text-muted-foreground">留空槽位不下载，已填国内双槽位自动字段融合</span>
              </div>
              <div className="grid gap-3 sm:grid-cols-2">
                <div>
                  <div className="mb-1.5 text-[11px] text-muted-foreground">全球城市 MMDB（HTTPS）</div>
                  <Input
                    size="small"
                    placeholder="MMDB / .mmdb.gz / .tar.gz 下载地址"
                    value={worldUrl}
                    onChange={e => setDraft(d => ({ ...d, world_url: e.target.value }))}
                  />
                </div>
                <div>
                  <div className="mb-1.5 text-[11px] text-muted-foreground">全球 ASN MMDB（可选）</div>
                  <Input
                    size="small"
                    placeholder="GeoLite2-ASN / GeoIP2-ISP .mmdb"
                    value={asnUrl}
                    onChange={e => setDraft(d => ({ ...d, asn_url: e.target.value }))}
                  />
                </div>
                <div>
                  <div className="mb-1.5 text-[11px] text-muted-foreground">国内 IPv4 / 机房库（HTTPS）</div>
                  <Input
                    size="small"
                    placeholder="支持 GeoCN .mmdb / ip2region .xdb / .ipdb(.gz)"
                    value={china4Url}
                    onChange={e => setDraft(d => ({ ...d, china_ipv4_url: e.target.value }))}
                  />
                </div>
                <div>
                  <div className="mb-1.5 text-[11px] text-muted-foreground">国内双栈区县库（推荐 GeoCN.mmdb）</div>
                  <Input
                    size="small"
                    placeholder="支持 GeoCN .mmdb / ip2region_v6.xdb / .ipdb"
                    value={china6Url}
                    onChange={e => setDraft(d => ({ ...d, china_ipv6_url: e.target.value }))}
                  />
                </div>
                <div className="sm:col-span-2">
                  <div className="mb-1.5 flex items-center justify-between gap-2 text-[11px] text-muted-foreground">
                    <span>
                      Authorization 鉴权头（可选）{u.has_auth_header && !draft.clear_auth_header && <span className="ml-1.5 text-success">· 已保存</span>}
                      {draft.clear_auth_header && <span className="ml-1.5 text-warning">· 保存后清除</span>}
                    </span>
                    {u.has_auth_header && (
                      <button
                        type="button"
                        className="text-primary hover:underline"
                        onClick={() => setDraft(d => ({ ...d, auth_header: '', clear_auth_header: !d.clear_auth_header }))}
                      >
                        {draft.clear_auth_header ? '取消清除' : '清除已保存鉴权头'}
                      </button>
                    )}
                  </div>
                  <Input.Password
                    size="small"
                    disabled={!!draft.clear_auth_header}
                    placeholder={draft.clear_auth_header ? '保存配置后将清除旧鉴权头' : u.has_auth_header ? '留空保持已保存鉴权头' : '例如 Bearer <token>'}
                    value={draft.auth_header ?? ''}
                    onChange={e => setDraft(d => ({ ...d, auth_header: e.target.value, clear_auth_header: false }))}
                  />
                </div>
              </div>
            </div>
          )}

          {(u.last_update_at || lastUpdateResults) && (
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 pt-1 text-[11px] text-muted-foreground tabular-nums">
              {u.last_update_at && (
                <span className="inline-flex items-center gap-1.5">
                  <span>最近同步：{formatTime(u.last_update_at, true)}</span>
                  {u.last_update_status && (
                    <span className={u.last_update_status === 'ok' ? 'text-success' : u.last_update_status === 'partial' ? 'text-warning' : 'text-destructive'}>
                      · {u.last_update_status === 'ok' ? '成功' : u.last_update_status === 'partial' ? '部分成功' : '失败'}
                    </span>
                  )}
                </span>
              )}
              {u.last_update_error && <span className="text-destructive">{u.last_update_error}</span>}
              {lastUpdateResults && lastUpdateResults.map(r => (
                <span key={r.slot} className="inline-flex items-center gap-1">
                  <span className="status-dot" data-tone={r.status === 'updated' ? 'ok' : r.status === 'failed' ? 'error' : 'idle'} />
                  <span>{r.slot}: {r.message}</span>
                </span>
              ))}
            </div>
          )}
        </div>

        <div className="px-4 py-3.5 sm:px-6 sm:py-4 space-y-2.5">
          <form onSubmit={onLookup} className="flex flex-wrap items-center gap-2 sm:gap-2.5">
            <span className="inline-flex items-center gap-1.5 font-medium text-foreground">
              <IconGlobe size={14} className="text-primary shrink-0" />
              <span>归属地精度实测</span>
            </span>
            <div className="flex w-full min-w-0 items-center gap-2 sm:w-auto">
              <Input
                size="small"
                className="min-w-0 flex-1 sm:w-72 sm:flex-none"
                aria-label="验证 IP 归属地输入框"
                placeholder="输入 IPv4 / IPv6，例如 222.172.244.80"
                value={ipInput}
                onChange={e => setIpInput(e.target.value)}
              />
              <Button size="small" htmlType="submit" icon={<IconSearch size={12} />} loading={lookupMutation.isPending} disabled={!ipInput.trim()}>
                查询
              </Button>
            </div>
            {data.reloaded_at && <span className="text-[11px] text-muted-foreground tabular-nums sm:ml-auto">最近加载：{formatTime(data.reloaded_at, true)}</span>}
          </form>

          {lookupResult && (
            <div className="flex flex-wrap items-center gap-2.5 rounded-lg border bg-muted/30 px-3 py-2">
              <code className="text-foreground font-medium">{lookupResult.normalized_ip}</code>
              <span className="text-[11px] text-muted-foreground uppercase">{lookupResult.family}</span>
              {lookupResult.geo ? (
                <IPGeoBadge ip={lookupResult.normalized_ip} geo={lookupResult.geo} compact={false} label="查询结果" />
              ) : (
                <Space size={6}>
                  <IPGeoBadge ip={lookupResult.normalized_ip} />
                  <span className="text-muted-foreground">{lookupResult.label || '未命中离线库记录'}</span>
                </Space>
              )}
            </div>
          )}

          {!data.enabled && (
            <Alert
              type="info"
              role="status"
              showIcon
              title="尚未加载离线 IP 库"
              description="选择上方任一方案后点击右上角「一键更新离线库」即可拉取并热重载生效，也可在 server.toml 中指定本地库路径。"
            />
          )}
        </div>
      </div>
    </section>
  )
}
