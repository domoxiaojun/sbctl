import { useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Button, Input, InputNumber, Select, Space, Switch, Tag } from 'antd'
import { CloudDownload, Globe, RefreshCw, Save, Search } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { SettingsHeader } from '@/components/business/settings-system'
import { IPGeoBadge } from '@/components/business/ip-geo-badge'
import { geoLoadLabel, geoPrecisionLabel } from '@/lib/ip-geo'
import { formatBytes, formatTime } from '@/lib/format'
import { toast } from '@/lib/toast'

const statusColor: Record<Schema['IPGeolocationStatus']['world'], string> = {
  ready: 'success',
  not_configured: 'default',
  unavailable: 'error',
  unsupported: 'warning',
}

type PresetKey = Schema['IPGeoUpdaterConfig']['preset']
type MaxMindEdition = Schema['IPGeoUpdaterConfig']['maxmind_edition']

const PRESET_OPTIONS: Array<{ value: PresetKey; label: string; hint: string }> = [
  {
    value: 'high_precision_bundle',
    label: '高精度全套（免 Key：GeoLite2-City + GeoLite2-ASN + 国内双栈城商库）',
    hint: '推荐默认方案：48 MB 全球城市双栈（中文地名+半径防误报）+ 8.7 MB 全球 ASN/云厂商/CDN + 42 MB 国内 IPv4/IPv6 省市区县与运营商双栈。',
  },
  {
    value: 'dbip_high_precision',
    label: '海外高细度全套（官方 DB-IP City ~119 MB + GeoLite2-ASN + 国内双栈）',
    hint: '适合侧重海外/港澳台细粒度城市与区县识别：直接从 DB-IP 官方拉取当月高精度城市库（~119 MB）并搭配全球 ASN 与国内双栈库。',
  },
  {
    value: 'maxmind_official',
    label: 'MaxMind 官方直连（商业 GeoIP2-Enterprise / GeoIP2-City+ISP / GeoLite2）',
    hint: '最高精度方案：填入 MaxMind Account ID 与 License Key，自动解压官方 .tar.gz 并原子校验替换；企业版单库即可集齐最高精城市与完整 ASN/ISP。',
  },
  {
    value: 'custom_urls',
    label: '商业高精度直链（IPinfo Core/City · DB-IP 商业版 · IPIP 商业地级市）',
    hint: '直接填写商业授权 HTTPS 下载地址（支持 .mmdb / .mmdb.gz / .tar.gz / .ipdb 自动解压与可选 Authorization 令牌）。',
  },
]

const EDITION_OPTIONS: Array<{ value: MaxMindEdition; label: string }> = [
  { value: 'geoip2_enterprise', label: 'GeoIP2-Enterprise（商业旗舰：单库城市+ASN+ISP）' },
  { value: 'geoip2_city', label: 'GeoIP2-City + GeoIP2-ISP（商业双库）' },
  { value: 'geolite2', label: 'GeoLite2-City + GeoLite2-ASN（官方免费双库）' },
]

