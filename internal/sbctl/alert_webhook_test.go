package sbctl

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAlertWebhookPersistsTransitionsAndOrderedRetries(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	received := make(chan M, 8)
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		event := object(raw)
		if r.Method != "POST" || r.Header.Get("Idempotency-Key") != event["event_id"] || strings.Contains(string(raw), "private-test") || len(event) != 7 {
			t.Errorf("unexpected notification fields: %v", event)
		}
		received <- event
		if calls.Add(1) == 1 {
			<-r.Context().Done()
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	c.Settings.AlertWebhookURL = server.URL
	hook := newAlertWebhook(c.Settings)
	hook.client.Transport = server.Client().Transport
	hook.client.Timeout = 300 * time.Millisecond
	const key = "billing:private-test"
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		alert(d, key, "private-test title", "private-test description", "medium", "node_hk")
		if d.Value("SELECT count(*) FROM alert_webhook_events") != int64(0) {
			t.Fatal("default persisted notifications")
		}
	})
	hook.configure()
	hook.configure()
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		alert(d, key, "different private-test", "private-test", "medium", "node_hk")
		d.Exec("UPDATE alerts SET state='acknowledged' WHERE dedupe_key=?", key)
		alert(d, key, "private-test", "private-test", "high", "node_hk")
		d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", key)
		d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", key)
		if d.Value("SELECT count(*) FROM alert_webhook_events") != int64(3) {
			t.Fatal("expected initial, severity change and recovery")
		}
	})
	if !hook.step(t.Context()) || hook.step(t.Context()) {
		t.Fatal("later events advanced while first delivery was pending")
	}
	first := <-received
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		row := d.One("SELECT * FROM alert_webhook_events WHERE event_id=?", first["event_id"])
		if row["attempts"] != int64(1) || row["last_error"] != "DELIVERY_FAILED" || integer(row["available_at"]) <= time.Now().Unix() {
			t.Fatalf("timeout was not rescheduled: %v", row)
		}
		d.Exec("UPDATE alert_webhook_events SET available_at=0 WHERE event_id=?", first["event_id"])
	})
	// Another delivery worker reopens the same durable queue after restart.
	other := newAlertWebhook(c.Settings)
	other.client.Transport = server.Client().Transport
	other.configure()
	for i := 0; i < 3; i++ {
		if !other.step(t.Context()) {
			t.Fatal("missing pending delivery", i)
		}
	}
	retry, escalation, recovery := <-received, <-received, <-received
	if string(canonical(first)) != string(canonical(retry)) || escalation["severity"] != "high" || escalation["state"] != "open" || recovery["state"] != "resolved" || recovery["event_id"] == first["event_id"] || recovery["type"] != "billing" || recovery["node_id"] != "node_hk" {
		t.Fatalf("invalid retry or transitions: %v %v %v", retry, escalation, recovery)
	}
	if other.step(t.Context()) {
		t.Fatal("delivered queue was not drained")
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) { alert(d, key, "reopened", "private-test", "high", "node_hk") })
	off := c.Settings
	off.AlertWebhookURL = ""
	newAlertWebhook(off).configure()
	if other.step(t.Context()) {
		t.Fatal("old destination drained disabled notifications")
	}
}

func TestSlowAlertWebhookDoesNotHoldRevocations(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	arrived, release := make(chan struct{}, 1), make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case arrived <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	c.Settings.AlertWebhookURL = srv.URL
	h := newAlertWebhook(c.Settings)
	h.client.Transport = srv.Client().Transport
	h.client.Timeout = 30 * time.Second
	tr := newGatedTransport()
	w := NewWorker(c, tr)
	c.CreateUser("admin", "webhook-setup-user-001", CreateUser{DisplayName: "test", GroupIDs: []string{"grp_hk"}}, nil)
	w.Step()
	w.Reconcile()
	user := Views{c.Settings}.Users()[0]
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); w.run(ctx, 2, h) }()
	defer func() { close(release); cancel(); <-done }()
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("notification never reached local receiver")
	}
	revision := integer(user["revision"])
	op := c.DisableUser("admin", "webhook-disable-user-001", str(user["id"]), DisableUser{&revision, "test"})
	waitFor(t, "revocation while the webhook is blocked", func() bool { return operationState(c, str(op["operation_id"])) == "completed" })
}
