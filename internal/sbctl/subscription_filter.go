package sbctl

import (
	"net/url"
	"strings"
)

type SubscriptionFilter struct {
	Regions   []string
	Protocols []string
	Stack     string
	Query     string
}

func (f SubscriptionFilter) Active() bool {
	return len(f.Regions) > 0 || len(f.Protocols) > 0 || f.Stack != "" || f.Query != ""
}

func normalizeProtocolFilter(raw string) string {
	p := strings.ToLower(strings.TrimSpace(raw))
	if p == "ss" {
		return "shadowsocks"
	}
	if p == "hy2" {
		return "hysteria2"
	}
	return p
}

func parseSubscriptionFilter(q url.Values) SubscriptionFilter {
	splitList := func(raw string, transform func(string) string) []string {
		out := []string{}
		for _, part := range strings.Split(raw, ",") {
			v := strings.TrimSpace(part)
			if v == "" {
				continue
			}
			if transform != nil {
				v = transform(v)
			} else {
				v = strings.ToLower(v)
			}
			if v != "" && !contains(out, v) {
				out = append(out, v)
			}
		}
		return out
	}
	stack := strings.ToLower(strings.TrimSpace(q.Get("stack")))
	if stack != "" && !contains([]string{"ipv4", "ipv6", "dual"}, stack) {
		fail("INVALID_REQUEST", "stack 筛选参数仅支持 ipv4、ipv6 或 dual", 422)
	}
	return SubscriptionFilter{
		Regions:   splitList(q.Get("region"), nil),
		Protocols: splitList(q.Get("protocol"), normalizeProtocolFilter),
		Stack:     stack,
		Query:     strings.ToLower(strings.TrimSpace(q.Get("q"))),
	}
}

func (f SubscriptionFilter) QueryString() string {
	q := url.Values{}
	if len(f.Regions) > 0 {
		q.Set("region", strings.Join(f.Regions, ","))
	}
	if len(f.Protocols) > 0 {
		q.Set("protocol", strings.Join(f.Protocols, ","))
	}
	if f.Stack != "" {
		q.Set("stack", f.Stack)
	}
	if f.Query != "" {
		q.Set("q", f.Query)
	}
	encoded := q.Encode()
	if encoded == "" {
		return ""
	}
	return "?" + encoded
}

func (f SubscriptionFilter) matchesMeta(item M) bool {
	if len(f.Regions) > 0 {
		reg := strings.ToLower(str(item["region"]))
		if !contains(f.Regions, reg) {
			return false
		}
	}
	if len(f.Protocols) > 0 {
		proto := normalizeProtocolFilter(str(item["protocol"]))
		if !contains(f.Protocols, proto) {
			return false
		}
	}
	if f.Stack != "" {
		fam := strings.ToLower(str(item["address_family"]))
		switch f.Stack {
		case "ipv4":
			if fam != "ipv4" && fam != "" {
				return false
			}
		case "ipv6":
			if fam != "ipv6" {
				return false
			}
		case "dual":
			if fam != "" && fam != "dual" {
				return false
			}
		}
	}
	if f.Query != "" {
		hay := strings.ToLower(str(item["name"]) + " " + str(item["node_id"]) + " " + str(item["node_name"]))
		if !strings.Contains(hay, f.Query) {
			return false
		}
	}
	return true
}
