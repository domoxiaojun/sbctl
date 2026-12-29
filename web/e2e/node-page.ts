import { expect, type Page, type Route } from '@playwright/test'
import { fixtures } from '../src/demo/fixtures'
import { createNodeManagementDemo } from '../src/demo/node-management'

// Use the production client and stub only the controller; the dialog must not
// infer an empty configuration or a successful check from an incomplete read.
export async function nodePage(page: Page, handle: (route: Route, path: string) => Promise<void> | undefined, view: 'status' | 'config' = 'config') {
  const data = fixtures(Date.now()), node = data.nodes[0]
  const management = createNodeManagementDemo(() => data)
  await page.route('**/api/v1/**', async route => {
    const req = route.request(), path = new URL(req.url()).pathname.slice('/api/v1'.length)
    const handled = handle(route, path)
    if (handled) return handled
    if (path === '/session') return route.fulfill({ json: { admin_id: 'test', display_name: '测试', csrf_token: 'csrf-test' } })
    if (path === '/groups') return route.fulfill({ json: data.groups })
    if (path === `/nodes/${node.id}`) return route.fulfill({ json: node })
    const response = await management(new Request(req.url(), { method: req.method(), headers: req.headers(), body: req.postData() }), path)
    return response ? route.fulfill({ status: response.status, contentType: 'application/json', body: await response.text() }) : route.fulfill({ status: 404, json: {} })
  })
  await page.goto(`http://127.0.0.1:14186/nodes/${node.id}?node_view=${view}`)
  await expect(page.getByRole('heading', { name: view === 'config' ? 'sing-box 管理' : node.name, exact: true })).toBeVisible()
  return node
}
