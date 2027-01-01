import { useMemo, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { BarChart3, List } from 'lucide-react'
import type { Schema } from '@/api/types'
import { IconArrowDown, IconArrowUp, IconArrowUpRight } from '@/components/ui/icons'
import {
  buildDailyTrafficBars,
  resolveDailyTotalBytes,
  shouldShowDailyTick,
  type DailyTrafficWindow,
} from '@/lib/daily-traffic'
import { byteParts, exactBytes, formatBytes } from '@/lib/format'
import { useI18n } from '@/lib/i18n'

const WINDOW_OPTIONS: readonly DailyTrafficWindow[] = [7, 14, 30]

export function OverviewDailyTraffic({
  data,
  days,
  onDaysChange,
  loading,
  error,
  onRetry,
}: {
  data?: Schema['OverviewDailyTraffic']
  days: DailyTrafficWindow
  onDaysChange: (days: DailyTrafficWindow) => void
  loading: boolean
  error?: unknown
  onRetry: () => void
}) {
  const { m, t } = useI18n()
  const [selectedDate, setSelectedDate] = useState<string | null>(null)
  const [hoveredDate, setHoveredDate] = useState<string | null>(null)
  const [viewMode, setViewMode] = useState<'bars' | 'table'>('bars')

  const items = useMemo(() => data?.items ?? [], [data?.items])
  const todayDate = data?.today?.date ?? items[items.length - 1]?.date ?? ''

  const effectiveSelectedDate = useMemo(() => {
    if (selectedDate && items.some(item => item.date === selectedDate)) return selectedDate
    return todayDate
  }, [items, selectedDate, todayDate])

  const activeDate = hoveredDate && items.some(item => item.date === hoveredDate)
    ? hoveredDate
    : effectiveSelectedDate

  const activeItem = useMemo(
    () => items.find(item => item.date === activeDate) ?? data?.today ?? items[items.length - 1],
    [activeDate, data?.today, items],
  )

  const bars = useMemo(
    () => buildDailyTrafficBars(items, todayDate, m.overview.today),
    [items, todayDate, m.overview.today],
  )

  const reversedBars = useMemo(() => [...bars].reverse(), [bars])

  const activeTotal = activeItem ? resolveDailyTotalBytes(activeItem) : null
  const activeUnavailable = !activeItem || activeTotal === null || activeItem.status === 'unavailable'
  const activeTotalParts = !activeUnavailable && activeTotal !== null ? byteParts(activeTotal) : null
  const activeIsToday = Boolean(activeItem && activeItem.date === todayDate)
  const activeDateLabel = activeItem
    ? (activeIsToday ? `${m.overview.today} · ${activeItem.date.slice(5).replace('-', '/')}` : activeItem.date.slice(5).replace('-', '/'))
    : ''

  const detailSearch = activeItem
    ? { traffic_view: 'ledger' as const, from: activeItem.date, to: activeItem.date }
    : { traffic_view: 'ledger' as const }

  const hasRangeData = Boolean(data && data.known_days > 0)

  return (
    <section className="atlas-daily" aria-labelledby="atlas-daily-title">
      <div className="atlas-daily-head">
        <div className="atlas-daily-title-group">
          <h2 id="atlas-daily-title">{m.overview.dailyTraffic}</h2>
          {activeDateLabel && (
            <span className="atlas-daily-date-chip" data-today={activeIsToday ? 'true' : 'false'}>
              {activeDateLabel}
            </span>
          )}
          {activeItem?.status === 'partial' && (
            <span className="atlas-daily-partial" title={m.overview.dailyPartialHint}>
              <i aria-hidden="true" />
              {m.overview.dailyPartial}
            </span>
          )}
          {effectiveSelectedDate !== todayDate && todayDate && (
            <button
              type="button"
              className="atlas-daily-reset"
              onClick={() => {
                setHoveredDate(null)
                setSelectedDate(todayDate)
              }}
            >
              {m.overview.backToToday}
            </button>
          )}
        </div>
        <div className="atlas-daily-controls">
          <div className="atlas-daily-window" role="group" aria-label={m.overview.dailyTraffic}>
            {WINDOW_OPTIONS.map(option => (
              <button
                key={option}
                type="button"
                aria-pressed={days === option}
                onClick={() => {
                  setHoveredDate(null)
                  onDaysChange(option)
                }}
              >
                {t(m.overview.dailyDays, { days: option })}
              </button>
            ))}
          </div>
          <button
            type="button"
            className="atlas-daily-mode-btn"
            aria-label={viewMode === 'bars' ? m.overview.dailyTableView : m.overview.dailyChartView}
            title={viewMode === 'bars' ? m.overview.dailyTableView : m.overview.dailyChartView}
            aria-pressed={viewMode === 'table'}
            onClick={() => setViewMode(prev => (prev === 'bars' ? 'table' : 'bars'))}
          >
            {viewMode === 'bars' ? <List size={13} aria-hidden="true" /> : <BarChart3 size={13} aria-hidden="true" />}
          </button>
          <Link to="/usage" search={detailSearch} className="atlas-daily-link" title={m.overview.dailyDetails}>
            <span>{m.overview.dailyDetails}</span>
            <IconArrowUpRight size={12} />
          </Link>
        </div>
      </div>

      {loading && !data ? (
        <div className="atlas-daily-skeleton" aria-busy="true">
          <div className="atlas-daily-skeleton-summary" />
          <div className="atlas-daily-skeleton-bars">
            {Array.from({ length: 7 }).map((_, idx) => (
              <span key={idx} style={{ height: `${28 + ((idx * 17) % 52)}%` }} />
            ))}
          </div>
        </div>
      ) : error && !data ? (
        <div className="atlas-daily-empty" role="alert">
          <span>{m.overview.dailyLoadError}</span>
          <button type="button" onClick={onRetry}>{m.common.retry}</button>
        </div>
      ) : (
        <>
          <div className="atlas-daily-metrics">
            <div className="atlas-daily-total" title={!activeUnavailable && activeTotal ? exactBytes(activeTotal) : undefined}>
              <span className="atlas-daily-metric-label">{m.overview.totalUsed}</span>
              {activeTotalParts ? (
                <div className="atlas-daily-total-value">
                  <strong>{activeTotalParts.value}</strong>
                  {activeTotalParts.unit && <span>{activeTotalParts.unit}</span>}
                </div>
              ) : (
                <div className="atlas-daily-total-value is-empty">
                  <strong>—</strong>
                  <span>{m.overview.dailyUnavailable}</span>
                </div>
              )}
            </div>
            <div className="atlas-daily-split">
              <span title={!activeUnavailable && activeItem?.download_bytes ? exactBytes(activeItem.download_bytes) : undefined}>
                <IconArrowDown size={13} className="atlas-daily-down-icon" />
                <span className="atlas-daily-dir-label">{m.overview.download}</span>
                <b>{activeUnavailable ? '—' : formatBytes(activeItem?.download_bytes)}</b>
              </span>
              <span title={!activeUnavailable && activeItem?.upload_bytes ? exactBytes(activeItem.upload_bytes) : undefined}>
                <IconArrowUp size={13} className="atlas-daily-up-icon" />
                <span className="atlas-daily-dir-label">{m.overview.upload}</span>
                <b>{activeUnavailable ? '—' : formatBytes(activeItem?.upload_bytes)}</b>
              </span>
            </div>
          </div>

          {viewMode === 'bars' ? (
            <div className="atlas-daily-chart-wrap">
              <div
                className="atlas-daily-bars"
                data-density={days > 14 ? 'dense' : days > 7 ? 'medium' : 'normal'}
                style={{ gridTemplateColumns: `repeat(${Math.max(bars.length, 1)}, minmax(0, 1fr))` }}
                onMouseLeave={() => setHoveredDate(null)}
              >
                {bars.map((bar, idx) => {
                  const isActive = bar.item.date === activeDate
                  const isSelected = bar.item.date === effectiveSelectedDate
                  const showTick = shouldShowDailyTick(idx, bars.length)
                  const dayTotalStr = resolveDailyTotalBytes(bar.item)
                  const ariaText = bar.unavailable || dayTotalStr === null
                    ? `${bar.item.date} ${m.overview.dailyUnavailable}`
                    : `${bar.item.date} ${m.overview.totalUsed} ${formatBytes(dayTotalStr)} ${m.overview.download} ${formatBytes(bar.item.download_bytes)} ${m.overview.upload} ${formatBytes(bar.item.upload_bytes)}`
                  return (
                    <button
                      key={bar.item.date}
                      type="button"
                      className="atlas-daily-bar-btn"
                      data-active={isActive ? 'true' : 'false'}
                      data-selected={isSelected ? 'true' : 'false'}
                      data-status={bar.item.status}
                      aria-pressed={isSelected}
                      aria-label={ariaText}
                      onMouseEnter={() => setHoveredDate(bar.item.date)}
                      onFocus={() => setHoveredDate(bar.item.date)}
                      onBlur={() => setHoveredDate(null)}
                      onClick={() => setSelectedDate(bar.item.date)}
                    >
                      <span className="atlas-daily-bar-track" aria-hidden="true">
                        {bar.unavailable ? (
                          <i className="atlas-daily-bar-missing" />
                        ) : bar.isZero ? (
                          <i className="atlas-daily-bar-zero" />
                        ) : (
                          <span className="atlas-daily-bar-stack" style={{ height: `${bar.heightPct}%` }}>
                            {bar.uploadPct > 0 && <i className="up" style={{ flexGrow: bar.uploadPct }} />}
                            {bar.downloadPct > 0 && <i className="down" style={{ flexGrow: bar.downloadPct }} />}
                          </span>
                        )}
                      </span>
                      <span className="atlas-daily-bar-tick" data-visible={showTick ? 'true' : 'false'}>
                        {showTick ? bar.shortDate : ''}
                      </span>
                    </button>
                  )
                })}
              </div>
              <div className="atlas-daily-foot">
                {hasRangeData && data ? (
                  <span title={exactBytes(data.total_bytes)}>
                    {t(m.overview.dailyRangeTotal, { days: data.days })}{' '}
                    <b>{formatBytes(data.total_bytes)}</b>
                    <span className="atlas-daily-foot-split">
                      {' '}· ↓ {formatBytes(data.total_download_bytes)} · ↑ {formatBytes(data.total_upload_bytes)}
                    </span>
                  </span>
                ) : (
                  <span>{m.overview.dailyNoData}</span>
                )}
              </div>
            </div>
          ) : (
            <div className="atlas-daily-table-wrap">
              <table className="atlas-daily-table">
                <thead>
                  <tr>
                    <th>{m.overview.dailyDateCol}</th>
                    <th>{m.overview.totalUsed}</th>
                    <th>{m.overview.download}</th>
                    <th>{m.overview.upload}</th>
                    <th aria-label={m.overview.dailyDetails} />
                  </tr>
                </thead>
                <tbody>
                  {reversedBars.map(bar => {
                    const isSelected = bar.item.date === effectiveSelectedDate
                    const dayTotalStr = resolveDailyTotalBytes(bar.item)
                    const label = bar.item.date === todayDate
                      ? `${m.overview.today} · ${bar.item.date.slice(5).replace('-', '/')}`
                      : bar.item.date.slice(5).replace('-', '/')
                    return (
                      <tr
                        key={bar.item.date}
                        data-selected={isSelected ? 'true' : 'false'}
                        onClick={() => setSelectedDate(bar.item.date)}
                      >
                        <td className="atlas-daily-td-date">
                          <span>{label}</span>
                          {bar.item.status === 'partial' && (
                            <i className="atlas-daily-dot-partial" title={m.overview.dailyPartialHint} aria-hidden="true" />
                          )}
                        </td>
                        <td className="atlas-daily-td-total" title={!bar.unavailable && dayTotalStr ? exactBytes(dayTotalStr) : undefined}>
                          {bar.unavailable ? <span className="atlas-dim">{m.overview.dailyUnavailable}</span> : formatBytes(dayTotalStr)}
                        </td>
                        <td title={!bar.unavailable && bar.item.download_bytes ? exactBytes(bar.item.download_bytes) : undefined}>
                          {bar.unavailable ? '—' : formatBytes(bar.item.download_bytes)}
                        </td>
                        <td title={!bar.unavailable && bar.item.upload_bytes ? exactBytes(bar.item.upload_bytes) : undefined}>
                          {bar.unavailable ? '—' : formatBytes(bar.item.upload_bytes)}
                        </td>
                        <td className="atlas-daily-td-link">
                          <Link
                            to="/usage"
                            search={{ traffic_view: 'ledger', from: bar.item.date, to: bar.item.date }}
                            aria-label={`${bar.item.date} ${m.overview.dailyDetails}`}
                            onClick={event => event.stopPropagation()}
                          >
                            <IconArrowUpRight size={12} />
                          </Link>
                        </td>
                      </tr>
                    )
                  })}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}
    </section>
  )
}
