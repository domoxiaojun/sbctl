import { createRootRoute, createRoute, createRouter, lazyRouteComponent } from '@tanstack/react-router'
import Shell from './routes/shell'
import { DataState } from '@/shared/ui/data-state'
import type { Filters } from './api/types'
import { trafficSearch, type TrafficFilters } from '@/shared/lib/traffic'
import { searchText } from '@/shared/lib/connection-analysis'
const NODE_VIEWS = ['status', 'config', 'tasks'] as const
const NODES_LIST_VIEWS = ['directory', 'matrix', 'routing', 'outbounds'] as const
const USER_VIEWS = ['overview', 'traffic', 'access', 'audit'] as const
const USER_SUB_STATES = ['published', 'pending', 'revoked', 'revoke_pending'] as const
const USER_ATTENTIONS = ['expiring_7d', 'expired', 'quota_warning', 'quota_exceeded', 'ip_exceeded', 'unlimited', 'limited'] as const
const OPS_VIEWS = ['operations', 'audit'] as const
const SETTINGS_VIEWS = ['health', 'backup', 'notifications', 'security', 'preferences'] as const
const PAGE_ACTIONS = ['create'] as const

function allowed<T extends string>(value: unknown, choices: readonly T[]): T | undefined {
  return choices.find(choice => choice === value)
}

function validateConsoleSearch(raw: Record<string, unknown>): Filters & TrafficFilters & {
  node_view?: (typeof NODE_VIEWS)[number]
  nodes_view?: (typeof NODES_LIST_VIEWS)[number]
  user_view?: (typeof USER_VIEWS)[number]
  ops_view?: (typeof OPS_VIEWS)[number]
  settings_view?: (typeof SETTINGS_VIEWS)[number]
  action?: (typeof PAGE_ACTIONS)[number]
} {
  const page = Number(raw.page), size = Number(raw.page_size)
  const rawGroupId = searchText(raw.group_id, 80)
  return {
    ...trafficSearch(raw),
    archived: allowed(raw.archived, ['false', 'true', 'all'] as const),
    q: searchText(raw.q, 100),
    page: Number.isSafeInteger(page) && page >= 1 ? Math.min(page, 100_000) : undefined,
    page_size: [8, 20, 50].includes(size) ? size : undefined,
    status: searchText(raw.status, 32),
    region: searchText(raw.region, 80),
    group_id: rawGroupId && /^[a-zA-Z0-9._:-]{1,80}$/.test(rawGroupId) ? rawGroupId : undefined,
    subscription_state: allowed(raw.subscription_state, USER_SUB_STATES),
    attention: allowed(raw.attention, USER_ATTENTIONS),
    sort: allowed(raw.sort, ['name', 'bytes', 'created'] as const),
    node_view: allowed(raw.node_view, NODE_VIEWS),
    nodes_view: allowed(raw.nodes_view, NODES_LIST_VIEWS),
    user_view: allowed(raw.user_view, USER_VIEWS),
    ops_view: allowed(raw.ops_view, OPS_VIEWS),
    settings_view: allowed(raw.settings_view, SETTINGS_VIEWS),
    action: allowed(raw.action, PAGE_ACTIONS),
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
const newNode = createRoute({ getParentRoute: () => root, path: '/nodes/new', component: lazyRouteComponent(() => import('@/features/nodes'), 'NodeSetupPage') })
const setupNode = createRoute({ getParentRoute: () => root, path: '/nodes/$nodeId/setup', component: lazyRouteComponent(() => import('@/features/nodes'), 'NodeSetupPage') })
const users = createRoute({ getParentRoute: () => root, path: '/users', component: lazyRouteComponent(() => import('./routes/users'), 'UsersPage') })
const user = createRoute({ getParentRoute: () => root, path: '/users/$userId', component: lazyRouteComponent(() => import('./routes/users'), 'UserDetail') })
const usage = createRoute({ getParentRoute: () => root, path: '/usage', component: lazyRouteComponent(() => import('./routes/usage')) })
const operations = createRoute({ getParentRoute: () => root, path: '/operations', component: lazyRouteComponent(() => import('./routes/operations'), 'OperationsPage') })
const operation = createRoute({ getParentRoute: () => root, path: '/operations/$operationId', component: lazyRouteComponent(() => import('./routes/operations'), 'OperationDetail') })
const alerts = createRoute({ getParentRoute: () => root, path: '/alerts', component: lazyRouteComponent(() => import('./routes/secondary'), 'AlertsPage') })
const settings = createRoute({ getParentRoute: () => root, path: '/settings', component: lazyRouteComponent(() => import('./routes/secondary'), 'SettingsPage') })
export const router = createRouter({ routeTree: root.addChildren([overview, nodes, node, newNode, setupNode, users, user, usage, operations, operation, alerts, settings]), defaultPreload: 'intent', scrollRestoration: true, defaultPendingComponent: () => <DataState loading /> })
declare module '@tanstack/react-router' { interface Register { router: typeof router } }
