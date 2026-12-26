package sbctl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSubscriptionPublicationsTrackDeliveredEntries(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	c.CreateUser("admin", "history-create-user1", CreateUser{DisplayName: "版本验收", GroupIDs: []string{"grp_hk"}}, nil)
	id := str(Views{c.Settings}.Users()[0]["id"])
	latest := func() M { return c.SubscriptionPublications(id, 0) }
	if r := latest(); integer(r["latest_revision"]) != 0 || len(r["pending"].([]M)) != 2 {
		t.Fatal("unverified entries reported as published")
	}
	verify := func(protocol string) {
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			d.Exec("UPDATE credentials SET verified_revision=1 WHERE user_id=? AND protocol=?", id, protocol)
		})
		c.RefreshSubscription(id)
	}
	verify("anytls")
	first := latest()
	entries := mapping(first["version"])["entries"].([]M)
	pending := first["pending"].([]M)
	if integer(first["live_revision"]) != 1 || len(entries) != 1 || entries[0]["protocol"] != "anytls" || len(pending) != 1 || pending[0]["protocol"] != "tuic" || pending[0]["reason"] != "awaiting_verification" {
		t.Fatalf("partial release not distinguished: %v", first)
	}
	link := str(c.SubscriptionLink("admin", "history-reveal-link1", id)["url"])
	token := strings.Split(link, "/")[4]
	profile := string(c.Public.Read(token, "surge.conf"))
	if !strings.Contains(profile, str(entries[0]["client_name"])+" = anytls") || strings.Contains(profile, "tuic-v5") {
		t.Fatal("history and delivered profile disagree")
	}
	verify("tuic")
	c.RefreshSubscription(id)
	second := latest()
	diff := mapping(second["diff"])
	if integer(second["live_revision"]) != 2 || len(diff["added"].([]M)) != 1 || diff["added"].([]M)[0]["protocol"] != "tuic" || len(second["pending"].([]M)) != 0 {
		t.Fatal("retry or added diff is incorrect")
	}
	userRev, generation := int64(1), int64(1)
	c.ResetSubscription("admin", "history-reset-link01", id, ResetSubscription{&userRev, &generation, "重置交付"})
	if r := latest(); integer(r["live_revision"]) != 3 || integer(r["latest_revision"]) != 3 || integer(mapping(r["version"])["generation"]) != 2 {
		t.Fatal("reset did not publish exactly one new revision for the new token")
	}
	c.RefreshSubscription(id)
	diff = mapping(latest()["diff"])
	if diff["link_reset"] != true || len(diff["changed"].([]M))+len(diff["added"].([]M))+len(diff["removed"].([]M)) != 0 {
		t.Fatal("link reset changed endpoint history")
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		eps := decodeEndpoints(d.Value("SELECT endpoints_json FROM nodes WHERE id='node_hk'"))
		for i := range eps {
			if eps[i].Protocol == "anytls" {
				eps[i].Port = 8443
			}
		}
		d.Exec("UPDATE nodes SET endpoints_json=? WHERE id='node_hk'", string(canonical(eps)))
		d.Exec("UPDATE credentials SET revoked=1 WHERE user_id=? AND protocol='tuic'", id)
	})
	stale := latest()
	if len(stale["pending"].([]M)) != 2 || mapping(stale["version"])["revision"] != int64(3) {
		t.Fatal("current intent replaced confirmed history")
	}
	c.RefreshSubscription(id)
	fourth := latest()
	diff = mapping(fourth["diff"])
	changes := diff["changed"].([]M)
	if len(changes) != 1 || integer(mapping(changes[0]["after"])["port"]) != 8443 || len(diff["removed"].([]M)) != 1 || diff["removed"].([]M)[0]["protocol"] != "tuic" {
		t.Fatal("missing field change or removal")
	}
	body := string(canonical(fourth))
	for _, secret := range []string{token, "password", "uuid", "fingerprint", "token_hash", "secret_ciphertext"} {
		if strings.Contains(body, secret) {
			t.Fatal("sensitive material in publication history")
		}
	}
	if old := c.SubscriptionPublications(id, 1); digest(old["version"]) != digest(first["version"]) || integer(old["next_revision"]) != 2 {
		t.Fatal("historical snapshot changed")
	}
	c.DisableUser("admin", "history-disable-user", id, DisableUser{&userRev, "停用"})
	c.RevokeSubscription(id)
	last := latest()
	if last["live_revision"] != nil || integer(last["latest_revision"]) != 5 || mapping(last["version"])["kind"] != "withdrawn" || len(mapping(last["diff"])["removed"].([]M)) != 1 {
		t.Fatal("last removal not recorded exactly once")
	}
	c.CreateUser("admin", "history-create-user2", CreateUser{DisplayName: "第二位", GroupIDs: []string{"grp_hk"}}, nil)
	var other string
	transaction(c.Settings.ControlDB, false, func(d *DB) { other = str(d.Value("SELECT id FROM users WHERE id<>?", id)) })
	expectFault(t, "NOT_FOUND", func() { c.SubscriptionPublications(other, 1) })
}

