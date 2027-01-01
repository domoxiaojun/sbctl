import fs from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const webDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')

const GOVERNED_CSS_FILES = [
  'src/styles/globals.css',
  'src/styles/atlas.css',
]

const GOVERNED_TSX_FILES = [
  'src/components/ui/console-theme.tsx',
  'src/routes/overview.tsx',
  'src/routes/nodes.tsx',
  'src/routes/users.tsx',
  'src/components/business/traffic-explorer.tsx',
]

const EXEMPT_RE = /(?:\/\*|\/\/)\s*lint-exempt:/
const ARBITRARY_TEXT_PX_RE = /!?text-\[(\d+(?:\.\d+)?)px\]/g
const ARBITRARY_TEXT_REM_RE = /!?text-\[(\d+(?:\.\d+)?)rem\]/g
const CSS_FONT_PX_RE = /font-size\s*:\s*(\d+(?:\.\d+)?)px/g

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

// 2. Check governed CSS files for unexempted !important and <12px font-size
for (const rel of GOVERNED_CSS_FILES) {
  const content = await fs.readFile(path.join(webDir, rel), 'utf8')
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

// 3. Check governed TSX files for <12px arbitrary font sizes and raw !important CSS
for (const rel of GOVERNED_TSX_FILES) {
  const content = await fs.readFile(path.join(webDir, rel), 'utf8')
  const lines = content.split(/\r?\n/)
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]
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
    if (line.includes('!important') && !isExempt(lines, i)) {
      violations.push(`${rel}:${i + 1}: unexempted !important`)
    }
  }
}

if (violations.length > 0) {
  console.error('Style guardrail check failed:')
  for (const v of violations) console.error(`  - ${v}`)
  process.exitCode = 1
} else {
  console.log(`Style guardrails passed (${GOVERNED_CSS_FILES.length} CSS + ${GOVERNED_TSX_FILES.length} TSX files checked).`)
}
