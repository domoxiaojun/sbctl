CREATE TABLE IF NOT EXISTS admins (
 id TEXT PRIMARY KEY, login_name TEXT UNIQUE NOT NULL, display_name TEXT NOT NULL,
 password_hash TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE IF NOT EXISTS admin_totp (
 admin_id TEXT PRIMARY KEY REFERENCES admins(id) ON DELETE CASCADE,
 secret_ciphertext TEXT NOT NULL, recovery_hashes_json TEXT NOT NULL DEFAULT '[]',
 enabled INTEGER NOT NULL DEFAULT 0, updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions (
 token_hash TEXT PRIMARY KEY, admin_id TEXT NOT NULL REFERENCES admins(id),
 expires_at REAL NOT NULL, created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS login_failures (subject TEXT NOT NULL, attempted_at REAL NOT NULL);
CREATE INDEX IF NOT EXISTS login_failure_time ON login_failures(subject,attempted_at);
CREATE TABLE IF NOT EXISTS nodes (
 id TEXT PRIMARY KEY, name TEXT NOT NULL, region TEXT NOT NULL, location TEXT NOT NULL,
 management_address TEXT NOT NULL, public_host TEXT NOT NULL,
 public_ipv4 TEXT NOT NULL DEFAULT '', public_ipv6 TEXT NOT NULL DEFAULT '',
 subscription_address_mode TEXT NOT NULL DEFAULT 'dual_stack',
 connection_json TEXT NOT NULL, endpoints_json TEXT NOT NULL,
 template_hash TEXT NOT NULL, image_digest TEXT NOT NULL, revision INTEGER NOT NULL DEFAULT 0,
 applied_revision INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE IF NOT EXISTS groups (id TEXT PRIMARY KEY, name TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS group_nodes (
 group_id TEXT NOT NULL REFERENCES groups(id), node_id TEXT NOT NULL REFERENCES nodes(id),
 PRIMARY KEY(group_id,node_id)
);
CREATE TABLE IF NOT EXISTS users (
 id TEXT PRIMARY KEY, display_name TEXT NOT NULL, note TEXT NOT NULL, status TEXT NOT NULL,
 revision INTEGER NOT NULL, created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS grants (
 user_id TEXT NOT NULL REFERENCES users(id), group_id TEXT NOT NULL REFERENCES groups(id),
 PRIMARY KEY(user_id,group_id)
);
CREATE TABLE IF NOT EXISTS user_inbound_grants (
 user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
 inbound_id TEXT NOT NULL DEFAULT '*',
 PRIMARY KEY(user_id,node_id,inbound_id)
);
CREATE INDEX IF NOT EXISTS user_inbound_grants_node ON user_inbound_grants(node_id,inbound_id);
-- Preserve the scope of existing group and wildcard grants on discovery.
CREATE TABLE IF NOT EXISTS inbound_grant_exclusions (
 node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
 user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 inbound_id TEXT NOT NULL,
 PRIMARY KEY(node_id,user_id,inbound_id)
);
CREATE INDEX IF NOT EXISTS inbound_grant_exclusions_user ON inbound_grant_exclusions(user_id);
CREATE TABLE IF NOT EXISTS credentials (
 id TEXT PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id), node_id TEXT NOT NULL REFERENCES nodes(id),
 inbound_id TEXT NOT NULL DEFAULT '', protocol TEXT NOT NULL, generation INTEGER NOT NULL, secret_ciphertext TEXT NOT NULL,
 fingerprint TEXT NOT NULL, revoked INTEGER NOT NULL DEFAULT 0, verified_revision INTEGER,
 UNIQUE(user_id,node_id,inbound_id,generation), UNIQUE(node_id,inbound_id,fingerprint)
);
CREATE INDEX IF NOT EXISTS credentials_inbound ON credentials(node_id,inbound_id,protocol,revoked);
CREATE TABLE IF NOT EXISTS revocations (
 node_id TEXT NOT NULL REFERENCES nodes(id), fingerprint TEXT NOT NULL, credential_id TEXT NOT NULL,
 created_at TEXT NOT NULL, PRIMARY KEY(node_id,fingerprint)
);
CREATE TABLE IF NOT EXISTS subscriptions (
 user_id TEXT PRIMARY KEY REFERENCES users(id), token_hash TEXT UNIQUE NOT NULL, token_ciphertext TEXT NOT NULL,
 generation INTEGER NOT NULL, state TEXT NOT NULL, publish_revision INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS subscription_publications (
 user_id TEXT NOT NULL REFERENCES subscriptions(user_id) ON DELETE CASCADE,
 revision INTEGER NOT NULL, generation INTEGER NOT NULL, kind TEXT NOT NULL,
 published_at TEXT, entries_json TEXT NOT NULL, PRIMARY KEY(user_id,revision)
);
CREATE TABLE IF NOT EXISTS operations (
 id TEXT PRIMARY KEY, kind TEXT NOT NULL, user_id TEXT REFERENCES users(id), subject TEXT NOT NULL,
 state TEXT NOT NULL, priority INTEGER NOT NULL, created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS operation_targets (
 operation_id TEXT NOT NULL REFERENCES operations(id), node_id TEXT NOT NULL REFERENCES nodes(id),
 state TEXT NOT NULL, message TEXT NOT NULL, request_id TEXT,
 PRIMARY KEY(operation_id,node_id)
);
CREATE TABLE IF NOT EXISTS node_requests (
 id TEXT PRIMARY KEY, node_id TEXT NOT NULL REFERENCES nodes(id), revision INTEGER NOT NULL,
 payload_hash TEXT NOT NULL, payload_ciphertext TEXT NOT NULL, created_at TEXT NOT NULL,
 receipt_json TEXT, UNIQUE(node_id,revision)
);
CREATE TABLE IF NOT EXISTS outbox (
 id TEXT PRIMARY KEY, operation_id TEXT NOT NULL REFERENCES operations(id), node_id TEXT NOT NULL REFERENCES nodes(id),
 priority INTEGER NOT NULL, state TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0,
 next_attempt_at REAL NOT NULL, lease_owner TEXT, lease_until REAL NOT NULL DEFAULT 0,
 claim_generation INTEGER NOT NULL DEFAULT 0, request_id TEXT
);
CREATE INDEX IF NOT EXISTS outbox_ready ON outbox(state,priority,next_attempt_at,lease_until);
CREATE TABLE IF NOT EXISTS idempotency (
 admin_id TEXT NOT NULL, key TEXT NOT NULL, method TEXT NOT NULL, path TEXT NOT NULL,
 payload_hash TEXT NOT NULL, response_json TEXT NOT NULL, response_status INTEGER NOT NULL,
 created_at TEXT NOT NULL, PRIMARY KEY(admin_id,key)
);
CREATE TABLE IF NOT EXISTS alerts (
 id TEXT PRIMARY KEY, dedupe_key TEXT UNIQUE NOT NULL, title TEXT NOT NULL, description TEXT NOT NULL,
 severity TEXT NOT NULL, state TEXT NOT NULL, node_id TEXT, created_at TEXT NOT NULL, ack_by TEXT
);
CREATE TABLE IF NOT EXISTS audit (
 id INTEGER PRIMARY KEY, actor TEXT NOT NULL, action TEXT NOT NULL, target_id TEXT NOT NULL,
 summary TEXT NOT NULL, created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS node_management (
 node_id TEXT PRIMARY KEY REFERENCES nodes(id), version INTEGER NOT NULL DEFAULT 0,
 binding_json TEXT NOT NULL DEFAULT '{}', checked_at TEXT, check_json TEXT
);
CREATE TABLE IF NOT EXISTS node_jobs (
 id TEXT PRIMARY KEY, kind TEXT NOT NULL, node_id TEXT NOT NULL, state TEXT NOT NULL,
 input_json TEXT NOT NULL, result_json TEXT, error_code TEXT, message TEXT,
 created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
 lease_owner TEXT, lease_until REAL NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS user_management (
 user_id TEXT PRIMARY KEY REFERENCES users(id), version INTEGER NOT NULL DEFAULT 0, archived_at TEXT,
 expires_at TEXT, quota_limit_bytes TEXT NOT NULL DEFAULT '0',
 quota_reset_day INTEGER NOT NULL DEFAULT 0, quota_reset_cycle TEXT NOT NULL DEFAULT '',
 max_online_ips INTEGER NOT NULL DEFAULT 0, ip_limit_action TEXT NOT NULL DEFAULT 'alert'
);
CREATE TABLE IF NOT EXISTS user_quota_baselines (
 user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
 upload_offset TEXT NOT NULL DEFAULT '0',
 download_offset TEXT NOT NULL DEFAULT '0',
 reset_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS node_catalog (
 node_id TEXT PRIMARY KEY REFERENCES nodes(id), catalog_json TEXT NOT NULL, checked_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS inbound_retirements (
 job_id TEXT PRIMARY KEY REFERENCES node_jobs(id),
 operation_id TEXT UNIQUE NOT NULL REFERENCES operations(id),
 inbound_id TEXT NOT NULL, template_hash TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS node_config_snapshots (
 node_id TEXT PRIMARY KEY REFERENCES nodes(id), event_seq INTEGER NOT NULL,
 semantic_hash TEXT NOT NULL, runtime_epoch TEXT NOT NULL,
 config_ciphertext TEXT NOT NULL, projection_ciphertext TEXT NOT NULL,
 state TEXT NOT NULL, error_code TEXT, checked_at TEXT NOT NULL, updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS node_config_history (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
 event_seq INTEGER NOT NULL,
 semantic_hash TEXT NOT NULL,
 source TEXT NOT NULL,
 state TEXT NOT NULL,
 summary TEXT NOT NULL,
 config_json TEXT NOT NULL,
 created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS node_config_history_node ON node_config_history(node_id,id DESC);
CREATE TABLE IF NOT EXISTS agent_registrations (
 id TEXT PRIMARY KEY, node_id TEXT NOT NULL UNIQUE, code_hash TEXT NOT NULL UNIQUE,
 expires_at REAL NOT NULL, used_at TEXT, created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS agents (
 node_id TEXT PRIMARY KEY REFERENCES nodes(id), token_hash TEXT NOT NULL UNIQUE,
 public_key TEXT NOT NULL, version TEXT NOT NULL, capabilities_json TEXT NOT NULL DEFAULT '{}',
 last_seen TEXT NOT NULL, state TEXT NOT NULL DEFAULT 'online'
);
CREATE TABLE IF NOT EXISTS agent_commands (
 id TEXT PRIMARY KEY, node_id TEXT NOT NULL REFERENCES nodes(id), action TEXT NOT NULL,
 body_ciphertext TEXT NOT NULL, state TEXT NOT NULL DEFAULT 'queued', response_ciphertext TEXT,
 error_code TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
 lease_until REAL NOT NULL DEFAULT 0, expires_at REAL NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS agent_commands_ready ON agent_commands(node_id,state,created_at);
CREATE TABLE IF NOT EXISTS node_billing (
 node_id TEXT PRIMARY KEY REFERENCES nodes(id), quota_bytes INTEGER NOT NULL DEFAULT 0,
 reset_day INTEGER NOT NULL DEFAULT 1, accounting_mode TEXT NOT NULL DEFAULT 'both',
 warn_percent INTEGER NOT NULL DEFAULT 80, source TEXT NOT NULL DEFAULT 'inbounds',
 cycle_timezone TEXT NOT NULL DEFAULT 'Asia/Singapore', auto_drain_percent INTEGER NOT NULL DEFAULT 0,
 auto_drained INTEGER NOT NULL DEFAULT 0,
 monthly_cost REAL NOT NULL DEFAULT 0, currency TEXT NOT NULL DEFAULT 'USD',
 billing_cycle TEXT NOT NULL DEFAULT 'monthly', renew_at TEXT NOT NULL DEFAULT '',
 auto_renew INTEGER NOT NULL DEFAULT 0, renew_remind_days INTEGER NOT NULL DEFAULT 7,
 updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS node_subscription_routes (
 node_id TEXT NOT NULL REFERENCES nodes(id),
 inbound_id TEXT NOT NULL DEFAULT '*',
 route_label TEXT NOT NULL DEFAULT '',
 server_override TEXT NOT NULL DEFAULT '',
 port_override INTEGER NOT NULL DEFAULT 0,
 updated_at TEXT NOT NULL,
 PRIMARY KEY(node_id,inbound_id)
);
CREATE INDEX IF NOT EXISTS node_subscription_routes_node ON node_subscription_routes(node_id);

-- Each alert transition and its notification are committed by the same writer.
CREATE TABLE IF NOT EXISTS alert_webhook_incidents (
 alert_id TEXT PRIMARY KEY, started_at INTEGER NOT NULL DEFAULT (unixepoch())
);
CREATE TABLE IF NOT EXISTS alert_webhook_events (
 seq INTEGER PRIMARY KEY, event_id TEXT UNIQUE NOT NULL DEFAULT (lower(hex(randomblob(16)))),
 alert_id TEXT NOT NULL, category TEXT NOT NULL, node_id TEXT, severity TEXT NOT NULL,
 state TEXT NOT NULL, started_at INTEGER NOT NULL, occurred_at INTEGER NOT NULL DEFAULT (unixepoch()),
 attempts INTEGER NOT NULL DEFAULT 0, available_at INTEGER NOT NULL DEFAULT 0, lease TEXT NOT NULL DEFAULT '', last_error TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS alert_webhook_order ON alert_webhook_events(alert_id,seq);
CREATE VIEW IF NOT EXISTS alert_webhook_current AS
 SELECT a.id AS alert_id, substr(a.dedupe_key,1,instr(a.dedupe_key,':')-1) AS category,
        a.node_id,a.severity,CASE WHEN a.state='resolved' THEN 'resolved' ELSE 'open' END AS state,i.started_at
 FROM alerts a JOIN alert_webhook_incidents i ON i.alert_id=a.id;
CREATE TRIGGER IF NOT EXISTS alert_webhook_new AFTER INSERT ON alerts
 WHEN NEW.state='open' AND EXISTS(SELECT 1 FROM meta WHERE key='alert-webhook-route')
 BEGIN
  INSERT INTO alert_webhook_incidents(alert_id) VALUES(NEW.id);
  INSERT INTO alert_webhook_events(alert_id,category,node_id,severity,state,started_at)
   SELECT * FROM alert_webhook_current WHERE alert_id=NEW.id;
 END;
CREATE TRIGGER IF NOT EXISTS alert_webhook_changed AFTER UPDATE OF state,severity ON alerts
 WHEN ((OLD.state='resolved' AND NEW.state='open') OR (OLD.state<>'resolved' AND NEW.state='resolved') OR (NEW.state='open' AND OLD.severity<>NEW.severity))
 AND EXISTS(SELECT 1 FROM meta WHERE key='alert-webhook-route')
 BEGIN
  INSERT INTO alert_webhook_incidents(alert_id) SELECT NEW.id WHERE NOT EXISTS(SELECT 1 FROM alert_webhook_incidents WHERE alert_id=NEW.id);
  INSERT INTO alert_webhook_events(alert_id,category,node_id,severity,state,started_at)
   SELECT * FROM alert_webhook_current WHERE alert_id=NEW.id;
  DELETE FROM alert_webhook_incidents WHERE alert_id=NEW.id AND NEW.state='resolved';
 END;

-- Record when a subscription enters its current unresolved publication or
-- withdrawal state. Never backdate pending work left by an older controller.
CREATE TABLE IF NOT EXISTS subscription_pending_since (
 user_id TEXT PRIMARY KEY REFERENCES subscriptions(user_id) ON DELETE CASCADE,
 since_at TEXT NOT NULL
);
CREATE TRIGGER IF NOT EXISTS subscription_pending_on_insert
AFTER INSERT ON subscriptions WHEN NEW.state IN ('pending','revoke_pending')
BEGIN
 INSERT INTO subscription_pending_since(user_id,since_at)
 VALUES(NEW.user_id,strftime('%Y-%m-%dT%H:%M:%fZ','now'));
END;
CREATE TRIGGER IF NOT EXISTS subscription_pending_on_transition
AFTER UPDATE OF state ON subscriptions WHEN OLD.state<>NEW.state AND (OLD.state IN ('pending','revoke_pending') OR NEW.state IN ('pending','revoke_pending'))
BEGIN
 DELETE FROM subscription_pending_since WHERE user_id=NEW.user_id;
 INSERT INTO subscription_pending_since(user_id,since_at)
 SELECT NEW.user_id,strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE NEW.state IN ('pending','revoke_pending');
END;
CREATE INDEX IF NOT EXISTS subscriptions_by_state ON subscriptions(state,user_id);
CREATE INDEX IF NOT EXISTS outbox_unfinished ON outbox(operation_id,node_id) WHERE state<>'done';
CREATE INDEX IF NOT EXISTS outbox_node_lease ON outbox(node_id,lease_until) WHERE lease_until>0;
CREATE INDEX IF NOT EXISTS node_jobs_unfinished ON node_jobs(created_at) WHERE state IN ('queued','running');
CREATE INDEX IF NOT EXISTS node_jobs_node_running ON node_jobs(node_id,state,lease_until) WHERE state='running';
CREATE INDEX IF NOT EXISTS node_jobs_node_created ON node_jobs(node_id,created_at DESC,id DESC);
CREATE INDEX IF NOT EXISTS agent_commands_done_upd ON agent_commands(updated_at) WHERE state IN ('done','completed','failed','expired');
CREATE INDEX IF NOT EXISTS idempotency_created ON idempotency(created_at);
CREATE INDEX IF NOT EXISTS login_failures_time ON login_failures(attempted_at);
CREATE INDEX IF NOT EXISTS operations_created ON operations(created_at DESC);
CREATE INDEX IF NOT EXISTS operations_active ON operations(state) WHERE state NOT IN ('completed','failed','superseded');
CREATE INDEX IF NOT EXISTS alerts_state_created ON alerts(state,created_at DESC);
CREATE INDEX IF NOT EXISTS audit_target_id ON audit(target_id,id DESC);

CREATE TABLE IF NOT EXISTS node_probe_history (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
 status TEXT NOT NULL,
 min_latency_ms INTEGER,
 reachable_count INTEGER NOT NULL DEFAULT 0,
 total_tcp_count INTEGER NOT NULL DEFAULT 0,
 checked_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS node_probe_history_node ON node_probe_history(node_id,id DESC);

CREATE TABLE IF NOT EXISTS external_outbounds (
 id TEXT PRIMARY KEY,
 name TEXT NOT NULL,
 tag TEXT NOT NULL UNIQUE,
 protocol TEXT NOT NULL,
 server TEXT NOT NULL,
 port INTEGER NOT NULL,
 outbound_ciphertext TEXT NOT NULL,
 remark TEXT NOT NULL DEFAULT '',
 last_probe_status TEXT NOT NULL DEFAULT '',
 last_probe_latency_ms INTEGER,
 last_probe_error TEXT NOT NULL DEFAULT '',
 last_probe_at TEXT,
 created_at TEXT NOT NULL,
 updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS external_outbounds_created ON external_outbounds(created_at DESC, id DESC);
