import { ArrowDown, ArrowUp, Globe2 } from 'lucide-react'
import type { Schema } from '@/api/types'
import { formatRate } from '@/lib/format'

const chineseRegions = new Intl.DisplayNames('zh-CN', { type: 'region', fallback: 'none' })

function regionLabel(region: Schema['Region']) {
  const id = region.id.toUpperCase()
  if (id === 'HK') return '中国香港'
  if (id === 'MO') return '中国澳门'
  if (id === 'UK') return '英国'
  return (/^[A-Z]{2}$/.test(id) && id !== 'ZZ' ? chineseRegions.of(id) : undefined) || region.name || region.id || '未登记地区'
}

export function RegionOverview({ regions }: { regions: Schema['Region'][] }) {
  const active = regions.filter(region => region.node_count > 0)
    .map(region => ({ ...region, label: regionLabel(region) }))
    .sort((a, b) => b.node_count - a.node_count || a.label.localeCompare(b.label, 'zh-CN'))
  if (active.length === 0) return null

  return <section className="atlas-region-digest" aria-labelledby="atlas-region-digest">
    <header className="atlas-digest-header">
      <h2 id="atlas-region-digest"><Globe2 size={17} aria-hidden="true" />地区实时总况</h2>
      <span>{active.length} 个已部署地区</span>
    </header>
    <div className="atlas-digest-grid">
      {active.map(region => {
        const stats = region.snapshot
        return <section key={region.id} aria-label={region.label} className="atlas-digest-region">
          <div className="atlas-digest-title">
            <h3>{region.label}</h3>
            <span><b>{region.node_count}</b> 台节点</span>
          </div>
          {stats && stats.rate_node_count > 0 ? <dl className="atlas-digest-rates">
            <div><dt><ArrowDown size={14} aria-hidden="true" />下载</dt><dd>{formatRate(stats.download_bps)}</dd></div>
            <div><dt><ArrowUp size={14} aria-hidden="true" />上传</dt><dd>{formatRate(stats.upload_bps)}</dd></div>
          </dl> : <p className="atlas-digest-missing">{!stats ? '主控尚未提供地区实时统计' : stats.fresh_node_count === 0 ? '暂无实时采样' : '等待下一次速率采样'}</p>}
          <div className="atlas-digest-meta">
            <span>{region.online_count}/{region.node_count} 台正常</span>
            {stats && <>
              {stats.fresh_node_count > 0 && <span>{stats.active_connections} 活跃连接</span>}
              <span>采样覆盖 {stats.fresh_node_count}/{region.node_count} 台</span>
              {stats.rate_node_count !== stats.fresh_node_count && <span>速率覆盖 {stats.rate_node_count}/{region.node_count} 台</span>}
            </>}
          </div>
        </section>
      })}
    </div>
  </section>
}
