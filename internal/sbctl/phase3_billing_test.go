package sbctl

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestPhase3DualTrackBillingTimezoneHistoryAutoDrainAndResume(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()

	// 1. 验证 UTC 自定义时区下使用 .hours.json 准确切分 2025-03 账期边界（剔除 SG 00:00..07:00，即 UTC 2月28日）
	feb28 := time.Date(2025, 2, 28, 0, 0, 0, 0, trafficZone)
	mar01 := time.Date(2025, 3, 1, 0, 0, 0, 0, trafficZone)
	mar02 := time.Date(2025, 3, 2, 0, 0, 0, 0, trafficZone)
	writeHourlyFixture := func(day time.Time, buckets M) {
		atomicWrite(hoursPath(c.Settings.TrafficSnapshot, "node_hk", day.Format(time.DateOnly)), canonical(M{"hours": buckets}), 0644)
	}
	mar01Hours := M{}
	for h := 0; h < 24; h++ {
		hr := mar01.Add(time.Duration(h) * time.Hour)
		up, down := "100", "200" // 00..07 属于 UTC 二月
		if h >= 8 {
			up, down = "500", "1000" // 08..23 属于 UTC 三月 (16 小时 * 1500 = 24000)
		}
		mar01Hours[fmt.Sprintf("%02d", h)] = M{
			"from":     hr.Format(time.RFC3339Nano),
			"to":       hr.Add(time.Hour).Format(time.RFC3339Nano),
			"inbounds": M{"anytls-in": M{"upload_bytes": up, "download_bytes": down}},
		}
	}
	writeHourlyFixture(mar01, mar01Hours)
	atomicWrite(historyPath(c.Settings.TrafficSnapshot, "node_hk", mar01.Format(time.DateOnly)), canonical(M{
		"from":     mar01.Format(time.RFC3339Nano),
		"to":       mar02.Format(time.RFC3339Nano),
		"inbounds": M{"anytls-in": M{"upload_bytes": "999999", "download_bytes": "999999"}},
	}), 0644)
	mar02Hours := M{}
	for h := 0; h < 8; h++ {
		hr := mar02.Add(time.Duration(h) * time.Hour)
		mar02Hours[fmt.Sprintf("%02d", h)] = M{
			"from":     hr.Format(time.RFC3339Nano),
			"to":       hr.Add(time.Hour).Format(time.RFC3339Nano),
			"inbounds": M{"anytls-in": M{"upload_bytes": "100", "download_bytes": "200"}}, // 8 * 300 = 2400
		}
	}
	writeHourlyFixture(mar02, mar02Hours)
	_ = feb28

	utcCfg := NodeBilling{QuotaBytes: "50000", ResetDay: 1, AccountingMode: "both", WarnPercent: 80, Source: "inbounds", CycleTimezone: "UTC"}
	// 查截至 UTC 2025-03-02 00:00:00Z (= SG 2025-03-02 08:00:00)，应正好是 Mar01 08..23 = 24000（不含 Mar01 00..07 的 2400 与 Mar02 的 2400）
	viewUTC := computeNodeBillingView(c.Settings, "node_hk", utcCfg, time.Date(2025, 3, 2, 0, 0, 0, 0, time.UTC))
	if viewUTC["used_bytes"] != "24000" || viewUTC["cycle_from"] != "2025-03-01" || viewUTC["cycle_to"] != "2025-03-31" {
		t.Fatalf("UTC hourly cycle boundary failed: %v", viewUTC)
	}

	// 验证近 6 周期历史账单
	hist := Views{c.Settings}.NodeBillingHistory("node_hk", 6, time.Date(2025, 3, 15, 0, 0, 0, 0, time.UTC))
	cycles := hist["cycles"].([]M)
	if len(cycles) != 6 || cycles[0]["cycle_from"] != "2025-03-01" || cycles[1]["cycle_from"] != "2025-02-01" {
		t.Fatalf("unexpected billing history: %v", hist)
	}

	// 2. 验证 host_interface 双轨计费 + 超额自动熔断 + 调高配额自动恢复与补发凭据
	w := NewWorker(c, &fakeTransport{})
	c.CreateUser("admin", "phase3-drain-user-01", CreateUser{DisplayName: "熔断测试用户", GroupIDs: []string{"grp_hk"}}, nil)
	w.Step()
	uid := str(Views{c.Settings}.Users()[0]["id"])
	tok := strings.Split(str(c.SubscriptionLink("admin", "phase3-drain-link1", uid)["url"]), "/")[4]
	if len(c.Public.Read(tok, "surge.conf")) == 0 {
		t.Fatal("expected initial published subscription")
	}

	nowUTC := time.Now().UTC()
	resetDay := time.Now().In(trafficZone).AddDate(0, 0, -5).Day()
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		b := NodeBilling{
			QuotaBytes:       "1000",
			ResetDay:         resetDay,
			AccountingMode:   "both",
			WarnPercent:      80,
			Source:           "host_interface",
			CycleTimezone:    "Asia/Singapore",
			AutoDrainPercent: 90,
		}
		saveNodeBilling(d, "node_hk", &b)
	})
	boot := "3101175f-7a05-4a53-8f59-d832389b81bc"
	s1 := nowUTC.Add(-10 * time.Second)
	s2 := nowUTC.Add(-2 * time.Second)
	tr.receiveHostInterface("node_hk", M{"name": "eth0", "boot_id": boot, "ifindex": 2, "sampled_at": s1, "rx_bytes": "100", "tx_bytes": "200"}, s1)
	tr.receiveHostInterface("node_hk", M{"name": "eth0", "boot_id": boot, "ifindex": 2, "sampled_at": s2, "rx_bytes": "500", "tx_bytes": "750"}, s2) // delta rx=400, tx=550, total=950 (>= 90% of 1000)

	w.Reconcile()
	nodeView := Views{c.Settings}.Node("node_hk")
	nb := mapping(nodeView["billing"])
	if boolean(nodeView["enabled"]) || !boolean(nb["auto_drained"]) || str(nb["source"]) != "host_interface" || str(nb["interface_used_bytes"]) != "950" {
		t.Fatalf("expected auto-drained node on host_interface billing, got node=%v billing=%v", nodeView["enabled"], nb)
	}
	expectFault(t, "NOT_FOUND", func() { c.Public.Read(tok, "surge.conf") })

	// 模拟进入新周期或提高配额上限 -> 自动恢复启用并补发凭据
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		b := NodeBilling{
			QuotaBytes:       "100000",
			ResetDay:         resetDay,
			AccountingMode:   "both",
			WarnPercent:      80,
			Source:           "host_interface",
			CycleTimezone:    "Asia/Singapore",
			AutoDrainPercent: 90,
		}
		saveNodeBilling(d, "node_hk", &b)
	})
	w.Reconcile()
	nodeResumed := Views{c.Settings}.Node("node_hk")
	nbResumed := mapping(nodeResumed["billing"])
	if !boolean(nodeResumed["enabled"]) || boolean(nbResumed["auto_drained"]) {
		t.Fatalf("expected auto-resumed node after quota increase: enabled=%v auto_drained=%v", nodeResumed["enabled"], nbResumed["auto_drained"])
	}
	w.Step() // 执行补发出的新凭据任务并发布订阅
	if len(c.Public.Read(tok, "surge.conf")) == 0 {
		t.Fatal("expected subscription republished after auto-resume")
	}
}

