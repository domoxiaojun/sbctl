import { lazy, Suspense, useMemo, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { ArrowRight, ChevronDown, ChevronLeft, ChevronRight, Crosshair, Globe2, MapPin, Radar } from 'lucide-react'
import { defaultView, regionView, type Region } from './regions'

const Globe = lazy(() => import('./globe').then(m => ({ default: m.Globe })))

export function AtlasView({ regions }: { regions: Region[] }) {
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

  return <div className="atlas-view" aria-label="节点分布">
    <header className="atlas-view-head">
      <div className="atlas-view-id"><Globe2 size={14} />地区分布</div>
      <div className="atlas-toggle" aria-label="地区展示方式" role="group">
        <button type="button" aria-pressed={mode === 'globe'} onClick={() => setMode('globe')}>地球</button>
        <button type="button" aria-pressed={mode === 'list'} onClick={() => setMode('list')}>列表</button>
      </div>
    </header>
    {mode === 'globe' ? <div className="atlas-stage">
      <Suspense fallback={<div className="absolute inset-0 grid place-items-center text-xs text-muted-foreground">正在加载地球仪…</div>}>
        <Globe regions={shownRegions} selectedId={id} view={view} onSpin={spin} onSelect={select} />
      </Suspense>
      <div className="atlas-spin" role="group" aria-label="旋转地球">
        <button type="button" aria-label="向左转动地球" title="向左转动地球" onClick={() => spin(-35, 0)}><ChevronLeft size={17} /></button>
        <button type="button" aria-label="重置地球视角" title="重置地球视角" onClick={() => setCamera(undefined)}><Crosshair size={15} /></button>
        <button type="button" aria-label="向右转动地球" title="向右转动地球" onClick={() => spin(35, 0)}><ChevronRight size={17} /></button>
      </div>
    </div> : <div className="atlas-region-list">
      {shownRegions.length > 0 ? <ul>{shownRegions.map(region => <li key={region.id}>
        <Link to="/nodes" search={{ region: region.id }} className="atlas-region-row">
          <span><b>{region.id.toUpperCase()}</b>{region.name}</span><span>{region.online_count}/{region.node_count} 正常 <ArrowRight size={14} /></span>
        </Link>
      </li>)}</ul> : <p>还没有已登记的节点。</p>}
    </div>}
    <div className="atlas-region-focus">
      {selected ? <>
        <label className="atlas-region-picker">
          <MapPin size={15} aria-hidden="true" />
          <select aria-label="选择地区" value={id} onChange={e => select(e.target.value)}>
            {shownRegions.map(region => <option key={region.id} value={region.id}>{region.name} · {region.id.toUpperCase()}</option>)}
          </select>
          <ChevronDown size={14} className="opacity-65" aria-hidden="true" />
        </label>
        <div className="atlas-region-copy" aria-live="polite">
          <span>{selected.online_count}/{selected.node_count} 台正常</span>
          {!reference && <span>未标注地理位置</span>}
        </div>
        <Link to="/nodes" search={{ region: id }} className="atlas-region-open">查看节点 <ArrowRight size={15} /></Link>
      </> : <span className="atlas-no-regions"><Radar size={16} />还没有已登记的节点</span>}
    </div>
    <p className="atlas-map-note">{mode === 'globe' ? '标记为地区参考位置，并非服务器坐标' : '地区范围按节点登记信息统计'}</p>
  </div>
}
