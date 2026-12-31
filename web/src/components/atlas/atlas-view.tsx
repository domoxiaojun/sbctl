import { useMemo, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { Select } from 'antd'
import { IconArrowRight, IconChevronLeft, IconChevronRight, IconCrosshair, IconGlobe, IconPin } from '@/components/ui/icons'
import { useI18n } from '@/lib/i18n'
import { Globe } from './globe'
import { defaultView, regionView, type Region } from './regions'

export function AtlasView({ regions }: { regions: Region[] }) {
  const { m, tr } = useI18n()
  const defaultId = useMemo(() => regions.find(r => r.id === 'sg')?.id ?? regions.find(r => regionView(r.id))?.id ?? regions[0]?.id ?? '', [regions])
  const [selection, setSelection] = useState('')
  const [camera, setCamera] = useState<{ key: string; lon: number; lat: number }>()
  const [mode, setMode] = useState<'globe' | 'list'>('globe')
  const selected = regions.find(region => region.id === selection) ?? regions.find(region => region.id === defaultId)
  const id = selected?.id ?? ''
  const reference = regionView(id)
  const base = selection && reference ? reference : defaultView
  const view = camera?.key === id ? camera : base
  const shownRegions = useMemo(() => [...regions].sort((a, b) => b.node_count - a.node_count || a.id.localeCompare(b.id)), [regions])
  const select = (next: string) => {
    setSelection(next)
    setCamera(undefined)
  }
  const spin = (x: number, y: number) => {
    setCamera(current => {
      const from = current?.key === id ? current : base
      return { key: id, lon: ((from.lon + x + 540) % 360) - 180, lat: Math.max(-78, Math.min(78, from.lat + y)) }
    })
  }

  return <div className="atlas-view" aria-label={m.overview.regionDistribution}>
    <header className="atlas-view-head">
      <div className="atlas-view-id"><IconGlobe size={14} />{m.overview.regionDistribution}</div>
      <div className="atlas-toggle" aria-label={m.overview.regionDistribution} role="group">
        <button type="button" aria-pressed={mode === 'globe'} onClick={() => setMode('globe')}>{m.overview.globe}</button>
        <button type="button" aria-pressed={mode === 'list'} onClick={() => setMode('list')}>{m.overview.list}</button>
      </div>
    </header>
    {mode === 'globe' ? <div className="atlas-stage">
      <Globe regions={shownRegions} selectedId={id} view={view} onSpin={spin} onSelect={select} />
      <div className="atlas-spin" role="group" aria-label="旋转地球">
        <button type="button" aria-label="向左转动地球" title="向左转动地球" onClick={() => spin(-35, 0)}><IconChevronLeft size={15} /></button>
        <button type="button" aria-label="重置地球视角" title="重置地球视角" onClick={() => setCamera(undefined)}><IconCrosshair size={14} /></button>
        <button type="button" aria-label="向右转动地球" title="向右转动地球" onClick={() => spin(35, 0)}><IconChevronRight size={15} /></button>
      </div>
    </div> : <div className="atlas-region-list">
      {shownRegions.length > 0 ? <ul>{shownRegions.map(region => <li key={region.id}>
        <Link to="/nodes" search={{ region: region.id }} className="atlas-region-row">
          <span><b>{region.id.toUpperCase()}</b>{region.name}</span><span>{region.online_count}/{region.node_count} 正常 <IconArrowRight size={13} /></span>
        </Link>
      </li>)}</ul> : <p>还没有已登记的节点。</p>}
    </div>}
    <div className="atlas-region-focus">
      {selected ? <>
        <div className="atlas-region-picker">
          <IconPin size={14} />
          <Select
            aria-label="选择地区"
            variant="borderless"
            size="small"
            popupMatchSelectWidth={false}
            value={id}
            onChange={select}
            className="min-w-28 font-semibold"
            options={shownRegions.map(region => ({ value: region.id, label: `${tr(region.name)} · ${region.id.toUpperCase()}` }))}
          />
        </div>
        <div className="atlas-region-copy" aria-live="polite">
          <span>{selected.online_count}/{selected.node_count} {m.overview.normalSuffix}</span>
          {!reference && <span>—</span>}
        </div>
        <Link to="/nodes" search={{ region: id }} className="atlas-region-open">{m.overview.viewNodes} <IconArrowRight size={13} /></Link>
      </> : <span className="atlas-no-regions"><IconGlobe size={14} />{m.overview.noNodes}</span>}
    </div>
    <p className="atlas-map-note">{mode === 'globe' ? m.overview.globeNote : m.overview.listNote}</p>
  </div>
}
