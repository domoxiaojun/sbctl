import type { Schema } from '@/api/types'

export type ServiceCategory = 'ai' | 'video' | 'social' | 'dev' | 'cloud' | 'gaming' | 'comms' | 'infra'

export type ServiceMatch = {
  id: string
  name: string
  category: ServiceCategory
  categoryLabel: string
  /** Semantic CSS tone used for compact badges & dots */
  tone: 'cyan' | 'violet' | 'rose' | 'emerald' | 'amber' | 'blue' | 'slate'
}

const categoryLabels: Record<ServiceCategory, string> = {
  ai: 'AI 服务',
  video: '影音流媒体',
  social: '社交与资讯',
  dev: '开发与代码',
  cloud: '云与基础服务',
  gaming: '游戏娱乐',
  comms: '即时通讯',
  infra: '网络设施',
}

type DomainRule = {
  id: string
  name: string
  category: ServiceCategory
  tone: ServiceMatch['tone']
  suffixes: readonly string[]
  orgPatterns?: readonly string[]
}

const domainRules: readonly DomainRule[] = [
  // AI & LLM
  {
    id: 'openai',
    name: 'OpenAI',
    category: 'ai',
    tone: 'emerald',
    suffixes: ['openai.com', 'chatgpt.com', 'oaistatic.com', 'oaiusercontent.com', 'chatgpt.livekit.cloud'],
    orgPatterns: ['openai'],
  },
  {
    id: 'claude',
    name: 'Claude',
    category: 'ai',
    tone: 'amber',
    suffixes: ['claude.ai', 'anthropic.com', 'claudeusercontent.com'],
    orgPatterns: ['anthropic'],
  },
  {
    id: 'gemini',
    name: 'Gemini AI',
    category: 'ai',
    tone: 'blue',
    suffixes: ['gemini.google.com', 'aistudio.google.com', 'generativelanguage.googleapis.com', 'deepmind.google', 'deepmind.com', 'notebooklm.google.com'],
  },
  {
    id: 'cursor',
    name: 'Cursor',
    category: 'ai',
    tone: 'violet',
    suffixes: ['cursor.sh', 'cursor.com', 'cursor-cdn.com'],
  },
  {
    id: 'xai',
    name: 'Grok / xAI',
    category: 'ai',
    tone: 'slate',
    suffixes: ['x.ai', 'grok.com'],
  },
  {
    id: 'perplexity',
    name: 'Perplexity',
    category: 'ai',
    tone: 'cyan',
    suffixes: ['perplexity.ai', 'pplx.ai'],
  },
  {
    id: 'deepseek',
    name: 'DeepSeek',
    category: 'ai',
    tone: 'blue',
    suffixes: ['deepseek.com'],
  },
  {
    id: 'copilot',
    name: 'Copilot',
    category: 'ai',
    tone: 'violet',
    suffixes: ['githubcopilot.com'],
  },

  // Video & Streaming
  {
    id: 'tiktok',
    name: 'TikTok',
    category: 'video',
    tone: 'rose',
    suffixes: ['tiktok.com', 'tiktokcdn.com', 'tiktokcdn-us.com', 'tiktokcdn-eu.com', 'tiktokv.com', 'tiktokv.us', 'byteoversea.com', 'ibytedtos.com', 'ibyteimg.com', 'muscdn.com', 'musical.ly', 'ttwstatic.com'],
    orgPatterns: ['tiktok', 'bytedance'],
  },
  {
    id: 'youtube',
    name: 'YouTube',
    category: 'video',
    tone: 'rose',
    suffixes: ['youtube.com', 'googlevideo.com', 'ytimg.com', 'youtu.be', 'ggpht.com', 'youtubei.googleapis.com'],
  },
  {
    id: 'netflix',
    name: 'Netflix',
    category: 'video',
    tone: 'rose',
    suffixes: ['netflix.com', 'nflxvideo.net', 'nflxso.net', 'nflxext.com', 'nflximg.net'],
    orgPatterns: ['netflix'],
  },
  {
    id: 'disney',
    name: 'Disney+',
    category: 'video',
    tone: 'blue',
    suffixes: ['disneyplus.com', 'dssott.com', 'bamgrid.com', 'disney-plus.net'],
  },
  {
    id: 'twitch',
    name: 'Twitch',
    category: 'video',
    tone: 'violet',
    suffixes: ['twitch.tv', 'ttvnw.net', 'jtvnw.net'],
    orgPatterns: ['twitch'],
  },
  {
    id: 'bilibili',
    name: 'Bilibili',
    category: 'video',
    tone: 'cyan',
    suffixes: ['bilibili.com', 'bilivideo.com', 'bilivideo.cn', 'hdslb.com', 'biliapi.net', 'biliapi.com', 'acgvideo.com'],
  },
  {
    id: 'spotify',
    name: 'Spotify',
    category: 'video',
    tone: 'emerald',
    suffixes: ['spotify.com', 'scdn.co', 'spotifycdn.com', 'spoti.fi'],
    orgPatterns: ['spotify'],
  },

  // Comms & Social
  {
    id: 'telegram',
    name: 'Telegram',
    category: 'comms',
    tone: 'cyan',
    suffixes: ['telegram.org', 't.me', 'telegra.ph', 'tdesktop.com', 'telesco.pe', 'telegram.me'],
    orgPatterns: ['telegram'],
  },
  {
    id: 'discord',
    name: 'Discord',
    category: 'comms',
    tone: 'violet',
    suffixes: ['discord.com', 'discord.gg', 'discordapp.com', 'discordapp.net', 'discord.media', 'discord.co'],
  },
  {
    id: 'whatsapp',
    name: 'WhatsApp',
    category: 'comms',
    tone: 'emerald',
    suffixes: ['whatsapp.net', 'whatsapp.com', 'wa.me'],
  },
  {
    id: 'slack',
    name: 'Slack',
    category: 'comms',
    tone: 'violet',
    suffixes: ['slack.com', 'slack-edge.com', 'slack-msgs.com'],
  },
  {
    id: 'zoom',
    name: 'Zoom',
    category: 'comms',
    tone: 'blue',
    suffixes: ['zoom.us', 'zoom.com', 'zoomgov.com'],
    orgPatterns: ['zoom video'],
  },
  {
    id: 'line',
    name: 'LINE',
    category: 'comms',
    tone: 'emerald',
    suffixes: ['line.me', 'line-scdn.net', 'line-apps.com', 'naver.jp'],
  },
  {
    id: 'wechat',
    name: '微信 / 腾讯',
    category: 'comms',
    tone: 'emerald',
    suffixes: ['weixin.qq.com', 'wechat.com', 'wx.qq.com', 'qpic.cn', 'qq.com', 'gtimg.cn', 'tencent.com'],
    orgPatterns: ['tencent'],
  },
  {
    id: 'x',
    name: 'X / Twitter',
    category: 'social',
    tone: 'slate',
    suffixes: ['x.com', 'twitter.com', 'twimg.com', 't.co', 'abs.twimg.com'],
    orgPatterns: ['twitter'],
  },
  {
    id: 'instagram',
    name: 'Instagram',
    category: 'social',
    tone: 'rose',
    suffixes: ['instagram.com', 'cdninstagram.com'],
  },
  {
    id: 'meta',
    name: 'Meta / FB',
    category: 'social',
    tone: 'blue',
    suffixes: ['facebook.com', 'fbcdn.net', 'fb.com', 'meta.com', 'threads.net'],
    orgPatterns: ['facebook', 'meta platforms'],
  },
  {
    id: 'reddit',
    name: 'Reddit',
    category: 'social',
    tone: 'amber',
    suffixes: ['reddit.com', 'redd.it', 'redditmedia.com', 'redditstatic.com'],
  },
  {
    id: 'xiaohongshu',
    name: '小红书',
    category: 'social',
    tone: 'rose',
    suffixes: ['xiaohongshu.com', 'xhscdn.com'],
  },

  // Dev & Productivity
  {
    id: 'github',
    name: 'GitHub',
    category: 'dev',
    tone: 'slate',
    suffixes: ['github.com', 'githubusercontent.com', 'githubassets.com', 'github.io', 'githubapp.com'],
    orgPatterns: ['github'],
  },
  {
    id: 'docker',
    name: 'Docker',
    category: 'dev',
    tone: 'blue',
    suffixes: ['docker.io', 'docker.com', 'docker.cdn.cloudflare.net'],
  },
  {
    id: 'npm',
    name: 'npm / Node',
    category: 'dev',
    tone: 'rose',
    suffixes: ['npmjs.org', 'npmjs.com', 'nodejs.org'],
  },
  {
    id: 'pypi',
    name: 'PyPI / Python',
    category: 'dev',
    tone: 'amber',
    suffixes: ['pypi.org', 'pythonhosted.org', 'python.org'],
  },
  {
    id: 'notion',
    name: 'Notion',
    category: 'dev',
    tone: 'slate',
    suffixes: ['notion.so', 'notion.site', 'notion-static.com'],
  },
  {
    id: 'figma',
    name: 'Figma',
    category: 'dev',
    tone: 'violet',
    suffixes: ['figma.com'],
  },
  {
    id: 'tailscale',
    name: 'Tailscale',
    category: 'infra',
    tone: 'cyan',
    suffixes: ['tailscale.com', 'tailscale.io'],
  },

  // Gaming
  {
    id: 'steam',
    name: 'Steam',
    category: 'gaming',
    tone: 'blue',
    suffixes: ['steampowered.com', 'steamcommunity.com', 'steamstatic.com', 'steamcontent.com', 'steamserver.net'],
    orgPatterns: ['valve'],
  },
  {
    id: 'playstation',
    name: 'PlayStation',
    category: 'gaming',
    tone: 'blue',
    suffixes: ['playstation.com', 'playstation.net', 'sonyentertainmentnetwork.com'],
  },
  {
    id: 'nintendo',
    name: 'Nintendo',
    category: 'gaming',
    tone: 'rose',
    suffixes: ['nintendo.net', 'nintendo.com', 'nintendo.co.jp'],
  },
  {
    id: 'hoyoverse',
    name: 'HoYoverse',
    category: 'gaming',
    tone: 'violet',
    suffixes: ['hoyoverse.com', 'mihoyo.com', 'yuanshen.com', 'starrails.com'],
  },

  // Big Tech & Cloud / CDN (placed after specific products like YouTube/Gemini/GitHub)
  {
    id: 'apple',
    name: 'Apple / iCloud',
    category: 'cloud',
    tone: 'slate',
    suffixes: ['apple.com', 'icloud.com', 'icloud-content.com', 'mzstatic.com', 'cdn-apple.com', 'apple-dns.net', 'aaplimg.com'],
    orgPatterns: ['apple inc'],
  },
  {
    id: 'google',
    name: 'Google',
    category: 'cloud',
    tone: 'blue',
    suffixes: ['google.com', 'googleapis.com', 'gstatic.com', 'googleusercontent.com', 'gvt1.com', 'gvt2.com', '1e100.net', 'google.com.hk', 'google.co.jp', 'googleadservices.com', 'doubleclick.net', 'android.com'],
    orgPatterns: ['google llc', 'google cloud'],
  },
  {
    id: 'microsoft',
    name: 'Microsoft',
    category: 'cloud',
    tone: 'cyan',
    suffixes: ['microsoft.com', 'live.com', 'office.com', 'office365.com', 'msedge.net', 'windows.net', 'windowsupdate.com', 'azure.com', 'bing.com', 'msn.com', 'skype.com', 'onedrive.com', 'sharepoint.com'],
    orgPatterns: ['microsoft'],
  },
  {
    id: 'cloudflare',
    name: 'Cloudflare',
    category: 'infra',
    tone: 'amber',
    suffixes: ['cloudflare.com', 'cloudflare-dns.com', 'cloudflareinsights.com', 'workers.dev', 'pages.dev', 'r2.dev', 'cfargotunnel.com'],
    orgPatterns: ['cloudflare'],
  },
  {
    id: 'aws',
    name: 'AWS / CloudFront',
    category: 'cloud',
    tone: 'amber',
    suffixes: ['amazonaws.com', 'cloudfront.net', 'aws.amazon.com', 'amazon.com'],
    orgPatterns: ['amazon.com', 'amazon technologies', 'amazon data services'],
  },
  {
    id: 'aliyun',
    name: '阿里云',
    category: 'cloud',
    tone: 'amber',
    suffixes: ['aliyun.com', 'aliyuncs.com', 'alicdn.com', 'taobao.com', 'tmall.com'],
    orgPatterns: ['alibaba', 'aliyun'],
  },
  {
    id: 'fastly',
    name: 'Fastly CDN',
    category: 'infra',
    tone: 'rose',
    suffixes: ['fastly.net', 'fastlylb.net'],
    orgPatterns: ['fastly'],
  },
  {
    id: 'akamai',
    name: 'Akamai CDN',
    category: 'infra',
    tone: 'cyan',
    suffixes: ['akamai.net', 'akamaiedge.net', 'akamaized.net', 'edgesuite.net', 'edgekey.net'],
    orgPatterns: ['akamai'],
  },
]

