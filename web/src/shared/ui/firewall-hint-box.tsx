import { useMemo, useState } from 'react'
import { Button as AntButton, Segmented, Tag } from 'antd'
import { Check, Copy, ShieldAlert } from '@/shared/ui/icons'
import { useCopyFeedback } from '@/shared/hooks/use-copy-feedback'
import {
  buildFirewallCommand,
  listenStackLabel,
  type FirewallPortRule,
  type FirewallTool,
} from '@/shared/lib/firewall-hint'

const STORAGE_KEY = 'sbctl:firewall-tool'

function loadPreferredTool(): FirewallTool {
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY)
    if (raw === 'ufw' || raw === 'firewalld' || raw === 'iptables' || raw === 'nftables') return raw
  } catch {
    // ignore storage errors
  }
  return 'ufw'
}

const TOOL_OPTIONS: { label: string; value: FirewallTool }[] = [
  { label: 'UFW', value: 'ufw' },
  { label: 'firewalld', value: 'firewalld' },
  { label: 'iptables', value: 'iptables' },
  { label: 'nftables', value: 'nftables' },
]

export function FirewallHintBox({
  rules,
  mode = 'compact',
  title = 'VPS 防火墙放行提醒',
}: {
  rules: FirewallPortRule[]
  mode?: 'compact' | 'panel'
  title?: string
}) {
  const [tool, setTool] = useState<FirewallTool>(() => loadPreferredTool())
  const { copied, copy } = useCopyFeedback()

  const result = useMemo(() => buildFirewallCommand(tool, rules), [tool, rules])

  if (!rules.length) return null

  const handleToolChange = (next: string | number) => {
    const value = String(next) as FirewallTool
    setTool(value)
    try {
      window.localStorage.setItem(STORAGE_KEY, value)
    } catch {
      // ignore storage errors
    }
  }

  return (
    <div
      className={
        mode === 'compact'
          ? 'space-y-2 rounded-lg border border-warning/35 bg-warning/[0.05] p-3 text-xs'
          : 'space-y-3 text-xs'
      }
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-1.5">
          <ShieldAlert size={14} className="text-warning shrink-0" />
          <span className="font-medium text-foreground">{title}</span>
          {rules.slice(0, mode === 'compact' ? 4 : 12).map(r => (
            <Tag key={r.port} color="gold" className="!m-0 font-mono text-[11px]">
              {r.port}/{r.transports.map(t => t.toUpperCase()).join('+')}
              {mode === 'compact' ? ` · ${listenStackLabel(r.stack)}` : ''}
            </Tag>
          ))}
          {mode === 'compact' && rules.length > 4 && (
            <span className="text-muted-foreground">等 {rules.length} 个端口</span>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          <Segmented size="small" value={tool} onChange={handleToolChange} options={TOOL_OPTIONS} />
          <AntButton
            size="small"
            icon={copied ? <Check size={12} /> : <Copy size={12} />}
            onClick={() => copy(result.command, '已复制防火墙放行命令')}
          >
            {copied ? '已复制' : '复制命令'}
          </AntButton>
        </div>
      </div>

      <pre
        aria-label="VPS 防火墙放行命令"
        className={`overflow-auto rounded-md border bg-background/90 px-3 py-2 font-mono text-[11px] leading-relaxed text-foreground select-all ${
          mode === 'compact' ? 'max-h-32' : 'max-h-60'
        }`}
      >
        {result.command}
      </pre>

      {result.notes.length > 0 && (
        <ul className="space-y-0.5 text-[11px] leading-relaxed text-muted-foreground">
          {result.notes.map((note, idx) => (
            <li key={idx}>• {note}</li>
          ))}
        </ul>
      )}
    </div>
  )
}
