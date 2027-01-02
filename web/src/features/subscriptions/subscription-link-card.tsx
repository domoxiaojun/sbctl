import { useId, useState } from 'react'
import { Button as AntButton, Space } from 'antd'
import { Check, Copy, QrCode } from '@/shared/ui/icons'
import { QRCodeSVG } from 'qrcode.react'
import { copyText } from '@/shared/lib/format'
import { toast } from '@/shared/lib/toast'

export function SubscriptionLinkCard({ format, url, className = '' }: { format: string; url: string; className?: string }) {
  const [showQR, setShowQR] = useState(false)
  const [copyState, setCopyState] = useState<'idle' | 'copied' | 'failed'>('idle')
  const qrId = useId()
  // Maximum UTF-8 byte payload of a version 40 QR code at correction level M.
  const fitsQR = new TextEncoder().encode(url).length <= 2331

  async function copyLink() {
    const ok = await copyText(url)
    setCopyState(ok ? 'copied' : 'failed')
    if (ok) toast.success(`已复制 ${format} 链接`)
  }

  return (
    <article className={`subscription-box flex h-full min-w-0 flex-col ${className}`.trim()} aria-label={`${format} 订阅`}>
      <div className="flex-1">
        <h3 className="text-sm font-semibold">{format}</h3>
        <p className="mt-2 select-all break-all font-mono text-xs">{url}</p>
      </div>
      <Space size={8} wrap className="mt-3 pt-1">
        <AntButton size="small" icon={copyState === 'copied' ? <Check size={13} /> : <Copy size={13} />} onClick={() => { void copyLink() }} aria-label={`${copyState === 'copied' ? '已复制' : '复制'} ${format} 链接`}>
          {copyState === 'copied' ? '已复制' : '复制链接'}
        </AntButton>
        {fitsQR && <AntButton size="small" type="text" icon={<QrCode size={13} />} aria-expanded={showQR} aria-controls={qrId} onClick={() => setShowQR(!showQR)}>
          {showQR ? '收起二维码' : '显示二维码'}
        </AntButton>}
      </Space>
      {copyState === 'failed' && <p role="alert" className="field-error mt-2">无法访问剪贴板，请选中链接手动复制。</p>}
      {!fitsQR && <p className="mt-2 text-xs text-muted-foreground">链接超过二维码容量，请复制链接订阅。</p>}
      <div id={qrId}>
        {showQR && fitsQR && <figure className="mt-4">
          <div className="inline-block rounded-lg border bg-white p-2">
            <QRCodeSVG role="img" title={`${format} 订阅二维码`} value={url} level="M" marginSize={4} size={224} className="h-auto max-w-full" />
          </div>
          <figcaption className="mt-2 text-xs text-muted-foreground">用支持订阅扫码的客户端扫描。</figcaption>
        </figure>}
      </div>
    </article>
  )
}