function matchesSuffix(host: string, suffix: string): boolean {
  return host === suffix || host.endsWith(`.${suffix}`)
}

function parseIPv4Int(ip: string): number | null {
  const parts = ip.split('.')
  if (parts.length !== 4) return null
  let out = 0
  for (const p of parts) {
    if (!/^\d{1,3}$/.test(p)) return null
    const n = Number(p)
    if (n > 255) return null
    out = ((out << 8) | n) >>> 0
  }
  return out
}

// Official Telegram IPv4 CIDR allocations (AS62041 / AS62014 / AS59930 / AS44907):
// 91.108.4.0/22, 91.108.8.0/21, 91.108.16.0/21, 91.108.56.0/22, 149.154.160.0/20
const telegramIPv4Cidrs: ReadonlyArray<readonly [number, number]> = [
  [(91 << 24 | 108 << 16 | 4 << 8) >>> 0, (~0 << 10) >>> 0],
  [(91 << 24 | 108 << 16 | 8 << 8) >>> 0, (~0 << 11) >>> 0],
  [(91 << 24 | 108 << 16 | 16 << 8) >>> 0, (~0 << 11) >>> 0],
  [(91 << 24 | 108 << 16 | 56 << 8) >>> 0, (~0 << 10) >>> 0],
  [(149 << 24 | 154 << 16 | 160 << 8) >>> 0, (~0 << 12) >>> 0],
]

