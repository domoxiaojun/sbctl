import { useEffect, useMemo, useRef, type PointerEvent } from 'react'
import landRows from './land-mask.json'
import { regionView, type Region, type View } from '@/shared/lib/regions'
import type { GlobeArc } from './globe-arcs'
import palette from '@/styles/palette.json'
import { useTheme } from '@/shared/lib/theme'

type Point = readonly [number, number, number]
const radians = Math.PI / 180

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

function roundedRect(ctx: CanvasRenderingContext2D, x: number, y: number, w: number, h: number, radius: number) {
  const r = Math.min(radius, w / 2, h / 2)
  ctx.beginPath()
  ctx.moveTo(x + r, y)
  ctx.arcTo(x + w, y, x + w, y + h, r)
  ctx.arcTo(x + w, y + h, x, y + h, r)
  ctx.arcTo(x, y + h, x, y, r)
  ctx.arcTo(x, y, x + w, y, r)
  ctx.closePath()
}

type Hotspot = { x: number; y: number; id: string }
type PreparedArc = {
  kind: GlobeArc['kind']
  weight: number
  points: Point[]
}
type DrawProps = { regions: Region[]; selectedId: string; view: View; preparedArcs?: PreparedArc[] }

const ARC_STEPS = 26

function prepareGlobeArcs(arcs?: GlobeArc[]): PreparedArc[] {
  if (!arcs?.length) return []
  return arcs.map(arc => {
    const v0 = vector(arc.fromLon, arc.fromLat)
    const v1 = vector(arc.toLon, arc.toLat)
    const dot = Math.max(-1, Math.min(1, v0[0] * v1[0] + v0[1] * v1[1] + v0[2] * v1[2]))
    const angle = Math.acos(dot)
    const lift = Math.min(0.32, Math.max(0.08, angle * 0.16))
    const points: Point[] = []
    for (let s = 0; s <= ARC_STEPS; s++) {
      points.push(slerpArcPoint(v0, v1, s / ARC_STEPS, lift))
    }
    return { kind: arc.kind, weight: arc.weight, points }
  })
}

function slerpArcPoint(a: Point, b: Point, t: number, lift: number): Point {
  const dot = Math.max(-1, Math.min(1, a[0] * b[0] + a[1] * b[1] + a[2] * b[2]))
  const omega = Math.acos(dot)
  let x: number
  let y: number
  let z: number
  if (omega < 1e-4) {
    x = a[0] + (b[0] - a[0]) * t
    y = a[1] + (b[1] - a[1]) * t
    z = a[2] + (b[2] - a[2]) * t
  } else {
    const sinO = Math.sin(omega)
    const w0 = Math.sin((1 - t) * omega) / sinO
    const w1 = Math.sin(t * omega) / sinO
    x = a[0] * w0 + b[0] * w1
    y = a[1] * w0 + b[1] * w1
    z = a[2] * w0 + b[2] * w1
  }
  const len = Math.hypot(x, y, z) || 1
  const alt = 1 + lift * Math.sin(t * Math.PI)
  return [(x / len) * alt, (y / len) * alt, (z / len) * alt]
}

const IDLE_FRAME_INTERVAL_MS = 66 // ~15fps for ambient pulse/satellite when camera is stationary

/**
 * Renders the heavy static globe layers (aura, graticule, 3D land dot matrix,
 * sphere shading, rim light, specular highlight, static orbital tracks) onto an
 * offscreen canvas that is reused across frames whenever view/size/theme are unchanged.
 */
