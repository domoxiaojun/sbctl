import { useEffect, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Button as AntButton, Input as AntInput, Progress, Select, Space, Switch, Tag } from 'antd'
import { Check, Copy, Cpu, HardDrive, MemoryStick, RefreshCw, ScrollText, ShieldCheck, Terminal } from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { useCopyFeedback } from '@/shared/hooks/use-copy-feedback'
import { formatBytes, formatTime, formatUptime } from '@/shared/lib/format'
import { toast } from '@/shared/lib/toast'

function progressColor(pct: number): string {
  if (pct >= 92) return '#ef4444'
  if (pct >= 75) return '#f59e0b'
  return '#10b981'
}

function levelColor(level: string): string {
  switch (level.toLowerCase()) {
    case 'error':
    case 'fatal':
      return 'error'
    case 'warn':
    case 'warning':
      return 'warning'
    case 'debug':
      return 'default'
    default:
      return 'processing'
  }
}

export function NodeDiagnosticsPanel({ nodeId, active }: { nodeId: string; active: boolean }) {
  const client = useQueryClient()
  const [logsExpanded, setLogsExpanded] = useState(false)
  const [logLevel, setLogLevel] = useState('')
  const [logQuery, setLogQuery] = useState('')
  const [debouncedLogQuery, setDebouncedLogQuery] = useState('')
  const [logLimit, setLogLimit] = useState(200)
  const [autoTail, setAutoTail] = useState(false)
  const { copied, copy } = useCopyFeedback()

  useEffect(() => {
    const timer = setTimeout(() => setDebouncedLogQuery(logQuery.trim()), 400)
    return () => clearTimeout(timer)
  }, [logQuery])

  const metricsQuery = useQuery({
    queryKey: ['node-host-metrics', nodeId],
    queryFn: ({ signal }) => api.nodeHostMetrics(nodeId, false, signal),
    enabled: active,
    refetchInterval: active ? 15_000 : false,
    staleTime: 10_000,
  })

  const refreshMetricsMutation = useMutation({
    mutationFn: () => api.nodeHostMetrics(nodeId, true),
    onSuccess: data => {
      client.setQueryData(['node-host-metrics', nodeId], data)
    },
    onError: err => toast.error(err.message),
  })

  const logsQuery = useQuery({
    queryKey: ['node-logs', nodeId, logLevel, debouncedLogQuery, logLimit],
    queryFn: ({ signal }) => api.nodeLogs(nodeId, { limit: logLimit, level: logLevel || undefined, q: debouncedLogQuery || undefined }, signal),
    enabled: active && logsExpanded,
    refetchInterval: active && logsExpanded && autoTail ? 5_000 : false,
    staleTime: 3_000,
  })

  const metrics = metricsQuery.data
  const latest: Schema['HostMetricsSample'] | null | undefined = metrics?.latest
  const fdPct = latest && latest.fd_limit > 0 ? Math.min(100, Math.round((latest.open_fds * 1000) / latest.fd_limit) / 10) : 0
  const logLines = logsQuery.data?.lines ?? []

  const copyLogs = () => {
    const text = logLines.map(l => `${l.timestamp ? `[${l.timestamp}] ` : ''}[${l.level.toUpperCase()}] ${l.message}`).join('\n')
    copy(text, `已复制 ${logLines.length} 条运行日志`)
  }

  return (
    <section className="panel min-w-0 p-5 space-y-4" aria-label="主机与内核资源监控">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h2 className="flex items-center gap-2 text-base font-semibold">
              <Cpu size={16} className="text-primary" />
              <span>服务器资源</span>
            </h2>
            <p className="mt-0.5 text-xs text-muted-foreground">
              实时查看 CPU、内存、磁盘与 sing-box 进程占用（内存/磁盘 ≥ 92% 或文件描述符 ≥ 85% 告警）。
            </p>
          </div>
          <Space size={8}>
            {latest && (
              <span className="text-xs text-muted-foreground tabular-nums">
                更新于 {formatTime(latest.sampled_at, true)}
              </span>
            )}
            <AntButton
              size="small"
              icon={<RefreshCw size={12} />}
              loading={metricsQuery.isFetching || refreshMetricsMutation.isPending}
              onClick={() => refreshMetricsMutation.mutate()}
            >
              刷新
            </AntButton>
          </Space>
        </div>

        {metricsQuery.error && <Alert type="error" showIcon title={metricsQuery.error.message} />}
        {metrics && !metrics.available && (
          <div role="status" className="surface-well rounded-[10px] px-3.5 py-2.5 text-xs text-muted-foreground">
            <strong className="font-medium text-foreground">{metrics.supported ? '等待节点上报主机资源' : '当前节点镜像未启用主机资源上报'}</strong>
            <span className="ml-2">{metrics.message || '升级配套 sing-box 镜像后将随心跳采集 CPU、内存、磁盘与 RSS 指标。'}</span>
          </div>
        )}
        {latest && (
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            <div className="rounded-lg border bg-muted/15 p-3.5 space-y-2">
              <div className="flex items-center justify-between text-xs text-muted-foreground">
                <span className="inline-flex items-center gap-1"><Cpu size={13} />CPU 负载</span>
                <span className="tabular-nums">Load {latest.load_avg_1.toFixed(2)}</span>
              </div>
              <div className="text-lg font-semibold tabular-nums">{latest.cpu_percent.toFixed(1)}%</div>
              <Progress percent={latest.cpu_percent} showInfo={false} size="small" strokeColor={progressColor(latest.cpu_percent)} />
            </div>
            <div className="rounded-lg border bg-muted/15 p-3.5 space-y-2">
              <div className="flex items-center justify-between text-xs text-muted-foreground">
                <span className="inline-flex items-center gap-1"><MemoryStick size={13} />系统内存</span>
                <span className="tabular-nums">RSS {formatBytes(String(latest.process_rss_bytes))}</span>
              </div>
              <div className="text-lg font-semibold tabular-nums">
                {latest.mem_percent.toFixed(1)}%
                <span className="ml-1.5 text-xs font-normal text-muted-foreground">
                  {formatBytes(String(latest.mem_used_bytes))} / {formatBytes(String(latest.mem_total_bytes))}
                </span>
              </div>
              <Progress percent={latest.mem_percent} showInfo={false} size="small" strokeColor={progressColor(latest.mem_percent)} />
            </div>
            <div className="rounded-lg border bg-muted/15 p-3.5 space-y-2">
              <div className="flex items-center justify-between text-xs text-muted-foreground">
                <span className="inline-flex items-center gap-1"><HardDrive size={13} />磁盘占用</span>
                <span className="tabular-nums">{formatBytes(String(latest.disk_total_bytes))}</span>
              </div>
              <div className="text-lg font-semibold tabular-nums">
                {latest.disk_percent.toFixed(1)}%
                <span className="ml-1.5 text-xs font-normal text-muted-foreground">
                  已用 {formatBytes(String(latest.disk_used_bytes))}
                </span>
              </div>
              <Progress percent={latest.disk_percent} showInfo={false} size="small" strokeColor={progressColor(latest.disk_percent)} />
            </div>
            <div className="rounded-lg border bg-muted/15 p-3.5 space-y-1.5">
              <div className="flex items-center justify-between text-xs text-muted-foreground">
                <span className="inline-flex items-center gap-1"><Terminal size={13} />内核句柄与运行</span>
                <span className="tabular-nums">协程 {latest.goroutines}</span>
              </div>
              <div className="text-lg font-semibold tabular-nums">
                {latest.open_fds}
                <span className="ml-1 text-xs font-normal text-muted-foreground">
                  / {latest.fd_limit || '—'} FD
                </span>
              </div>
              <div className="flex items-center justify-between text-xs text-muted-foreground tabular-nums">
                <span>占用 {fdPct}%</span>
                <span>运行 {formatUptime(latest.uptime_sec)}</span>
              </div>
            </div>
          </div>
        )}
        {metrics?.acme_status && metrics.acme_status.length > 0 && (
          <div className="space-y-2.5 border-t border-[var(--soft-border)] pt-4">
            <div className="flex items-center gap-2 text-xs font-medium text-foreground">
              <ShieldCheck size={14} className="text-primary" />
              <span>节点原生 ACME 自动证书状态</span>
            </div>
            <div className="grid gap-2.5 sm:grid-cols-2">
              {metrics.acme_status.map(cert => {
                const color = cert.status === 'valid' ? 'success' : cert.status === 'expiring' ? 'warning' : cert.status === 'expired' ? 'error' : 'processing'
                const label = cert.status === 'valid' ? '有效' : cert.status === 'expiring' ? '即将过期' : cert.status === 'expired' ? '已过期' : '签发中'
                return (
                  <div key={cert.inbound_tag} className="rounded-lg border bg-muted/15 px-3.5 py-2.5 text-xs space-y-1">
                    <div className="flex items-center justify-between gap-2">
                      <span className="font-medium text-foreground truncate">{cert.domains.join(', ') || cert.inbound_tag}</span>
                      <Tag color={color} className="m-0 shrink-0">{label}</Tag>
                    </div>
                    <div className="flex flex-wrap items-center justify-between gap-1 text-xs text-muted-foreground">
                      <span>入站 {cert.inbound_tag}{cert.issuer ? ` · ${cert.issuer}` : ''}</span>
                      {typeof cert.days_left === 'number' && cert.not_after && (
                        <span className="tabular-nums">剩余 {cert.days_left} 天</span>
                      )}
                    </div>
                    {cert.error && <div className="text-xs text-destructive">{cert.error}</div>}
                  </div>
                )
              })}
            </div>
          </div>
        )}
        <section className="border-t pt-4 space-y-3" aria-label="节点运行日志">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="flex items-center gap-1.5 text-sm font-semibold">
                <ScrollText size={15} className="text-primary" />
                <span>运行日志</span>
              </h3>
              <span className="text-xs text-muted-foreground">在线查看 sing-box 最新日志</span>
            </div>
            <Space size={8} wrap>
              {logsExpanded && (
                <label className="inline-flex cursor-pointer items-center gap-1.5 text-xs text-muted-foreground">
                  <Switch size="small" checked={autoTail} onChange={setAutoTail} />
                  <span>自动刷新</span>
                </label>
              )}
              <AntButton
                size="small"
                type={logsExpanded ? 'default' : 'primary'}
                ghost={!logsExpanded}
                icon={<ScrollText size={12} />}
                loading={logsQuery.isFetching}
                onClick={() => {
                  if (!logsExpanded) setLogsExpanded(true)
                  else void logsQuery.refetch()
                }}
              >
                {logsExpanded ? '刷新日志' : '查看日志'}
              </AntButton>
              {logsExpanded && (
                <AntButton size="small" type="text" onClick={() => setLogsExpanded(false)}>收起</AntButton>
              )}
            </Space>
          </div>

          {logsExpanded && (
            <div className="space-y-3">
              <div className="flex flex-wrap items-center gap-2">
                <Select
                  size="small"
                  aria-label="日志级别筛选"
                  style={{ width: 120 }}
                  value={logLevel}
                  onChange={setLogLevel}
                  options={[
                    { value: '', label: '全部级别' },
                    { value: 'error', label: 'ERROR' },
                    { value: 'warn', label: 'WARN' },
                    { value: 'info', label: 'INFO' },
                    { value: 'debug', label: 'DEBUG' },
                  ]}
                />
                <AntInput
                  size="small"
                  aria-label="日志关键词搜索"
                  className="w-full sm:w-56"
                  allowClear
                  placeholder="筛选关键字，如 timeout / reject"
                  value={logQuery}
                  onChange={e => setLogQuery(e.target.value)}
                />
                <Select
                  size="small"
                  aria-label="日志行数上限"
                  style={{ width: 110 }}
                  value={logLimit}
                  onChange={setLogLimit}
                  options={[
                    { value: 100, label: '最近 100 行' },
                    { value: 200, label: '最近 200 行' },
                    { value: 500, label: '最近 500 行' },
                  ]}
                />
                {logLines.length > 0 && (
                  <AntButton size="small" icon={copied ? <Check size={12} /> : <Copy size={12} />} onClick={copyLogs}>
                    {copied ? '已复制' : `复制 (${logLines.length})`}
                  </AntButton>
                )}
              </div>

              {logsQuery.error && <Alert type="error" showIcon title={logsQuery.error.message} />}
              {logsQuery.data && !logsQuery.data.supported && (
                <div role="status" className="surface-well rounded-[10px] px-3.5 py-2.5 text-xs text-muted-foreground">
                  <strong className="font-medium text-foreground">当前节点镜像不支持远程日志拉取</strong>
                  {logsQuery.data.message && <span className="ml-2">{logsQuery.data.message}</span>}
                </div>
              )}
              {logsQuery.data?.supported && (
                <div
                  className="max-h-80 overflow-auto rounded-lg border bg-muted/20 p-3 font-mono text-xs leading-5"
                  aria-label="节点运行日志输出"
                >
                  {logLines.length === 0 ? (
                    <p className="py-4 text-center text-muted-foreground">当前筛选条件下暂无匹配日志。</p>
                  ) : (
                    <ul className="space-y-1">
                      {logLines.map((line, idx) => (
                        <li key={`${line.timestamp}-${idx}`} className="flex items-start gap-2 break-all">
                          {line.timestamp && (
                            <span className="shrink-0 text-xs text-muted-foreground tabular-nums">
                              {formatTime(line.timestamp, true)}
                            </span>
                          )}
                          <Tag color={levelColor(line.level)} className="m-0 shrink-0 text-xs leading-4">
                            {line.level.toUpperCase()}
                          </Tag>
                          <span className="min-w-0 flex-1">{line.message}</span>
                        </li>
                      ))}
                    </ul>
                  )}
                </div>
              )}
            </div>
          )}
        </section>
      </section>
  )
}