function isTelegramIP(ip: string): boolean {
  const v4 = parseIPv4Int(ip)
  if (v4 !== null) {
    for (const [net, mask] of telegramIPv4Cidrs) {
      if ((v4 & mask) >>> 0 === net) return true
    }
    return false
  }
  return (
    ip.startsWith('2001:b28:f23c:') ||
    ip.startsWith('2001:b28:f23d:') ||
    ip.startsWith('2001:b28:f23f:') ||
    ip.startsWith('2001:67c:4e8:') ||
    ip.startsWith('2001:67c:4e9:')
  )
}

function isCloudflareDNS(ip: string): boolean {
  return ip === '1.1.1.1' || ip === '1.0.0.1' || ip === '2606:4700:4700::1111' || ip === '2606:4700:4700::1001'
}

function isGoogleDNS(ip: string): boolean {
  return ip === '8.8.8.8' || ip === '8.8.4.4' || ip === '2001:4860:4860::8888' || ip === '2001:4860:4860::8844'
}

function toMatch(rule: DomainRule): ServiceMatch {
  return {
    id: rule.id,
    name: rule.name,
    category: rule.category,
    categoryLabel: categoryLabels[rule.category],
    tone: rule.tone,
  }
}

/**
 * Identify well-known apps, platforms, and infrastructure from domain, IP, or GeoIP AS organization.
 * Zero external dependencies; O(N) over a small static table (< 50 rules).
 */
