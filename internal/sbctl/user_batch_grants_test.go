package sbctl

import (
	"strings"
	"testing"
	"time"
)

func seedSecondGroupNode(c *Control) {
	c.Register(M{
		"id":            "node_jp",
		"name":          "日本",
		"region":        "jp",
		"location":      "日本",
		"connection":    M{"address": "100.70.0.11"},
		"endpoints":     []Endpoint{{Protocol: "anytls", Tag: "anytls-in", Server: "jp.example.test", Port: 443, SNI: "jp.example.test"}},
		"template_hash": strings.Repeat("c", 64),
		"image_digest":  "sha256:" + strings.Repeat("d", 64),
		"group_id":      "grp_jp",
		"group_name":    "日本",
	})
}

func TestBatchUpdateGrantsAddRemoveReplaceAndSkips(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	seedSecondGroupNode(c)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	w := NewWorker(c, &fakeTransport{})
	handler := AdminOnlyAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, handler)

	// Create a second active user (u2) and a disabled user (u3) in addition to existing user.
	createUserAndReconcile := func(key, name string, groups []string) string {
		op := c.CreateUser("admin", key, CreateUser{DisplayName: name, GroupIDs: groups}, nil)
		for w.Step() {
		}
		w.Reconcile()
		var uid string
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			uid = str(d.Value("SELECT user_id FROM operations WHERE id=?", op["operation_id"]))
		})
		return uid
	}
	u1 := createUserAndReconcile("batch-grants-u1-0001", "批量用户甲", []string{"grp_hk"})
	u2 := createUserAndReconcile("batch-grants-u2-0002", "批量用户乙", []string{"grp_hk"})
	u3 := createUserAndReconcile("batch-grants-u3-0003", "批量禁用用户丙", []string{"grp_hk"})
	var u3Rev int64
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		u3Rev = integer(d.Value("SELECT revision FROM users WHERE id=?", u3))
	})
	c.DisableUser("admin", "batch-grants-disable-u3", u3, DisableUser{Revision: &u3Rev, Reason: "测试跳过禁用用户"})
	for w.Step() {
	}
	w.Reconcile()

	// 1. Add grp_jp to u1, u2, u3 -> u1 & u2 updated, u3 skipped.
	addRec := callAPI("POST", "/api/v1/users/batch-grants", M{
		"user_ids":  []string{u1, u2, u3},
		"mode":      "add",
		"group_ids": []string{"grp_jp"},
		"reason":    "批量追加日本分组",
	}, "batch-grants-add-0001")
	addObj := validateOpenAPI("/api/v1/users/batch-grants", "post", addRec)
	if integer(addObj["updated"]) != 2 || len(array(addObj["skipped"])) != 1 {
		t.Fatalf("expected 2 updated & 1 skipped, got %#v", addObj)
	}
	for w.Step() {
	}
	w.Reconcile()

	u1View := Views{c.Settings}.User(u1)
	if !contains(stringsOf(u1View["group_ids"]), "grp_hk") || !contains(stringsOf(u1View["group_ids"]), "grp_jp") {
		t.Fatalf("expected u1 to have both grp_hk and grp_jp, got %#v", u1View["group_ids"])
	}

	// 2. Re-adding grp_jp should report unchanged=2, updated=0.
	dupRec := callAPI("POST", "/api/v1/users/batch-grants", M{
		"user_ids":  []string{u1, u2},
		"mode":      "add",
		"group_ids": []string{"grp_jp"},
	}, "batch-grants-add-0002")
	dupObj := validateOpenAPI("/api/v1/users/batch-grants", "post", dupRec)
	if integer(dupObj["updated"]) != 0 || integer(dupObj["unchanged"]) != 2 {
		t.Fatalf("expected 0 updated & 2 unchanged, got %#v", dupObj)
	}

	// 3. Remove grp_hk from u1 & u2 -> keeps grp_jp.
	rmRec := callAPI("POST", "/api/v1/users/batch-grants", M{
		"user_ids":  []string{u1, u2},
		"mode":      "remove",
		"group_ids": []string{"grp_hk"},
		"reason":    "移除香港分组",
	}, "batch-grants-rm-0003")
	rmObj := validateOpenAPI("/api/v1/users/batch-grants", "post", rmRec)
	if integer(rmObj["updated"]) != 2 {
		t.Fatalf("expected 2 updated on remove, got %#v", rmObj)
	}
	for w.Step() {
	}
	w.Reconcile()

	// 4. Attempting to remove the last remaining group (grp_jp) skips safely instead of leaving 0 grants.
	rmLastRec := callAPI("POST", "/api/v1/users/batch-grants", M{
		"user_ids":  []string{u1},
		"mode":      "remove",
		"group_ids": []string{"grp_jp"},
	}, "batch-grants-rm-last-0004")
	rmLastObj := validateOpenAPI("/api/v1/users/batch-grants", "post", rmLastRec)
	if integer(rmLastObj["updated"]) != 0 || len(array(rmLastObj["skipped"])) != 1 {
		t.Fatalf("expected safe skip when removing last grant, got %#v", rmLastObj)
	}

	// 5. Replace back to grp_hk.
	repRec := callAPI("POST", "/api/v1/users/batch-grants", M{
		"user_ids":  []string{u1, u2},
		"mode":      "replace",
		"group_ids": []string{"grp_hk"},
		"reason":    "统一替换为香港分组",
	}, "batch-grants-rep-0005")
	repObj := validateOpenAPI("/api/v1/users/batch-grants", "post", repRec)
	if integer(repObj["updated"]) != 2 {
		t.Fatalf("expected 2 updated on replace, got %#v", repObj)
	}
}

