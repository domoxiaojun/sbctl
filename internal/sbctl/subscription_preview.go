package sbctl

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

var (
	surgeSecretRE = regexp.MustCompile(`(?i)\b(password|uuid|username|obfs-password)=([^,\r\n]+)`)
	uriSecretRE   = regexp.MustCompile(`^([a-zA-Z0-9+.-]+://)([^@#\r\n]+)(@.+)$`)
)

func redactSubscriptionContent(format string, raw []byte) string {
	switch format {
	case "mihomo.yaml", "proxies.yaml", "clash.yaml":
		var doc M
		if err := yaml.Unmarshal(raw, &doc); err == nil {
			sanitized := sanitizeNodeConfig(doc)
			if out, err := yaml.Marshal(sanitized); err == nil {
				return string(out)
			}
		}
	case "sing-box.json", "sing-box-profile.json":
		var doc M
		if err := json.Unmarshal(raw, &doc); err == nil {
			sanitized := sanitizeNodeConfig(doc)
			if out, err := json.MarshalIndent(sanitized, "", "  "); err == nil {
				return string(out) + "\n"
			}
		}
	case "surge.conf":
		return surgeSecretRE.ReplaceAllString(string(raw), "${1}=••••••")
	case "v2ray.txt":
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
		if err != nil {
			decoded = raw
		}
		lines := strings.Split(strings.TrimSpace(string(decoded)), "\n")
		out := make([]string, 0, len(lines))
		for _, line := range lines {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			if strings.HasPrefix(line, "vmess://") {
				if vmRaw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(line, "vmess://")); err == nil {
					var vm M
					if err := json.Unmarshal(vmRaw, &vm); err == nil {
						if str(vm["id"]) != "" {
							vm["id"] = "••••••"
						}
						out = append(out, "vmess://"+string(canonical(vm)))
						continue
					}
				}
			}
			out = append(out, uriSecretRE.ReplaceAllString(line, "${1}••••••${3}"))
		}
		return strings.Join(out, "\n") + "\n"
	}
	return string(raw)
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
