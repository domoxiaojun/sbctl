import fs from 'node:fs'
import path from 'node:path'
import zlib from 'node:zlib'
import { describe, expect, it } from 'vitest'
import allowedCjkList from './fixtures/allowed-cjk.json'

const SRC_DIR = path.resolve(import.meta.dirname, '../src')

function walkFiles(dir: string, exts: string[], out: string[] = []): string[] {
  for (const ent of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, ent.name)
    if (ent.isDirectory()) {
      if (ent.name === 'generated') continue
      walkFiles(full, exts, out)
    } else if (exts.some(ext => ent.name.endsWith(ext))) {
      out.push(full)
    }
  }
  return out
}

const KNOWN_TAGS = [
  'cmap', 'head', 'hhea', 'hmtx', 'maxp', 'name', 'OS/2', 'post', 'cvt ', 'fpgm',
  'glyf', 'loca', 'prep', 'CFF ', 'VORG', 'EBDT', 'EBLC', 'EBSC', 'BASE', 'GDEF',
  'GPOS', 'GSUB', 'JSTF', 'DSIG', 'gasp', 'hdmx', 'kern', 'LTSH', 'PCLT', 'VDMX',
  'vhea', 'vmtx', 'BSLN', 'feat', 'lcar', 'morx', 'opbd', 'prop', 'trak', 'Zapf',
  'Silf', 'Glat', 'Gloc', 'Feat', 'Sill', 'CFF2', 'MVAR', 'HVAR', 'VVAR', 'STAT',
  'fvar', 'avar', 'cvar', 'gvar', 'COLR', 'CPAL', 'SVG ', 'sbix', 'acnt', 'ankr',
  'bdat', 'bhed', 'bloc', 'bsln', 'fdsc', 'fmtx', 'fond', 'gcid', 'just', 'kerx',
  'ltag', 'meta', 'mort', 'trak', 'xref',
]

function readBase128(buf: Buffer, pos: { i: number }): number {
  let accum = 0
  for (let k = 0; k < 5; k++) {
    const b = buf[pos.i++]
    accum = (accum << 7) | (b & 0x7f)
    if ((b & 0x80) === 0) return accum >>> 0
  }
  throw new Error('Invalid WOFF2 UIntBase128')
}

function extractWoff2Codepoints(woff2Path: string): Set<number> {
  const buf = fs.readFileSync(woff2Path)
  expect(buf.toString('ascii', 0, 4)).toBe('wOF2')
  const numTables = buf.readUInt16BE(12)
  const pos = { i: 48 }
  const tables: Array<{ tag: string; len: number }> = []
  for (let t = 0; t < numTables; t++) {
    const flags = buf[pos.i++]
    const tagIdx = flags & 0x3f
    const tag = tagIdx === 63 ? buf.toString('ascii', pos.i, (pos.i += 4)) : KNOWN_TAGS[tagIdx]
    const origLen = readBase128(buf, pos)
    const xformVer = (flags >> 6) & 0x03
    const hasXform = (tag === 'glyf' || tag === 'loca') ? xformVer === 0 : xformVer !== 0
    const len = hasXform ? readBase128(buf, pos) : origLen
    tables.push({ tag, len })
  }
  const raw = zlib.brotliDecompressSync(buf.subarray(pos.i))
  let offset = 0
  let cmapBuf: Buffer | null = null
  for (const t of tables) {
    if (t.tag === 'cmap') {
      cmapBuf = raw.subarray(offset, offset + t.len)
      break
    }
    offset += t.len
  }
  expect(cmapBuf).not.toBeNull()
  const cmap = cmapBuf!
  const numSub = cmap.readUInt16BE(2)
  const cps = new Set<number>()
  for (let s = 0; s < numSub; s++) {
    const subOff = cmap.readUInt32BE(4 + s * 8 + 4)
    const fmt = cmap.readUInt16BE(subOff)
    if (fmt === 4) {
      const segCount = cmap.readUInt16BE(subOff + 6) / 2
      const endOff = subOff + 14
      const startOff = endOff + segCount * 2 + 2
      const deltaOff = startOff + segCount * 2
      const rangeOff = deltaOff + segCount * 2
      for (let i = 0; i < segCount; i++) {
        const endC = cmap.readUInt16BE(endOff + i * 2)
        const startC = cmap.readUInt16BE(startOff + i * 2)
        if (startC === 0xffff) continue
        const delta = cmap.readInt16BE(deltaOff + i * 2)
        const rOff = cmap.readUInt16BE(rangeOff + i * 2)
        for (let c = startC; c <= endC; c++) {
          let gid = 0
          if (rOff === 0) gid = (c + delta) & 0xffff
          else {
            const gPos = rangeOff + i * 2 + rOff + (c - startC) * 2
            if (gPos + 2 <= cmap.length) {
              gid = cmap.readUInt16BE(gPos)
              if (gid !== 0) gid = (gid + delta) & 0xffff
            }
          }
          if (gid !== 0) cps.add(c)
        }
      }
    } else if (fmt === 12) {
      const nGroups = cmap.readUInt32BE(subOff + 12)
      for (let g = 0; g < nGroups; g++) {
        const gOff = subOff + 16 + g * 12
        const sCode = cmap.readUInt32BE(gOff)
        const eCode = cmap.readUInt32BE(gOff + 4)
        for (let c = sCode; c <= eCode; c++) cps.add(c)
      }
    }
  }
  return cps
}

