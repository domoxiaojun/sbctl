import { useState } from 'react'
import { Alert, Button as AntButton, Modal, Space, Tag } from 'antd'
import { ArrowUpCircle, Check, Copy } from 'lucide-react'
import type { Node } from '@/api/types'
import { useCopyFeedback } from '@/hooks/use-copy-feedback'

export function NodeUpgradeButton({ node, image, configDir = '/etc/sing-box', latestVersion, size = 'middle' }: {
  node: Node
  image?: string
  configDir?: string
  latestVersion?: string
  size?: 'small' | 'middle'
}) {
  const [open, setOpen] = useState(false)
  const { copied, copy } = useCopyFeedback()
  const targetImage = image || 'ghcr.io/domoxiaojun/sing-box:latest'
  const upgradeCmd = [
    `# 在节点「${node.name}」(${node.id}) 宿主机执行安全升级（自动备份当前 config.json）`,
    `set -euo pipefail`,
    `cp -a "${configDir}/config.json" "${configDir}/config.json.bak.$(date -u +%Y%m%dT%H%M%SZ)"`,
    `cd /opt/sbctl-node 2>/dev/null || cd /opt/sing-box 2>/dev/null || true`,
    `if [ -f docker-compose.yml ] || [ -f compose.yml ]; then`,
    `  docker compose pull && docker compose up -d`,
    `else`,
    `  docker pull "${targetImage}" && docker restart sing-box`,
    `fi`,
    `docker ps --filter name=sing-box --format "table {{.Names}}\\t{{.Image}}\\t{{.Status}}"`,
  ].join('\n')

  return <>
    <AntButton size={size} icon={<ArrowUpCircle size={size === 'small' ? 13 : 15} />} onClick={() => setOpen(true)}>
      升级节点镜像
    </AntButton>
    <Modal
      open={open}
      onCancel={() => setOpen(false)}
      title={`安全升级节点「${node.name}」镜像`}
      width={640}
      footer={
        <Space>
          <AntButton onClick={() => setOpen(false)}>关闭</AntButton>
          <AntButton type="primary" icon={copied ? <Check size={14} /> : <Copy size={14} />} onClick={() => copy(upgradeCmd, '已复制节点安全升级命令')}>
            {copied ? '已复制命令' : '复制升级命令'}
          </AntButton>
        </Space>
      }
    >
      <div className="space-y-3.5 pt-2">
        <div className="flex flex-wrap items-center gap-2 text-xs">
          <span>当前运行内核：</span>
          <Tag color="blue" className="!m-0">sing-box {node.version || '未知'}</Tag>
          {latestVersion && latestVersion !== node.version && (
            <>
              <span>→ 舰队最新基准：</span>
              <Tag color="success" className="!m-0">sing-box {latestVersion}</Tag>
            </>
          )}
        </div>
        <Alert
          type="info"
          showIcon
          title="零丢配置安全升级步骤"
          description="命令会先在宿主机备份 config.json，再拉取新版镜像并重建容器。容器启动后 Agent 将自动重连主控并同步最新版本号，用户授权与流量账本不受影响。"
        />
        <pre className="max-h-72 overflow-auto rounded-lg border bg-muted/35 p-3 font-mono text-xs leading-5 select-all">{upgradeCmd}</pre>
      </div>
    </Modal>
  </>
}
