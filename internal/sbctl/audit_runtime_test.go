package sbctl

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestServingGracefulShutdownCancelsLiveSSE(t *testing.T) {
	c := testControl(t)
	CreateAdmin(c.Settings, "admin", "管理员", "AuditSsePass!2026")
	tok, _ := Login(c.Settings, "admin", "AuditSsePass!2026", "test")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		serving(ctx, addr, API(c))
	}()

	var resp *http.Response
	client := &http.Client{}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		req, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/api/v1/traffic/live/stream", nil)
		req.AddCookie(&http.Cookie{Name: CookieName, Value: tok})
		resp, err = client.Do(req)
		if err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("failed to connect to SSE endpoint: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected SSE response status=%d type=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("serving did not shut down within 2s with live SSE connection open")
	}
}

func TestAlertWebhookDeliversUserQuotaCategory(t *testing.T) {
	t.Parallel()
	var received M
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body M
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(400)
			return
		}
		mu.Lock()
		received = body
		mu.Unlock()
		w.WriteHeader(200)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	c := testControl(t)
	c.Settings.AlertWebhookURL = srv.URL
	c.Settings.AlertWebhookFormat = "json"
	hook := newAlertWebhook(c.Settings)
	hook.client.Transport = srv.Client().Transport
	hook.configure()

	transaction(c.Settings.ControlDB, true, func(d *DB) {
		alert(d, "user-quota:usr_test", "用户流量配额已用尽", "detail", "high", "")
	})
	if !hook.step(context.Background()) {
		t.Fatal("expected webhook step to deliver user-quota event")
	}
	mu.Lock()
	gotType := str(received["type"])
	mu.Unlock()
	if gotType != "user-quota" {
		t.Fatalf("expected webhook type 'user-quota', got %q (%#v)", gotType, received)
	}
}

func TestRetryNodeJobIdempotencyAndStateCheck(t *testing.T) {
	c := testControl(t)
	CreateAdmin(c.Settings, "admin", "管理员", "RetryJobPass!2026")
	h := API(c)

	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/session", strings.NewReader(`{"login_name":"admin","password":"RetryJobPass!2026"}`))
	loginReq.Header.Set("Origin", "https://admin.test")
	loginReq.Header.Set("Content-Type", "application/json")
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != 200 {
		t.Fatalf("login failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	var sessionBody M
	_ = json.Unmarshal(loginRec.Body.Bytes(), &sessionBody)
	csrf := str(sessionBody["csrf_token"])
	var sessionCookie *http.Cookie
	for _, ck := range loginRec.Result().Cookies() {
		if ck.Name == CookieName {
			sessionCookie = ck
			break
		}
	}
	if sessionCookie == nil || csrf == "" {
		t.Fatal("missing session cookie or CSRF token")
	}

	ts := now()
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("INSERT INTO node_jobs(id,kind,node_id,state,input_json,created_at,updated_at) VALUES ('njob_done','check','node_hk','completed','{}',?,?)", ts, ts)
		d.Exec("INSERT INTO node_jobs(id,kind,node_id,state,error_code,message,input_json,created_at,updated_at) VALUES ('njob_fail','check','node_hk','failed','ERR','failed','{}',?,?)", ts, ts)
	})

	callRetry := func(jobID, idemKey string) (int, M) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/node-jobs/"+jobID+"/retry", nil)
		req.Header.Set("Origin", "https://admin.test")
		req.Header.Set("X-CSRF-Token", csrf)
		if idemKey != "" {
			req.Header.Set("Idempotency-Key", idemKey)
		}
		req.AddCookie(sessionCookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var out M
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	if st, body := callRetry("njob_fail", ""); st != 400 || str(body["code"]) != "KEY_REQUIRED" {
		t.Fatalf("expected 400 KEY_REQUIRED, got %d %#v", st, body)
	}
	if st, body := callRetry("njob_done", "retry-done-000001"); st != 409 || str(body["code"]) != "JOB_NOT_FAILED" {
		t.Fatalf("expected 409 JOB_NOT_FAILED for completed job, got %d %#v", st, body)
	}
	if st, body := callRetry("njob_fail", "retry-idemp-key-01"); st != 202 || str(body["job_id"]) != "njob_fail" {
		t.Fatalf("expected 202 for failed job retry, got %d %#v", st, body)
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if str(d.Value("SELECT state FROM node_jobs WHERE id='njob_fail'")) != "queued" {
			t.Fatal("expected njob_fail state to become queued")
		}
	})
	if st, body := callRetry("njob_fail", "retry-idemp-key-01"); st != 202 || str(body["job_id"]) != "njob_fail" {
		t.Fatalf("expected idempotent 202 replay even after queued transition, got %d %#v", st, body)
	}
	if st, body := callRetry("njob_fail", "retry-idemp-key-02"); st != 409 || str(body["code"]) != "JOB_NOT_FAILED" {
		t.Fatalf("expected new key on non-failed job to return 409 JOB_NOT_FAILED, got %d %#v", st, body)
	}
}

func TestPublicStorePeriodicAccessPrune(t *testing.T) {
	dir := t.TempDir()
	store := PublicStore{Root: filepath.Join(dir, "subscriptions"), AccessDir: filepath.Join(dir, "access")}
	tok := strings.Repeat("a", 48)
	key := hash([]byte(tok))
	store.Publish(key, 1, map[string]string{
		"surge.conf":  "surge-body",
		"mihomo.yaml": "proxies: []",
	})

	orphan1 := filepath.Join(store.AccessDir, hash([]byte("orphan-1"))+".jsonl")
	if err := os.MkdirAll(store.AccessDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(orphan1, []byte("{}\n"), 0644); err != nil {
		t.Fatal(err)
	}

	store.RecordAccess(tok, "1.1.1.1", "ua", "sing-box.json", "ok")
	if exists(orphan1) {
		t.Fatal("expected orphan1 to be pruned on initial access log creation")
	}

	orphan2 := filepath.Join(store.AccessDir, hash([]byte("orphan-2"))+".jsonl")
	if err := os.WriteFile(orphan2, []byte("{}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	accessPruneMu.Lock()
	accessPruneAt[store.accessDir()] = time.Now().Add(-11 * time.Minute)
	accessPruneMu.Unlock()

	store.RecordAccess(tok, "2.2.2.2", "ua", "sing-box.json", "ok")
	if exists(orphan2) {
		t.Fatal("expected orphan2 to be pruned periodically when accessPruneInterval elapsed")
	}
}

func TestPooledDBConcurrentEvictionSafety(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	n := maxPooledDatabases + 4
	paths := make([]string, n)
	for i := range paths {
		p := filepath.Join(dir, fmt.Sprintf("ctrl-%d.db", i))
		initialize(p, "control")
		paths[i] = p
	}

	var wg sync.WaitGroup
	for g := range 6 {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for step := range 24 {
				p := paths[(workerID*7+step)%len(paths)]
				if step%4 == 0 {
					transaction(p, true, func(d *DB) {
						putMeta(d, fmt.Sprintf("k-%d", workerID), fmt.Sprint(step))
					})
				} else {
					transaction(p, false, func(d *DB) {
						_ = d.Value("SELECT value FROM meta WHERE key='schema_version'")
					})
				}
				if step%9 == 0 {
					invalidatePooledDB(p)
				}
			}
		}(g)
	}
	wg.Wait()
}
