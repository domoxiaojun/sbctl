import { useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Button, Input, Space, Tag } from 'antd'
import { Globe, RefreshCw, Search } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { SettingsHeader } from '@/components/business/settings-system'
import { IPGeoBadge } from '@/components/business/ip-geo-badge'
import { geoLoadLabel } from '@/lib/ip-geo'
import { formatTime } from '@/lib/format'
import { toast } from '@/lib/toast'

const statusColor: Record<Schema['IPGeolocationStatus']['world'], string> = {
  ready: 'success',
  not_configured: 'default',
  unavailable: 'error',
  unsupported: 'warning',
}

export function IpGeoSettingsCard() {
  const client = useQueryClient()
  const query = useQuery({
    queryKey: ['ip-geo-settings'],
    queryFn: ({ signal }) => api.ipGeoSettings(signal),
  })
  const [ipInput, setIpInput] = useState('')
  const [lookupResult, setLookupResult] = useState<Schema['IPGeoLookupResult'] | null>(null)

  const reloadMutation = useMutation({
    mutationFn: () => api.reloadIpGeo(crypto.randomUUID()),
    onSuccess: async res => {
      client.setQueryData(['ip-geo-settings'], res)
      toast.success(res.enabled ? '离线 IP 归属地库已热重载并立即生效' : '已重新检测 IP 库（当前尚未检测到就绪数据库）')
      await Promise.all([
        client.invalidateQueries({ queryKey: ['nodes'] }),
        client.invalidateQueries({ queryKey: ['traffic-connections'] }),
        client.invalidateQueries({ queryKey: ['traffic-live'] }),
      ])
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

  const onLookup = (e: FormEvent) => {
    e.preventDefault()
    const val = ipInput.trim()
    if (!val) return
    lookupMutation.mutate(val)
  }

  const dbs: Array<{ key: string; label: string; info: Schema['IPGeoDatabaseInfo'] }> = [
    { key: 'world', label: '全球双栈 MMDB', info: data.world },
    { key: 'cn4', label: '国内 IPv4 IPDB', info: data.china_ipv4 },
    { key: 'cn6', label: '国内 IPv6 IPDB', info: data.china_ipv6 },
  ]

  return (
    <section className="panel mt-4" aria-label="离线 IP 归属地库">
      <SettingsHeader
        title="离线 IP 归属地库"
        description="全站所有 IP（实时活跃连接、历史流量审查、节点公网地址与订阅防泄露审计）均通过本地只读库离线标注，绝不向第三方外发连接 IP。"
        action={
          <Button
            size="small"
            icon={<RefreshCw size={13} />}
            loading={reloadMutation.isPending}
            onClick={() => reloadMutation.mutate()}
          >
            热重载 IP 库
          </Button>
        }
      />
      <div className="space-y-4 p-4 sm:p-5 text-xs">
        <div className="grid gap-3 sm:grid-cols-3">
          {dbs.map(db => (
            <div key={db.key} className="rounded-lg border bg-muted/15 px-3.5 py-2.5 space-y-1">
              <div className="flex items-center justify-between gap-2">
                <span className="font-medium text-foreground">{db.label}</span>
                <Tag color={statusColor[db.info.status]} className="!m-0">{geoLoadLabel[db.info.status]}</Tag>
              </div>
              <div className="text-[11px] text-muted-foreground">
                {db.info.database_date ? `库版本日期：${db.info.database_date}` : db.info.configured ? '已配置路径，等待有效库文件' : '未配置路径'}
              </div>
            </div>
          ))}
        </div>

        <form onSubmit={onLookup} className="flex flex-wrap items-center gap-2 rounded-lg border bg-muted/15 p-3">
          <Globe size={14} className="text-primary shrink-0" aria-hidden />
          <span className="font-medium text-foreground">即时归属地验证</span>
          <Input
            size="small"
            style={{ width: 240 }}
            aria-label="验证 IP 归属地输入框"
            placeholder="输入任意 IPv4 / IPv6，例如 8.8.8.8"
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
            title="当前未挂载离线 IP 归属地库（内网/CGNAT 仍会自动识别）"
            description="如需全站自动展示公网 IP 国家/省/市归属，将 MaxMind GeoLite2-City.mmdb / GeoLite2-Country.mmdb（兼容 Country.mmdb 与 DB-IP）或 IPIP .ipdb 放入 $SBCTL_ROOT/data/ip-geo 并附加 -f ops/controller/compose.ip-geolocation.yaml 挂载，更新库文件后点右上角「热重载 IP 库」即可免重启生效。"
          />
        )}
      </div>
    </section>
  )
}
