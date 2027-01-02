package publicstore

import (
	"encoding/json"
	"fmt"
	"html"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"sbctl/internal/qr"
	"sbctl/internal/subrender"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func isTrustedProxyAddr(remoteAddr string, trustedProxies []string) bool {
	if len(trustedProxies) == 0 {
		return false
	}
	host := strings.TrimSpace(remoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	for _, raw := range trustedProxies {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if pfx, err := netip.ParsePrefix(raw); err == nil && pfx.Contains(ip) {
			return true
		}
		if addr, err := netip.ParseAddr(raw); err == nil && addr.Unmap() == ip {
			return true
		}
	}
	return false
}

func isHTTPSPortalRequest(r *http.Request, trustedProxies []string) bool {
	if r.TLS != nil {
		return true
	}
	if isTrustedProxyAddr(r.RemoteAddr, trustedProxies) {
		proto := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])
		return strings.EqualFold(proto, "https")
	}
	return false
}

func FormatHumanBytes(n int64) string { return formatHumanBytes(n) }
func RenderPortalHTML(r *http.Request, tok string, meta M, entries []M, trustedProxies ...string) []byte {
	return renderSubscriptionPortalHTML(r, tok, meta, entries, trustedProxies...)
}
func RenderPortalQRSVG(r *http.Request, tok string, store PublicStore, trustedProxies ...string) []byte {
	return renderPortalQRSVG(r, tok, store, trustedProxies...)
}

var portalQRCache = struct {
	sync.Mutex
	items map[string][]byte
}{items: map[string][]byte{}}

func safePortalOrigin(r *http.Request, trustedProxies []string) string {
	if configured := strings.TrimRight(strings.TrimSpace(env("SBCTL_PUBLIC_BASE_URL", "")), "/"); configured != "" {
		if u, err := url.Parse(configured); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
			return u.Scheme + "://" + u.Host
		}
	}
	scheme := "http"
	if isHTTPSPortalRequest(r, trustedProxies) {
		scheme = "https"
	}
	host := strings.TrimSpace(r.Host)
	if host == "" || len(host) > 255 || strings.ContainsAny(host, "/\\ \t\r\n@'\"<>?#;%") {
		return ""
	}
	for _, ch := range host {
		if ch < 0x21 || ch == 0x7f {
			return ""
		}
	}
	return scheme + "://" + host
}

func (p PublicStore) ReadPortalInfo(t string) (M, []M) {
	if !match(`^[A-Za-z0-9_-]{40,100}$`, t) {
		fail("NOT_FOUND", "订阅不存在或已撤销", 404)
	}
	key := hash([]byte(t))
	entry := mapping(p.cachedCurrent()[key])
	if len(entry) == 0 {
		fail("NOT_FOUND", "订阅不存在或已撤销", 404)
	}
	meta := M{
		"userinfo": str(entry["userinfo"]),
		"portal":   mapping(entry["portal"]),
		"revision": integer(entry["revision"]),
	}
	entries := p.readInternalMetaForEntry(key, entry)
	return meta, entries
}

func parsePortalUsageBig(userinfo string) (upload, download, total *big.Int, expire int64) {
	up, down, tot, exp := subrender.ParseUserinfo(userinfo)
	parseBig := func(s string) *big.Int {
		v := new(big.Int)
		if _, ok := v.SetString(strings.TrimSpace(s), 10); !ok || v.Sign() < 0 {
			return big.NewInt(0)
		}
		return v
	}
	upload = parseBig(up)
	download = parseBig(down)
	total = parseBig(tot)
	expire, _ = strconv.ParseInt(exp, 10, 64)
	return
}

func formatHumanBytesBig(n *big.Int) string {
	if n == nil || n.Sign() <= 0 {
		return "0 B"
	}
	if n.IsInt64() {
		return formatHumanBytes(n.Int64())
	}
	units := []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}
	f, _ := new(big.Float).SetInt(n).Float64()
	i := 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	return fmt.Sprintf("%.2f %s", f, units[i])
}

func formatHumanBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	v := float64(n)
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.2f %s", v, units[i])
}

func renderSubscriptionPortalHTML(r *http.Request, tok string, meta M, entries []M, trustedProxies ...string) []byte {
	portal := mapping(meta["portal"])
	displayName := str(portal["name"])
	if displayName == "" {
		displayName = "订阅用户"
	}
	resetDay := integer(portal["reset_day"])
	pendingNodes := integer(portal["pending_nodes"])
	upload, download, total, expire := parsePortalUsageBig(str(meta["userinfo"]))
	used := new(big.Int).Add(upload, download)
	hasQuota := total.Sign() > 0
	pct := 0.0
	if hasQuota {
		uF, _ := new(big.Float).SetInt(used).Float64()
		tF, _ := new(big.Float).SetInt(total).Float64()
		if tF > 0 {
			pct = uF * 100 / tF
		}
		if pct > 100 {
			pct = 100
		}
	}

	expireText := "永久有效"
	expireSub := "无到期限制"
	if expire > 0 {
		t := time.Unix(expire, 0).UTC()
		expireText = t.Format("2006-01-02")
		rem := time.Until(t)
		if rem <= 0 {
			expireSub = "已到期"
		} else {
			daysLeft := int(math.Ceil(rem.Hours() / 24))
			expireSub = fmt.Sprintf("剩余约 %d 天", daysLeft)
		}
	}
	resetText := "未开启自动重置"
	if resetDay > 0 {
		resetText = fmt.Sprintf("每月 %d 日重置 (UTC+8)", resetDay)
	}

	regionSet := map[string]bool{}
	protoSet := map[string]bool{}
	safeNodes := make([]M, 0, len(entries))
	for _, e := range entries {
		reg := strings.ToLower(str(e["region"]))
		proto := strings.ToLower(str(e["protocol"]))
		if reg != "" {
			regionSet[reg] = true
		}
		if proto != "" {
			protoSet[proto] = true
		}
		nodeItem := M{
			"name":     str(e["name"]),
			"region":   reg,
			"protocol": proto,
			"stack":    strings.ToLower(str(e["address_family"])),
		}
		if e["latency_ms"] != nil {
			nodeItem["latency_ms"] = integer(e["latency_ms"])
		}
		safeNodes = append(safeNodes, nodeItem)
	}
	regions := make([]string, 0, len(regionSet))
	for k := range regionSet {
		regions = append(regions, k)
	}
	slices.Sort(regions)
	protos := make([]string, 0, len(protoSet))
	for k := range protoSet {
		protos = append(protos, k)
	}
	slices.Sort(protos)

	basePath := "/s/" + tok
	origin := safePortalOrigin(r, trustedProxies)

	portalJSON, _ := json.Marshal(M{
		"name":         displayName,
		"origin":       origin,
		"basePath":     basePath,
		"regions":      regions,
		"protos":       protos,
		"nodes":        safeNodes,
		"pendingNodes": pendingNodes,
	})
	safeJSON := strings.ReplaceAll(string(portalJSON), "</", `<\/`)

	quotaLine := formatHumanBytesBig(used) + " / 不限流量"
	if hasQuota {
		quotaLine = fmt.Sprintf("%s / %s (%.1f%%)", formatHumanBytesBig(used), formatHumanBytesBig(total), pct)
	}

	barColor := "#4f46e5"
	if hasQuota && pct >= 90 {
		barColor = "#dc2626"
	} else if hasQuota && pct >= 75 {
		barColor = "#d97706"
	}

	htmlDoc := fmt.Sprintf(`<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex,nofollow">
<title>%s · 订阅状态与下载</title>
<style>
:root{--bg:#f8fafc;--card:#ffffff;--border:#e2e8f0;--fg:#0f172a;--muted:#64748b;--primary:#4f46e5;--primary-bg:#eef2ff;--ok:#059669;--ok-bg:#ecfdf5;--code:#f1f5f9}
@media(prefers-color-scheme:dark){:root{--bg:#0b1120;--card:#111827;--border:#1f2937;--fg:#f8fafc;--muted:#94a3b8;--primary:#818cf8;--primary-bg:#1e1b4b;--ok:#34d399;--ok-bg:#064e3b;--code:#0f172a}}
*{box-sizing:border-box}
body{margin:0;background:var(--bg);color:var(--fg);font:14px/1.6 -apple-system,BlinkMacSystemFont,"PingFang SC","Microsoft YaHei",system-ui,sans-serif;-webkit-font-smoothing:antialiased}
.wrap{max-width:860px;margin:0 auto;padding:28px 16px 48px}
.head{display:flex;flex-wrap:wrap;justify-content:space-between;align-items:center;gap:12px;margin-bottom:20px}
.head h1{margin:0;font-size:22px;font-weight:700;letter-spacing:-.02em}
.badge{display:inline-flex;align-items:center;gap:6px;padding:4px 10px;border-radius:999px;font-size:12px;font-weight:600;background:var(--ok-bg);color:var(--ok)}
.sync-banner{margin-bottom:16px;padding:12px 16px;border-radius:12px;border:1px solid #f59e0b66;background:#fef3c7;color:#92400e;font-size:13px;display:flex;align-items:center;gap:8px}
@media(prefers-color-scheme:dark){.sync-banner{background:#451a0380;color:#fcd34d;border-color:#f59e0b55}}
.grid{display:grid;gap:14px;grid-template-columns:repeat(auto-fit,minmax(220px,1fr));margin-bottom:16px}
.card{background:var(--card);border:1px solid var(--border);border-radius:14px;padding:18px 20px}
.card h2{margin:0 0 12px;font-size:15px;font-weight:650}
.k{font-size:12px;color:var(--muted)}
.v{font-size:20px;font-weight:700;margin-top:4px;font-variant-numeric:tabular-nums}
.sub{font-size:12px;color:var(--muted);margin-top:6px}
.bar{height:8px;background:var(--code);border-radius:999px;overflow:hidden;margin-top:10px}
.bar>i{display:block;height:100%%;border-radius:999px;transition:width .3s}
.links{display:grid;gap:12px;grid-template-columns:repeat(auto-fit,minmax(260px,1fr))}
.link-box{border:1px dashed var(--border);border-radius:10px;padding:12px 14px;background:var(--bg);display:flex;flex-direction:column;justify-content:space-between;gap:10px}
.link-box strong{font-size:13px}
.link-box code{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:11px;color:var(--muted);word-break:break-all}
.row{display:flex;flex-wrap:wrap;gap:8px;align-items:center}
.btn{display:inline-flex;align-items:center;justify-content:center;gap:6px;height:34px;padding:0 12px;border-radius:8px;border:1px solid var(--border);background:var(--card);color:var(--fg);font-size:12px;font-weight:550;cursor:pointer;text-decoration:none}
.btn:hover{border-color:var(--primary);color:var(--primary)}
.btn-p{background:var(--primary);border-color:var(--primary);color:#fff}
.btn-p:hover{opacity:.92;color:#fff}
.qr-panel{margin-top:8px;padding:12px;border-radius:10px;border:1px solid var(--border);background:var(--card);display:flex;flex-direction:column;align-items:center;gap:6px}
.qr-panel img{width:184px;height:184px;border-radius:8px;background:#fff;padding:6px;display:block}
.imports{display:grid;gap:8px;grid-template-columns:repeat(auto-fit,minmax(175px,1fr));margin-top:14px}
select{height:34px;border-radius:8px;border:1px solid var(--border);background:var(--card);color:var(--fg);padding:0 10px;font-size:12px}
.tags{display:flex;flex-wrap:wrap;gap:6px;margin-top:10px}
.tag{font-size:11px;padding:2px 8px;border-radius:6px;background:var(--code);color:var(--muted);border:1px solid var(--border)}
.sec{margin-bottom:16px}
.toast{position:fixed;bottom:20px;left:50%%;transform:translateX(-50%%);background:#0f172a;color:#fff;padding:8px 16px;border-radius:999px;font-size:12px;opacity:0;pointer-events:none;transition:opacity .2s}
.toast.show{opacity:1}
footer{margin-top:24px;text-align:center;font-size:12px;color:var(--muted)}
</style>
</head>
<body>
<div class="wrap">
  <div class="head">
    <div>
      <h1>%s</h1>
      <div class="k" data-i18n="portal_sub">个人只读订阅门户 · 请勿将本页链接分享给他人</div>
    </div>
    <div class="row">
      <span class="badge" id="portal-badge">● 订阅生效中 · %d 个节点</span>
      <select id="portal-lang" aria-label="Language" style="height:28px;font-size:12px">
        <option value="zh-CN">简体中文</option>
        <option value="zh-TW">繁體中文</option>
        <option value="en-US">English</option>
      </select>
    </div>
  </div>

  <div class="sync-banner" id="sync-banner" style="display:none"></div>

  <div class="grid">
    <div class="card">
      <div class="k" data-i18n="quota_label">已用流量 / 配额</div>
      <div class="v">%s</div>
      <div class="bar"><i style="width:%.1f%%;background:%s"></i></div>
      <div class="sub">↑ <span data-i18n="up">上传</span> %s · ↓ <span data-i18n="down">下载</span> %s</div>
    </div>
    <div class="card">
      <div class="k" data-i18n="expiry_label">账号有效期</div>
      <div class="v">%s</div>
      <div class="sub">%s</div>
      <div class="sub">%s</div>
    </div>
  </div>

  <section class="card sec">
    <h2 data-i18n="quick_import">快速导入客户端</h2>
    <div class="k" data-i18n="quick_import_desc">一键导入提供各客户端开箱即用的完整配置；下方亦保留纯节点列表供 Proxy-Provider / Surge Policy-Path / Sub-Store 使用。</div>
    <div class="imports" id="import-btns"></div>
  </section>

  <section class="card sec">
    <h2 data-i18n="sub_links">订阅链接与子订阅筛选</h2>
    <div class="row" style="margin-bottom:12px">
      <select id="f-region" aria-label="按地区筛选"><option value="" data-i18n="all_regions">全部地区</option></select>
      <select id="f-proto" aria-label="按协议筛选"><option value="" data-i18n="all_protos">全部协议</option></select>
      <select id="f-stack" aria-label="按地址族筛选">
        <option value="" data-i18n="all_stacks">全部协议栈</option>
        <option value="ipv4" data-i18n="ipv4_only">仅 IPv4</option>
        <option value="ipv6" data-i18n="ipv6_only">仅 IPv6</option>
        <option value="dual" data-i18n="dual_stack">双栈主域名</option>
      </select>
      <span class="k" id="match-count"></span>
    </div>
    <div class="links" id="sub-links"></div>
  </section>

  <section class="card sec">
    <h2 id="nodes-heading">当前可用节点（%d）</h2>
    <div class="tags" id="node-tags"></div>
  </section>

  <footer data-i18n="footer">个人只读状态页 · 页面内不含管理接口</footer>
</div>
<div class="toast" id="toast" role="status"></div>
<script>
const DATA = %s;
const I18N = {
  'zh-CN': {
    portal_sub: '个人只读订阅门户 · 请勿将本页链接分享给他人',
    badge: n => '● 订阅生效中 · ' + n + ' 个节点',
    sync_pending: n => '⏳ 正在向 ' + n + ' 台节点热同步最新凭据，如刚调整授权请稍候 10–30 秒后刷新订阅。',
    quota_label: '已用流量 / 配额', up: '上传', down: '下载', expiry_label: '账号有效期',
    quick_import: '快速导入客户端',
    quick_import_desc: '一键导入提供各客户端开箱即用的完整配置；下方亦保留纯节点列表供 Proxy-Provider / Surge Policy-Path / Sub-Store 使用。',
    sub_links: '订阅链接与子订阅筛选',
    all_regions: '全部地区', all_protos: '全部协议', all_stacks: '全部协议栈',
    ipv4_only: '仅 IPv4', ipv6_only: '仅 IPv6', dual_stack: '双栈主域名',
    matched: (a, b) => '已匹配 ' + a + ' / ' + b + ' 个节点',
    nodes_heading: n => '当前可用节点（' + n + '）',
    imp_clash: '一键导入 Clash / Mihomo', imp_sb: '一键导入 sing-box',
    imp_sr: '一键导入 Shadowrocket', imp_surge: '一键导入 Surge',
    fmt_adaptive: '自适应订阅（自动识别客户端）',
    copy_link: '复制链接', copied: '已复制 ', manual_copy: '请手动复制 ',
    show_qr: '扫码二维码', hide_qr: '隐藏二维码', qr_tip: '使用手机代理客户端扫码导入',
    footer: '个人只读状态页 · 页面内不含管理接口'
  },
  'zh-TW': {
    portal_sub: '個人唯讀訂閱入口 · 請勿將本頁連結分享給他人',
    badge: n => '● 訂閱生效中 · ' + n + ' 個節點',
    sync_pending: n => '⏳ 正在向 ' + n + ' 台節點熱同步最新憑據，如剛調整授權請稍候 10–30 秒後重新整理訂閱。',
    quota_label: '已用流量 / 配額', up: '上傳', down: '下載', expiry_label: '帳號有效期',
    quick_import: '快速匯入用戶端',
    quick_import_desc: '一鍵匯入提供各用戶端開箱即用的完整設定；下方亦保留純節點列表供 Proxy-Provider / Surge Policy-Path / Sub-Store 使用。',
    sub_links: '訂閱連結與子訂閱篩選',
    all_regions: '全部地區', all_protos: '全部協議', all_stacks: '全部協議棧',
    ipv4_only: '僅 IPv4', ipv6_only: '僅 IPv6', dual_stack: '雙棧主網域',
    matched: (a, b) => '已符合 ' + a + ' / ' + b + ' 個節點',
    nodes_heading: n => '目前可用節點（' + n + '）',
    imp_clash: '一鍵匯入 Clash / Mihomo', imp_sb: '一鍵匯入 sing-box',
    imp_sr: '一鍵匯入 Shadowrocket', imp_surge: '一鍵匯入 Surge',
    fmt_adaptive: '自適應訂閱（自動識別用戶端）',
    copy_link: '複製連結', copied: '已複製 ', manual_copy: '請手動複製 ',
    show_qr: '掃碼二維碼', hide_qr: '隱藏二維碼', qr_tip: '使用手機代理用戶端掃碼匯入',
    footer: '個人唯讀狀態頁 · 頁面內不含管理介面'
  },
  'en-US': {
    portal_sub: 'Personal read-only subscription portal · Do not share this link',
    badge: n => '● Active · ' + n + ' nodes',
    sync_pending: n => '⏳ Syncing latest credentials to ' + n + ' node(s). If your access was just updated, please refresh your subscription in 10–30 seconds.',
    quota_label: 'Traffic Used / Quota', up: 'Upload', down: 'Download', expiry_label: 'Expiration',
    quick_import: 'Quick Client Import',
    quick_import_desc: 'One-click buttons import full ready-to-run client profiles; pure nodelists are also available below for proxy-providers and Sub-Store.',
    sub_links: 'Subscription URLs & Filters',
    all_regions: 'All Regions', all_protos: 'All Protocols', all_stacks: 'All Stacks',
    ipv4_only: 'IPv4 Only', ipv6_only: 'IPv6 Only', dual_stack: 'Dual-stack Host',
    matched: (a, b) => 'Matched ' + a + ' / ' + b + ' nodes',
    nodes_heading: n => 'Available Nodes (' + n + ')',
    imp_clash: 'Import to Clash / Mihomo', imp_sb: 'Import to sing-box',
    imp_sr: 'Import to Shadowrocket', imp_surge: 'Import to Surge',
    fmt_adaptive: 'Adaptive Subscription (Auto-detect Client)',
    copy_link: 'Copy URL', copied: 'Copied ', manual_copy: 'Copy manually: ',
    show_qr: 'QR Code', hide_qr: 'Hide QR', qr_tip: 'Scan with your mobile proxy client',
    footer: 'Read-only personal status page · No admin APIs exposed'
  }
};
function detectLang() {
  try {
    const saved = localStorage.getItem('portal_lang');
    if (saved && I18N[saved]) return saved;
  } catch {}
  const nav = (navigator.language || 'zh-CN').toLowerCase();
  if (nav.startsWith('zh-tw') || nav.startsWith('zh-hk') || nav.startsWith('zh-hant')) return 'zh-TW';
  if (nav.startsWith('zh')) return 'zh-CN';
  return 'en-US';
}
let curLang = detectLang();
const selLang = document.getElementById('portal-lang');
if (selLang) {
  selLang.value = curLang;
  selLang.addEventListener('change', () => {
    curLang = selLang.value;
    try { localStorage.setItem('portal_lang', curLang); } catch {}
    applyStaticI18n();
    render();
  });
}
function L() { return I18N[curLang] || I18N['zh-CN']; }
function applyStaticI18n() {
  const dict = L();
  document.documentElement.lang = curLang;
  document.querySelectorAll('[data-i18n]').forEach(el => {
    const k = el.getAttribute('data-i18n');
    if (typeof dict[k] === 'string') el.textContent = dict[k];
  });
  const b = document.getElementById('portal-badge');
  if (b) b.textContent = dict.badge((DATA.nodes || []).length);
  const sb = document.getElementById('sync-banner');
  if (sb) {
    const p = Number(DATA.pendingNodes || 0);
    if (p > 0) {
      sb.textContent = dict.sync_pending(p);
      sb.style.display = 'flex';
    } else {
      sb.style.display = 'none';
    }
  }
  const nh = document.getElementById('nodes-heading');
  if (nh) nh.textContent = dict.nodes_heading((DATA.nodes || []).length);
}
const base = (DATA.origin || location.origin) + DATA.basePath;
const toast = msg => {
  const el = document.getElementById('toast');
  el.textContent = msg;
  el.classList.add('show');
  clearTimeout(window.__t);
  window.__t = setTimeout(() => el.classList.remove('show'), 1800);
};
const copyStr = async (txt, label) => {
  try { await navigator.clipboard.writeText(txt); toast(L().copied + label); }
  catch { prompt(L().manual_copy + label, txt); }
};
const b64Url = s => {
  const bytes = new TextEncoder().encode(s);
  let bin = '';
  bytes.forEach(b => { bin += String.fromCharCode(b); });
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '');
};

const selReg = document.getElementById('f-region');
const selProto = document.getElementById('f-proto');
const selStack = document.getElementById('f-stack');
(DATA.regions || []).forEach(r => { const o = document.createElement('option'); o.value = r; o.textContent = r.toUpperCase(); selReg.appendChild(o); });
(DATA.protos || []).forEach(p => { const o = document.createElement('option'); o.value = p; o.textContent = p.toUpperCase(); selProto.appendChild(o); });

function queryStr() {
  const q = new URLSearchParams();
  if (selReg.value) q.set('region', selReg.value);
  if (selProto.value) q.set('protocol', selProto.value);
  if (selStack.value) q.set('stack', selStack.value);
  const s = q.toString();
  return s ? '?' + s : '';
}

function render() {
  const qs = queryStr();
  const matched = (DATA.nodes || []).filter(n => {
    if (selReg.value && n.region !== selReg.value) return false;
    if (selProto.value && n.protocol !== selProto.value) return false;
    if (selStack.value) {
      if (selStack.value === 'ipv4' && n.stack !== 'ipv4' && n.stack !== '') return false;
      if (selStack.value === 'ipv6' && n.stack !== 'ipv6') return false;
      if (selStack.value === 'dual' && n.stack !== '' && n.stack !== 'dual') return false;
    }
    return true;
  });
  const dict = L();
  document.getElementById('match-count').textContent = dict.matched(matched.length, (DATA.nodes || []).length);

  const clashUrl = base + '/clash.yaml' + qs;
  const mihomoUrl = base + '/mihomo.yaml' + qs;
  const sbProfileUrl = base + '/sing-box-profile.json' + qs;
  const sbUrl = base + '/sing-box.json' + qs;
  const v2Url = base + '/v2ray.txt' + qs;
  const surgeProfileUrl = base + '/surge-profile.conf' + qs;
  const surgeUrl = base + '/surge.conf' + qs;
  const adaptiveUrl = base + qs;

  const imports = [
    [dict.imp_clash, 'clash://install-config?url=' + encodeURIComponent(clashUrl) + '&name=' + encodeURIComponent(DATA.name)],
    [dict.imp_sb, 'sing-box://import-remote-profile?url=' + encodeURIComponent(sbProfileUrl) + '#' + encodeURIComponent(DATA.name)],
    [dict.imp_sr, 'shadowrocket://add/sub://' + b64Url(v2Url) + '?remark=' + encodeURIComponent(DATA.name)],
    [dict.imp_surge, 'surge:///install-config?url=' + encodeURIComponent(surgeProfileUrl)],
  ];
  const impWrap = document.getElementById('import-btns');
  impWrap.innerHTML = '';
  imports.forEach(([label, href]) => {
    const a = document.createElement('a');
    a.className = 'btn btn-p';
    a.href = href;
    a.textContent = label;
    impWrap.appendChild(a);
  });

  const formats = [
    [dict.fmt_adaptive, adaptiveUrl, 'adaptive'],
    ['Clash / Mihomo 完整配置 (clash.yaml)', clashUrl, 'clash.yaml'],
    ['sing-box 完整配置 (sing-box-profile.json)', sbProfileUrl, 'sing-box-profile.json'],
    ['Surge 完整配置 (surge-profile.conf)', surgeProfileUrl, 'surge-profile.conf'],
    ['V2Ray / Shadowrocket URI (Base64)', v2Url, 'v2ray.txt'],
    ['Mihomo / Sub-Store 纯节点列表 (mihomo.yaml)', mihomoUrl, 'mihomo.yaml'],
    ['Surge Policy-Path 纯节点列表 (surge.conf)', surgeUrl, 'surge.conf'],
    ['sing-box 纯出站片段 (sing-box.json)', sbUrl, 'sing-box.json'],
  ];
  const linkWrap = document.getElementById('sub-links');
  linkWrap.innerHTML = '';
  formats.forEach(([label, url, fmtKey]) => {
    const box = document.createElement('div');
    box.className = 'link-box';
    const top = document.createElement('div');
    const st = document.createElement('strong');
    st.textContent = label;
    const cd = document.createElement('code');
    cd.style.display = 'block';
    cd.style.marginTop = '4px';
    cd.textContent = url;
    top.appendChild(st);
    top.appendChild(cd);
    const actions = document.createElement('div');
    actions.className = 'row';
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'btn';
    btn.style.flex = '1';
    btn.textContent = dict.copy_link;
    btn.onclick = () => copyStr(url, label);
    const qrBtn = document.createElement('button');
    qrBtn.type = 'button';
    qrBtn.className = 'btn';
    qrBtn.textContent = dict.show_qr;
    const qrWrap = document.createElement('div');
    qrWrap.className = 'qr-panel';
    qrWrap.style.display = 'none';
    qrBtn.onclick = () => {
      if (qrWrap.style.display === 'none') {
        const qp = new URLSearchParams(qs ? qs.slice(1) : '');
        qp.set('format', fmtKey);
        const img = document.createElement('img');
        img.alt = label + ' QR';
        img.src = DATA.basePath + '/qr.svg?' + qp.toString();
        const cap = document.createElement('span');
        cap.className = 'k';
        cap.textContent = L().qr_tip;
        qrWrap.innerHTML = '';
        qrWrap.appendChild(img);
        qrWrap.appendChild(cap);
        qrWrap.style.display = 'flex';
        qrBtn.textContent = L().hide_qr;
      } else {
        qrWrap.style.display = 'none';
        qrBtn.textContent = L().show_qr;
      }
    };
    actions.appendChild(btn);
    actions.appendChild(qrBtn);
    box.appendChild(top);
    box.appendChild(actions);
    box.appendChild(qrWrap);
    linkWrap.appendChild(box);
  });

  const tagWrap = document.getElementById('node-tags');
  tagWrap.innerHTML = '';
  matched.forEach(n => {
    const sp = document.createElement('span');
    sp.className = 'tag';
    const lat = typeof n.latency_ms === 'number' && n.latency_ms >= 0 ? ' · ' + n.latency_ms + ' ms' : '';
    sp.textContent = n.name + ' · ' + (n.protocol || '').toUpperCase() + lat;
    tagWrap.appendChild(sp);
  });
}

[selReg, selProto, selStack].forEach(el => el.addEventListener('change', render));
applyStaticI18n();
render();
</script>
</body>
</html>`,
		html.EscapeString(displayName),
		html.EscapeString(displayName),
		len(entries),
		html.EscapeString(quotaLine),
		pct,
		barColor,
		html.EscapeString(formatHumanBytesBig(upload)),
		html.EscapeString(formatHumanBytesBig(download)),
		html.EscapeString(expireText),
		html.EscapeString(expireSub),
		html.EscapeString(resetText),
		len(entries),
		safeJSON,
	)
	return []byte(htmlDoc)
}