func TestUsersServerSideAttentionFilteringAndCounts(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	seedSecondGroupNode(c)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	w := NewWorker(c, &fakeTransport{})
	handler := AdminOnlyAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, handler)

	expSoon := time.Now().UTC().Add(48 * time.Hour).Format(time.RFC3339)
	expPast := time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
	c.CreateUser("admin", "attn-u-soon-0001", CreateUser{
		DisplayName:     "即将到期用户",
		GroupIDs:        []string{"grp_hk"},
		ExpiresAt:       &expSoon,
		QuotaLimitBytes: "10737418240",
	}, nil)
	c.CreateUser("admin", "attn-u-past-0002", CreateUser{
		DisplayName: "已过期用户",
		GroupIDs:    []string{"grp_jp"},
		ExpiresAt:   &expPast,
	}, nil)
	for w.Step() {
	}
	w.Reconcile()

	// Check attention_counts on unfiltered list (even with small page_size=1).
	allRec := callAPI("GET", "/api/v1/users?page=1&page_size=1", nil, "")
	allObj := validateOpenAPI("/api/v1/users", "get", allRec)
	counts := mapping(allObj["attention_counts"])
	if integer(counts["expiring_7d"]) != 1 || integer(counts["expired"]) != 1 {
		t.Fatalf("unexpected attention_counts: %#v", counts)
	}

	// Filter by attention=expiring_7d -> total=1.
	soonRec := callAPI("GET", "/api/v1/users?attention=expiring_7d", nil, "")
	soonObj := validateOpenAPI("/api/v1/users", "get", soonRec)
	if integer(soonObj["total"]) != 1 || str(mapping(array(soonObj["items"])[0])["display_name"]) != "即将到期用户" {
		t.Fatalf("unexpected expiring_7d result: %#v", soonObj)
	}

	// Filter by group_id=grp_jp & attention=expired -> total=1.
	pastRec := callAPI("GET", "/api/v1/users?group_id=grp_jp&attention=expired", nil, "")
	pastObj := validateOpenAPI("/api/v1/users", "get", pastRec)
	if integer(pastObj["total"]) != 1 || str(mapping(array(pastObj["items"])[0])["display_name"]) != "已过期用户" {
		t.Fatalf("unexpected expired+group result: %#v", pastObj)
	}
}
