import { execFileSync } from 'node:child_process'
import { existsSync, lstatSync, readFileSync, readdirSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { guide, isCode, maps, modules, owner, render, structure } from './project-map.mjs'

process.chdir(resolve(import.meta.dirname, '..'))
const read = path => readFileSync(path, 'utf8')
const git = (...args) => execFileSync('git', args, { encoding: 'utf8', maxBuffer: 16 * 1024 * 1024 })
const paths = (...args) => git(...args).split('\0').filter(Boolean)
const errors = []
const [mode, base] = process.argv.slice(2)
if (!['check', 'write', 'lines'].includes(mode)) throw Error('Expected check, write or lines')

function archiveFiles(dir = '.') {
  return readdirSync(dir, { withFileTypes: true }).flatMap(entry => {
    if (['.git', '.pi', 'node_modules', 'dist', 'coverage', 'playwright-report', 'test-results'].includes(entry.name)) return []
    const path = join(dir, entry.name)
    if (entry.isDirectory()) return archiveFiles(path)
    return entry.isFile() ? [path] : []
  })
}

const repository = existsSync('.git')
const untracked = repository ? paths('ls-files', '-z', '--others', '--exclude-standard') : []
const files = repository
  ? [...new Set([...paths('ls-files', '-z', '--cached'), ...untracked])].filter(p => existsSync(p) && lstatSync(p).isFile())
  : archiveFiles()

function checkDocs() {
  const guides = Object.keys(modules).map(guide)
  for (const path of [...maps, ...guides]) {
    if (!files.includes(path) || !read(path).trim()) {
      errors.push(`Missing ${path}`)
      continue
    }
    for (const [, href] of read(path).matchAll(/\[[^\]]*\]\(([^\s)]+)\)/g)) {
      if (/^(?:[a-z]+:|#)/i.test(href)) continue
      const target = join(dirname(path), decodeURIComponent(href.split('#')[0]))
      if (!existsSync(target)) errors.push(`Broken link in ${path}: ${href}`)
    }
  }
  if (!repository) {
    if (base) errors.push('A Git worktree is required to compare BASE')
    else console.log('Source archive, skipping Git change comparison.')
    return
  }
  const start = base ? git('merge-base', '--', base, 'HEAD').trim() : git('rev-parse', '--verify', 'HEAD').trim()
  const changed = new Set([...paths('diff', '--name-only', '-z', '--no-renames', start, '--'), ...untracked])
  const required = new Map()
  for (const path of changed) {
    const area = owner(path)
    if (!area) continue
    for (const doc of [...maps, guide(area)]) {
      if (!required.has(doc)) required.set(doc, path)
    }
  }
  for (const [doc, example] of required) {
    const existed = git('ls-tree', '--name-only', start, '--', doc).trim()
    const normalized = text => text.replace(/\s/g, '')
    if (!changed.has(doc) || !files.includes(doc) || (existed && normalized(git('show', `${start}:${doc}`)) === normalized(read(doc)))) {
      errors.push(`Update ${doc} for ${example}`)
    }
  }
}

if (mode === 'write') {
  writeFileSync(structure, render(files))
  console.log(`Updated ${structure}`)
} else {
  let count = 0, max = 0
  for (const file of files.filter(isCode)) {
    const text = read(file)
    const n = text.split(/\r\n?|\n/).length - Number(/[\r\n]$/.test(text) || !text)
    count++
    max = Math.max(max, n)
    if (n > 300) errors.push(`${file}: ${n} lines (limit 300)`)
  }
  console.log(`Checked ${count} code files, longest ${max} lines.`)
  if (mode === 'check') {
    if (!existsSync(structure) || read(structure) !== render(files)) errors.push(`Stale ${structure}, run make map`)
    checkDocs()
  }
  if (errors.length) {
    console.error(errors.join('\n'))
    process.exitCode = 1
  }
}