export function IpGeoSettingsCard() {
  const client = useQueryClient()
  const query = useQuery({
    queryKey: ['ip-geo-settings'],
    queryFn: ({ signal }) => api.ipGeoSettings(signal),
  })
  const [ipInput, setIpInput] = useState('')
  const [lookupResult, setLookupResult] = useState<Schema['IPGeoLookupResult'] | null>(null)
  const [lastUpdateResults, setLastUpdateResults] = useState<Schema['IPGeoUpdateSlotResult'][] | null>(null)

  // Local draft overrides (synced cleanly from server data on first load / save)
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
    update_interval_days?: number
  }>({})

  const invalidateGeoConsumers = async () => {
    await Promise.all([
      client.invalidateQueries({ queryKey: ['nodes'] }),
      client.invalidateQueries({ queryKey: ['traffic-connections'] }),
      client.invalidateQueries({ queryKey: ['traffic-live'] }),
    ])
  }

  const reloadMutation = useMutation({
    mutationFn: () => api.reloadIpGeo(crypto.randomUUID()),
    onSuccess: async res => {
      client.setQueryData(['ip-geo-settings'], res)
      toast.success(res.enabled ? '离线 IP 归属地库已热重载并立即生效' : '已重新检测 IP 库（当前尚未检测到就绪数据库）')
      await invalidateGeoConsumers()
    },
    onError: err => toast.error(err.message),
  })

  const saveConfigMutation = useMutation({
    mutationFn: (body: Schema['IPGeoUpdaterConfigInput']) => api.saveIpGeoConfig(body, crypto.randomUUID()),
    onSuccess: res => {
      client.setQueryData(['ip-geo-settings'], res)
      setDraft({})
      toast.success('高精度离线 IP 库源与更新策略已保存')
    },
    onError: err => toast.error(err.message),
  })

  const updateNowMutation = useMutation({
    mutationFn: async () => {
      // Save unsaved draft first so clicking "立即拉取高精度库" immediately uses the selected preset/URLs
      if (Object.keys(draft).length > 0 && query.data) {
        const saved = await api.saveIpGeoConfig(buildPayload(query.data.updater), crypto.randomUUID())
        client.setQueryData(['ip-geo-settings'], saved)
        setDraft({})
      }
      return api.updateIpGeoNow(crypto.randomUUID())
    },
    onSuccess: async res => {
      client.setQueryData(['ip-geo-settings'], res.settings)
      setLastUpdateResults(res.results)
      if (res.status === 'ok') {
        toast.success('高精度离线 IP 库已全部校验替换并热重载生效')
      } else if (res.status === 'partial') {
        toast.warning('部分离线 IP 库更新成功，失败项已保留旧库')
      } else {
        toast.error('离线 IP 库拉取失败，现有旧库未受影响')
      }
      await invalidateGeoConsumers()
    },
    onError: err => toast.error(err.message),
  })

  const lookupMutation = useMutation({
    mutationFn: (ip: string) => api.lookupIpGeo(ip, crypto.randomUUID()),
    onSuccess: res => setLookupResult(res),
    onError: err => {
      setLookupResult(null)
      toast.error(err.message)
    },
  })

  const data = query.data
  if (!data) return null

  const u = data.updater
  const preset: PresetKey = draft.preset ?? u.preset
  const maxmindEdition: MaxMindEdition = draft.maxmind_edition ?? u.maxmind_edition
  const maxmindAccountId = draft.maxmind_account_id ?? u.maxmind_account_id
  const worldUrl = draft.world_url ?? u.world_url
  const asnUrl = draft.asn_url ?? u.asn_url
  const china4Url = draft.china_ipv4_url ?? u.china_ipv4_url
  const china6Url = draft.china_ipv6_url ?? u.china_ipv6_url
  const autoUpdate = draft.auto_update ?? u.auto_update
  const intervalDays = draft.update_interval_days ?? u.update_interval_days

  const buildPayload = (base: Schema['IPGeoUpdaterConfig']): Schema['IPGeoUpdaterConfigInput'] => {
    const payload: Schema['IPGeoUpdaterConfigInput'] = {
      preset: draft.preset ?? base.preset,
      maxmind_edition: draft.maxmind_edition ?? base.maxmind_edition,
      auto_update: draft.auto_update ?? base.auto_update,
      update_interval_days: draft.update_interval_days ?? base.update_interval_days,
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

  const dbs: Array<{ key: string; label: string; info: Schema['IPGeoDatabaseInfo'] }> = [
    { key: 'world', label: '全球高精城市库', info: data.world },
    { key: 'asn', label: '全球 ASN / 机房库', info: data.asn },
    { key: 'cn4', label: '国内 IPv4 高精库', info: data.china_ipv4 },
    { key: 'cn6', label: '国内 IPv6 高精库', info: data.china_ipv6 },
  ]
  const activePresetMeta = PRESET_OPTIONS.find(p => p.value === preset) ?? PRESET_OPTIONS[0]

  return (
    <section className="panel mt-4" aria-label="离线 IP 归属地库">
      <SettingsHeader
        title="高精度离线 IP 归属地与 ASN 情报库"
        description="全站所有 IP（实时活跃连接、历史流量审查、节点公网地址与订阅防泄露审计）均通过本地高精度只读库离线标注，输出国家/省/市/区县与运营商/ASN，绝不向第三方外发连接 IP。"
        action={
          <Space size={8}>
            <Button
              size="small"
              icon={<RefreshCw size={13} />}
              loading={reloadMutation.isPending}
              onClick={() => reloadMutation.mutate()}
            >
              热重载
            </Button>
            <Button
              size="small"
              type="primary"
              icon={<CloudDownload size={13} />}
              loading={updateNowMutation.isPending}
              onClick={() => updateNowMutation.mutate()}
            >
              立即拉取高精度库
            </Button>
          </Space>
        }
      />
      <div className="space-y-4 p-4 sm:p-5 text-xs">
        <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
          {dbs.map(db => {
            const prec = geoPrecisionLabel[db.info.precision] ?? geoPrecisionLabel.none
            return (
              <div key={db.key} className="rounded-lg border bg-muted/15 px-3.5 py-2.5 space-y-1.5">
                <div className="flex items-center justify-between gap-1.5">
                  <span className="font-medium text-foreground truncate">{db.label}</span>
                  <Tag color={statusColor[db.info.status]} className="!m-0 shrink-0">{geoLoadLabel[db.info.status]}</Tag>
                </div>
                <div className="flex flex-wrap items-center gap-1">
                  {db.info.status === 'ready' && (
                    <Tag color={prec.color} className="!m-0 text-[10px] leading-4">{prec.text}</Tag>
                  )}
                  {db.info.database_type && (
                    <Tag className="!m-0 text-[10px] leading-4 text-muted-foreground">{db.info.database_type}</Tag>
                  )}
                  {db.info.managed && (
                    <Tag color="blue" className="!m-0 text-[10px] leading-4">托管</Tag>
                  )}
                </div>
                <div className="text-[11px] text-muted-foreground">
                  {db.info.database_date
                    ? `版本 ${db.info.database_date}${db.info.file_size_bytes > 0 ? ` · ${formatBytes(String(db.info.file_size_bytes))}` : ''}`
                    : db.info.configured
                      ? '已配置路径，等待有效库文件'
                      : '未加载（可点右上角一键拉取）'}
                </div>
              </div>
            )
          })}
        </div>

        {data.world.status === 'ready' && data.world.precision === 'country_only' && (
          <Alert
            type="warning"
            showIcon
            title="当前全球库仅为国家粗粒度库（非高精度城市库）"
            description="建议下方选择「高精度全套」「海外高细度 DB-IP」「MaxMind GeoIP2」或「IPinfo Core/City」后点击「立即拉取高精度库」，即可自动升级为城市 + ASN 机房高精度。"
          />
        )}

        <div className="rounded-lg border bg-muted/10 p-3.5 space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <div className="font-medium text-foreground">免 SSH 高精度库源与定时自动更新</div>
              <div className="text-[11px] text-muted-foreground mt-0.5">{activePresetMeta.hint}</div>
            </div>
            <Space size={10} wrap>
              <span className="inline-flex items-center gap-1.5 text-[11px] text-muted-foreground">
                <Switch
                  size="small"
                  checked={autoUpdate}
                  onChange={checked => setDraft(d => ({ ...d, auto_update: checked }))}
                  aria-label="开启定时自动更新高精度 IP 库"
                />
                自动更新
              </span>
              {autoUpdate && (
                <span className="inline-flex items-center gap-1 text-[11px] text-muted-foreground">
                  每
                  <InputNumber
                    size="small"
                    min={1}
                    max={30}
                    style={{ width: 64 }}
                    value={intervalDays}
                    onChange={val => setDraft(d => ({ ...d, update_interval_days: Number(val) || 7 }))}
                    aria-label="自动更新周期（天）"
                  />
                  天
                </span>
              )}
              <Button
                size="small"
                icon={<Save size={12} />}
                loading={saveConfigMutation.isPending}
                onClick={() => saveConfigMutation.mutate(buildPayload(u))}
              >
                保存配置
              </Button>
            </Space>
          </div>

          <div className="grid gap-2.5 sm:grid-cols-2">
            <div className="sm:col-span-2">
              <div className="mb-1 text-[11px] text-muted-foreground">高精度数据库方案</div>
              <Select
                size="small"
                style={{ width: '100%' }}
                value={preset}
                options={PRESET_OPTIONS.map(o => ({ value: o.value, label: o.label }))}
                onChange={val => setDraft(d => ({ ...d, preset: val }))}
                aria-label="选择高精度 IP 数据库方案"
              />
            </div>

            {preset === 'maxmind_official' && (
              <>
                <div className="sm:col-span-2">
                  <div className="mb-1 text-[11px] text-muted-foreground">MaxMind 高精度版本</div>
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
                  <div className="mb-1 text-[11px] text-muted-foreground">MaxMind Account ID</div>
                  <Input
                    size="small"
                    placeholder="例如 123456"
                    value={maxmindAccountId}
                    onChange={e => setDraft(d => ({ ...d, maxmind_account_id: e.target.value }))}
                  />
                </div>
                <div>
                  <div className="mb-1 text-[11px] text-muted-foreground">
                    MaxMind License Key {u.has_maxmind_license_key && <Tag color="success" className="!ml-1 !m-0 text-[10px]">已加密保存</Tag>}
                  </div>
                  <Input.Password
                    size="small"
                    placeholder={u.has_maxmind_license_key ? '留空保持已保存密钥' : '粘贴 MaxMind License Key'}
                    value={draft.maxmind_license_key ?? ''}
                    onChange={e => setDraft(d => ({ ...d, maxmind_license_key: e.target.value, clear_maxmind_key: false }))}
                  />
                </div>
              </>
            )}

            {preset === 'custom_urls' && (
              <>
                <div>
                  <div className="mb-1 text-[11px] text-muted-foreground">全球高精度城市/企业 MMDB（HTTPS）</div>
                  <Input
                    size="small"
                    placeholder="IPinfo Core/City、DB-IP City、GeoIP2-Enterprise .mmdb/.tar.gz"
                    value={worldUrl}
                    onChange={e => setDraft(d => ({ ...d, world_url: e.target.value }))}
                  />
                </div>
                <div>
                  <div className="mb-1 text-[11px] text-muted-foreground">全球 ASN / ISP MMDB（HTTPS，可选）</div>
                  <Input
                    size="small"
                    placeholder="GeoLite2-ASN / GeoIP2-ISP / DB-IP ASN .mmdb"
                    value={asnUrl}
                    onChange={e => setDraft(d => ({ ...d, asn_url: e.target.value }))}
                  />
                </div>
                <div>
                  <div className="mb-1 text-[11px] text-muted-foreground">国内高精度 IPv4 / 双栈 IPDB（HTTPS）</div>
                  <Input
                    size="small"
                    placeholder="IPIP 商业地级市或双栈 .ipdb / .ipdb.gz"
                    value={china4Url}
                    onChange={e => setDraft(d => ({ ...d, china_ipv4_url: e.target.value }))}
                  />
                </div>
                <div>
                  <div className="mb-1 text-[11px] text-muted-foreground">国内高精度 IPv6 IPDB（可选，双栈可留空）</div>
                  <Input
                    size="small"
                    placeholder="独立 IPv6 .ipdb；双栈单库时留空即可自动复用"
                    value={china6Url}
                    onChange={e => setDraft(d => ({ ...d, china_ipv6_url: e.target.value }))}
                  />
                </div>
                <div className="sm:col-span-2">
                  <div className="mb-1 text-[11px] text-muted-foreground">
                    可选 Authorization 鉴权头 {u.has_auth_header && <Tag color="success" className="!ml-1 !m-0 text-[10px]">已加密保存</Tag>}
                  </div>
                  <Input.Password
                    size="small"
                    placeholder={u.has_auth_header ? '留空保持已保存鉴权头' : '例如 Bearer <token>（下载链接自带 ?token= 时可留空）'}
                    value={draft.auth_header ?? ''}
                    onChange={e => setDraft(d => ({ ...d, auth_header: e.target.value, clear_auth_header: false }))}
                  />
                </div>
              </>
            )}
          </div>

          {(u.last_update_at || lastUpdateResults) && (
            <div className="flex flex-wrap items-center gap-2 border-t pt-2 text-[11px] text-muted-foreground">
              {u.last_update_at && (
                <span>
                  最近同步：{formatTime(u.last_update_at, true)}
                  {u.last_update_status && (
                    <Tag
                      color={u.last_update_status === 'ok' ? 'success' : u.last_update_status === 'partial' ? 'warning' : 'error'}
                      className="!ml-1.5 !m-0 text-[10px]"
                    >
                      {u.last_update_status === 'ok' ? '全部成功' : u.last_update_status === 'partial' ? '部分成功' : '同步失败'}
                    </Tag>
                  )}
                </span>
              )}
              {u.last_update_error && <span className="text-destructive">{u.last_update_error}</span>}
              {lastUpdateResults && lastUpdateResults.map(r => (
                <Tag key={r.slot} color={r.status === 'updated' ? 'success' : r.status === 'failed' ? 'error' : 'default'} className="!m-0 text-[10px]">
                  {r.slot}: {r.message}
                </Tag>
              ))}
            </div>
          )}
        </div>

        <form onSubmit={onLookup} className="flex flex-wrap items-center gap-2 rounded-lg border bg-muted/15 p-3">
          <Globe size={14} className="text-primary shrink-0" aria-hidden />
          <span className="font-medium text-foreground">即时高精度验证</span>
          <Input
            size="small"
            style={{ width: 240 }}
            aria-label="验证 IP 归属地输入框"
            placeholder="输入任意 IPv4 / IPv6，例如 138.201.81.199"
            value={ipInput}
            onChange={e => setIpInput(e.target.value)}
          />
          <Button size="small" htmlType="submit" icon={<Search size={12} />} loading={lookupMutation.isPending} disabled={!ipInput.trim()}>
            测试查询
          </Button>
          {data.reloaded_at && <span className="ml-auto text-[11px] text-muted-foreground">最近加载：{formatTime(data.reloaded_at, true)}</span>}
        </form>

        {lookupResult && (
          <div className="flex flex-wrap items-center gap-2 rounded-lg border bg-background px-3.5 py-2.5">
            <code className="text-foreground font-medium">{lookupResult.normalized_ip}</code>
            <Tag className="!m-0">{lookupResult.family.toUpperCase()}</Tag>
            {lookupResult.geo ? (
              <IPGeoBadge ip={lookupResult.normalized_ip} geo={lookupResult.geo} compact={false} label="查询结果" />
            ) : (
              <Space size={6}>
                <IPGeoBadge ip={lookupResult.normalized_ip} />
                <span className="text-muted-foreground">{lookupResult.label || '当前离线库未命中该公网 IP'}</span>
              </Space>
            )}
          </div>
        )}

        {!data.enabled && (
          <Alert
            type="info"
            role="status"
            showIcon
            title="当前尚未加载离线高精度 IP 库（内网/CGNAT 仍会自动识别）"
            description="直接点击右上角「立即拉取高精度库」即可零配置自动安装全球高精城市库 + 全球 ASN/机房库 + 国内 IPv4/IPv6 双栈城市运营商库，并免重启立即生效；也支持通过 server.toml 挂载已有本地授权文件。"
          />
        )}
      </div>
    </section>
  )
}
