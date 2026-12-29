package sbctl

import (
	"net/http"
	"strconv"
)

func registerUserRoutes(auth adminRoute, c *Control) {
	s := c.Settings
	v := Views{s}
	auth("GET /api/v1/groups", func(w http.ResponseWriter, r *http.Request, a M) { jsonResponse(w, 200, v.Groups()) })
	auth("POST /api/v1/groups", func(w http.ResponseWriter, r *http.Request, a M) {
		var input SaveGroupInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SaveGroup(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("DELETE /api/v1/groups/{id}", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.DeleteGroup(str(a["admin_id"]), r.PathValue("id")))
	})
	auth("POST /api/v1/users", func(w http.ResponseWriter, r *http.Request, a M) {
		var input CreateUser
		decode(requestBody(w, r), &input)
		jsonResponse(w, 202, c.CreateUser(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input, nil))
	})
	auth("POST /api/v1/users/batch", func(w http.ResponseWriter, r *http.Request, a M) {
		var input BatchCreateUsersInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 202, c.BatchCreateUsers(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("POST /api/v1/users/batch-metadata", func(w http.ResponseWriter, r *http.Request, a M) {
		var input BatchUserMetadataInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.BatchEditUsers(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("POST /api/v1/users/{id}/metadata", func(w http.ResponseWriter, r *http.Request, a M) {
		var input UserMetadata
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.EditUser(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	auth("POST /api/v1/users/archive", func(w http.ResponseWriter, r *http.Request, a M) {
		var input ArchiveUsers
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.ArchiveUsers(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("POST /api/v1/users/delete", func(w http.ResponseWriter, r *http.Request, a M) {
		var input DeleteUsers
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.DeleteUsers(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("POST /api/v1/users/{id}/subscription-reset", func(w http.ResponseWriter, r *http.Request, a M) {
		var input ResetSubscription
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.ResetSubscription(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	auth("POST /api/v1/users/{id}/quota-reset", func(w http.ResponseWriter, r *http.Request, a M) {
		var input ResetUserQuota
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.ResetUserQuota(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	auth("POST /api/v1/users/{id}/disable", func(w http.ResponseWriter, r *http.Request, a M) {
		var input DisableUser
		decode(requestBody(w, r), &input)
		jsonResponse(w, 202, c.DisableUser(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	auth("POST /api/v1/users/{id}/enable", func(w http.ResponseWriter, r *http.Request, a M) {
		var input EnableUser
		decode(requestBody(w, r), &input)
		jsonResponse(w, 202, c.EnableUser(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	auth("POST /api/v1/users/{id}/rotate-credentials", func(w http.ResponseWriter, r *http.Request, a M) {
		var input RotateCredentials
		decode(requestBody(w, r), &input)
		jsonResponse(w, 202, c.RotateCredentials(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	auth("POST /api/v1/users/{id}/grants/preview", func(w http.ResponseWriter, r *http.Request, a M) {
		var input GrantSelection
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.PreviewGrants(r.PathValue("id"), input))
	})
	auth("POST /api/v1/users/{id}/grants", func(w http.ResponseWriter, r *http.Request, a M) {
		var input UpdateGrants
		decode(requestBody(w, r), &input)
		jsonResponse(w, 202, c.UpdateGrants(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	auth("GET /api/v1/users/{id}/audit", func(w http.ResponseWriter, r *http.Request, a M) {
		rows := []M{}
		transaction(s.ControlDB, false, func(d *DB) {
			userManagement(d, r.PathValue("id"))
			rows = d.Rows("SELECT action,summary,created_at FROM audit WHERE target_id=? ORDER BY id DESC LIMIT 30", r.PathValue("id"))
		})
		jsonResponse(w, 200, rows)
	})
	auth("GET /api/v1/users/{id}/subscription", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.Subscription(r.PathValue("id")))
	})
	auth("GET /api/v1/users/{id}/subscription/publications", func(w http.ResponseWriter, r *http.Request, a M) {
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
	auth("GET /api/v1/users/{id}/subscription-access", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.SubscriptionAccess(r.PathValue("id")))
	})
	auth("POST /api/v1/users/{id}/subscription-link", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.SubscriptionLink(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id")))
	})
	auth("POST /api/v1/users/{id}/subscription-preview", func(w http.ResponseWriter, r *http.Request, a M) {
		var input SubscriptionPreviewInput
		if r.ContentLength != 0 {
			decode(requestBody(w, r), &input)
		}
		jsonResponse(w, 200, c.PreviewSubscription(r.PathValue("id"), input))
	})
}
