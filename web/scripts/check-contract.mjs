import fs from 'node:fs/promises'
import openapiTS, { astToString, COMMENT_HEADER } from 'openapi-typescript'
import ts from 'typescript'

const output = new URL('../src/api/generated/', import.meta.url)
const source = astToString(await openapiTS(new URL('../../contracts/openapi.json', import.meta.url)))
const file = ts.createSourceFile('schema.d.ts', source, ts.ScriptTarget.Latest, true)
const files = new Map()
const imports = []

// Split only complete members. Types keep their original names and references through schema.d.ts.
function domain(name) {
  if (/traffic|^(Live|FinishedLive|IP|HostInterface|Managed)/i.test(name)) return 'Traffic'
  if (/subscription|publication/i.test(name)) return 'Subscriptions'
  if (/users?|grants?|groups?|quota|credentials/i.test(name)) return 'Users'
  if (/agent|node|protocol|bootstrap|config|ledger/i.test(name)) return 'Nodes'
  return 'System'
}

function emit(filename, body) {
  const text = COMMENT_HEADER + body.trim() + '\n'
  if (text.split('\n').length - 1 > 300) throw Error(`Split oversized declaration in ${filename}`)
  files.set(filename, text)
}

function parts(prefix, members) {
  const names = []
  for (const [area, group] of Object.entries(Object.groupBy(members, m => domain(m.name.text)))) {
    let chunk = '', index = 0
    function flush() {
      const name = `${prefix}${area}${++index}`
      const filename = `${prefix.toLowerCase()}-${area.toLowerCase()}-${index}`
      const refs = ['components', 'operations', 'paths', 'webhooks', '$defs'].filter(id => chunk.includes(`${id}[`))
      const header = refs.length ? `import type { ${refs.join(', ')} } from './schema'\n\n` : ''
      emit(`${filename}.d.ts`, `${header}export interface ${name} {${chunk}\n}`)
      imports.push(`import type { ${name} } from './${filename}'`)
      names.push(name)
      chunk = ''
    }
    for (const member of group) {
      const text = member.getFullText(file)
      if (chunk && (chunk + text).split('\n').length > 285) flush()
      chunk += text
    }
    if (chunk) flush()
  }
  return names.length ? ` extends ${names.join(', ')}` : ''
}

const entry = file.statements.map(statement => {
  if (!ts.isInterfaceDeclaration(statement)) return statement.getText(file)
  const name = statement.name.text
  if (name === 'paths' || name === 'operations') {
    const prefix = name === 'paths' ? 'Paths' : 'Operations'
    return `export interface ${name}${parts(prefix, statement.members)} {}`
  }
  if (name === 'components') {
    const schemas = statement.members.find(member => member.name.text === 'schemas')
    if (!schemas || !ts.isTypeLiteralNode(schemas.type)) return statement.getText(file)
    const base = parts('Schemas', schemas.type.members)
    return `interface Schemas${base} {}\n` + source.slice(statement.getStart(file), schemas.type.getStart(file)) +
      'Schemas' + source.slice(schemas.type.end, statement.end)
  }
  return statement.getText(file)
})
emit('schema.d.ts', imports.join('\n') + '\n\n' + entry.join('\n'))

const write = process.argv.includes('--write')
if (write) await fs.mkdir(output, { recursive: true })
const existing = await fs.readdir(output)
const stale = existing.filter(name => /^(paths|schemas|operations)-[a-z]+-\d+\.d\.ts$/.test(name) && !files.has(name))
const drift = [...stale]
for (const [name, text] of files) {
  const path = new URL(name, output)
  if (existing.includes(name) && await fs.readFile(path, 'utf8') === text) continue
  if (write) await fs.writeFile(path, text)
  else drift.push(name)
}
if (write) {
  for (const name of stale) await fs.unlink(new URL(name, output))
} else if (drift.length) {
  throw Error(`API types have drifted. Run pnpm api:generate and review ${drift.join(', ')}`)
}
console.log(`${files.size} generated type files match the OpenAPI contract.`)