func renderPortalQRSVG(r *http.Request, tok string, store PublicStore, trustedProxies ...string) []byte {
	// Verify token exists & is not revoked without re-reading _meta.json from disk.
	if !store.HasValidToken(tok) {
		fail("NOT_FOUND", "订阅不存在或已撤销", 404)
	}
	origin := safePortalOrigin(r, trustedProxies)
	if origin == "" {
		origin = "http://localhost"
	}
	fmtParam := strings.TrimSpace(r.URL.Query().Get("format"))
	pathSuffix := ""
	switch fmtParam {
	case "", "adaptive":
		pathSuffix = ""
	case "clash.yaml", "mihomo.yaml", "proxies.yaml", "sing-box.json", "sing-box-profile.json", "surge.conf", "surge-profile.conf", "v2ray.txt":
		pathSuffix = "/" + fmtParam
	default:
		fail("INVALID_REQUEST", "不支持的二维码订阅格式", 422)
	}
	filter := subrender.ParseFilter(r.URL.Query())
	target := origin + "/s/" + tok + pathSuffix
	if encoded := filter.QueryString(); encoded != "" {
		target += "?" + encoded
	}
	cacheKey := hash([]byte(target))
	portalQRCache.Lock()
	if cached, ok := portalQRCache.items[cacheKey]; ok {
		portalQRCache.Unlock()
		return cached
	}
	portalQRCache.Unlock()
	svg := []byte(qr.RenderSVG(target))
	portalQRCache.Lock()
	if len(portalQRCache.items) >= 256 {
		portalQRCache.items = map[string][]byte{}
	}
	portalQRCache.items[cacheKey] = svg
	portalQRCache.Unlock()
	return svg
}