func TestSubscriptionPublicationsUpgradeAndFailure(t *testing.T) {
	t.Parallel()
	c, w, _, id := grantControl(t)
	transaction(c.Settings.ControlDB, true, func(d *DB) { d.Exec("DROP TABLE subscription_publications") })
	c.Initialize()
	unknown := c.SubscriptionPublications(id, 0)
	if integer(unknown["live_revision"]) != 1 || len(mapping(unknown["version"])) != 0 || (Views{c.Settings}).Subscription(id)["published_nodes_known"] != false {
		t.Fatal("fabricated pre-upgrade history")
	}
	w.Reconcile()
	baseline := mapping(c.SubscriptionPublications(id, 0)["version"])
	if integer(baseline["revision"]) != 1 || baseline["published_at"] != nil || len(baseline["entries"].([]M)) != 2 {
		t.Fatal("missing verified legacy baseline")
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) { d.Exec("UPDATE credentials SET revoked=1 WHERE user_id=? AND protocol='tuic'", id) })
	// Block only the new revision. The previous public index and profiles remain readable.
	var key string
	transaction(c.Settings.ControlDB, false, func(d *DB) { key = str(d.Value("SELECT token_hash FROM subscriptions WHERE user_id=?", id)) })
	target := filepath.Join(c.Public.Root, "data", key, "2")
	check(os.WriteFile(target, []byte("block"), 0600))
	w.Reconcile()
	failed := c.SubscriptionPublications(id, 0)
	p := failed["pending"].([]M)
	if integer(failed["live_revision"]) != 1 || integer(failed["latest_revision"]) != 1 || len(p) != 1 || p[0]["reason"] != "awaiting_removal" {
		t.Fatal("failed write replaced journal or public revision")
	}
	check(os.Remove(target))
	w.Reconcile()
	w.Reconcile()
	if r := c.SubscriptionPublications(id, 0); integer(r["live_revision"]) != 2 || len(mapping(r["diff"])["removed"].([]M)) != 1 {
		t.Fatal("retry did not record exactly one revision")
	}
	index := filepath.Join(c.Public.Root, "index.json")
	check(os.Rename(index, index+".old"))
	check(os.Mkdir(index, 0700))
	r := c.SubscriptionPublications(id, 1)
	if r["index_known"] != false || mapping(r["version"])["revision"] != int64(1) {
		t.Fatal("unreadable live index hid committed history")
	}
}

func TestLegacyPublicationMismatchStartsNewHistory(t *testing.T) {
	t.Parallel()
	c, w, _, id := grantControl(t)
	var key string
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("DELETE FROM subscription_publications WHERE user_id=?", id)
		key = str(d.Value("SELECT token_hash FROM subscriptions WHERE user_id=?", id))
	})
	c.Public.Publish(key, 1, map[string]string{"surge.conf": "old", "mihomo.yaml": "old"})
	w.Reconcile()
	r := c.SubscriptionPublications(id, 0)
	if integer(r["live_revision"]) != 2 || mapping(r["version"])["published_at"] == nil || r["diff"] != nil || r["previous_revision"] != nil {
		t.Fatal("mismatched legacy files were presented as a known previous version")
	}
}
