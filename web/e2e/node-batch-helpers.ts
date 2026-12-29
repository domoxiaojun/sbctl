import { type Page } from '@playwright/test'
import { fixtures } from '../src/demo/fixtures'

export type Reply = { value?: unknown; error?: { code: string; message: string; status: number } }
export const pick = (page: Page, name: string, id: string) => page.getByRole('checkbox', { name: `选择 ${name} ${id}`, exact: true })
export const bar = (page: Page) => page.getByRole('group', { name: '批量节点操作' })
export const progress = (page: Page) => page.getByRole('region', { name: '批量任务进度' })
export const line = (page: Page, name: string) => progress(page).getByRole('listitem').filter({ hasText: name })
// The demo backend keeps accepted node jobs and their request keys in session storage.
export const saved = (page: Page) => page.evaluate(() => {
  const state = JSON.parse(sessionStorage.getItem('sbctl-demo-node-management-v1') ?? '{}') as { jobs?: [string, { kind: string; node_id: string }][]; requests?: [string, unknown][] }
  return { jobs: (state.jobs ?? []).map(([, job]) => `${job.kind}:${job.node_id}`).sort(), keys: (state.requests ?? []).map(([key]) => key) }
})
// Exercise the production HTTP client and its error mapping without depending
// on a Vite module URL or mutating the module the application imported.
export async function script(page: Page, backend: (name: string, ...args: unknown[]) => Reply) {
  const seed = fixtures(Date.now()).nodes
  await page.route('**/api/v1/**', async route => {
    const request = route.request(), url = new URL(request.url()), path = url.pathname.slice('/api/v1'.length)
    if (path === '/session') return route.fulfill({ json: { admin_id: 'batch-test', display_name: '测试', csrf_token: 'test' } })
    let response: Reply
    if (path === '/nodes') {
      response = backend('nodes', Object.fromEntries(url.searchParams))
      if (response.value === undefined && !response.error) {
        const region = url.searchParams.get('region'), rows = region ? seed.filter(n => n.region === region) : seed
        const pageSize = Number(url.searchParams.get('page_size') || 8)
        response = { value: { items: rows.slice(0, pageSize), total: rows.length, page: 1, page_size: pageSize } }
      }
    } else if (/^\/nodes\/[^/]+\/config$/.test(path)) response = backend('config', path.split('/')[2])
    else if (path === '/node-jobs' && request.method() === 'POST') response = backend('submit', request.postDataJSON(), request.headers()['idempotency-key'])
    else if (path.startsWith('/node-jobs/')) response = backend('job', path.split('/')[2])
    else return route.fulfill({ status: 404, json: { code: 'NOT_FOUND', message: path } })
    if (response.error?.status === 0) return route.abort('failed')
    if (response.error) return route.fulfill({ status: response.error.status, json: response.error })
    return route.fulfill({ status: request.method() === 'POST' ? 202 : 200, json: response.value })
  })
}
