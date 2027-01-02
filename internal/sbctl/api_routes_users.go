package sbctl

import (
	"net/http"
	"strconv"
	"time"
)

func (rt *apiRouter) registerUserGroupRoutes() {
	c, s, v := rt.c, rt.s, rt.v
	rt.auth("GET /api/v1/user-plans", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.UserPlans())
	})
	rt.auth("POST /api/v1/user-plans", func(w http.ResponseWriter, r *http.Request, a M) {
		var input UserPlanInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SaveUserPlan(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("DELETE /api/v1/user-plans/{id}", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.DeleteUserPlan(str(a["admin_id"]), r.PathValue("id")))
	})
	rt.auth("GET /api/v1/groups", func(w http.ResponseWriter, r *http.Request, a M) { jsonResponse(w, 200, v.Groups()) })
	rt.auth("POST /api/v1/groups", func(w http.ResponseWriter, r *http.Request, a M) {
		var input SaveGroupInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SaveGroup(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("DELETE /api/v1/groups/{id}", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.DeleteGroup(str(a["admin_id"]), r.PathValue("id")))
	})
	rt.auth("GET /api/v1/users", func(w http.ResponseWriter, r *http.Request, a M) {
		f := userFilters(r)
		if f.View == "summary" {
			jsonResponse(w, 200, PaginateUsers(v.UsersSummary(), f))
			return
		}
		jsonResponse(w, 200, PaginateUsers(v.Users(), f))
	})
	rt.auth("GET /api/v1/users/{id}", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.User(r.PathValue("id")))
	})
	rt.auth("POST /api/v1/users", func(w http.ResponseWriter, r *http.Request, a M) {
		var input CreateUser
		decode(requestBody(w, r), &input)
		jsonResponse(w, 202, c.CreateUser(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input, nil))
	})
	rt.auth("POST /api/v1/users/batch", func(w http.ResponseWriter, r *http.Request, a M) {
		var input BatchCreateUsersInput
		decode(requestBody(w, r, 256*1024), &input)
		jsonResponse(w, 202, c.BatchCreateUsers(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("POST /api/v1/users/batch-metadata", func(w http.ResponseWriter, r *http.Request, a M) {
		var input BatchUserMetadataInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.BatchEditUsers(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("POST /api/v1/users/batch-grants", func(w http.ResponseWriter, r *http.Request, a M) {
		var input BatchUserGrantsInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.BatchUpdateGrants(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("POST /api/v1/users/{id}/metadata", func(w http.ResponseWriter, r *http.Request, a M) {
		var input UserMetadata
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.EditUser(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	rt.auth("POST /api/v1/users/archive", func(w http.ResponseWriter, r *http.Request, a M) {
		var input ArchiveUsers
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.ArchiveUsers(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("POST /api/v1/users/delete", func(w http.ResponseWriter, r *http.Request, a M) {
		var input DeleteUsers
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.DeleteUsers(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("POST /api/v1/users/{id}/subscription-reset", func(w http.ResponseWriter, r *http.Request, a M) {
		var input ResetSubscription
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.ResetSubscription(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	rt.auth("POST /api/v1/users/{id}/quota-reset", func(w http.ResponseWriter, r *http.Request, a M) {
		var input ResetUserQuota
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.ResetUserQuota(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	rt.auth("POST /api/v1/users/{id}/disable", func(w http.ResponseWriter, r *http.Request, a M) {
		var input DisableUser
		decode(requestBody(w, r), &input)
		jsonResponse(w, 202, c.DisableUser(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	rt.auth("POST /api/v1/users/{id}/enable", func(w http.ResponseWriter, r *http.Request, a M) {
		var input EnableUser
		decode(requestBody(w, r), &input)
		jsonResponse(w, 202, c.EnableUser(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	rt.auth("POST /api/v1/users/{id}/rotate-credentials", func(w http.ResponseWriter, r *http.Request, a M) {
		var input RotateCredentials
		decode(requestBody(w, r), &input)
		jsonResponse(w, 202, c.RotateCredentials(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	rt.auth("POST /api/v1/users/{id}/grants/preview", func(w http.ResponseWriter, r *http.Request, a M) {
		var input GrantSelection
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.PreviewGrants(r.PathValue("id"), input))
	})
	rt.auth("POST /api/v1/users/{id}/grants", func(w http.ResponseWriter, r *http.Request, a M) {
		var input UpdateGrants
		decode(requestBody(w, r), &input)
		jsonResponse(w, 202, c.UpdateGrants(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	rt.auth("GET /api/v1/users/{id}/audit", func(w http.ResponseWriter, r *http.Request, a M) {
		rows := []M{}
		transaction(s.ControlDB, false, func(d *DB) {
			userManagement(d, r.PathValue("id"))
			rows = d.Rows("SELECT action,summary,created_at FROM audit WHERE target_id=? ORDER BY id DESC LIMIT 30", r.PathValue("id"))
		})
		jsonResponse(w, 200, rows)
	})
	rt.auth("GET /api/v1/users/{id}/traffic", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.UserTrafficDetail(r.PathValue("id"), r.URL.Query()))
	})
	rt.auth("GET /api/v1/users/{id}/connections", func(w http.ResponseWriter, r *http.Request, a M) {
		g, release := c.acquireGeo()
		defer release()
		jsonResponse(w, 200, v.UserConnectionsAudit(r.PathValue("id"), r.URL.Query(), g))
	})
	rt.auth("GET /api/v1/users/{id}/connections/export", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
		g, release := c.acquireGeo()
		defer release()
		v.ExportUserConnectionsCSV(w, r.PathValue("id"), r.URL.Query(), g)
	})
	rt.auth("GET /api/v1/users/{id}/subscription", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.Subscription(r.PathValue("id")))
	})
	rt.auth("GET /api/v1/users/{id}/subscription/publications", func(w http.ResponseWriter, r *http.Request, a M) {
		var revision int64
		if values, ok := r.URL.Query()["revision"]; ok {
			var err error
			revision, err = strconv.ParseInt(values[0], 10, 64)
			if len(values) != 1 || err != nil || revision < 1 {
				fail("INVALID_REQUEST", "发布版本必须是正整数", 422)
			}
		}
		jsonResponse(w, 200, c.SubscriptionPublications(r.PathValue("id"), revision))
	})
	rt.auth("GET /api/v1/users/{id}/subscription-access", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.SubscriptionAccess(r.PathValue("id")))
	})
	rt.auth("POST /api/v1/users/{id}/subscription-link", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.SubscriptionLink(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id")))
	})
	rt.auth("POST /api/v1/users/{id}/subscription-preview", func(w http.ResponseWriter, r *http.Request, a M) {
		var input SubscriptionPreviewInput
		if r.ContentLength != 0 {
			decode(requestBody(w, r), &input)
		}
		jsonResponse(w, 200, c.PreviewSubscription(r.PathValue("id"), input))
	})
}
