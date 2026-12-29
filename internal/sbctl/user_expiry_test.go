package sbctl

import (
	"github.com/pelletier/go-toml/v2"

	"path/filepath"
	"testing"
)

func TestExpiredWorkerCannotAllocateRequest(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	c.CreateUser("admin", "expired-worker-create", CreateUser{DisplayName: "测试", GroupIDs: []string{"grp_hk"}}, nil)
	old := NewWorker(c, &fakeTransport{})
	task := old.Claim()
	transaction(c.Settings.ControlDB, true, func(d *DB) { d.Exec("UPDATE outbox SET lease_until=0 WHERE id=?", task["id"]) })
	expectFault(t, "OUTBOX_LEASE_LOST", func() { old.Request(task) })
	fresh := NewWorker(c, &fakeTransport{})
	claimed := fresh.Claim()
	expectFault(t, "OUTBOX_LEASE_LOST", func() { old.Request(task) })
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if integer(d.Value("SELECT revision FROM nodes WHERE id='node_hk'")) != 0 || integer(d.Value("SELECT count(*) FROM node_requests")) != 0 {
			t.Fatal("stale worker allocated a revision")
		}
	})
	fresh.Request(claimed)
}

func TestMixedSupersededTargetsAreTerminal(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	id, disabled := disabledUser(t, c, NewWorker(c, &fakeTransport{}))
	rev := int64(2)
	c.EnableUser("admin", "mixed-enable-request", id, EnableUser{&rev, "恢复"})
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		// Reuse an existing target with two terminal states from different nodes.
		d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,connection_json,endpoints_json,template_hash,image_digest,revision,applied_revision,created_at,enabled) SELECT 'node_other',name,region,location,management_address,public_host,connection_json,endpoints_json,template_hash,image_digest,revision,applied_revision,created_at,enabled FROM nodes WHERE id='node_hk'")
		d.Exec("UPDATE operation_targets SET state='verified' WHERE operation_id=?", disabled["operation_id"])
		d.Exec("INSERT INTO operation_targets VALUES (?, 'node_other','superseded','已由后续变更替代',NULL)", disabled["operation_id"])
	})
	NewWorker(c, &fakeTransport{}).Reconcile()
	if one(Views{c.Settings}.Operations(), str(disabled["operation_id"]))["state"] != "superseded" {
		t.Fatal("mixed terminal targets stayed pending")
	}
}

func TestEnableUsesCurrentGroupsAndRetainsHistoricalUsage(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	w := NewWorker(c, &fakeTransport{})
	id, _ := disabledUser(t, c, w)
	w.Step()
	atomicWrite(c.Settings.TrafficSnapshot, canonical(M{"nodes": M{"node_hk": M{"snapshot": M{"started_at": now(), "sampled_at": now()}, "synced_at": now()}}}), 0644)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,connection_json,endpoints_json,template_hash,image_digest,revision,applied_revision,created_at,enabled) SELECT 'node_new',name,region,location,management_address,public_host,connection_json,endpoints_json,template_hash,image_digest,0,0,created_at,enabled FROM nodes WHERE id='node_hk'")
		d.Exec("DELETE FROM group_nodes WHERE group_id='grp_hk'")
		d.Exec("INSERT INTO group_nodes VALUES ('grp_hk','node_new')")
	})
	markTestEndpointsVerified(c)
	rev := int64(2)
	enabled := c.EnableUser("admin", "current-group-enable", id, EnableUser{&rev, "恢复"})
	v := Views{c.Settings}
	u, sub := v.Users()[0], v.Subscription(id)
	op := one(v.Operations(), str(enabled["operation_id"]))
	ts := array(op["targets"])
	if len(ts) != 1 || mapping(ts[0])["node_id"] != "node_new" || integer(u["node_count"]) != 1 || integer(sub["total_nodes"]) != 1 {
		t.Fatal("authorization still counts removed historical nodes")
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if integer(d.Value("SELECT count(*) FROM credentials WHERE node_id='node_hk' AND revoked=0")) != 0 {
			t.Fatal("removed node received new access")
		}
	})
}

func TestEnableCLIUsesSharedIdempotentDomain(t *testing.T) {
	c := testControl(t)
	id, _ := disabledUser(t, c, NewWorker(c, &fakeTransport{}))
	config := filepath.Join(t.TempDir(), "server.toml")
	body, err := toml.Marshal(c.Settings)
	if err != nil {
		t.Fatal(err)
	}
	atomicWrite(config, body, 0600)
	t.Setenv("SBCTL_CONFIG", config)
	args := []string{"enable-user", id, "2", "恢复", "cli-enable-request"}
	if ControllerMain(args) != 0 || ControllerMain(args) != 0 {
		t.Fatal("CLI enable or retry failed")
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if integer(d.Value("SELECT count(*) FROM operations WHERE kind='enable_user'")) != 1 || integer(d.Value("SELECT count(*) FROM credentials WHERE revoked=0")) != 2 {
			t.Fatal("CLI created duplicate credentials")
		}
	})
}
