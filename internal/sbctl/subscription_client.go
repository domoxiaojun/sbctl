package sbctl

import (
	"fmt"
	"strings"
	"time"
)

func detectSubscriptionClient(ua string) string {
	low := strings.ToLower(strings.TrimSpace(ua))
	if low == "" {
		return "未知客户端"
	}
	switch {
	case strings.Contains(low, "clash-verge"), strings.Contains(low, "clash verge"):
		return "Clash Verge"
	case strings.Contains(low, "flclash"):
		return "FlClash"
	case strings.Contains(low, "nyanpasu"):
		return "Clash Nyanpasu"
	case strings.Contains(low, "mihomo"), strings.Contains(low, "clash.meta"):
		return "Mihomo"
	case strings.Contains(low, "stash"):
		return "Stash"
	case strings.Contains(low, "clash"):
		return "Clash"
	case strings.Contains(low, "shadowrocket"):
		return "Shadowrocket"
	case strings.Contains(low, "surge"):
		return "Surge"
	case strings.Contains(low, "sing-box"), strings.Contains(low, "singbox"), strings.Contains(low, "sfi"), strings.Contains(low, "sfa"), strings.Contains(low, "sfm"):
		return "sing-box"
	case strings.Contains(low, "quantumult"):
		return "Quantumult X"
	case strings.Contains(low, "loon"):
		return "Loon"
	case strings.Contains(low, "karing"):
		return "Karing"
	case strings.Contains(low, "hiddify"):
		return "Hiddify"
	case strings.Contains(low, "streisand"):
		return "Streisand"
	case strings.Contains(low, "nekobox"), strings.Contains(low, "nekoray"):
		return "NekoBox"
	case strings.Contains(low, "v2ray"):
		return "V2Ray"
	case strings.Contains(low, "mozilla"), strings.Contains(low, "chrome"), strings.Contains(low, "safari"):
		return "浏览器"
	case strings.Contains(low, "curl"), strings.Contains(low, "wget"):
		return "命令行工具"
	default:
		return "其他客户端"
	}
}

func enrichSubscriptionAccess(geo *connectionGeo, report M) M {

	items, _ := report["items"].([]M)
	cutoff := time.Now().UTC().Add(-24 * time.Hour)
	locations24h := map[string]bool{}
	for _, item := range items {
		item["client_name"] = detectSubscriptionClient(str(item["user_agent"]))
		ip := str(item["ip"])
		loc := ""
		if ip != "" && geo != nil {
			loc = geo.lookupLabel(ip)
		}
		item["ip_location"] = loc
		if loc != "" && str(item["status"]) == "delivered" {
			if ts, err := time.Parse(time.RFC3339Nano, str(item["at"])); err == nil && !ts.Before(cutoff) {
				locations24h[loc] = true
			}
		}
	}
	uniqueIPs := int(integer(report["unique_ips_24h"]))
	uniqueLocs := len(locations24h)
	reasons := []string{}
	if uniqueIPs >= 5 {
		reasons = append(reasons, fmt.Sprintf("过去 24 小时出现 %d 个不同来源 IP", uniqueIPs))
	}
	if uniqueLocs >= 3 {
		reasons = append(reasons, fmt.Sprintf("过去 24 小时跨 %d 个不同归属地拉取", uniqueLocs))
	}
	report["unique_locations_24h"] = uniqueLocs
	report["anomaly_reasons"] = reasons
	if len(reasons) > 0 {
		report["leak_warning"] = true
	}
	return report
}