describe('UI design system, typography, microcopy & WOFF2 guardrails', () => {
  const tsFiles = walkFiles(SRC_DIR, ['.ts', '.tsx'])

  it('eliminates sub-12px arbitrary font sizes and keeps JSX !important overrides >= 95% reduced', () => {
    const sub12Hits: string[] = []
    let jsxImportantCount = 0
    for (const file of tsFiles) {
      const content = fs.readFileSync(file, 'utf8')
      const rel = path.relative(SRC_DIR, file)
      const sub12 = content.match(/!?text-\[(?:[0-9]|10(?:\.[0-9]+)?|11(?:\.[0-9]+)?)px\]/g)
      if (sub12) sub12Hits.push(`${rel}: ${sub12.join(', ')}`)

      for (const strMatch of content.matchAll(/["'`]([^"'`\n]{1,260})["'`]/g)) {
        const s = strMatch[1]
        for (const _im of s.matchAll(/(?:^|\s)!(?:m|p|h|w|min-|max-|text-|bg-|border-|rounded|px|py|pl|pr|pt|pb|mt|mb|ml|mr|mx|my|gap|leading|shadow)[a-z0-9-[\]/.%]*/g)) {
          void _im
          jsxImportantCount++
        }
      }
    }
    expect(sub12Hits).toEqual([])
    expect(jsxImportantCount).toBeLessThanOrEqual(15)
  })

  it('eliminates dual-icon and legacy primitive imports in routes and business components', () => {
    const violations: string[] = []
    for (const file of tsFiles) {
      const rel = path.relative(SRC_DIR, file).replace(/\\/g, '/')
      if (contentImports(file, 'lucide-react')) {
        violations.push(`${rel}: imports lucide-react`)
      }
      if ((rel.startsWith('routes/') || rel.startsWith('features/')) &&
          (contentImports(file, '@/shared/ui/button') || contentImports(file, '@/shared/ui/dialog'))) {
        violations.push(`${rel}: imports deprecated ui/button or ui/dialog`)
      }
    }
    expect(violations).toEqual([])
  })

  it('bans AI-marketing microcopy buzzwords and directional hand-holding filler', () => {
    const bannedRe = /一键|无缝|全方位|轻松|点击(?:右侧|上方|下方|右上角|左上角)|自动回滚|不受影响/
    const violations: string[] = []
    for (const file of tsFiles) {
      const rel = path.relative(SRC_DIR, file).replace(/\\/g, '/')
      if (rel === 'shared/locales/runtime-i18n.ts') continue
      const lines = fs.readFileSync(file, 'utf8').split(/\r?\n/)
      lines.forEach((line, idx) => {
        const trimmed = line.trim()
        if (trimmed.startsWith('//') || trimmed.startsWith('*') || trimmed.startsWith('{/*')) return
        if (bannedRe.test(trimmed)) {
          violations.push(`${rel}:${idx + 1}: ${trimmed}`)
        }
      })
    }
    expect(violations).toEqual([])
  })

  it('verifies WOFF2 embedded CJK cmap integrity and zero new out-of-subset CJK glyphs', () => {
    const regCps = extractWoff2Codepoints(path.join(SRC_DIR, 'styles/fonts/yuan-regular.woff2'))
    const medCps = extractWoff2Codepoints(path.join(SRC_DIR, 'styles/fonts/yuan-medium.woff2'))
    let embeddedCjk = 0
    for (const cp of regCps) {
      if (medCps.has(cp) && cp >= 0x4e00 && cp <= 0x9fff) embeddedCjk++
    }
    expect(embeddedCjk).toBe(710)

    const allowed = new Set<string>(allowedCjkList)
    const unexpected: string[] = []
    for (const file of tsFiles) {
      const rel = path.relative(SRC_DIR, file).replace(/\\/g, '/')
      for (const ch of fs.readFileSync(file, 'utf8')) {
        if (/[\u4e00-\u9fff]/.test(ch) && !allowed.has(ch)) {
          unexpected.push(`${rel}: ${ch}`)
        }
      }
    }
    expect(unexpected).toEqual([])
  })

  it('removes infinite green status-breathe animation and legacy navy/cyan hardcoded theme colors', () => {
    const globalsCss = fs.readFileSync(path.join(SRC_DIR, 'styles/globals.css'), 'utf8')
    const consoleTheme = fs.readFileSync(path.join(SRC_DIR, 'shared/ui/console-theme.tsx'), 'utf8')
    expect(globalsCss).not.toContain('status-breathe')
    expect(consoleTheme).not.toContain('#060c18')
    expect(consoleTheme).not.toContain('#1b2d4b')
    expect(consoleTheme).not.toContain('rgba(56, 189, 248')
  })
})

function contentImports(filePath: string, spec: string): boolean {
  const txt = fs.readFileSync(filePath, 'utf8')
  return new RegExp(`from\\s+['"]${spec.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}['"]`).test(txt)
}
