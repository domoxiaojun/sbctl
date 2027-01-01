import { useMemo, useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Button, Select } from 'antd'
import { Sparkles } from 'lucide-react'
import { api } from '@/api/client'
import { IconArrowRight, IconChevronLeft, IconChevronRight, IconCrosshair, IconGlobe, IconPin } from '@/components/ui/icons'
import { generateIdempotencyKey } from '@/lib/format'
import { useI18n } from '@/lib/i18n'
import { toast } from '@/lib/toast'
import { Globe } from './globe'
import type { GlobeArc } from './globe-arcs'
import { defaultView, formatRegionName, isUnknownRegionCode, regionView, type Region } from './regions'

export function AtlasView({ regions, arcs, paused = false }: { regions: Region[]; arcs?: GlobeArc[]; paused?: boolean }) {
  const { locale, m } = useI18n()
  const client = useQueryClient()
  const shownRegions = useMemo(
    () => [...regions].sort((a, b) => b.node_count - a.node_count || a.id.localeCompare(b.id)),
    [regions],
  )
  const defaultId = useMemo(
    () => shownRegions.find(r => regionView(r.id))?.id ?? shownRegions[0]?.id ?? '',
    [shownRegions],
  )
  const [selection, setSelection] = useState('')
  const [camera, setCamera] = useState<{ key: string; lon: number; lat: number }>()
  const [mode, setMode] = useState<'globe' | 'list'>('globe')
  const selected = shownRegions.find(region => region.id === selection) ?? shownRegions.find(region => region.id === defaultId)
  const id = selected?.id ?? ''
  const reference = regionView(id)
  const base = reference ?? defaultView
  const view = camera?.key === id ? camera : base
  const unknownNodesCount = useMemo(
    () => shownRegions.filter(r => isUnknownRegionCode(r.id)).reduce((sum, r) => sum + r.node_count, 0),
    [shownRegions],
  )
  const unmappedNodesCount = useMemo(
    () => shownRegions.filter(r => !regionView(r.id)).reduce((sum, r) => sum + r.node_count, 0),
    [shownRegions],
  )
  const detectRegions = useMutation({
    mutationFn: () => api.autoDetectNodeRegions(generateIdempotencyKey()),
    onSuccess: async res => {
      if (res.updated_count > 0) {
        toast.success(`已自动识别 ${res.updated_count} 台节点的地区${res.remaining_count > 0 ? `（仍有 ${res.remaining_count} 台需手动指定）` : ''}`)
      } else if (res.remaining_count > 0) {
        toast.info(`暂未能通过离线 IP 库或节点名识别剩余 ${res.remaining_count} 台节点，可在「系统 → 离线 IP 归属地库」更新后重试或手动编辑`)
      } else {
        toast.info('所有节点均已配置地区')
      }
      await Promise.all([
        client.invalidateQueries({ queryKey: ['overview'] }),
        client.invalidateQueries({ queryKey: ['nodes'] }),
      ])
    },
    onError: error => toast.error(error.message),
  })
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
      <Globe regions={shownRegions} selectedId={id} view={view} arcs={arcs} paused={paused} onSpin={spin} onSelect={select} />
      <div className="atlas-spin" role="group" aria-label="旋转地球">
        <button type="button" aria-label="向左转动地球" title="向左转动地球" onClick={() => spin(-35, 0)}><IconChevronLeft size={15} /></button>
        <button type="button" aria-label="重置地球视角" title="重置地球视角" onClick={() => setCamera(undefined)}><IconCrosshair size={14} /></button>
        <button type="button" aria-label="向右转动地球" title="向右转动地球" onClick={() => spin(35, 0)}><IconChevronRight size={15} /></button>
      </div>
    </div> : <div className="atlas-region-list">
      {shownRegions.length > 0 ? <ul>{shownRegions.map(region => <li key={region.id}>
        <Link to="/nodes" search={{ region: region.id }} className="atlas-region-row">
          <span><b>{region.id.toUpperCase()}</b>{formatRegionName(region.id, locale, region.name)}</span>
          <span>{region.online_count}/{region.node_count} {m.overview.normalSuffix} <IconArrowRight size={13} /></span>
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
            options={shownRegions.map(region => ({
              value: region.id,
              label: `${formatRegionName(region.id, locale, region.name)} · ${region.id.toUpperCase()}`,
            }))}
          />
        </div>
        <div className="atlas-region-copy" aria-live="polite">
          <span>{selected.online_count}/{selected.node_count} {m.overview.normalSuffix}</span>
          {!reference && <span>· 未标注坐标</span>}
        </div>
        <Link to="/nodes" search={{ region: id }} className="atlas-region-open">{m.overview.viewNodes} <IconArrowRight size={13} /></Link>
      </> : <span className="atlas-no-regions"><IconGlobe size={14} />{m.overview.noNodes}</span>}
    </div>
    <div className="atlas-map-note flex flex-wrap items-center justify-center gap-x-2 gap-y-1">
      <span>{mode === 'globe' ? m.overview.globeNote : m.overview.listNote}</span>
      {mode === 'globe' && arcs && arcs.length > 0 && (
        <span className="inline-flex items-center gap-1.5 text-cyan-500">
          <span>·</span>
          <span className="h-1.5 w-1.5 rounded-full bg-cyan-400 animate-pulse" />
          <span>{`实时连接 ${arcs.length} 条`}</span>
        </span>
      )}
      {unmappedNodesCount > 0 && (
        <span className="inline-flex items-center gap-1.5 text-warning">
          <span>· {unknownNodesCount > 0 ? `${unknownNodesCount} 台待识别地区未在地球标注` : `${unmappedNodesCount} 台节点未匹配地球坐标`}</span>
          {unknownNodesCount > 0 && (
            <Button
              size="small"
              type="link"
              className="!h-auto !px-1 !py-0 !text-[11px]"
              icon={<Sparkles size={11} />}
              loading={detectRegions.isPending}
              onClick={() => detectRegions.mutate()}
            >
              自动识别地区
            </Button>
          )}
        </span>
      )}
    </div>
  </div>
}
