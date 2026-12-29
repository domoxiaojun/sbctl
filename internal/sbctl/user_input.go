package sbctl

import (
	"strings"
	"unicode/utf8"
)

type EndpointGrant struct {
	NodeID    string `json:"node_id"`
	InboundID string `json:"inbound_id"`
}

type CreateUser struct {
	DisplayName     string          `json:"display_name"`
	Note            string          `json:"note"`
	GroupIDs        []string        `json:"group_ids,omitempty"`
	Endpoints       []EndpointGrant `json:"endpoints,omitempty"`
	ExpiresAt       *string         `json:"expires_at,omitempty"`
	QuotaLimitBytes string          `json:"quota_limit_bytes,omitempty"`
	QuotaResetDay   int             `json:"quota_reset_day,omitempty"`
}

func (c *CreateUser) Validate() {
	c.DisplayName = strings.TrimSpace(c.DisplayName)
	c.Note = strings.TrimSpace(c.Note)
	if utf8.RuneCountInString(c.DisplayName) < 1 || utf8.RuneCountInString(c.DisplayName) > 40 || utf8.RuneCountInString(c.Note) > 160 || len(c.GroupIDs)+len(c.Endpoints) < 1 || len(c.GroupIDs) > 100 || len(c.Endpoints) > 2000 {
		fail("INVALID_REQUEST", "用户名称、备注或授权节点/分组无效", 422)
	}
	for _, s := range []string{c.DisplayName, c.Note} {
		for _, r := range s {
			if r < 32 || r == 127 {
				fail("INVALID_REQUEST", "文本包含控制字符", 422)
			}
		}
	}
	for _, g := range c.GroupIDs {
		validIdentity(g)
	}
	c.GroupIDs = unique(c.GroupIDs)
	c.Endpoints = normalizeEndpointGrants(c.Endpoints)
	expStr, quota := validateUserMetaFields(c.ExpiresAt, c.QuotaLimitBytes)
	c.ExpiresAt = expStr
	c.QuotaLimitBytes = quota
	if c.QuotaResetDay < 0 || c.QuotaResetDay > 31 {
		fail("INVALID_REQUEST", "每月自动重置日须在 0 至 31 之间（0 表示关闭）", 422)
	}
}

type DisableUser struct {
	Revision *int64 `json:"revision"`
	Reason   string `json:"reason"`
}

func (d DisableUser) Validate() {
	if d.Revision == nil || *d.Revision < 0 || utf8.RuneCountInString(d.Reason) < 1 || utf8.RuneCountInString(d.Reason) > 160 {
		fail("INVALID_REQUEST", "禁用参数无效", 422)
	}
}

type EnableUser struct {
	Revision *int64 `json:"revision"`
	Reason   string `json:"reason"`
}

func (e *EnableUser) Validate() {
	e.Reason = strings.TrimSpace(e.Reason)
	if e.Revision == nil || *e.Revision < 0 || utf8.RuneCountInString(e.Reason) < 1 || utf8.RuneCountInString(e.Reason) > 160 {
		fail("INVALID_REQUEST", "重新启用参数无效", 422)
	}
	for _, r := range e.Reason {
		if r < 32 || r == 127 {
			fail("INVALID_REQUEST", "原因不能包含控制字符", 422)
		}
	}
}