function paintStaticGlobe(
  ctx: CanvasRenderingContext2D,
  w: number,
  h: number,
  view: View,
  mode: 'light' | 'dark',
) {
  const tone = palette.globe[mode]
  const isDark = mode === 'dark'
  ctx.clearRect(0, 0, w, h)
  const cx = w * .5, cy = h * .5
  const r = Math.max(12, Math.min(w * .425, h * .442))
  const tr = project(view)

  // Deep atmospheric aura behind the globe.
  const aura = ctx.createRadialGradient(cx - r * .14, cy - r * .08, r * .42, cx, cy, Math.min(r * 1.42, h * .5))
  aura.addColorStop(0, tone.auraCore)
  aura.addColorStop(.54, tone.auraMiddle)
  aura.addColorStop(1, tone.auraOuter)
  ctx.fillStyle = aura
  ctx.fillRect(0, 0, w, h)

  const orbitRx = Math.min(r * 1.34, w * .485)
  const orbitRy = r * .31
  const orbitTilt = -.21

  // Back half of primary orbital ring + faint counter-tilted telemetry guide (behind the sphere).
  ctx.save()
  ctx.translate(cx, cy)
  ctx.rotate(.44)
  ctx.beginPath()
  ctx.setLineDash([2.5, 5.5])
  ctx.ellipse(0, 0, Math.min(r * 1.24, w * .46), r * .24, 0, Math.PI, Math.PI * 2)
  ctx.strokeStyle = isDark ? 'rgba(56, 189, 248, 0.16)' : 'rgba(0, 102, 255, 0.14)'
  ctx.lineWidth = .85
  ctx.stroke()
  ctx.setLineDash([])
  ctx.restore()

  ctx.save()
  ctx.translate(cx, cy)
  ctx.rotate(orbitTilt)
  ctx.beginPath()
  ctx.ellipse(0, 0, orbitRx, orbitRy, 0, Math.PI, Math.PI * 2)
  ctx.strokeStyle = isDark ? 'rgba(56, 189, 248, 0.22)' : 'rgba(56, 189, 248, 0.30)'
  ctx.lineWidth = .95
  ctx.stroke()
  ctx.restore()

  // Sphere base shading.
  const globe = ctx.createRadialGradient(cx - r * .30, cy - r * .32, r * .06, cx + r * .14, cy + r * .16, r * 1.15)
  globe.addColorStop(0, tone.shellCore)
  globe.addColorStop(.66, tone.shellMiddle)
  globe.addColorStop(1, tone.shellEdge)
  bulb(ctx, cx, cy, r)
  ctx.fillStyle = globe
  ctx.fill()

  ctx.save()
  ctx.clip()

  // Graticule lines (equator slightly more luminous for spatial orientation).
  ctx.lineWidth = .7
  for (let idx = 0; idx < graticule.length; idx++) {
    const line = graticule[idx]
    ctx.strokeStyle = idx === 4
      ? (isDark ? 'rgba(56, 189, 248, 0.25)' : 'rgba(0, 102, 255, 0.22)')
      : tone.grid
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

  // Single-pass projection into three shading buckets (cached offscreen when camera is stationary).
  const bucketLow: number[] = []
  const bucketMid: number[] = []
  const bucketHigh: number[] = []
  const baseDot = Math.max(.68, r * .005)
  for (const p of land) {
    const [x, y, z] = tr(p)
    if (z < 0) continue
    const size = baseDot * (.64 + z * .5)
    const px = cx + r * x, py = cy + r * y
    if (z < .34) bucketLow.push(px, py, size)
    else if (z < .68) bucketMid.push(px, py, size)
    else bucketHigh.push(px, py, size)
  }
  for (const [pts, fill] of [[bucketLow, tone.landLow], [bucketMid, tone.landMid], [bucketHigh, tone.landHigh]] as const) {
    if (!pts.length) continue
    ctx.beginPath()
    for (let i = 0; i < pts.length; i += 3) {
      const px = pts[i], py = pts[i + 1], size = pts[i + 2]
      ctx.moveTo(px + size, py)
      ctx.arc(px, py, size, 0, Math.PI * 2)
    }
    ctx.fillStyle = fill
    ctx.fill()
  }

  // Fresnel atmospheric rim light + specular glass reflection inside the sphere clip.
  const rim = ctx.createRadialGradient(cx, cy, r * .72, cx, cy, r * 1.01)
  rim.addColorStop(0, 'rgba(56, 189, 248, 0)')
  rim.addColorStop(.78, isDark ? 'rgba(56, 189, 248, 0.08)' : 'rgba(0, 102, 255, 0.05)')
  rim.addColorStop(1, isDark ? 'rgba(125, 211, 252, 0.34)' : 'rgba(6, 182, 212, 0.24)')
  ctx.fillStyle = rim
  ctx.fillRect(cx - r, cy - r, r * 2, r * 2)

  const spec = ctx.createRadialGradient(cx - r * .36, cy - r * .38, r * .02, cx - r * .28, cy - r * .30, r * .62)
  spec.addColorStop(0, isDark ? 'rgba(224, 242, 254, 0.14)' : 'rgba(255, 255, 255, 0.65)')
  spec.addColorStop(1, 'rgba(255, 255, 255, 0)')
  ctx.fillStyle = spec
  ctx.fillRect(cx - r, cy - r, r * 2, r * 2)

  ctx.restore()

  // Crisp sphere atmospheric rim stroke.
  bulb(ctx, cx, cy, r)
  ctx.strokeStyle = tone.shellStroke
  ctx.lineWidth = 1.15
  ctx.stroke()

  // Front half of orbital rings (passing cleanly in front of the sphere).
  ctx.save()
  ctx.translate(cx, cy)
  ctx.rotate(.44)
  ctx.beginPath()
  ctx.setLineDash([2.5, 5.5])
  ctx.ellipse(0, 0, Math.min(r * 1.24, w * .46), r * .24, 0, 0, Math.PI)
  ctx.strokeStyle = isDark ? 'rgba(45, 212, 191, 0.24)' : 'rgba(6, 182, 212, 0.22)'
  ctx.lineWidth = .9
  ctx.stroke()
  ctx.setLineDash([])
  ctx.restore()

  ctx.save()
  ctx.translate(cx, cy)
  ctx.rotate(orbitTilt)
  ctx.beginPath()
  ctx.ellipse(0, 0, orbitRx, orbitRy, 0, 0, Math.PI)
  ctx.strokeStyle = tone.ring
  ctx.lineWidth = 1.15
  ctx.stroke()
  ctx.restore()
}

/**
 * Renders only lightweight dynamic elements on top of the cached static globe
 * (orbital beacon, live traffic arcs, region radar pulses & callout badge).
 */
function paintDynamicOverlay(
  ctx: CanvasRenderingContext2D,
  w: number,
  h: number,
  { regions, selectedId, view, preparedArcs }: DrawProps,
  mode: 'light' | 'dark',
  timeSec: number,
  animated: boolean,
): Hotspot[] {
  const tone = palette.globe[mode]
  const semantic = palette[mode]
  const isDark = mode === 'dark'
  const cx = w * .5, cy = h * .5
  const r = Math.max(12, Math.min(w * .425, h * .442))
  const tr = project(view)

  const orbitRx = Math.min(r * 1.34, w * .485)
  const orbitRy = r * .31
  const orbitTilt = -.21
  const satelliteAngle = animated ? ((timeSec * 0.44) % (Math.PI * 2)) : 0.72

  // Luminous orbital telemetry beacon + trailing arc when passing in front of the sphere.
  if (Math.sin(satelliteAngle) >= 0) {
    ctx.save()
    ctx.translate(cx, cy)
    ctx.rotate(orbitTilt)
    const trailStart = Math.max(0, satelliteAngle - 0.36)
    ctx.beginPath()
    ctx.ellipse(0, 0, orbitRx, orbitRy, 0, trailStart, satelliteAngle)
    ctx.strokeStyle = isDark ? 'rgba(125, 211, 252, 0.65)' : 'rgba(0, 102, 255, 0.48)'
    ctx.lineWidth = 1.7
    ctx.stroke()

    const sx = Math.cos(satelliteAngle) * orbitRx
    const sy = Math.sin(satelliteAngle) * orbitRy
    const glow = ctx.createRadialGradient(sx, sy, 0.5, sx, sy, 10)
    glow.addColorStop(0, isDark ? 'rgba(125, 211, 252, 0.95)' : 'rgba(0, 102, 255, 0.85)')
    glow.addColorStop(1, 'rgba(56, 189, 248, 0)')
    ctx.fillStyle = glow
    ctx.fillRect(sx - 10, sy - 10, 20, 20)
    bulb(ctx, sx, sy, 2.5)
    ctx.fillStyle = isDark ? '#e0f2fe' : '#ffffff'
    ctx.fill()
    ctx.restore()
  }

  // Live 3D great-circle traffic arcs with animated comet pulses (using pre-sampled 3D unit points).
  if (preparedArcs && preparedArcs.length > 0) {
    const steps = ARC_STEPS
    for (let aIdx = 0; aIdx < preparedArcs.length; aIdx++) {
      const arc = preparedArcs[aIdx]
      const proj: Array<[number, number, number]> = []
      let anyFront = false
      for (let s = 0; s <= steps; s++) {
        const [px, py, pz] = tr(arc.points[s])
        if (pz > 0) anyFront = true
        proj.push([cx + px * r, cy + py * r, pz])
      }
      if (!anyFront) continue

      const isInbound = arc.kind === 'inbound'
      const baseRgb = isInbound
        ? (isDark ? '56, 189, 248' : '2, 132, 199')
        : (isDark ? '52, 211, 153' : '5, 150, 105')

      // Base glowing ribbon
      ctx.save()
      ctx.lineCap = 'round'
      ctx.lineWidth = 0.85 + arc.weight * 1.45
      for (let s = 0; s < steps; s++) {
        const [x0, y0, z0] = proj[s]
        const [x1, y1, z1] = proj[s + 1]
        const zAvg = (z0 + z1) * 0.5
        if (zAvg < -0.06) continue
        const alpha = Math.max(0, Math.min(1, (zAvg + 0.06) * 1.8)) * (0.18 + arc.weight * 0.32)
        ctx.beginPath()
        ctx.moveTo(x0, y0)
        ctx.lineTo(x1, y1)
        ctx.strokeStyle = `rgba(${baseRgb}, ${alpha.toFixed(3)})`
        ctx.stroke()
      }

      // Origin & destination mini beacons on front hemisphere
      for (const endPt of [proj[0], proj[steps]]) {
        if (endPt[2] > 0.04) {
          bulb(ctx, endPt[0], endPt[1], 1.8 + arc.weight * 0.9)
          ctx.fillStyle = `rgba(${baseRgb}, ${isDark ? 0.85 : 0.72})`
          ctx.fill()
        }
      }

      // Animated high-speed energy comet pulse travelling along the arc
      if (animated) {
        const speed = 0.28 + arc.weight * 0.32
        const headT = (timeSec * speed + aIdx * 0.27) % 1
        const trailLen = 0.22
        const headFloat = headT * steps
        const headPos = Math.min(steps, Math.floor(headFloat))
        const tailPos = Math.max(0, Math.floor((headT - trailLen) * steps))
        for (let s = tailPos; s < headPos; s++) {
          const [x0, y0, z0] = proj[s]
          const [x1, y1, z1] = proj[s + 1]
          const zAvg = (z0 + z1) * 0.5
          if (zAvg < -0.02) continue
          const frac = (s - tailPos + 1) / Math.max(1, headPos - tailPos)
          const alpha = frac * frac * Math.min(1, (zAvg + 0.08) * 2.2) * (0.65 + arc.weight * 0.3)
          ctx.beginPath()
          ctx.moveTo(x0, y0)
          ctx.lineTo(x1, y1)
          ctx.lineWidth = 1.2 + frac * (1.2 + arc.weight * 1.4)
          ctx.strokeStyle = `rgba(${baseRgb}, ${alpha.toFixed(3)})`
          ctx.stroke()
        }
        const idx0 = Math.min(steps - 1, Math.floor(headFloat))
        const segF = headFloat - idx0
        const p0 = proj[idx0]
        const p1 = proj[idx0 + 1]
        const hz = p0[2] + (p1[2] - p0[2]) * segF
        if (hz > 0) {
          const sx = p0[0] + (p1[0] - p0[0]) * segF
          const sy = p0[1] + (p1[1] - p0[1]) * segF
          const glow = ctx.createRadialGradient(sx, sy, 0.4, sx, sy, 7 + arc.weight * 4)
          glow.addColorStop(0, `rgba(255, 255, 255, 0.95)`)
          glow.addColorStop(0.35, `rgba(${baseRgb}, 0.85)`)
          glow.addColorStop(1, `rgba(${baseRgb}, 0)`)
          ctx.fillStyle = glow
          ctx.fillRect(sx - 12, sy - 12, 24, 24)
        }
      }
      ctx.restore()
    }
  }

  // Region beacons with holographic radar pulse and frosted callout badge for the active region.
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
    const color = incomplete ? semantic.atlasGold : semantic.atlasGreen
    const halo = ctx.createRadialGradient(px, py, 1, px, py, active ? 28 : 17)
    halo.addColorStop(0, incomplete ? tone.haloWarn : tone.haloGood)
    halo.addColorStop(1, incomplete ? tone.haloWarnClear : tone.haloGoodClear)
    ctx.fillStyle = halo
    ctx.fillRect(px - 29, py - 29, 58, 58)

    // Animated dual-phase radar pulse rings on the selected region.
    if (active && animated) {
      for (const offset of [0, 0.5]) {
        const phase = (timeSec * 0.48 + offset) % 1
        const pulseR = 7 + phase * 21
        ctx.save()
        ctx.globalAlpha = (1 - phase) * (1 - phase) * (isDark ? 0.68 : 0.52)
        bulb(ctx, px, py, pulseR)
        ctx.strokeStyle = color
        ctx.lineWidth = 1.25
        ctx.stroke()
        ctx.restore()
      }
    }

    if (active) {
      // Precision rotating reticle brackets around the focused region.
      const reticleAngle = animated ? timeSec * 0.55 : 0.4
      ctx.save()
      ctx.translate(px, py)
      ctx.rotate(reticleAngle)
      ctx.strokeStyle = color
      ctx.lineWidth = 1.5
      for (let seg = 0; seg < 4; seg++) {
        const a0 = seg * (Math.PI / 2) + 0.28
        ctx.beginPath()
        ctx.arc(0, 0, 11.5, a0, a0 + Math.PI / 2 - 0.56)
        ctx.stroke()
      }
      ctx.restore()
    } else {
      bulb(ctx, px, py, 6.8)
      ctx.strokeStyle = color
      ctx.lineWidth = .95
      ctx.stroke()
    }

    bulb(ctx, px, py, active ? 4.4 : 2.7)
    ctx.fillStyle = color
    ctx.fill()

    // Inner bright core specular dot.
    bulb(ctx, px, py, active ? 1.7 : 1.0)
    ctx.fillStyle = isDark ? '#f8fafc' : '#ffffff'
    ctx.fill()

    if (!active) continue

    const label = `${region.id.toUpperCase().slice(0, 8)} · ${region.online_count}/${region.node_count}`
    ctx.font = '600 10.5px ui-monospace, SFMono-Regular, Menlo, monospace'
    const textW = ctx.measureText(label).width
    const badgeW = textW + 16
    const badgeH = 22
    const preferLeft = px > cx + r * .24
    const direction = preferLeft ? -1 : 1
    const rawOx = px + direction * 24
    const oy = Math.max(18, py - 30)
    const badgeX = Math.max(8, Math.min(w - badgeW - 8, direction > 0 ? rawOx + 10 : rawOx - 10 - badgeW))
    const badgeY = oy - badgeH / 2
    const anchorX = direction > 0 ? badgeX : badgeX + badgeW

    ctx.beginPath()
    ctx.moveTo(px + direction * 12, py - 5)
    ctx.lineTo(rawOx, oy)
    ctx.lineTo(anchorX, oy)
    ctx.strokeStyle = color
    ctx.lineWidth = 1
    ctx.stroke()

    roundedRect(ctx, badgeX, badgeY, badgeW, badgeH, 7)
    ctx.fillStyle = isDark ? 'rgba(9, 17, 32, 0.84)' : 'rgba(255, 255, 255, 0.90)'
    ctx.fill()
    ctx.strokeStyle = isDark ? 'rgba(125, 211, 252, 0.36)' : 'rgba(0, 102, 255, 0.24)'
    ctx.lineWidth = 1
    ctx.stroke()

    ctx.fillStyle = semantic.atlasInk
    ctx.textAlign = 'left'
    ctx.textBaseline = 'middle'
    ctx.fillText(label, badgeX + 8, oy + 0.5)
    ctx.textBaseline = 'alphabetic'
  }
  return dots
}

