import { createRootRoute, createRoute, createRouter, lazyRouteComponent } from '@tanstack/react-router'
import Shell from './routes/shell'
import { DataState } from './components/business/data-state'
import type { Filters } from './api/types'
import { trafficSearch, type TrafficFilters } from './lib/traffic'
import { searchText } from './lib/connection-analysis'
const NODE_VIEWS = ['status', 'config', 'tasks'] as const
const NODE_LIST_MODES = ['directory', 'matrix'] as const
const MATRIX_GROUPS = ['region', 'group'] as const
const MATRIX_ISSUES = ['all', 'offline', 'high_latency', 'quota_warn', 'drift', 'version_skew'] as const
const USER_VIEWS = ['overview', 'access', 'audit'] as const
const SETTINGS_VIEWS = ['health', 'backup', 'notifications', 'security', 'preferences'] as const

function allowed<T extends string>(value: unknown, choices: readonly T[]): T | undefined {
  return choices.find(choice => choice === value)
}

function validateConsoleSearch(raw: Record<string, unknown>): Filters & TrafficFilters & {
  node_view?: (typeof NODE_VIEWS)[number]
  node_list_mode?: (typeof NODE_LIST_MODES)[number]
  matrix_group?: (typeof MATRIX_GROUPS)[number]
  matrix_issue?: (typeof MATRIX_ISSUES)[number]
  user_view?: (typeof USER_VIEWS)[number]
  settings_view?: (typeof SETTINGS_VIEWS)[number]
} {
  const page = Number(raw.page), size = Number(raw.page_size)
  return {
    ...trafficSearch(raw),
    archived: allowed(String(raw.archived), ['false', 'true', 'all'] as const),
    q: searchText(raw.q, 100),
    page: Number.isSafeInteger(page) && page >= 1 ? Math.min(page, 100_000) : undefined,
    page_size: [8, 20, 50].includes(size) ? size : undefined,
    status: searchText(raw.status, 32),
    region: searchText(raw.region, 80),
    sort: allowed(raw.sort, ['name', 'bytes', 'created'] as const),
    node_view: allowed(raw.node_view, NODE_VIEWS),
    node_list_mode: allowed(raw.node_list_mode, NODE_LIST_MODES),
    matrix_group: allowed(raw.matrix_group, MATRIX_GROUPS),
    matrix_issue: allowed(raw.matrix_issue, MATRIX_ISSUES),
    user_view: allowed(raw.user_view, USER_VIEWS),
    settings_view: allowed(raw.settings_view, SETTINGS_VIEWS),
  }
}
const root = createRootRoute({
  component: Shell,
  validateSearch: validateConsoleSearch,
  notFoundComponent: () => <DataState title="没有找到这个页面" />,
  errorComponent: ({ error, reset }) => <DataState error={error instanceof Error ? error : new Error('页面暂时无法显示')} retry={reset} />,
})
const overview = createRoute({ getParentRoute: () => root, path: '/', component: lazyRouteComponent(() => import('./routes/overview')) })
const nodes = createRoute({ getParentRoute: () => root, path: '/nodes', component: lazyRouteComponent(() => import('./routes/nodes'), 'NodesPage') })
const node = createRoute({ getParentRoute: () => root, path: '/nodes/$nodeId', component: lazyRouteComponent(() => import('./routes/nodes'), 'NodeDetail') })
const newNode = createRoute({ getParentRoute: () => root, path: '/nodes/new', component: lazyRouteComponent(() => import('./components/business/node-management'), 'NodeSetupPage') })
const setupNode = createRoute({ getParentRoute: () => root, path: '/nodes/$nodeId/setup', component: lazyRouteComponent(() => import('./components/business/node-management'), 'NodeSetupPage') })
const users = createRoute({ getParentRoute: () => root, path: '/users', component: lazyRouteComponent(() => import('./routes/users'), 'UsersPage') })
const user = createRoute({ getParentRoute: () => root, path: '/users/$userId', component: lazyRouteComponent(() => import('./routes/users'), 'UserDetail') })
const usage = createRoute({ getParentRoute: () => root, path: '/usage', component: lazyRouteComponent(() => import('./routes/usage')) })
const operations = createRoute({ getParentRoute: () => root, path: '/operations', component: lazyRouteComponent(() => import('./routes/operations'), 'OperationsPage') })
const operation = createRoute({ getParentRoute: () => root, path: '/operations/$operationId', component: lazyRouteComponent(() => import('./routes/operations'), 'OperationDetail') })
const alerts = createRoute({ getParentRoute: () => root, path: '/alerts', component: lazyRouteComponent(() => import('./routes/secondary'), 'AlertsPage') })
const settings = createRoute({ getParentRoute: () => root, path: '/settings', component: lazyRouteComponent(() => import('./routes/secondary'), 'SettingsPage') })
const components = createRoute({ getParentRoute: () => root, path: '/components', component: import.meta.env.DEV ? lazyRouteComponent(() => import('./demo/components-page')) : () => <DataState title="页面不可用" /> })
export const router = createRouter({ routeTree: root.addChildren([overview, nodes, node, newNode, setupNode, users, user, usage, operations, operation, alerts, settings, components]), defaultPreload: 'intent', scrollRestoration: true, defaultPendingComponent: () => <DataState loading /> })
declare module '@tanstack/react-router' { interface Register { router: typeof router } }
