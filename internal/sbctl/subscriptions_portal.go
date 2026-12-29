package sbctl

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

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
	entries := p.ReadInternalMeta(t)
	return meta, entries
}

func parsePortalUsage(userinfo string) (upload, download, total, expire int64) {
	up, down, tot, exp := parseSubscriptionUserinfo(userinfo)
	upload, _ = strconv.ParseInt(up, 10, 64)
	download, _ = strconv.ParseInt(down, 10, 64)
	total, _ = strconv.ParseInt(tot, 10, 64)
	expire, _ = strconv.ParseInt(exp, 10, 64)
	return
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

func renderSubscriptionPortalHTML(r *http.Request, tok string, meta M, entries []M) []byte {
	portal := mapping(meta["portal"])
	displayName := str(portal["name"])
	if displayName == "" {
		displayName = "订阅用户"
	}
	resetDay := integer(portal["reset_day"])
	upload, download, total, expire := parsePortalUsage(str(meta["userinfo"]))
	used := upload + download
	hasQuota := total > 0
	pct := 0.0
	if hasQuota {
		pct = float64(used) * 100 / float64(total)
		if pct > 100 {
			pct = 100
		}
	}

	expireText := "永久有效"
	expireSub := "无到期限制"
	if expire > 0 {
		t := time.Unix(expire, 0).UTC()
		expireText = t.Format("2006-01-02")
		daysLeft := int(time.Until(t).Hours() / 24)
		if daysLeft < 0 {
			expireSub = "已到期"
		} else {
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

	scheme := "https"
	if r.TLS == nil && !strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "http"
	}
	host := r.Host
	basePath := "/s/" + tok
	origin := ""
	if host != "" {
		origin = scheme + "://" + host
	}

	portalJSON, _ := json.Marshal(M{
		"name":     displayName,
		"origin":   origin,
		"basePath": basePath,
		"regions":  regions,
		"protos":   protos,
		"nodes":    safeNodes,
	})
	safeJSON := strings.ReplaceAll(string(portalJSON), "</", `<\/`)

	quotaLine := formatHumanBytes(used) + " / 不限流量"
	if hasQuota {
		quotaLine = fmt.Sprintf("%s / %s (%.1f%%)", formatHumanBytes(used), formatHumanBytes(total), pct)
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
      <div class="k">个人只读订阅门户 · 请勿将本页链接分享给他人</div>
    </div>
    <span class="badge">● 订阅生效中 · %d 个节点</span>
  </div>

  <div class="grid">
    <div class="card">
      <div class="k">已用流量 / 配额</div>
      <div class="v">%s</div>
      <div class="bar"><i style="width:%.1f%%;background:%s"></i></div>
      <div class="sub">↑ 上传 %s · ↓ 下载 %s</div>
    </div>
    <div class="card">
      <div class="k">账号有效期</div>
      <div class="v">%s</div>
      <div class="sub">%s</div>
      <div class="sub">%s</div>
    </div>
  </div>

  <section class="card sec">
    <h2>快速导入客户端（纯节点列表）</h2>
    <div class="k">本订阅仅提供纯净节点列表（Nodelist），分流规则由客户端自行维护。</div>
    <div class="imports" id="import-btns"></div>
  </section>

  <section class="card sec">
    <h2>订阅链接与子订阅筛选</h2>
    <div class="row" style="margin-bottom:12px">
      <select id="f-region" aria-label="按地区筛选"><option value="">全部地区</option></select>
      <select id="f-proto" aria-label="按协议筛选"><option value="">全部协议</option></select>
      <select id="f-stack" aria-label="按地址族筛选">
        <option value="">全部协议栈</option>
        <option value="ipv4">仅 IPv4</option>
        <option value="ipv6">仅 IPv6</option>
        <option value="dual">双栈主域名</option>
      </select>
      <span class="k" id="match-count"></span>
    </div>
    <div class="links" id="sub-links"></div>
  </section>

  <section class="card sec">
    <h2>当前可用节点（%d）</h2>
    <div class="tags" id="node-tags"></div>
  </section>

  <footer>由 sbctl 提供的只读状态页 · 页面内不含管理接口</footer>
</div>
<div class="toast" id="toast" role="status"></div>
<script>
const DATA = %s;
const base = (DATA.origin || location.origin) + DATA.basePath;
const toast = msg => {
  const el = document.getElementById('toast');
  el.textContent = msg;
  el.classList.add('show');
  clearTimeout(window.__t);
  window.__t = setTimeout(() => el.classList.remove('show'), 1800);
};
const copyStr = async (txt, label) => {
  try { await navigator.clipboard.writeText(txt); toast('已复制 ' + label); }
  catch { prompt('请手动复制 ' + label, txt); }
};
const b64 = s => {
  const bytes = new TextEncoder().encode(s);
  let bin = '';
  bytes.forEach(b => { bin += String.fromCharCode(b); });
  return btoa(bin);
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
  document.getElementById('match-count').textContent = '已匹配 ' + matched.length + ' / ' + (DATA.nodes || []).length + ' 个节点';

  const mihomoUrl = base + '/mihomo.yaml' + qs;
  const sbUrl = base + '/sing-box.json' + qs;
  const v2Url = base + '/v2ray.txt' + qs;
  const surgeUrl = base + '/surge.conf' + qs;
  const adaptiveUrl = base + qs;

  const imports = [
    ['一键导入 Clash / Mihomo', 'clash://install-config?url=' + encodeURIComponent(mihomoUrl) + '&name=' + encodeURIComponent(DATA.name)],
    ['一键导入 sing-box', 'sing-box://import-remote-profile?url=' + encodeURIComponent(sbUrl) + '#' + encodeURIComponent(DATA.name)],
    ['一键导入 Shadowrocket', 'shadowrocket://add/sub://' + b64(v2Url) + '?remark=' + encodeURIComponent(DATA.name)],
    ['一键导入 Surge', 'surge:///install-config?url=' + encodeURIComponent(surgeUrl)],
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
    ['自适应节点列表（自动识别客户端）', adaptiveUrl, 'adaptive'],
    ['Mihomo / Clash Nodelist (proxies)', mihomoUrl, 'mihomo.yaml'],
    ['Surge Proxy List', surgeUrl, 'surge.conf'],
    ['sing-box Outbounds JSON', sbUrl, 'sing-box.json'],
    ['V2Ray / Shadowrocket URI (Base64)', v2Url, 'v2ray.txt'],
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
    btn.textContent = '复制链接';
    btn.onclick = () => copyStr(url, label);
    const qrBtn = document.createElement('button');
    qrBtn.type = 'button';
    qrBtn.className = 'btn';
    qrBtn.textContent = '扫码二维码';
    const qrWrap = document.createElement('div');
    qrWrap.className = 'qr-panel';
    qrWrap.style.display = 'none';
    qrBtn.onclick = () => {
      if (qrWrap.style.display === 'none') {
        const qp = new URLSearchParams(qs ? qs.slice(1) : '');
        qp.set('format', fmtKey);
        const img = document.createElement('img');
        img.alt = label + ' 二维码';
        img.src = DATA.basePath + '/qr.svg?' + qp.toString();
        const cap = document.createElement('span');
        cap.className = 'k';
        cap.textContent = '使用手机代理客户端扫码导入';
        qrWrap.innerHTML = '';
        qrWrap.appendChild(img);
        qrWrap.appendChild(cap);
        qrWrap.style.display = 'flex';
        qrBtn.textContent = '隐藏二维码';
      } else {
        qrWrap.style.display = 'none';
        qrBtn.textContent = '扫码二维码';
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
		html.EscapeString(formatHumanBytes(upload)),
		html.EscapeString(formatHumanBytes(download)),
		html.EscapeString(expireText),
		html.EscapeString(expireSub),
		html.EscapeString(resetText),
		len(entries),
		safeJSON,
	)
	return []byte(htmlDoc)
}

func renderPortalQRSVG(r *http.Request, tok string, store PublicStore) []byte {
	// Verify token exists & is not revoked.
	_, _ = store.ReadPortalInfo(tok)
	scheme := "https"
	if r.TLS == nil && !strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "http"
	}
	host := r.Host
	if host == "" {
		host = "localhost"
	}
	fmtParam := strings.TrimSpace(r.URL.Query().Get("format"))
	pathSuffix := ""
	switch fmtParam {
	case "", "adaptive":
		pathSuffix = ""
	case "clash.yaml", "mihomo.yaml", "proxies.yaml", "sing-box.json", "sing-box-profile.json", "surge.conf", "v2ray.txt":
		pathSuffix = "/" + fmtParam
	default:
		fail("INVALID_REQUEST", "不支持的二维码订阅格式", 422)
	}
	q := url.Values{}
	for _, k := range []string{"region", "protocol", "stack"} {
		if v := strings.TrimSpace(r.URL.Query().Get(k)); v != "" {
			q.Set(k, v)
		}
	}
	target := scheme + "://" + host + "/s/" + tok + pathSuffix
	if encoded := q.Encode(); encoded != "" {
		target += "?" + encoded
	}
	return []byte(renderQRCodeSVG(target))
}
