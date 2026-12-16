import { useEffect, useRef, type PointerEvent } from 'react'
import landRows from './land-mask.json'
import { chrome } from '@/styles/palette.json'

export type Region = { id: string; name: string; node_count: number; online_count: number }
export type View = { lon: number; lat: number }
type Point = readonly [number, number, number]
const radians = Math.PI / 180

// Regional reference points, not inferred server positions. Unknown codes stay in the picker.
const regionViews: Readonly<Record<string, View>> = Object.freeze(Object.assign(Object.create(null), {
  sg: { lon: 103.8, lat: 1.35 }, hk: { lon: 114.15, lat: 22.32 }, jp: { lon: 137.5, lat: 36.45 },
  us: { lon: -98.5, lat: 39.8 }, de: { lon: 10.45, lat: 51.15 }, tw: { lon: 121, lat: 23.7 },
  kr: { lon: 127.8, lat: 36.3 }, gb: { lon: -2.4, lat: 54 }, uk: { lon: -2.4, lat: 54 },
  fr: { lon: 2.3, lat: 46.6 }, nl: { lon: 5.4, lat: 52.1 }, ca: { lon: -106, lat: 56 },
  au: { lon: 134, lat: -25 }, cn: { lon: 104, lat: 35 }, in: { lon: 79, lat: 22 },
  br: { lon: -52, lat: -11 }, id: { lon: 118, lat: -3 }, my: { lon: 109.2, lat: 4.2 },
  th: { lon: 101, lat: 15 }, vn: { lon: 107.5, lat: 16 }, ae: { lon: 54.2, lat: 24.4 },
}))
export const defaultView = { lon: 116, lat: 21 }

export function regionView(id: string): View | undefined {
  return regionViews[id.toLowerCase()]
}

function vector(lon: number, lat: number): Point {
  const a = lon * radians, b = lat * radians, c = Math.cos(b)
  return [c * Math.sin(a), Math.sin(b), c * Math.cos(a)]
}

const land = landRows.flatMap(([lat, ...longitudes]) => longitudes.map(lon => vector(lon, lat)))
const parallel = Array.from({ length: 9 }, (_, i) => Array.from({ length: 91 }, (_, x) => vector(x * 4 - 180, i * 18 - 72)))
const meridian = Array.from({ length: 12 }, (_, i) => Array.from({ length: 46 }, (_, y) => vector(i * 30, y * 4 - 90)))
const graticule = [...parallel, ...meridian]

function project(view: View) {
  const a = view.lon * radians, b = view.lat * radians
  const sinA = Math.sin(a), cosA = Math.cos(a), sinB = Math.sin(b), cosB = Math.cos(b)
  return ([x, y, z]: Point): Point => {
    const plane = z * cosA + x * sinA
    return [x * cosA - z * sinA, plane * sinB - y * cosB, plane * cosB + y * sinB]
  }
}

