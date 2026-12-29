import { useMemo } from 'react'
import { Link } from '@tanstack/react-router'
import { IconArrowDown, IconArrowUp, IconGlobe } from '@/components/ui/icons'
import type { Schema } from '@/api/types'
import { formatRate } from '@/lib/format'
import { formatMessage, useI18n, type Locale } from '@/lib/i18n'

function regionLabel(region: Schema['Region'], locale: Locale, displayNames: Intl.DisplayNames) {
  const id = region.id.toUpperCase()
  if (locale === 'zh-CN') {
    if (id === 'HK') return '中国香港'
    if (id === 'MO') return '中国澳门'
    if (id === 'UK') return '英国'
  } else if (locale === 'zh-TW') {
    if (id === 'HK') return '香港'
    if (id === 'MO') return '澳門'
    if (id === 'UK') return '英國'
  }
  const iso = id === 'UK' ? 'GB' : id
  return (/^[A-Z]{2}$/.test(iso) && iso !== 'ZZ' ? displayNames.of(iso) : undefined) || region.name || region.id
}

export function RegionOverview({ regions }: { regions: Schema['Region'][] }) {
  const { locale, m } = useI18n()
  const displayNames = useMemo(() => new Intl.DisplayNames(locale, { type: 'region', fallback: 'none' }), [locale])
  const active = regions.filter(region => region.node_count > 0)
    .map(region => ({
      ...region,
      label: regionLabel(region, locale, displayNames),
      totalBps: region.snapshot && region.snapshot.rate_node_count > 0
        ? region.snapshot.download_bps + region.snapshot.upload_bps
        : 0,
    }))
    .sort((a, b) => b.totalBps - a.totalBps || b.node_count - a.node_count || a.label.localeCompare(b.label, locale))
  if (active.length === 0) return null
  const maxBps = Math.max(...active.map(r => r.totalBps), 1)

  return <section className="atlas-region-digest" aria-labelledby="atlas-region-digest">
    <header className="atlas-digest-header">
      <h2 id="atlas-region-digest"><IconGlobe size={16} />{m.overview.regionDigest}</h2>
      <span>{formatMessage(m.overview.deployedRegions, { count: active.length })}</span>
    </header>
    <div className="atlas-digest-grid">
      {active.map(region => {
        const stats = region.snapshot
        const hasRate = !!stats && stats.rate_node_count > 0
        const sharePct = hasRate ? Math.max(4, Math.round((region.totalBps / maxBps) * 100)) : 0
        const tone = region.online_count === region.node_count ? 'ok' : region.online_count > 0 ? 'warn' : 'error'
        return <Link key={region.id} to="/nodes" search={{ region: region.id }} aria-label={region.label} className="atlas-digest-region">
          <div className="atlas-digest-title">
            <span className="status-dot" data-tone={tone} />
            <h3>{region.label}</h3>
            <span><b>{region.node_count}</b></span>
          </div>
          {hasRate ? <dl className="atlas-digest-rates">
            <div><dt><IconArrowDown size={13} />{m.overview.download}</dt><dd>{formatRate(stats.download_bps)}</dd></div>
            <div><dt><IconArrowUp size={13} />{m.overview.upload}</dt><dd>{formatRate(stats.upload_bps)}</dd></div>
          </dl> : <p className="atlas-digest-missing">{!stats || stats.fresh_node_count === 0 ? m.overview.noLiveSample : m.overview.waitingRate}</p>}
          {hasRate && (
            <div className="atlas-digest-bar" aria-hidden="true">
              <i style={{ width: `${sharePct}%` }} />
            </div>
          )}
          <div className="atlas-digest-meta">
            <span>{region.online_count}/{region.node_count} {m.overview.normalSuffix}</span>
            {stats && <>
              {stats.fresh_node_count > 0 && <span>{stats.active_connections} {m.overview.activeConnections}</span>}
              <span>{stats.fresh_node_count}/{region.node_count}</span>
            </>}
          </div>
        </Link>
      })}
    </div>
  </section>
}
