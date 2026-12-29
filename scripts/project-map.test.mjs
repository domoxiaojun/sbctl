import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import { copyFileSync, mkdirSync, mkdtempSync, renameSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join } from 'node:path'
import test from 'node:test'
import { guide, isCode, maps, modules, owner } from './project-map.mjs'

function fixture(t) {
  const cwd = mkdtempSync(join(tmpdir(), 'sbctl-map-'))
  t.after(() => rmSync(cwd, { recursive: true, force: true }))
  const git = (...args) => execFileSync('git', args, { cwd, encoding: 'utf8' }).trim()
  const write = (path, content = '# Guide\n') => {
    mkdirSync(join(cwd, dirname(path)), { recursive: true })
    writeFileSync(join(cwd, path), content)
  }
  const run = (args, expected = 0) => {
    const r = spawnSync(process.execPath, ['scripts/check-map.mjs', ...args], { cwd, encoding: 'utf8' })
    assert.equal(r.status, expected, r.stdout + r.stderr)
    return r.stderr
  }
  const commit = () => {
    git('add', '.')
    git('-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.invalid', '-c', 'commit.gpgsign=false', 'commit', '-qm', 'fixture')
    return git('rev-parse', 'HEAD')
  }
  git('init', '-q')
  mkdirSync(join(cwd, 'scripts'))
  for (const script of ['project-map.mjs', 'check-map.mjs']) {
    copyFileSync(join(import.meta.dirname, script), join(cwd, 'scripts', script))
  }
  for (const doc of [...maps, ...Object.keys(modules).map(guide)]) write(doc)
  write('internal/sbctl/node_test.go', 'package sbctl\n')
  run(['write'])
  return { cwd, run, git, write, commit, base: commit() }
}

test('ownership spans layers and includes tests, workflows and generated code', () => {
  for (const [path, area] of Object.entries({
    'internal/sbctl/phase1_agent_test.go': 'agent', 'internal/sbctl/production_ledger_test.go': 'traffic',
    'internal/sbctl/api_contract_test.go': 'api', 'internal/sbctl/evals_grants_test.go': 'access',
    'internal/sbctl/api_traffic.go': 'traffic', 'internal/sbctl/agent_poll.go': 'agent',
    'internal/sbctl/schema/control.sql': 'control', 'web/src/routes/users.tsx': 'access',
    'web/e2e/node-operator.spec.ts': 'nodes', 'web/src/styles/globals.css': 'console',
    'web/src/api/generated/schema.d.ts': 'api', '.github/workflows/release.yml': 'delivery',
  })) {
    assert.equal(owner(path), area)
    assert.ok(isCode(path))
  }
  assert.equal(owner('contracts/openapi.json'), 'api')
  assert.ok(!isCode('contracts/openapi.json'))
  assert.ok(!isCode('web/pnpm-lock.yaml'))
})

test('line cap counts blank lines, CRLF and an unterminated last line on untracked files', t => {
  const { write, run } = fixture(t)
  const path = 'new directory/例.ts'
  write(path, '\r\n'.repeat(300))
  run(['lines'])
  write(path, '\r\n'.repeat(300) + '// last')
  assert.match(run(['lines'], 1), /例.ts: 301 lines/)
  assert.match(run(['check'], 1), /Stale docs\/STRUCTURE/)
})

test('moves require both guides, both maps and regenerated inventory even across commits', t => {
  const { cwd, write, run, git, commit, base } = fixture(t)
  renameSync(join(cwd, 'internal/sbctl/node_test.go'), join(cwd, 'internal/sbctl/traffic_test.go'))
  git('add', '-u')
  const failures = run(['check'], 1)
  for (const file of [...maps, guide('traffic'), guide('nodes'), 'docs/STRUCTURE.md']) assert.ok(failures.includes(file), failures)
  run(['write'])
  for (const doc of [...maps, guide('traffic')]) write(doc, '# Changed\n')
  write(guide('nodes'), '# Guide   \n')
  commit()
  run(['check'])
  assert.match(run(['check', base], 1), /nodes\.md/)
  write(guide('nodes'), '# Changed\n')
  run(['check', base])
  commit()
  run(['check', base])
  write('internal/sbctl/traffic_test.go', 'package sbctl\n// changed\n')
  git('add', 'internal/sbctl/traffic_test.go')
  assert.match(run(['check'], 1), /traffic\.md/)
})

test('documentation links are checked even without source changes', t => {
  const { run, write } = fixture(t)
  write(maps[0], '[missing](internal/sbctl/missing.go)')
  assert.match(run(['check'], 1), /Broken link/)
})