func TestPhase3UserExpiryAutoDisableAndEnableGuard(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	w := NewWorker(c, &fakeTransport{})
	futureExp := time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)
	c.CreateUser("admin", "phase3-exp-create1", CreateUser{
		DisplayName:     "限时用户",
		GroupIDs:        []string{"grp_hk"},
		ExpiresAt:       &futureExp,
		QuotaLimitBytes: "5368709120",
	}, nil)
	w.Step()
	u := Views{c.Settings}.Users()[0]
	uid := str(u["id"])
	if str(u["expires_at"]) == "" || str(u["quota_limit_bytes"]) != "5368709120" {
		t.Fatalf("expected user expires_at and quota_limit_bytes persisted, got %v", u)
	}
	tok := strings.Split(str(c.SubscriptionLink("admin", "phase3-exp-link1", uid)["url"]), "/")[4]
	if len(c.Public.Read(tok, "surge.conf")) == 0 {
		t.Fatal("expected published subscription before expiry")
	}

	// 将到期时间推进至过去并触发 Worker.Reconcile()
	pastExp := time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE user_management SET expires_at=? WHERE user_id=?", pastExp, uid)
	})
	w.Reconcile()
	uAfter := Views{c.Settings}.User(uid)
	if str(uAfter["status"]) != "disabled" || str(uAfter["subscription_state"]) != "revoked" {
		t.Fatalf("expected expired user disabled and revoked: %v", uAfter)
	}
	expectFault(t, "NOT_FOUND", func() { c.Public.Read(tok, "surge.conf") })

	// 到期状态下禁止直接重新启用
	expectFault(t, "USER_EXPIRED", func() {
		c.EnableUser("admin", "phase3-exp-reenable1", uid, EnableUser{Revision: int64Ptr(integer(uAfter["revision"])), Reason: "尝试启用已过期账号"})
	})

	// 清空到期时间后，还需要可读的账本来核验流量上限。
	ver := integer(uAfter["metadata_version"])
	c.EditUser("admin", "phase3-exp-edit1", uid, UserMetadata{
		Version:         &ver,
		DisplayName:     "限时用户",
		Note:            "续期为永久",
		ExpiresAt:       strPtr(""),
		QuotaLimitBytes: "10737418240",
	})
	expectFault(t, "TRAFFIC_UNAVAILABLE", func() {
		c.EnableUser("admin", "phase3-exp-reenable2", uid, EnableUser{Revision: int64Ptr(integer(uAfter["revision"])), Reason: "续期恢复启用"})
	})
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	c.EnableUser("admin", "phase3-exp-reenable2", uid, EnableUser{Revision: int64Ptr(integer(uAfter["revision"])), Reason: "续期恢复启用"})
	w.Step()
	uEnabled := Views{c.Settings}.User(uid)
	if str(uEnabled["status"]) != "active" || uEnabled["expires_at"] != nil || str(uEnabled["quota_limit_bytes"]) != "10737418240" {
		t.Fatalf("expected re-enabled user with cleared expiry: %v", uEnabled)
	}
}
