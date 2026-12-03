import { useId, useState } from 'react'
import { Check, Copy, QrCode } from 'lucide-react'
import { QRCodeSVG } from 'qrcode.react'
import { Button } from '@/components/ui/button'

export function SubscriptionLinkCard({ format, url }: { format: string; url: string }) {
  const [showQR, setShowQR] = useState(false)
  const [copyState, setCopyState] = useState<'idle' | 'copied' | 'failed'>('idle')
  const qrId = useId()
  // Maximum UTF-8 byte payload of a version 40 QR code at correction level M.
  const fitsQR = new TextEncoder().encode(url).length <= 2331

  async function copyLink() {
    try {
      await navigator.clipboard.writeText(url)
      setCopyState('copied')
    } catch {
      setCopyState('failed')
    }
  }

  return (
    <article className="subscription-box mt-4 min-w-0" aria-label={`${format} 订阅`}>
      <h3 className="text-sm font-semibold">{format}</h3>
      <p className="mt-2 select-all break-all font-mono text-xs">{url}</p>
      <div className="mt-3 flex flex-wrap gap-2">
        <Button variant="outline" size="sm" onClick={copyLink} aria-label={`${copyState === 'copied' ? '已复制' : '复制'} ${format} 链接`}>
          {copyState === 'copied' ? <Check /> : <Copy />}{copyState === 'copied' ? '已复制' : '复制链接'}
        </Button>
        {fitsQR && <Button variant="ghost" size="sm" aria-expanded={showQR} aria-controls={qrId} onClick={() => setShowQR(!showQR)}>
          <QrCode />{showQR ? '收起二维码' : '显示二维码'}
        </Button>}
      </div>
      {copyState === 'failed' && <p role="alert" className="field-error mt-2">无法访问剪贴板，请选中链接手动复制。</p>}
      {!fitsQR && <p className="mt-2 text-xs text-muted-foreground">链接超过二维码容量，请复制链接订阅。</p>}
      <div id={qrId}>
        {showQR && fitsQR && <figure className="mt-4">
          <QRCodeSVG role="img" title={`${format} 订阅二维码`} value={url} level="M" marginSize={4} size={224} className="h-auto max-w-full" />
          <figcaption className="mt-2 text-xs text-muted-foreground">用支持订阅扫码的客户端扫描。</figcaption>
        </figure>}
      </div>
    </article>
  )
}