export function Globe({
  regions,
  selectedId,
  view,
  arcs,
  forceTheme,
  paused = false,
  onSpin,
  onSelect,
}: {
  regions: Region[]
  selectedId: string
  view: View
  arcs?: GlobeArc[]
  forceTheme?: 'dark' | 'light'
  paused?: boolean
  onSpin: (x: number, y: number) => void
  onSelect: (id: string) => void
}) {
  const themeMode = useTheme().resolvedTheme
  const mode = forceTheme ?? themeMode
  const canvas = useRef<HTMLCanvasElement>(null)
  const baseCacheRef = useRef<{ canvas: HTMLCanvasElement; key: string } | null>(null)
  const hotspots = useRef<Hotspot[]>([])
  const renderedView = useRef(view)
  const preparedArcs = useMemo(() => prepareGlobeArcs(arcs), [arcs])
  const preparedArcsRef = useRef<PreparedArc[]>(preparedArcs)
  const kickRef = useRef<(() => void) | null>(null)
  useEffect(() => {
    preparedArcsRef.current = preparedArcs
    // Ensure static / reduced-motion frames also repaint when live arcs arrive.
    kickRef.current?.()
  }, [preparedArcs])

  const drag = useRef<{ id: number; x: number; y: number; travel: number } | null>(null)
  const regionsKey = regions.map(r => `${encodeURIComponent(r.id)}:${r.online_count}/${r.node_count}`).join('|')
  const regionsRef = useRef<Region[]>(regions)
  useEffect(() => {
    regionsRef.current = regions
  }, [regions])

  const targetViewRef = useRef(view)
  const animRef = useRef<{ from: View; start: number; animate: boolean }>({ from: view, start: 0, animate: false })
  useEffect(() => {
    const previous = renderedView.current
    const lonDelta = ((view.lon - previous.lon + 540) % 360) - 180
    const latDelta = view.lat - previous.lat
    const reducedMotion = typeof window !== 'undefined' && typeof window.matchMedia === 'function'
      && window.matchMedia('(prefers-reduced-motion: reduce)').matches
    targetViewRef.current = view
    animRef.current = {
      from: previous,
      start: performance.now(),
      animate: !drag.current && !reducedMotion && Math.max(Math.abs(lonDelta), Math.abs(latDelta)) > 5,
    }
    kickRef.current?.()
  }, [view])

  useEffect(() => {
    if (paused) {
      kickRef.current = null
      return
    }
    const element = canvas.current
    if (!element) return
    const ctx = element.getContext('2d')
    if (!ctx) return
    let frame = 0
    let inView = true
    let pageVisible = typeof document === 'undefined' ? true : !document.hidden
    const reducedMotion = typeof window !== 'undefined' && typeof window.matchMedia === 'function'
      && window.matchMedia('(prefers-reduced-motion: reduce)').matches
    const ambientMotion = !reducedMotion

    let lastPaintAt = -Infinity
    const draw = (now: number) => {
      const target = targetViewRef.current
      const anim = animRef.current
      const lonDelta = ((target.lon - anim.from.lon + 540) % 360) - 180
      const latDelta = target.lat - anim.from.lat
      const progress = anim.animate ? Math.max(0, Math.min(1, (now - anim.start) / 420)) : 1
      const isInteractive = progress < 1 || drag.current !== null
      if (!isInteractive && now - lastPaintAt < IDLE_FRAME_INTERVAL_MS) {
        if (ambientMotion && inView && pageVisible) {
          frame = requestAnimationFrame(draw)
        }
        return
      }
      const { width, height } = element.getBoundingClientRect()
      if (!width || !height) return
      const dpr = Math.min(window.devicePixelRatio || 1, 2)
      const pw = Math.ceil(width * dpr), ph = Math.ceil(height * dpr)
      if (element.width !== pw) element.width = pw
      if (element.height !== ph) element.height = ph
      const eased = 1 - (1 - progress) ** 4
      const current = progress >= 1 ? target : { lon: anim.from.lon + lonDelta * eased, lat: anim.from.lat + latDelta * eased }

      // Re-render the heavy 3D land/graticule base layer only when size, theme, or camera changes.
      const baseKey = `${pw}x${ph}:${mode}:${current.lon.toFixed(2)}:${current.lat.toFixed(2)}`
      let baseCache = baseCacheRef.current
      if (!baseCache && typeof document !== 'undefined') {
        baseCache = { canvas: document.createElement('canvas'), key: '' }
        baseCacheRef.current = baseCache
      }
      let drewFromCache = false
      if (baseCache) {
        const baseCtx = baseCache.canvas.getContext('2d')
        if (baseCtx) {
          if (baseCache.key !== baseKey) {
            if (baseCache.canvas.width !== pw) baseCache.canvas.width = pw
            if (baseCache.canvas.height !== ph) baseCache.canvas.height = ph
            baseCtx.setTransform(dpr, 0, 0, dpr, 0, 0)
            paintStaticGlobe(baseCtx, width, height, current, mode)
            baseCache.key = baseKey
          }
          ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
          ctx.clearRect(0, 0, width, height)
          ctx.drawImage(baseCache.canvas, 0, 0, width, height)
          drewFromCache = true
        }
      }
      if (!drewFromCache) {
        ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
        paintStaticGlobe(ctx, width, height, current, mode)
      }

      hotspots.current = paintDynamicOverlay(
        ctx,
        width,
        height,
        { regions: regionsRef.current, selectedId, view: current, preparedArcs: preparedArcsRef.current },
        mode,
        now * 0.001,
        ambientMotion,
      )
      lastPaintAt = now
      renderedView.current = current
      if ((progress < 1 || ambientMotion) && inView && pageVisible) {
        frame = requestAnimationFrame(draw)
      }
    }

    const kick = () => {
      lastPaintAt = -Infinity
      cancelAnimationFrame(frame)
      if (inView && pageVisible) frame = requestAnimationFrame(draw)
    }
    kickRef.current = kick

    kick()
    const resizeObserver = new ResizeObserver(kick)
    resizeObserver.observe(element)

    let intersectionObserver: IntersectionObserver | undefined
    if (typeof IntersectionObserver !== 'undefined') {
      intersectionObserver = new IntersectionObserver(entries => {
        inView = entries.some(entry => entry.isIntersecting)
        if (inView) kick()
        else cancelAnimationFrame(frame)
      }, { threshold: 0.02 })
      intersectionObserver.observe(element)
    }

    const onVisibility = () => {
      pageVisible = !document.hidden
      if (pageVisible) kick()
      else cancelAnimationFrame(frame)
    }
    document.addEventListener('visibilitychange', onVisibility)

    return () => {
      kickRef.current = null
      resizeObserver.disconnect()
      intersectionObserver?.disconnect()
      document.removeEventListener('visibilitychange', onVisibility)
      cancelAnimationFrame(frame)
    }
  }, [regionsKey, selectedId, mode, paused])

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
    }, { distance: 18 })
    if (hit.id) onSelect(hit.id)
  }

  return <canvas ref={canvas} aria-hidden="true" className="atlas-globe block h-full w-full cursor-grab active:cursor-grabbing"
    onPointerDown={start} onPointerMove={move} onPointerUp={end}
    onPointerCancel={() => { drag.current = null }} onLostPointerCapture={() => { drag.current = null }} />
}