function bulb(ctx: CanvasRenderingContext2D, x: number, y: number, r: number) {
  ctx.beginPath()
  ctx.arc(x, y, r, 0, Math.PI * 2)
}
type Hotspot = { x: number; y: number; id: string }
type DrawProps = { regions: Region[]; selectedId: string; view: View }
function paint(ctx: CanvasRenderingContext2D, w: number, h: number, { regions, selectedId, view }: DrawProps): Hotspot[] {
  ctx.clearRect(0, 0, w, h)
  const cx = w * .5, cy = h * .5
  const r = Math.max(12, Math.min(w * .43, h * .447))
  const tr = project(view)
  const aura = ctx.createRadialGradient(cx - r * .14, cy - r * .08, r * .42, cx, cy, Math.min(r * 1.35, h * .498))
  aura.addColorStop(0, 'rgba(31,94,190,.45)')
  aura.addColorStop(.58, 'rgba(24,92,211,.24)')
  aura.addColorStop(1, 'rgba(31,91,209,0)')
  ctx.fillStyle = aura
  ctx.fillRect(0, 0, w, h)

  // The surrounding rings are instrument markings, not physical links or measured traffic.
  ctx.save()
  ctx.translate(cx, cy)
  ctx.rotate(-.20)
  for (const [scale, color] of [[1.15, '#274573'], [1.27, '#1e3760'], [1.39, '#213458']] as const) {
    ctx.beginPath()
    ctx.ellipse(0, 0, Math.min(r * scale, w * .495), r * scale * .71, 0, 0, Math.PI * 2)
    ctx.strokeStyle = color
    ctx.setLineDash(scale === 1.27 ? [2, 7] : [])
    ctx.stroke()
  }
  ctx.restore()

  const globe = ctx.createRadialGradient(cx - r * .29, cy - r * .32, r * .07, cx + r * .14, cy + r * .16, r * 1.15)
  globe.addColorStop(0, '#17335e')
  globe.addColorStop(.67, '#102545')
  globe.addColorStop(1, '#081326')
  bulb(ctx, cx, cy, r)
  ctx.fillStyle = globe
  ctx.fill()
  ctx.strokeStyle = '#557db5'
  ctx.lineWidth = 1.05
  ctx.stroke()
  ctx.save()
  ctx.clip()
  ctx.strokeStyle = 'rgba(137,174,241,.18)'
  ctx.lineWidth = .7
  for (const line of graticule) {
    ctx.beginPath()
    let previous = false
    for (const point of line) {
      const [x, y, z] = tr(point), visible = z >= 0
      if (visible && previous) ctx.lineTo(cx + x * r, cy + y * r)
      else if (visible) ctx.moveTo(cx + x * r, cy + y * r)
      previous = visible
    }
    ctx.stroke()
  }
  // Use three paths (not thousands of DOM nodes); the geographic mask never needs a network request.
  for (const [min, max, fill] of [[0, .34, '#4274ac'], [.34, .68, '#689de8'], [.68, 1.01, '#90bbfb']] as const) {
    ctx.beginPath()
    for (const p of land) {
      const [x, y, z] = tr(p)
      if (z < min || z >= max) continue
      const size = Math.max(.65, r * .0048) * (.64 + z * .48)
      const px = cx + r * x, py = cy + r * y
      ctx.moveTo(px + size, py)
      ctx.arc(px, py, size, 0, Math.PI * 2)
    }
    ctx.fillStyle = fill
    ctx.fill()
  }
  ctx.restore()

  const dots: Hotspot[] = []
  const markers = [...regions].sort((a, b) => Number(a.id === selectedId) - Number(b.id === selectedId))
  for (const region of markers) {
    const coord = regionView(region.id)
    if (!coord) continue
    const [x, y, z] = tr(vector(coord.lon, coord.lat))
    if (z < .05) continue
    const px = cx + r * x, py = cy + r * y
    dots.push({ x: px, y: py, id: region.id })
    const active = region.id === selectedId, incomplete = region.online_count < region.node_count
    const color = incomplete ? chrome.atlasGold : chrome.atlasGreen
    const halo = ctx.createRadialGradient(px, py, 1, px, py, active ? 24 : 17)
    halo.addColorStop(0, incomplete ? '#eeb4699c' : '#5aeece9c')
    halo.addColorStop(1, incomplete ? '#eeb46900' : '#5aeece00')
    ctx.fillStyle = halo
    ctx.fillRect(px - 25, py - 25, 50, 50)
    bulb(ctx, px, py, active ? 12 : 7)
    ctx.strokeStyle = color
    ctx.lineWidth = active ? 1.5 : .9
    ctx.stroke()
    bulb(ctx, px, py, active ? 4.3 : 2.6)
    ctx.fillStyle = color
    ctx.fill()
    if (!active) continue

    const label = region.id.toUpperCase().slice(0, 8)
    const direction = px > cx + r * .30 ? -1 : 1
    const ox = px + direction * 28, oy = py - 32
    ctx.beginPath()
    ctx.moveTo(px + direction * 13, py - 5)
    ctx.lineTo(ox, oy)
    ctx.lineTo(ox + direction * 21, oy)
    ctx.strokeStyle = color
    ctx.lineWidth = .85
    ctx.stroke()
    ctx.fillStyle = chrome.atlasInk
    ctx.font = '600 11px monospace'
    ctx.textAlign = direction > 0 ? 'left' : 'right'
    ctx.fillText(label, ox + direction * 4, oy - 6)
  }
  return dots
}

