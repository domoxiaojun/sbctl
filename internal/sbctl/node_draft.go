package sbctl

import (
	"net/netip"
	"strings"
	"unicode/utf8"
)

type NodeDraft struct {
	ID                      string         `json:"id"`
	Name                    string         `json:"name"`
	Region                  string         `json:"region"`
	Location                string         `json:"location"`
	GroupID                 string         `json:"group_id"`
	GroupName               string         `json:"group_name"`
	Connection              NodeConnection `json:"connection"`
	Container               string         `json:"container"`
	ConfigDir               string         `json:"config_dir"`
	PublicHost              string         `json:"public_host"`
	PublicIPv4              string         `json:"public_ipv4,omitempty"`
	PublicIPv6              string         `json:"public_ipv6,omitempty"`
	SubscriptionAddressMode string         `json:"subscription_address_mode,omitempty"`
	ServerName              string         `json:"server_name,omitempty"`
}
type NodeJobInput struct {
	Kind             string          `json:"kind"`
	Draft            NodeDraft       `json:"draft"`
	InspectionID     string          `json:"inspection_id"`
	ExpectedVersion  int64           `json:"expected_version"`
	DesiredContainer string          `json:"desired_container,omitempty"`
	DesiredImage     string          `json:"desired_image,omitempty"`
	Change           *ProtocolChange `json:"protocol_change,omitempty"`
	ConfigChange     *ConfigChange   `json:"config_change,omitempty"`
	Billing          *NodeBilling    `json:"billing,omitempty"`
}

func containerName(s string) bool { return match(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`, s) }

func normalizeSubscriptionAddressMode(mode string) string {
	m := strings.TrimSpace(mode)
	if m == "" {
		return "dual_stack"
	}
	if !contains([]string{"dual_stack", "split_v4_v6", "ipv4_only", "ipv6_only"}, m) {
		fail("INVALID_REQUEST", "订阅地址模式无效，支持 dual_stack、split_v4_v6、ipv4_only 或 ipv6_only", 422)
	}
	return m
}

func stripIPv6Brackets(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		return strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

func normalizeAndValidateNodeAddresses(d *NodeDraft) {
	d.PublicHost = stripIPv6Brackets(d.PublicHost)
	if d.PublicHost != "" {
		if a, err := netip.ParseAddr(d.PublicHost); err == nil {
			d.PublicHost = a.Unmap().String()
		} else if !match(`^[a-zA-Z0-9.:-]{1,253}$`, d.PublicHost) {
			fail("INVALID_REQUEST", "公网主域名或地址格式无效", 422)
		}
	}
	d.PublicIPv4 = strings.TrimSpace(d.PublicIPv4)
	if d.PublicIPv4 != "" {
		if a, err := netip.ParseAddr(d.PublicIPv4); err == nil {
			a = a.Unmap()
			if !a.Is4() {
				fail("INVALID_REQUEST", "节点 IPv4 地址栏不能填写 IPv6 地址", 422)
			}
			d.PublicIPv4 = a.String()
		} else if strings.Contains(d.PublicIPv4, ":") || !match(`^[a-zA-Z0-9.-]{1,253}$`, d.PublicIPv4) {
			fail("INVALID_REQUEST", "节点 IPv4 地址或 v4 域名格式无效", 422)
		}
	}
	d.PublicIPv6 = stripIPv6Brackets(d.PublicIPv6)
	if d.PublicIPv6 != "" {
		if a, err := netip.ParseAddr(d.PublicIPv6); err == nil {
			if a.Is4() || a.Is4In6() {
				fail("INVALID_REQUEST", "节点 IPv6 地址栏不能填写 IPv4 地址", 422)
			}
			d.PublicIPv6 = a.String()
		} else if strings.Contains(d.PublicIPv6, ":") || !match(`^[a-zA-Z0-9.-]{1,253}$`, d.PublicIPv6) {
			fail("INVALID_REQUEST", "节点 IPv6 地址或 v6 域名格式无效", 422)
		}
	}
	d.SubscriptionAddressMode = normalizeSubscriptionAddressMode(d.SubscriptionAddressMode)
	switch d.SubscriptionAddressMode {
	case "ipv4_only":
		if d.PublicIPv4 == "" {
			fail("INVALID_REQUEST", "仅 IPv4 订阅模式需要填写节点 IPv4 地址或 v4 域名", 422)
		}
	case "ipv6_only":
		if d.PublicIPv6 == "" {
			fail("INVALID_REQUEST", "仅 IPv6 订阅模式需要填写节点 IPv6 地址或 v6 域名", 422)
		}
	case "split_v4_v6":
		if d.PublicIPv4 == "" && d.PublicIPv6 == "" {
			fail("INVALID_REQUEST", "双栈拆分模式至少需要填写 IPv4 或 IPv6 地址之一", 422)
		}
	}
}

func (d *NodeDraft) Validate() {
	d.Connection = parseConnection(d.Connection)
	if d.ConfigDir == "" {
		d.ConfigDir = "/etc/sing-box"
	}
	validateConfigDir(d.ConfigDir)
	if d.Container != "" && !containerName(d.Container) {
		fail("INVALID_REQUEST", "容器名格式无效", 422)
	}
	normalizeAndValidateNodeAddresses(d)
	if d.ServerName != "" && !match(`^[a-zA-Z0-9.-]{1,253}$`, d.ServerName) {
		fail("INVALID_REQUEST", "TLS 证书域名格式无效", 422)
	}
}
func validateNodeLabels(d NodeDraft) {
	validIdentity(d.ID)
	validIdentity(d.GroupID)
	for _, s := range []string{d.Name, d.Region, d.Location, d.GroupName} {
		if strings.TrimSpace(s) == "" || utf8.RuneCountInString(s) > 80 {
			fail("INVALID_REQUEST", "节点名称、地区与分组名称必填，最多 80 字", 422)
		}
		for _, r := range s {
			if r < 32 || r == 127 {
				fail("INVALID_REQUEST", "名称包含控制字符", 422)
			}
		}
	}
}
