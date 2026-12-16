import fs from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

async function inspect(dir) {
  for (const entry of await fs.readdir(dir, { withFileTypes: true })) {
    const name = path.join(dir, entry.name)
    if (entry.isDirectory()) await inspect(name)
    else if (/\.css$/.test(name)) {
      const css = await fs.readFile(name, 'utf8')
      if (/data:(?:font\/|application\/(?:font|x-font))/i.test(css)) {
        throw new Error(`Inlined font blocked by the controller CSP: ${name}`)
      }
    } else if (/\.(m?js|html)$/.test(name)) {
      const content = await fs.readFile(name, 'utf8')
      for (const marker of ['SBCTL_DEMO_FIXTURE_ONLY', 'sbctl-f0-synthetic-state-v1', 'DEMO-NOT-A-SECRET', 'synthetic-csrf', '组件与状态验收']) {
        if (content.includes(marker)) throw new Error(`Demo content in production bundle: ${name}`)
      }
    }
  }
}

await inspect(fileURLToPath(new URL('../dist/', import.meta.url)))
console.log('Production bundle excludes demo content and keeps fonts as same-origin files.')
