import fs from 'node:fs'
import path from 'node:path'
import { describe, expect, it } from 'vitest'

const SRC_ROOT = path.resolve(import.meta.dirname, '../src')

function walkSourceFiles(dir: string): string[] {
  const out: string[] = []
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name)
    if (entry.isDirectory()) {
      if (entry.name === 'generated') continue
      out.push(...walkSourceFiles(full))
    } else if (/\.(ts|tsx)$/.test(entry.name)) {
      out.push(full)
    }
  }
  return out
}

function resolveImportTarget(fromFile: string, spec: string): string | null {
  let candidateBase: string
  if (spec.startsWith('@/')) {
    candidateBase = path.join(SRC_ROOT, ...spec.slice(2).split('/'))
  } else if (spec.startsWith('.')) {
    candidateBase = path.resolve(path.dirname(fromFile), spec)
  } else {
    return null
  }
  for (const suffix of ['', '.ts', '.tsx', '/index.ts', '/index.tsx']) {
    const full = candidateBase + suffix
    if (fs.existsSync(full) && fs.statSync(full).isFile()) {
      return path.relative(SRC_ROOT, full).replace(/\\/g, '/')
    }
  }
  return null
}

function extractImportSpecifiers(code: string): string[] {
  const specs: string[] = []
  for (const m of code.matchAll(/\bfrom\s+['"]([^'"]+)['"]/g)) {
    specs.push(m[1])
  }
  for (const m of code.matchAll(/\bimport\s*\(\s*['"]([^'"]+)['"]\s*\)/g)) {
    specs.push(m[1])
  }
  return specs
}

describe('前端三层特性切片架构守卫 (Architectural Fitness Functions)', () => {
  const files = walkSourceFiles(SRC_ROOT)
  const graph = new Map<string, string[]>()
  const rawSpecsByFile = new Map<string, string[]>()

  for (const abs of files) {
    const rel = path.relative(SRC_ROOT, abs).replace(/\\/g, '/')
    const code = fs.readFileSync(abs, 'utf8')
    const specs = extractImportSpecifiers(code)
    rawSpecsByFile.set(rel, specs)
    const neighbors: string[] = []
    for (const s of specs) {
      const target = resolveImportTarget(abs, s)
      if (target && target !== rel) {
        neighbors.push(target)
      }
    }
    graph.set(rel, [...new Set(neighbors)])
  }

  it('全源码零循环依赖（Tarjan SCC 强连通分量 == 0 环）', () => {
    let index = 0
    const indices = new Map<string, number>()
    const lowlink = new Map<string, number>()
    const onStack = new Set<string>()
    const stack: string[] = []
    const cycles: string[][] = []

    function strongConnect(v: string) {
      indices.set(v, index)
      lowlink.set(v, index)
      index++
      stack.push(v)
      onStack.add(v)

      for (const w of graph.get(v) ?? []) {
        if (!graph.has(w)) continue
        if (!indices.has(w)) {
          strongConnect(w)
          lowlink.set(v, Math.min(lowlink.get(v)!, lowlink.get(w)!))
        } else if (onStack.has(w)) {
          lowlink.set(v, Math.min(lowlink.get(v)!, indices.get(w)!))
        }
      }

      if (lowlink.get(v) === indices.get(v)) {
        const scc: string[] = []
        while (stack.length > 0) {
          const w = stack.pop()!
          onStack.delete(w)
          scc.push(w)
          if (w === v) break
        }
        if (scc.length > 1) {
          cycles.push(scc)
        }
      }
    }

    for (const node of graph.keys()) {
      if (!indices.has(node)) strongConnect(node)
    }

    expect(cycles).toEqual([])
  })

  it('严格遵守 routes -> features -> shared 单向依赖与切片 index.ts 公共出口边界', () => {
    const violations: string[] = []

    for (const [rel, specs] of rawSpecsByFile.entries()) {
      const myFeature = rel.match(/^features\/([^/]+)\//)?.[1] ?? null
      const isShared = rel.startsWith('shared/')

      for (const spec of specs) {
        if (spec === 'lucide-react' || spec === 'class-variance-authority') {
          violations.push(`${rel} imports retired dependency "${spec}"`)
        }
        if (/^@\/(?:components|lib|hooks|locales)\//.test(spec)) {
          violations.push(`${rel} imports retired legacy path "${spec}"`)
        }
        const deepFeat = spec.match(/^@\/features\/([^/]+)\/(.+)$/)
        if (deepFeat && deepFeat[1] !== myFeature) {
          violations.push(`${rel} bypasses feature barrel via "${spec}"`)
        }
      }

      for (const target of graph.get(rel) ?? []) {
        if (isShared && (target.startsWith('features/') || target.startsWith('routes/'))) {
          violations.push(`shared module ${rel} depends upward on ${target}`)
        }
        if (myFeature && target.startsWith('routes/')) {
          violations.push(`feature module ${rel} depends upward on route ${target}`)
        }
        const targetFeature = target.match(/^features\/([^/]+)\/(.+)$/)
        if (targetFeature && targetFeature[1] !== myFeature && targetFeature[2] !== 'index.ts') {
          violations.push(`${rel} privately reaches into ${target} instead of features/${targetFeature[1]}/index.ts`)
        }
      }
    }

    expect(violations).toEqual([])
  })

  it('核心流量视图组件保持在 1000 行以内的可维护粒度', () => {
    for (const rel of ['features/traffic/traffic-connections.tsx', 'features/traffic/traffic-live.tsx']) {
      const lineCount = fs.readFileSync(path.join(SRC_ROOT, rel), 'utf8').split(/\r?\n/).length
      expect(lineCount, `${rel} line count`).toBeLessThan(1000)
    }
  })
})
