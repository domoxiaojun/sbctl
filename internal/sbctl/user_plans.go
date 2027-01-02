package sbctl

import (
	"fmt"
	"sbctl/internal/user"
	"strings"
)

const userPlansMetaKey = user.PlansMetaKey

type UserPlan = user.Plan
type UserPlanInput = user.PlanInput

func loadUserPlansTx(d *DB) []UserPlan { return user.LoadPlansTx(d) }
func userPlanToMap(p UserPlan) M       { return user.PlanToMap(p) }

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
