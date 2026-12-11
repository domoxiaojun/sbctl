package sbctl

import (
	"strings"
	"unicode"
)

type InboundIdentity struct {
	Tag       string `json:"tag"`
	Protocol  string `json:"protocol"`
	Port      int    `json:"port"`
	InboundID string `json:"inbound_id,omitempty"`
}
type StatisticsManifest struct {
	Inbounds      []InboundIdentity `json:"inbounds"`
	Outbounds     []string          `json:"outbounds"`
	LocalUsers    []string          `json:"local_users"`
	TotalInbounds int               `json:"total_inbounds"`
}

func validStatName(s string) bool {
	if s == "" || len(s) > 256 || strings.Contains(s, ">>>") {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}
