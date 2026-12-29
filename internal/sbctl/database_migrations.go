package sbctl

import (
	"strings"
)

type schemaMigration struct {
	metaKey string
	apply   func(*DB)
}

var schemaMigrations = map[string][]schemaMigration{
	"control": {
		{
			metaKey: "migration:agent-commands-expires-at",
			apply: func(d *DB) {
				if d.Value("SELECT 1 FROM pragma_table_info('agent_commands') WHERE name='expires_at'") == nil {
					d.Exec("ALTER TABLE agent_commands ADD COLUMN expires_at REAL NOT NULL DEFAULT 0")
				}
			},
		},
		{
			metaKey: "migration:phase3-phase4-schema",
			apply: func(d *DB) {
				if d.Value("SELECT 1 FROM pragma_table_info('user_management') WHERE name='expires_at'") == nil {
					d.Exec("ALTER TABLE user_management ADD COLUMN expires_at TEXT")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('user_management') WHERE name='quota_limit_bytes'") == nil {
					d.Exec("ALTER TABLE user_management ADD COLUMN quota_limit_bytes TEXT NOT NULL DEFAULT '0'")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('node_billing') WHERE name='source'") == nil {
					d.Exec("ALTER TABLE node_billing ADD COLUMN source TEXT NOT NULL DEFAULT 'inbounds'")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('node_billing') WHERE name='cycle_timezone'") == nil {
					d.Exec("ALTER TABLE node_billing ADD COLUMN cycle_timezone TEXT NOT NULL DEFAULT 'Asia/Singapore'")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('node_billing') WHERE name='auto_drain_percent'") == nil {
					d.Exec("ALTER TABLE node_billing ADD COLUMN auto_drain_percent INTEGER NOT NULL DEFAULT 0")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('node_billing') WHERE name='auto_drained'") == nil {
					d.Exec("ALTER TABLE node_billing ADD COLUMN auto_drained INTEGER NOT NULL DEFAULT 0")
				}
			},
		},
		{
			metaKey: "migration:user-quota-baselines",
			apply: func(d *DB) {
				d.Exec(`CREATE TABLE IF NOT EXISTS user_quota_baselines (
 user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
 upload_offset TEXT NOT NULL DEFAULT '0',
 download_offset TEXT NOT NULL DEFAULT '0',
 reset_at TEXT NOT NULL
)`)
			},
		},
		{
			metaKey: "migration:admin-totp",
			apply: func(d *DB) {
				d.Exec(`CREATE TABLE IF NOT EXISTS admin_totp (
 admin_id TEXT PRIMARY KEY REFERENCES admins(id) ON DELETE CASCADE,
 secret_ciphertext TEXT NOT NULL, recovery_hashes_json TEXT NOT NULL DEFAULT '[]',
 enabled INTEGER NOT NULL DEFAULT 0, updated_at TEXT NOT NULL
)`)
			},
		},
		{
			metaKey: "migration:node-subscription-addresses",
			apply: func(d *DB) {
				if d.Value("SELECT 1 FROM pragma_table_info('nodes') WHERE name='public_ipv4'") == nil {
					d.Exec("ALTER TABLE nodes ADD COLUMN public_ipv4 TEXT NOT NULL DEFAULT ''")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('nodes') WHERE name='public_ipv6'") == nil {
					d.Exec("ALTER TABLE nodes ADD COLUMN public_ipv6 TEXT NOT NULL DEFAULT ''")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('nodes') WHERE name='subscription_address_mode'") == nil {
					d.Exec("ALTER TABLE nodes ADD COLUMN subscription_address_mode TEXT NOT NULL DEFAULT 'dual_stack'")
				}
			},
		},
		{
			metaKey: "migration:user-quota-reset",
			apply: func(d *DB) {
				if d.Value("SELECT 1 FROM pragma_table_info('user_management') WHERE name='quota_reset_day'") == nil {
					d.Exec("ALTER TABLE user_management ADD COLUMN quota_reset_day INTEGER NOT NULL DEFAULT 0")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('user_management') WHERE name='quota_reset_cycle'") == nil {
					d.Exec("ALTER TABLE user_management ADD COLUMN quota_reset_cycle TEXT NOT NULL DEFAULT ''")
				}
			},
		},
		{
			metaKey: "migration:user-inbound-grants",
			apply: func(d *DB) {
				d.Exec(`CREATE TABLE IF NOT EXISTS user_inbound_grants (
 user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
 inbound_id TEXT NOT NULL DEFAULT '*',
 PRIMARY KEY(user_id,node_id,inbound_id)
)`)
				d.Exec("CREATE INDEX IF NOT EXISTS user_inbound_grants_node ON user_inbound_grants(node_id,inbound_id)")
			},
		},
		{
			metaKey: "migration:node-config-history",
			apply: func(d *DB) {
				d.Exec(`CREATE TABLE IF NOT EXISTS node_config_history (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
 event_seq INTEGER NOT NULL,
 semantic_hash TEXT NOT NULL,
 source TEXT NOT NULL,
 state TEXT NOT NULL,
 summary TEXT NOT NULL,
 config_json TEXT NOT NULL,
 created_at TEXT NOT NULL
)`)
				d.Exec("CREATE INDEX IF NOT EXISTS node_config_history_node ON node_config_history(node_id,id DESC)")
			},
		},
		{
			metaKey: "migration:node-probe-history",
			apply: func(d *DB) {
				d.Exec(`CREATE TABLE IF NOT EXISTS node_probe_history (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
 status TEXT NOT NULL,
 min_latency_ms INTEGER,
 reachable_count INTEGER NOT NULL DEFAULT 0,
 total_tcp_count INTEGER NOT NULL DEFAULT 0,
 checked_at TEXT NOT NULL
)`)
				d.Exec("CREATE INDEX IF NOT EXISTS node_probe_history_node ON node_probe_history(node_id,id DESC)")
			},
		},
		{
			metaKey: "migration:refresh-protocol-inventory",
			apply:   func(d *DB) { d.Exec("UPDATE node_catalog SET checked_at=''") },
		},
		{
			metaKey: "migration:hot-path-indexes-v18",
			apply: func(d *DB) {
				d.Exec("CREATE INDEX IF NOT EXISTS outbox_node_lease ON outbox(node_id,lease_until) WHERE lease_until>0")
				d.Exec("CREATE INDEX IF NOT EXISTS node_jobs_node_running ON node_jobs(node_id,state,lease_until) WHERE state='running'")
				d.Exec("CREATE INDEX IF NOT EXISTS node_jobs_node_created ON node_jobs(node_id,created_at DESC,id DESC)")
				d.Exec("CREATE INDEX IF NOT EXISTS agent_commands_active_exp ON agent_commands(state,expires_at) WHERE state IN ('queued','running')")
				d.Exec("CREATE INDEX IF NOT EXISTS agent_commands_done_upd ON agent_commands(updated_at) WHERE state IN ('done','completed','failed','expired')")
				d.Exec("CREATE INDEX IF NOT EXISTS idempotency_created ON idempotency(created_at)")
				d.Exec("CREATE INDEX IF NOT EXISTS login_failures_time ON login_failures(attempted_at)")
				d.Exec("CREATE INDEX IF NOT EXISTS operations_created ON operations(created_at DESC)")
				d.Exec("CREATE INDEX IF NOT EXISTS operations_active ON operations(state) WHERE state NOT IN ('completed','failed','superseded')")
				d.Exec("CREATE INDEX IF NOT EXISTS alerts_state_created ON alerts(state,created_at DESC)")
				d.Exec("CREATE INDEX IF NOT EXISTS audit_target_id ON audit(target_id,id DESC)")
			},
		},
	},
	"traffic": {
		{metaKey: "migration:live-minute-rate-samples", apply: func(d *DB) {
			if d.Value("SELECT 1 FROM pragma_table_info('live_minutes') WHERE name='baseline_samples'") == nil {
				d.Exec("ALTER TABLE live_minutes ADD COLUMN baseline_samples INTEGER NOT NULL DEFAULT 0")
			}
		}},
		{
			metaKey: "connection-detail-projection",
			apply: func(d *DB) {
				migrateConnectionSnapshots(d)
			},
		},
		{
			metaKey: "migration:drop-redundant-connection-indexes",
			apply: func(d *DB) {
				d.Exec("DROP INDEX IF EXISTS traffic_connections_domain")
				d.Exec("DROP INDEX IF EXISTS traffic_connections_outbound")
				d.Exec("DROP INDEX IF EXISTS traffic_connections_rule")
			},
		},
		{
			metaKey: "migration:traffic-hot-path-indexes-v18",
			apply: func(d *DB) {
				d.Exec("CREATE INDEX IF NOT EXISTS history_days_dirty ON history_days(node_id,day) WHERE dirty=1")
				d.Exec("CREATE INDEX IF NOT EXISTS history_hours_dirty ON history_hours(node_id,hour) WHERE dirty=1")
				d.Exec("CREATE INDEX IF NOT EXISTS history_hours_hour ON history_hours(hour)")
				d.Exec("CREATE INDEX IF NOT EXISTS traffic_connections_started_order ON connections(started_at DESC,connection_id DESC,node_id DESC)")
				d.Exec("CREATE INDEX IF NOT EXISTS traffic_connections_node_started_order ON connections(node_id,started_at DESC,connection_id DESC)")
			},
		},
		{
			metaKey: "migration:drop-prefix-redundant-connection-indexes-v20",
			apply: func(d *DB) {
				// Covered by left prefixes of traffic_connections_started_order and traffic_connections_node_started_order.
				d.Exec("DROP INDEX IF EXISTS traffic_connections_started")
				d.Exec("DROP INDEX IF EXISTS traffic_connections_node_started")
			},
		},
	},
}

