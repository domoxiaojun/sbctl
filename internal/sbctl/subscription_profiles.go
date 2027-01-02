package sbctl

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"sbctl/internal/subrender"
	"slices"
	"strings"
	"time"
)

const (
	subscriptionRulePresetMetaKey  = "subscription-rule-preset"
	subscriptionCustomRulesMetaKey = "subscription-custom-rules"
	internalSubscriptionMetaFile   = subrender.InternalMetaFile
)

type customSubscriptionRule = subrender.CustomRule
type SubscriptionFilter = subrender.SubscriptionFilter

func subscriptionCustomRules(d *DB) string {
	return str(d.Value("SELECT value FROM meta WHERE key=?", subscriptionCustomRulesMetaKey))
}

func subscriptionRulePreset(d *DB) string {
	switch str(d.Value("SELECT value FROM meta WHERE key=?", subscriptionRulePresetMetaKey)) {
	case "global":
		return "global"
	case "minimal":
		return "minimal"
	default:
		return "balanced"
	}
}

func parseCustomSubscriptionRules(raw string) ([]customSubscriptionRule, string) {
	return subrender.ParseCustomRules(raw)
}

func buildSurgeFullProfile(proxyLines []string, rulePreset string, customRaw ...string) string {
	return subrender.BuildSurgeFullProfile(proxyLines, rulePreset, customRaw...)
}

func buildClashFullProfile(proxies []M, rulePreset string, customRaw ...string) string {
	return subrender.BuildClashFullProfile(proxies, rulePreset, customRaw...)
}

func buildSingBoxFullProfile(outbounds []M, rulePreset string, customRaw ...string) string {
	return subrender.BuildSingBoxFullProfile(outbounds, rulePreset, customRaw...)
}

func buildSubscriptionMetaIndex(entries []M) string {
	return subrender.BuildMetaIndex(entries)
}

func parseSubscriptionFilter(q url.Values) SubscriptionFilter {
	return subrender.ParseFilter(q)
}

func filterSubscriptionContent(format string, raw []byte, metaEntries []M, f SubscriptionFilter) ([]byte, int, int) {
	return subrender.FilterContent(format, raw, metaEntries, f)
}

func validateSubscriptionSyntax(format string, raw []byte) bool {
	return subrender.ValidateSyntax(format, raw)
}

func redactSubscriptionContent(format string, raw []byte) string {
	return subrender.RedactContent(format, raw)
}

func detectSubscriptionClient(ua string) string {
	return subrender.DetectClient(ua)
}

type SubscriptionPreviewInput struct {
	Format   string `json:"format,omitempty"`
	Region   string `json:"region,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	Stack    string `json:"stack,omitempty"`
	Query    string `json:"q,omitempty"`
	Redact   *bool  `json:"redact,omitempty"`
}

func (c *Control) PreviewSubscription(userID string, req SubscriptionPreviewInput) M {
	validIdentity(userID)
	format := strings.TrimSpace(req.Format)
	if format == "" {
		format = "clash.yaml"
	}
	if !contains(subscriptionFiles, format) {
		fail("INVALID_REQUEST", "不支持的预览订阅格式", 422)
	}
	q := url.Values{}
	if req.Region != "" {
		q.Set("region", req.Region)
	}
	if req.Protocol != "" {
		q.Set("protocol", req.Protocol)
	}
	if req.Stack != "" {
		q.Set("stack", req.Stack)
	}
	if req.Query != "" {
		q.Set("q", req.Query)
	}
	filter := parseSubscriptionFilter(q)

	var tok string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		r := d.One("SELECT s.*,u.status FROM subscriptions s JOIN users u ON u.id=s.user_id WHERE user_id=?", userID)
		if r == nil {
			fail("NOT_FOUND", "用户不存在", 404)
		}
		if str(r["state"]) != "published" || str(r["status"]) != "active" {
			fail("NOT_READY", "订阅尚未发布或已撤销", 409)
		}
		tok = str(c.Vault.Decrypt(str(r["token_ciphertext"])))
	})

	raw, _ := c.Public.ReadWithMeta(tok, format)
	metaEntries := c.Public.ReadInternalMeta(tok)
	filteredRaw, matchedCount, totalCount := filterSubscriptionContent(format, raw, metaEntries, filter)
	if totalCount == 0 {
		totalCount = matchedCount
	}
	syntaxOK := validateSubscriptionSyntax(format, filteredRaw)

	regionsSet := map[string]bool{}
	protocolsSet := map[string]bool{}
	for _, m := range metaEntries {
		if r := str(m["region"]); r != "" {
			regionsSet[r] = true
		}
		if p := str(m["protocol"]); p != "" {
			protocolsSet[p] = true
		}
	}
	regions := make([]string, 0, len(regionsSet))
	for r := range regionsSet {
		regions = append(regions, r)
	}
	slices.Sort(regions)
	protocols := make([]string, 0, len(protocolsSet))
	for p := range protocolsSet {
		protocols = append(protocols, p)
	}
	slices.Sort(protocols)

	redact := true
	if req.Redact != nil {
		redact = *req.Redact
	}
	content := string(filteredRaw)
	if redact {
		content = redactSubscriptionContent(format, filteredRaw)
	} else if format == "v2ray.txt" {
		if decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(filteredRaw))); err == nil {
			content = string(decoded)
		}
	}

	return M{
		"user_id":          userID,
		"format":           format,
		"content":          content,
		"node_count":       matchedCount,
		"total_node_count": totalCount,
		"regions":          regions,
		"protocols":        protocols,
		"syntax_ok":        syntaxOK,
		"redacted":         redact,
		"query_string":     filter.QueryString(),
	}
}

func enrichSubscriptionAccessWithGeo(settings Settings, shared *connectionGeo, report M) M {
	geo := shared
	owned := false
	if geo == nil {
		geo = loadConnectionGeo(settings)
		owned = geo != nil
	}
	if owned {
		defer geo.Close()
	}

	items, _ := report["items"].([]M)
	cutoff := time.Now().UTC().Add(-24 * time.Hour)
	locations24h := map[string]bool{}
	for _, item := range items {
		item["client_name"] = detectSubscriptionClient(str(item["user_agent"]))
		ip := str(item["ip"])
		loc := ""
		if ip != "" && geo != nil {
			loc = geo.LookupLabel(ip)
		}
		item["ip_location"] = loc
		if loc != "" && str(item["status"]) == "delivered" {
			if ts, err := time.Parse(time.RFC3339Nano, str(item["at"])); err == nil && !ts.Before(cutoff) {
				locations24h[loc] = true
			}
		}
	}
	if geo != nil {
		report["ip_geolocation"] = geo.StatusMap()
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
