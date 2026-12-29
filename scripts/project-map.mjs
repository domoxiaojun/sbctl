import { basename, dirname } from 'node:path/posix'

export const modules = {
  control: '主控、鉴权与存储',
  agent: 'Agent 通道与任务调度',
  nodes: '节点、协议与配置',
  access: '用户、授权与订阅',
  traffic: '流量、账期与定位',
  console: '控制台框架与交互',
  api: '接口契约与演示服务',
  delivery: '构建、部署与验证',
}

export const guide = area => `docs/development/${area}.md`
export const structure = 'docs/STRUCTURE.md'
export const maps = ['AGENTS.md', 'docs/ARCHITECTURE.md']

// Data and documentation still appear in the tree. Generated declarations and CSS are code.
export function isCode(path) {
  return !/\.(md|txt|woff2?|ttf|mmdb|png|jpe?g|gif|webp|ico|json|sum)$/i.test(path) &&
    !['pnpm-lock.yaml', 'LICENSE-MIT'].includes(basename(path))
}

// The most specific boundaries come first. New product areas need their own rule and guide.
export function owner(path) {
  if (/\.(md|txt)$/.test(path) || basename(path) === 'LICENSE-MIT') return null
  if (/^(contracts\/|web\/(src\/(api|demo)\/|scripts\/check-contract|tests\/(contracts|system-contracts|api-recovery)))/.test(path)) return 'api'
  if (/^(cmd\/|go\.(mod|sum)$)/.test(path)) return 'control'
  if (path.startsWith('internal/sbctl/bootstrap/')) return 'nodes'
  if (/^internal\/sbctl\/(schema\/(traffic|ledger)\.sql|testdata\/ip-geo\/)/.test(path)) return 'traffic'
  if (/^(internal\/|web\/(src|public|tests|e2e)\/)/.test(path)) {
    const name = basename(path).split('.')[0].replaceAll('-', '_')
      .replace(/^(?:phase\d+|production|evals)_(?=.+_test$)/, '')
    if (/^(api_contract|contract_helpers)_test$/.test(name)) return 'api'
    if (/^(core_ledger|ledger|retention|agent_billing)_test$/.test(name)) return 'traffic'
    if (/^(preview_probe|lifecycle)_test$/.test(name)) return 'nodes'
    if (name === 'hardening_public_test') return 'access'
    if (/^(agent_|api_agent|control_agent|worker|transport|sim_|cluster_faults)/.test(name)) return 'agent'
    if (/^(api_traffic|billing|connection|history_|host_interface|ip_|live_|managed_(traffic|usage)|snapshot|statistics|telemetry|traffic|usage|analysis_chart|node_(billing|interface|ledger|auto_drain)|user_node_flow|protocol_traffic)/.test(name)) return 'traffic'
    if (/^(api_(users|public)|user|subscription|publication|group|grant|direct_grant|bidirectional_grant|quota|inbound_users|node_(endpoint|routes|route_editor)|control_operations|pending_request)/.test(name)) return 'access'
    if (/^(api_nodes|node|bootstrap|inbound|endpoint|protocol|scratch_protocol|config_|catalog_probe|enrollment|probe|latency|batch_config|fleet|ops_and_protocols)/.test(name) && name !== 'config_network') return 'nodes'
    if (/^(acceptance|version_test|test_init_test)/.test(name)) return 'delivery'
    if (/^(settings_|backup|alert|operation|session_|attention_)/.test(name)) return 'control'
    return path.startsWith('internal/') ? 'control' : 'console'
  }
  if (path === 'web/index.html') return 'console'
  return 'delivery'
}

function directories(paths) {
  const tree = new Map()
  for (const path of paths) {
    let node = tree
    for (const part of path.split('/').slice(0, -1)) {
      if (!node.has(part)) node.set(part, new Map())
      node = node.get(part)
    }
  }
  function draw(node, prefix = '') {
    return [...node].flatMap(([part, children], i) => {
      const last = i === node.size - 1
      return [prefix + (last ? '└── ' : '├── ') + part + '/', ...draw(children, prefix + (last ? '    ' : '│   '))]
    })
  }
  return ['sbctl/', ...draw(tree)]
}

function link(path) {
  const url = path.split('/').map(encodeURIComponent).join('/')
  return `[${basename(path)}](../${url})`
}

export function render(paths) {
  const files = [...new Set([...paths, structure])].sort()
  const groups = Object.groupBy(files, path => owner(path) ?? 'docs')
  const lines = [
    '# sbctl 项目结构树', '',
    '由 `make map` 生成。修改模块归属请编辑 [project-map.mjs](../scripts/project-map.mjs)。', '',
    '从 [架构与调用链](ARCHITECTURE.md) 查业务流程，从 [维护索引](../AGENTS.md) 查验证入口。下表的文件数包含测试、配置和资源。', '',
    '| 模块开发文档 | 文件数 |', '|---|---:|',
    ...Object.entries(modules).map(([key, title]) => `| [${title}](../${guide(key)}) | ${groups[key]?.length ?? 0} |`),
    '', '## 目录层级', '', '```text', ...directories(files), '```', '', '## 按职责查找文件', '',
  ]
  for (const [key, title] of Object.entries({ ...modules, docs: '文档与许可' })) {
    lines.push(`### ${title}`, '', '| 目录 | 文件 |', '|---|---|')
    for (const [dir, list] of Object.entries(Object.groupBy(groups[key] ?? [], dirname))) {
      for (let i = 0; i < list.length; i += 6) {
        const label = i === 0 ? `\`${dir}/\`` : ''
        lines.push(`| ${label} | ${list.slice(i, i + 6).map(link).join(' · ')} |`)
      }
    }
    lines.push('')
  }
  return lines.join('\n')
}
