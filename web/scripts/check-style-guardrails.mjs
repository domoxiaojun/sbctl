import fs from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const webDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')

async function walkFiles(dir, predicate) {
  const entries = await fs.readdir(dir, { withFileTypes: true })
  const out = []
  for (const e of entries) {
    const full = path.join(dir, e.name)
    if (e.isDirectory()) {
      if (e.name === 'generated' || e.name === 'fonts') continue
      out.push(...(await walkFiles(full, predicate)))
    } else if (predicate(full, e.name)) {
      out.push(full)
    }
  }
  return out
}

const EXEMPT_RE = /(?:\/\*|\/\/)\s*lint-exempt:/
const ARBITRARY_TEXT_PX_RE = /!?text-\[(\d+(?:\.\d+)?)px\]/g
const ARBITRARY_TEXT_REM_RE = /!?text-\[(\d+(?:\.\d+)?)rem\]/g
const CSS_FONT_PX_RE = /font-size\s*:\s*(\d+(?:\.\d+)?)px/g
const BANNED_IMPORT_RE = /from\s+['"](?:lucide-react|class-variance-authority|@\/components\/|@\/lib\/|@\/hooks\/|@\/locales\/|@\/features\/[^/'"]+\/[^'"]+)['"]/

const CJK_FLOOR_GLOB_RE = /^src\/(?:routes\/|shared\/ui\/(?:console-theme|common|data-table|status|workspace-tabs)\.tsx$|features\/traffic\/traffic-explorer\.tsx$)/

const violations = []

function isExempt(lines, index) {
  return EXEMPT_RE.test(lines[index] || '') || EXEMPT_RE.test(lines[index - 1] || '')
}

function stripCssComments(line) {
  return line.replace(/\/\*[\s\S]*?\*\//g, '')
}

// 1. Validate single-source palette.json floor
const palettePath = path.join(webDir, 'src/styles/palette.json')
const palette = JSON.parse(await fs.readFile(palettePath, 'utf8'))
const metaPx = Number.parseFloat(String(palette?.scale?.textMeta ?? '0'))
if (!Number.isFinite(metaPx) || metaPx < 12) {
  violations.push(`src/styles/palette.json: scale.textMeta must be >= 12px (found ${palette?.scale?.textMeta})`)
}

// 2. Glob all governed CSS files under src/styles/
const cssFiles = await walkFiles(
  path.join(webDir, 'src/styles'),
  (_, name) => name.endsWith('.css') && name !== 'palette.generated.css',
)
for (const abs of cssFiles) {
  const rel = path.relative(webDir, abs).replace(/\\/g, '/')
  const content = await fs.readFile(abs, 'utf8')
  const lines = content.split(/\r?\n/)
  let inBlockComment = false
  for (let i = 0; i < lines.length; i++) {
    const raw = lines[i]
    let active = raw
    if (inBlockComment) {
      const endIdx = active.indexOf('*/')
      if (endIdx === -1) continue
      active = active.slice(endIdx + 2)
      inBlockComment = false
    }
    const stripped = stripCssComments(active)
    if (stripped.includes('/*')) {
      inBlockComment = true
      active = stripped.slice(0, stripped.indexOf('/*'))
    } else {
      active = stripped
    }

    if (active.includes('!important') && !isExempt(lines, i)) {
      violations.push(`${rel}:${i + 1}: unexempted !important (add /* lint-exempt: <reason> */ if unavoidable) -> ${raw.trim()}`)
    }

    for (const match of active.matchAll(CSS_FONT_PX_RE)) {
      const px = Number.parseFloat(match[1])
      if (px < 12 && !isExempt(lines, i)) {
        violations.push(`${rel}:${i + 1}: font-size ${px}px violates >=12px CJK floor -> ${raw.trim()}`)
      }
    }
  }
}

// 3. Glob ALL TypeScript / TSX files under src/
const tsFiles = await walkFiles(
  path.join(webDir, 'src'),
  (_, name) => /\.(ts|tsx)$/.test(name),
)
for (const abs of tsFiles) {
  const rel = path.relative(webDir, abs).replace(/\\/g, '/')
  const content = await fs.readFile(abs, 'utf8')
  const lines = content.split(/\r?\n/)
  const checkFloor = CJK_FLOOR_GLOB_RE.test(rel)

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]
    if (line.includes('!important') && !isExempt(lines, i)) {
      violations.push(`${rel}:${i + 1}: unexempted !important`)
    }
    if (BANNED_IMPORT_RE.test(line)) {
      violations.push(`${rel}:${i + 1}: prohibited legacy or cross-slice deep import -> ${line.trim()}`)
    }
    if (checkFloor) {
      for (const match of line.matchAll(ARBITRARY_TEXT_PX_RE)) {
        const px = Number.parseFloat(match[1])
        if (px < 12 && !isExempt(lines, i)) {
          violations.push(`${rel}:${i + 1}: arbitrary font size "${match[0]}" violates >=12px CJK floor`)
        }
      }
      for (const match of line.matchAll(ARBITRARY_TEXT_REM_RE)) {
        const px = Number.parseFloat(match[1]) * 16
        if (px < 12 && !isExempt(lines, i)) {
          violations.push(`${rel}:${i + 1}: arbitrary font size "${match[0]}" (${px}px) violates >=12px CJK floor`)
        }
      }
    }
  }
}

if (violations.length > 0) {
  console.error(`Style & Architecture Guardrails failed (${violations.length} violations):`)
  for (const v of violations) {
    console.error(`  - ${v}`)
  }
  process.exit(1)
}
console.log(`Style & Architecture Guardrails passed (${cssFiles.length} CSS files, ${tsFiles.length} TS/TSX files).`)
