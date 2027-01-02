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
    } else if (/\.html$/.test(name)) {
      const html = await fs.readFile(name, 'utf8')
      if (/<script\b(?![^>]*\bsrc=)[^>]*>[\s\S]*?\S/i.test(html)) {
        throw new Error(`Inline <script> blocked by the controller CSP: ${name}`)
      }
      if (/\son[a-z]+\s*=/i.test(html)) {
        throw new Error(`Inline event handler blocked by the controller CSP: ${name}`)
      }
    }
  }
}

await inspect(fileURLToPath(new URL('../dist/', import.meta.url)))
console.log('Production bundle passes CSP checks (same-origin fonts, no inline scripts).')