export function Globe({ regions, selectedId, view, onSpin, onSelect }: DrawProps & {
  onSpin: (x: number, y: number) => void
  onSelect: (id: string) => void
}) {
  const canvas = useRef<HTMLCanvasElement>(null)
  const hotspots = useRef<Hotspot[]>([])
  const renderedView = useRef(view)
  const drag = useRef<{ id: number; x: number; y: number; travel: number } | null>(null)
  useEffect(() => {
    const element = canvas.current
    if (!element) return
    const ctx = element.getContext('2d')
    if (!ctx) return
    let frame = 0
    const previous = renderedView.current
    const lonDelta = ((view.lon - previous.lon + 540) % 360) - 180
    const latDelta = view.lat - previous.lat
    const start = performance.now()
    const animate = !drag.current && !window.matchMedia('(prefers-reduced-motion: reduce)').matches
      && Math.max(Math.abs(lonDelta), Math.abs(latDelta)) > 5
    const draw = (now: number) => {
      const { width, height } = element.getBoundingClientRect()
      if (!width || !height) return
      const dpr = Math.min(window.devicePixelRatio || 1, 2)
      const pw = Math.ceil(width * dpr), ph = Math.ceil(height * dpr)
      if (element.width !== pw) element.width = pw
      if (element.height !== ph) element.height = ph
      const progress = animate ? Math.max(0, Math.min(1, (now - start) / 380)) : 1
      const eased = 1 - (1 - progress) ** 3
      const current = progress >= 1 ? view : { lon: previous.lon + lonDelta * eased, lat: previous.lat + latDelta * eased }
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
      hotspots.current = paint(ctx, width, height, { regions, selectedId, view: current })
      renderedView.current = current
      if (progress < 1) frame = requestAnimationFrame(draw)
    }
    const render = () => {
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(draw)
    }
    render()
    const observer = new ResizeObserver(render)
    observer.observe(element)
    return () => { observer.disconnect(); cancelAnimationFrame(frame) }
  }, [regions, selectedId, view])

  function start(e: PointerEvent<HTMLCanvasElement>) {
    if (!e.isPrimary || e.button !== 0) return
    drag.current = { id: e.pointerId, x: e.clientX, y: e.clientY, travel: 0 }
    e.currentTarget.setPointerCapture(e.pointerId)
  }
  function move(e: PointerEvent<HTMLCanvasElement>) {
    const active = drag.current
    if (!active || active.id !== e.pointerId) return
    const dx = active.x - e.clientX, dy = active.y - e.clientY
    active.travel += Math.hypot(dx, dy)
    active.x = e.clientX
    active.y = e.clientY
    if (active.travel <= 4) return
    onSpin(dx * .48, -dy * .36)
  }
  function end(e: PointerEvent<HTMLCanvasElement>) {
    const active = drag.current
    if (!active || active.id !== e.pointerId) return
    drag.current = null
    if (active.travel > 4) return
    const bounds = e.currentTarget.getBoundingClientRect()
    const px = e.clientX - bounds.left, py = e.clientY - bounds.top
    const hit = hotspots.current.reduce<{ id?: string; distance: number }>((closest, p) => {
      const distance = Math.hypot(px - p.x, py - p.y)
      return distance < closest.distance ? { id: p.id, distance } : closest
    }, { distance: 16 })
    if (hit.id) onSelect(hit.id)
  }

  return <canvas ref={canvas} aria-hidden="true" className="atlas-globe"
    onPointerDown={start} onPointerMove={move} onPointerUp={end}
    onPointerCancel={() => { drag.current = null }} onLostPointerCapture={() => { drag.current = null }} />
}
