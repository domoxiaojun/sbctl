import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Button as AntButton, Modal, Segmented, Space, Tag } from 'antd'
import { ArrowUpCircle, Check, Copy } from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Node } from '@/api/types'
import { useCopyFeedback } from '@/shared/hooks/use-copy-feedback'

const SAFE_IMAGE_REF_RE = /^[a-zA-Z0-9._/@:-]+$/
function posixQuote(value: string): string {
  return `'${value.replace(/'/g, "'\\''")}'`
}
function escapeSedReplacement(value: string): string {
  return value.replace(/[\\|&]/g, '\\$&')
}

export function NodeUpgradeButton({ node, image, configDir = '/etc/sing-box', latestVersion, size = 'middle' }: {
  node: Node
  image?: string
  configDir?: string
  latestVersion?: string
  size?: 'small' | 'middle'
}) {
  const [open, setOpen] = useState(false)
  const [mode, setMode] = useState<'manual' | 'auto'>('manual')
  const { copied, copy } = useCopyFeedback()
  const releases = useQuery({
    queryKey: ['system-releases'],
    queryFn: ({ signal }) => api.systemReleases(false, signal),
    enabled: open,
    staleTime: 60_000,
  })
  const rawDigest = (releases.data?.agent_image || image || 'ghcr.io/domoxiaojun/sing-box:latest').trim()
  const liveDigest = SAFE_IMAGE_REF_RE.test(rawDigest) ? rawDigest : 'ghcr.io/domoxiaojun/sing-box:latest'
  const safeName = node.name.replace(/[\r\n]/g, ' ')
  const safeDir = configDir.replace(/[\r\n]/g, '')
  const qConfigFile = posixQuote(`${safeDir}/config.json`)
  const qDigest = posixQuote(liveDigest)
  const sedExpr = posixQuote(`s|ghcr\\.io/domoxiaojun/sing-box[^"' ]*|${escapeSedReplacement(liveDigest)}|g`)
  const upgradeCmd = [
    `# 在节点「${safeName}」(${node.id}) 宿主机执行安全升级（自动备份当前 config.json）`,
    `set -euo pipefail`,
    `cp -a ${qConfigFile} ${posixQuote(`${safeDir}/config.json.bak.`)}"$(date -u +%Y%m%dT%H%M%SZ)"`,
    `cd /opt/sbctl-node 2>/dev/null || cd /opt/sing-box 2>/dev/null || true`,
    `if [ -f docker-compose.yml ] || [ -f compose.yml ]; then`,
    `  sed -i.bak ${sedExpr} compose.yml docker-compose.yml 2>/dev/null || true`,
    `  docker compose pull && docker compose up -d`,
    `else`,
    `  docker pull ${qDigest}`,
    `  echo '未找到 compose.yml：新镜像已拉取完成，请使用原容器挂载参数重新创建 sing-box 容器以生效（仅 docker restart 不会切换镜像）'`,
    `fi`,
    `docker ps --filter name=sing-box --format "table {{.Names}}\\t{{.Image}}\\t{{.Status}}"`,
  ].join('\n')

  const autoCmd = [
    `# 一次性启用节点容器无人值守自动更新（仅更新带 sbctl.auto-update=true 标签的 sing-box 容器）`,
    `# 1. 在节点的 sing-box compose.yml 中添加 labels: ["com.centurylinklabs.watchtower.enable=true"]`,
    `# 2. 启动仅监听带标签容器的轻量级 Watchtower（每天凌晨检查并平滑重建，保留 config.json 与账本卷）：`,
    `docker run -d --name sbctl-node-watchtower --restart unless-stopped \\`,
    `  -v /var/run/docker.sock:/var/run/docker.sock \\`,
    `  containrrr/watchtower \\`,
    `  --label-enable --cleanup --schedule "0 30 4 * * *"`,
  ].join('\n')

  const activeCmd = mode === 'manual' ? upgradeCmd : autoCmd

  return <>
    <AntButton size={size} icon={<ArrowUpCircle size={size === 'small' ? 13 : 15} />} onClick={() => setOpen(true)}>
      升级节点镜像
    </AntButton>
    <Modal
      open={open}
      onCancel={() => setOpen(false)}
      title={`升级节点「${node.name}」镜像与自动更新`}
      width={660}
      footer={
        <Space>
          <AntButton onClick={() => setOpen(false)}>关闭</AntButton>
          <AntButton type="primary" icon={copied ? <Check size={14} /> : <Copy size={14} />} onClick={() => copy(activeCmd, mode === 'manual' ? '已复制节点安全升级命令' : '已复制自动更新配置命令')}>
            {copied ? '已复制命令' : mode === 'manual' ? '复制升级命令' : '复制自动更新配置'}
          </AntButton>
        </Space>
      }
    >
      <div className="space-y-3.5 pt-2">
        <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
          <div className="flex flex-wrap items-center gap-2">
            <span>当前内核：</span>
            <Tag color="blue" className="m-0">sing-box {node.version || '未知'}</Tag>
            {latestVersion && latestVersion !== node.version && (
              <>
                <span>→ 最新基准：</span>
                <Tag color="success" className="m-0">sing-box {latestVersion}</Tag>
              </>
            )}
          </div>
          <Segmented
            size="small"
            value={mode}
            onChange={v => setMode(v as 'manual' | 'auto')}
            options={[
              { label: '手动升级', value: 'manual' },
              { label: '自动更新', value: 'auto' },
            ]}
          />
        </div>
        {releases.data?.agent_image && (
          <div className="rounded-md border bg-muted/20 px-3 py-2 text-xs text-muted-foreground">
            <span className="font-medium text-foreground">配套节点镜像：</span>
            <code className="break-all">{releases.data.agent_image}</code>
          </div>
        )}
        <p className="text-xs text-muted-foreground leading-5">
          {mode === 'manual'
            ? '自动备份 config.json 并拉取固定摘要镜像重建容器，Agent 启动后自动重连主控。'
            : '通过 Watchtower --label-enable 仅跟踪带标签的 sing-box 容器。'}
        </p>
        <pre className="max-h-72 overflow-auto rounded-lg border bg-muted/35 p-3 font-mono text-xs leading-5 select-all">{activeCmd}</pre>
      </div>
    </Modal>
  </>
}