// Run before schema creation, which also creates the route index. Both old
// migration paths used to drop the entire table if route_label was missing.
func migrateLegacySubscriptionRoutes(d *DB) {
	columns := d.Rows("PRAGMA table_info(node_subscription_routes)")
	if len(columns) == 0 {
		return
	}
	for _, col := range columns {
		if col["name"] == "route_label" {
			return
		}
	}
	if d.Value("SELECT 1 FROM node_subscription_routes LIMIT 1") == nil {
		d.Exec("DROP TABLE node_subscription_routes") // Recreated by control.sql.
		return
	}
	// Only the known five-column layout can be upgraded without guessing
	// how to interpret a populated legacy route or its inbound binding.
	wantPK := map[string]int64{"node_id": 1, "inbound_id": 2, "server_override": 0, "port_override": 0, "updated_at": 0}
	for _, col := range columns {
		name := str(col["name"])
		wantType := "TEXT"
		if name == "port_override" {
			wantType = "INTEGER"
		}
		pk, ok := wantPK[name]
		if !ok || len(columns) != len(wantPK) || integer(col["pk"]) != pk ||
			integer(col["notnull"]) != 1 || !strings.EqualFold(str(col["type"]), wantType) {
			fail("SCHEMA_MISMATCH", "无法无损迁移旧订阅路由，请先备份并核对节点和入口绑定", 503)
		}
	}
	d.Exec("ALTER TABLE node_subscription_routes ADD COLUMN route_label TEXT NOT NULL DEFAULT ''")
}
