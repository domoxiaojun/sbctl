import fs from 'node:fs'
import path from 'node:path'
import { describe, expect, it } from 'vitest'

describe('前端依赖安全与设计系统收口校验', () => {
  const webRoot = path.resolve(import.meta.dirname, '..')
  const pkg = JSON.parse(fs.readFileSync(path.join(webRoot, 'package.json'), 'utf8')) as {
    dependencies?: Record<string, string>
    devDependencies?: Record<string, string>
  }

  it('已彻底移除 lucide-react、shadcn 与 class-variance-authority 依赖及 components.json', () => {
    const allDeps = { ...pkg.dependencies, ...pkg.devDependencies }
    expect(allDeps).not.toHaveProperty('lucide-react')
    expect(allDeps).not.toHaveProperty('shadcn')
    expect(allDeps).not.toHaveProperty('class-variance-authority')
    expect(allDeps).toHaveProperty('antd')
    expect(allDeps).toHaveProperty('@phosphor-icons/react')
    expect(fs.existsSync(path.join(webRoot, 'components.json'))).toBe(false)
    expect(fs.existsSync(path.join(webRoot, 'src', 'components'))).toBe(false)
  })
})
