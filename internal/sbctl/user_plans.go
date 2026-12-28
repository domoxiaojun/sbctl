package sbctl

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

const userPlansMetaKey = "user-plan-presets"

type UserPlan struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Description     string   `json:"description"`
	GroupIDs        []string `json:"group_ids"`
	DurationDays    int      `json:"duration_days"`
	QuotaLimitBytes string   `json:"quota_limit_bytes"`
	QuotaResetDay   int      `json:"quota_reset_day"`
	NoteTemplate    string   `json:"note_template"`
	UpdatedAt       string   `json:"updated_at"`
}

type UserPlanInput struct {
	ID              string   `json:"id,omitempty"`
	Name            string   `json:"name"`
	Description     string   `json:"description,omitempty"`
	GroupIDs        []string `json:"group_ids,omitempty"`
	DurationDays    int      `json:"duration_days,omitempty"`
	QuotaLimitBytes string   `json:"quota_limit_bytes,omitempty"`
	QuotaResetDay   int      `json:"quota_reset_day,omitempty"`
	NoteTemplate    string   `json:"note_template,omitempty"`
}

func (p *UserPlanInput) Validate() {
	p.ID = strings.TrimSpace(p.ID)
	if p.ID != "" {
		validIdentity(p.ID)
	}
	p.Name = strings.TrimSpace(p.Name)
	p.Description = strings.TrimSpace(p.Description)
	p.NoteTemplate = strings.TrimSpace(p.NoteTemplate)
	if utf8.RuneCountInString(p.Name) < 1 || utf8.RuneCountInString(p.Name) > 60 {
		fail("INVALID_REQUEST", "套餐名称须为 1 至 60 个字符", 422)
	}
	if utf8.RuneCountInString(p.Description) > 160 || utf8.RuneCountInString(p.NoteTemplate) > 160 {
		fail("INVALID_REQUEST", "套餐说明与备注模板不能超过 160 个字符", 422)
	}
	for _, s := range []string{p.Name, p.Description, p.NoteTemplate} {
		for _, r := range s {
			if r < 32 || r == 127 {
				fail("INVALID_REQUEST", "套餐文本不能包含控制字符", 422)
			}
		}
	}
	if p.DurationDays < 0 || p.DurationDays > 3650 {
		fail("INVALID_REQUEST", "套餐有效天数须在 0 至 3650 天之间（0 表示永久）", 422)
	}
	if p.QuotaResetDay < 0 || p.QuotaResetDay > 31 {
		fail("INVALID_REQUEST", "套餐月度重置日须在 0 至 31 之间", 422)
	}
	_, quotaNorm := validateUserMetaFields(nil, p.QuotaLimitBytes)
	p.QuotaLimitBytes = quotaNorm
	if len(p.GroupIDs) > 100 {
		fail("INVALID_REQUEST", "套餐最多关联 100 个节点组", 422)
	}
	for i := range p.GroupIDs {
		p.GroupIDs[i] = strings.TrimSpace(p.GroupIDs[i])
		validIdentity(p.GroupIDs[i])
	}
	p.GroupIDs = unique(p.GroupIDs)
	sort.Strings(p.GroupIDs)
}

func loadUserPlansTx(d *DB) []UserPlan {
	var plans []UserPlan
	if raw := str(d.Value("SELECT value FROM meta WHERE key=?", userPlansMetaKey)); raw != "" {
		_ = Attempt(func() { decode([]byte(raw), &plans) })
	}
	if plans == nil {
		plans = []UserPlan{}
	}
	for i := range plans {
		if plans[i].GroupIDs == nil {
			plans[i].GroupIDs = []string{}
		}
		if plans[i].QuotaLimitBytes == "" {
			plans[i].QuotaLimitBytes = "0"
		}
	}
	return plans
}

func userPlanToMap(p UserPlan) M {
	gids := p.GroupIDs
	if gids == nil {
		gids = []string{}
	}
	return M{
		"id":                p.ID,
		"name":              p.Name,
		"description":       p.Description,
		"group_ids":         gids,
		"duration_days":     p.DurationDays,
		"quota_limit_bytes": p.QuotaLimitBytes,
		"quota_reset_day":   p.QuotaResetDay,
		"note_template":     p.NoteTemplate,
		"updated_at":        p.UpdatedAt,
	}
}

func (c *Control) UserPlans() []M {
	var plans []UserPlan
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		plans = loadUserPlansTx(d)
	})
	out := make([]M, 0, len(plans))
	for _, p := range plans {
		out = append(out, userPlanToMap(p))
	}
	return out
}

func (c *Control) SaveUserPlan(actor, key string, req UserPlanInput) M {
	req.Validate()
	path := "/user-plans"
	var out M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, req); out != nil {
			return
		}
		for _, gid := range req.GroupIDs {
			if d.One("SELECT 1 FROM groups WHERE id=?", gid) == nil {
				fail("GROUP_UNKNOWN", "所选节点组不存在: "+gid, 404)
			}
		}
		plans := loadUserPlansTx(d)
		planID := req.ID
		if planID == "" {
			planID = identifier("plan")
		}
		next := UserPlan{
			ID:              planID,
			Name:            req.Name,
			Description:     req.Description,
			GroupIDs:        req.GroupIDs,
			DurationDays:    req.DurationDays,
			QuotaLimitBytes: req.QuotaLimitBytes,
			QuotaResetDay:   req.QuotaResetDay,
			NoteTemplate:    req.NoteTemplate,
			UpdatedAt:       now(),
		}
		updated := false
		for i := range plans {
			if plans[i].ID == planID {
				plans[i] = next
				updated = true
				break
			}
		}
		if !updated {
			if len(plans) >= 30 {
				fail("PLAN_LIMIT", "用户套餐模板最多保存 30 个", 409)
			}
			plans = append(plans, next)
		}
		putMeta(d, userPlansMetaKey, string(canonical(plans)))
		out = userPlanToMap(next)
		c.remember(d, actor, key, path, req, out, 200, false)
		audit(d, actor, "save_user_plan", planID, fmt.Sprintf("保存用户套餐模板「%s」", next.Name))
	})
	return out
}

func (c *Control) DeleteUserPlan(actor, id string) M {
	id = strings.TrimSpace(id)
	validIdentity(id)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		plans := loadUserPlansTx(d)
		idx := -1
		var name string
		for i, p := range plans {
			if p.ID == id {
				idx = i
				name = p.Name
				break
			}
		}
		if idx < 0 {
			fail("NOT_FOUND", "套餐模板不存在", 404)
		}
		plans = append(plans[:idx], plans[idx+1:]...)
		putMeta(d, userPlansMetaKey, string(canonical(plans)))
		audit(d, actor, "delete_user_plan", id, fmt.Sprintf("删除用户套餐模板「%s」", name))
	})
	return M{"deleted": true, "id": id}
}