export function identifyService(input: {
  domain?: string
  ip?: string
  geo?: Schema['IPGeolocation']
}): ServiceMatch | null {
  const host = (input.domain || '').trim().toLowerCase().replace(/\.$/, '')
  if (host) {
    for (const rule of domainRules) {
      if (rule.suffixes.some(s => matchesSuffix(host, s))) {
        return toMatch(rule)
      }
    }
  }

  const ip = (input.ip || '').trim().toLowerCase()
  if (ip) {
    if (isTelegramIP(ip)) {
      return { id: 'telegram', name: 'Telegram', category: 'comms', categoryLabel: categoryLabels.comms, tone: 'cyan' }
    }
    if (isCloudflareDNS(ip)) {
      return { id: 'cloudflare-dns', name: 'Cloudflare DNS', category: 'infra', categoryLabel: categoryLabels.infra, tone: 'amber' }
    }
    if (isGoogleDNS(ip)) {
      return { id: 'google-dns', name: 'Google DNS', category: 'infra', categoryLabel: categoryLabels.infra, tone: 'blue' }
    }
  }

  const org = `${input.geo?.as_org || ''} ${input.geo?.isp || ''}`.trim().toLowerCase()
  if (org) {
    for (const rule of domainRules) {
      if (rule.orgPatterns?.some(pat => org.includes(pat))) {
        return toMatch(rule)
      }
    }
  }

  return null
}

const toneClasses: Record<ServiceMatch['tone'], string> = {
  cyan: 'border-cyan-500/35 bg-cyan-500/10 text-cyan-600 dark:text-cyan-300',
  violet: 'border-violet-500/35 bg-violet-500/10 text-violet-600 dark:text-violet-300',
  rose: 'border-rose-500/35 bg-rose-500/10 text-rose-600 dark:text-rose-300',
  emerald: 'border-emerald-500/35 bg-emerald-500/10 text-emerald-600 dark:text-emerald-300',
  amber: 'border-amber-500/35 bg-amber-500/10 text-amber-700 dark:text-amber-300',
  blue: 'border-blue-500/35 bg-blue-500/10 text-blue-600 dark:text-blue-300',
  slate: 'border-border bg-muted/60 text-foreground/85',
}

const darkSurfaceToneClasses: Record<ServiceMatch['tone'], string> = {
  cyan: 'border-cyan-400/40 bg-cyan-500/15 text-cyan-200',
  violet: 'border-violet-400/40 bg-violet-500/15 text-violet-200',
  rose: 'border-rose-400/40 bg-rose-500/15 text-rose-200',
  emerald: 'border-emerald-400/40 bg-emerald-500/15 text-emerald-200',
  amber: 'border-amber-400/40 bg-amber-500/15 text-amber-200',
  blue: 'border-blue-400/40 bg-blue-500/15 text-blue-200',
  slate: 'border-slate-600/70 bg-slate-700/50 text-slate-200',
}

export function serviceToneClass(tone: ServiceMatch['tone'], forceDark = false): string {
  return forceDark ? darkSurfaceToneClasses[tone] : toneClasses[tone]
}
