CREATE TABLE IF NOT EXISTS snapshots (
 node_id TEXT PRIMARY KEY, ledger_id TEXT NOT NULL, seq INTEGER NOT NULL,
 checksum TEXT NOT NULL, document TEXT NOT NULL, synced_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS observations (
 node_id TEXT PRIMARY KEY, error_code TEXT, checked_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS ledger_replacements (
 node_id TEXT NOT NULL, ledger_id TEXT NOT NULL, replaced_by TEXT NOT NULL,
 document TEXT NOT NULL, registered_at TEXT NOT NULL, source_checksum TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(node_id,ledger_id), UNIQUE(node_id,replaced_by)
);
CREATE TABLE IF NOT EXISTS history_nodes (
 node_id TEXT PRIMARY KEY, started_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS history_days (
 node_id TEXT NOT NULL, day TEXT NOT NULL, document TEXT NOT NULL, dirty INTEGER NOT NULL DEFAULT 1,
 PRIMARY KEY(node_id, day)
);
CREATE INDEX IF NOT EXISTS history_days_dirty ON history_days(node_id,day) WHERE dirty=1;
CREATE TABLE IF NOT EXISTS history_hours (
 node_id TEXT NOT NULL, hour TEXT NOT NULL, document TEXT NOT NULL, dirty INTEGER NOT NULL DEFAULT 1,
 PRIMARY KEY(node_id, hour)
);
CREATE INDEX IF NOT EXISTS history_hours_dirty ON history_hours(node_id,hour) WHERE dirty=1;
CREATE INDEX IF NOT EXISTS history_hours_hour ON history_hours(hour);
CREATE TABLE IF NOT EXISTS connections (
 node_id TEXT NOT NULL, connection_id TEXT NOT NULL, user_id TEXT NOT NULL DEFAULT '', inbound_id TEXT NOT NULL DEFAULT '', inbound_tag TEXT NOT NULL DEFAULT '',
 inbound_type TEXT NOT NULL DEFAULT '', network TEXT NOT NULL DEFAULT '', domain TEXT NOT NULL DEFAULT '',
 destination TEXT NOT NULL DEFAULT '', source TEXT NOT NULL DEFAULT '', outbound TEXT NOT NULL DEFAULT '',
 source_ip TEXT NOT NULL DEFAULT '', destination_ip TEXT NOT NULL DEFAULT '', destination_port INTEGER NOT NULL DEFAULT 0,
 requested_destination TEXT NOT NULL DEFAULT '', domain_source TEXT NOT NULL DEFAULT '',
 outbound_type TEXT NOT NULL DEFAULT '', chain_json TEXT NOT NULL DEFAULT '[]', rule TEXT NOT NULL DEFAULT '',
 upload INTEGER NOT NULL DEFAULT 0, download INTEGER NOT NULL DEFAULT 0,
 started_at TEXT NOT NULL, closed_at TEXT NOT NULL DEFAULT '', observed_at TEXT NOT NULL,
 PRIMARY KEY(node_id, connection_id)
);
CREATE INDEX IF NOT EXISTS traffic_connections_user_time ON connections(user_id,started_at DESC) WHERE user_id<>'';
CREATE INDEX IF NOT EXISTS traffic_connections_user_node_time ON connections(user_id,node_id,started_at DESC) WHERE user_id<>'';
CREATE INDEX IF NOT EXISTS traffic_connections_active_user ON connections(user_id,observed_at) WHERE closed_at='' AND user_id<>'';
CREATE INDEX IF NOT EXISTS traffic_connections_started ON connections(started_at);
CREATE INDEX IF NOT EXISTS traffic_connections_started_order ON connections(started_at DESC,connection_id DESC,node_id DESC);
CREATE INDEX IF NOT EXISTS traffic_connections_node_started ON connections(node_id,started_at DESC);
CREATE INDEX IF NOT EXISTS traffic_connections_node_started_order ON connections(node_id,started_at DESC,connection_id DESC);
CREATE INDEX IF NOT EXISTS traffic_connections_source_ip_time ON connections(source_ip,started_at) WHERE source_ip<>'';
CREATE INDEX IF NOT EXISTS traffic_connections_ip_time ON connections(destination_ip,started_at) WHERE destination_ip<>'';
CREATE INDEX IF NOT EXISTS traffic_connections_port_time ON connections(destination_port,started_at) WHERE destination_port>0;
CREATE INDEX IF NOT EXISTS traffic_connections_domain_time ON connections(domain,started_at);
CREATE INDEX IF NOT EXISTS traffic_connections_upload_sort ON connections(upload,started_at,connection_id,node_id);
CREATE INDEX IF NOT EXISTS traffic_connections_download_sort ON connections(download,started_at,connection_id,node_id);
CREATE INDEX IF NOT EXISTS traffic_connections_bytes_sort ON connections(((upload>>1)+(download>>1)+(upload&download&1)),((upload&1)<>(download&1)),started_at,connection_id,node_id);
CREATE TABLE IF NOT EXISTS connection_day_revisions(day TEXT PRIMARY KEY, revision INTEGER NOT NULL);
INSERT OR IGNORE INTO meta VALUES('connection-cache-identity',lower(hex(randomblob(16))));
CREATE TRIGGER IF NOT EXISTS connection_revision_insert AFTER INSERT ON connections BEGIN
 INSERT INTO connection_day_revisions VALUES(substr(NEW.started_at,1,10),1) ON CONFLICT(day) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS connection_revision_delete AFTER DELETE ON connections BEGIN
 INSERT INTO connection_day_revisions VALUES(substr(OLD.started_at,1,10),1) ON CONFLICT(day) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS connection_revision_update AFTER UPDATE ON connections
 WHEN (NEW.node_id,NEW.user_id,NEW.inbound_tag,NEW.inbound_type,NEW.network,NEW.domain,NEW.destination,NEW.destination_ip,NEW.destination_port,NEW.source,NEW.source_ip,NEW.outbound,NEW.outbound_type,NEW.rule,NEW.upload,NEW.download,NEW.started_at,NEW.closed_at)
 IS NOT (OLD.node_id,OLD.user_id,OLD.inbound_tag,OLD.inbound_type,OLD.network,OLD.domain,OLD.destination,OLD.destination_ip,OLD.destination_port,OLD.source,OLD.source_ip,OLD.outbound,OLD.outbound_type,OLD.rule,OLD.upload,OLD.download,OLD.started_at,OLD.closed_at) BEGIN
 INSERT INTO connection_day_revisions VALUES(substr(OLD.started_at,1,10),1) ON CONFLICT(day) DO UPDATE SET revision=revision+1;
 INSERT INTO connection_day_revisions SELECT substr(NEW.started_at,1,10),1 WHERE substr(NEW.started_at,1,10)<>substr(OLD.started_at,1,10) ON CONFLICT(day) DO UPDATE SET revision=revision+1;
END;
CREATE TABLE IF NOT EXISTS connection_cursors (
 node_id TEXT PRIMARY KEY, ledger_id TEXT NOT NULL, seq INTEGER NOT NULL,
 history_gap INTEGER NOT NULL DEFAULT 0,
 last_page_gap INTEGER NOT NULL DEFAULT 0,
 last_gap_at TEXT NOT NULL DEFAULT '',
 last_gap_reason TEXT NOT NULL DEFAULT '',
 gap_count INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS connection_gap_events (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 node_id TEXT NOT NULL,
 ledger_id TEXT NOT NULL DEFAULT '',
 occurred_at TEXT NOT NULL,
 reason TEXT NOT NULL DEFAULT 'agent_reported',
 missing_estimate INTEGER NOT NULL DEFAULT 0,
 acknowledged INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS connection_gap_events_node_time ON connection_gap_events(node_id,occurred_at DESC);
CREATE INDEX IF NOT EXISTS connection_gap_events_time ON connection_gap_events(occurred_at);

CREATE TABLE IF NOT EXISTS live_minutes (
 node_id TEXT NOT NULL, minute INTEGER NOT NULL, last_ns INTEGER NOT NULL,
 samples INTEGER NOT NULL, baseline_samples INTEGER NOT NULL DEFAULT 0, upload_sum REAL NOT NULL, download_sum REAL NOT NULL, active_sum REAL NOT NULL,
 upload_peak INTEGER NOT NULL, download_peak INTEGER NOT NULL, PRIMARY KEY(node_id,minute)
);
CREATE INDEX IF NOT EXISTS live_minutes_time ON live_minutes(minute);

CREATE TABLE IF NOT EXISTS host_interfaces (
 node_id TEXT NOT NULL, name TEXT NOT NULL, boot_id TEXT NOT NULL, ifindex INTEGER NOT NULL,
 first_ns INTEGER NOT NULL, sampled_ns INTEGER NOT NULL, received_ns INTEGER NOT NULL,
 raw_rx TEXT NOT NULL, raw_tx TEXT NOT NULL, observed_rx TEXT NOT NULL, observed_tx TEXT NOT NULL,
 intervals INTEGER NOT NULL, samples INTEGER NOT NULL, gaps INTEGER NOT NULL,
 last_gap_ns INTEGER NOT NULL, last_gap_reason TEXT NOT NULL, rate_rx REAL, rate_tx REAL,
 PRIMARY KEY(node_id,name)
);
CREATE INDEX IF NOT EXISTS host_interfaces_recent ON host_interfaces(node_id,sampled_ns DESC);
CREATE TABLE IF NOT EXISTS host_interface_days (
 node_id TEXT NOT NULL, name TEXT NOT NULL, day TEXT NOT NULL,
 rx TEXT NOT NULL, tx TEXT NOT NULL, covered_ns INTEGER NOT NULL,
 boundary_rx TEXT NOT NULL, boundary_tx TEXT NOT NULL, boundary_ns INTEGER NOT NULL,
 samples INTEGER NOT NULL, gaps INTEGER NOT NULL, PRIMARY KEY(node_id,name,day)
);

-- Private administrative projection. It is not part of the traffic JSON export.
CREATE TABLE IF NOT EXISTS managed_usage_days (
 day TEXT NOT NULL,node_id TEXT NOT NULL,user_id TEXT NOT NULL,
 upload TEXT NOT NULL,download TEXT NOT NULL,PRIMARY KEY(day,node_id,user_id)
);
CREATE INDEX IF NOT EXISTS managed_usage_days_user ON managed_usage_days(user_id,day DESC);
CREATE TABLE IF NOT EXISTS managed_usage_hours (
 hour TEXT NOT NULL,node_id TEXT NOT NULL,user_id TEXT NOT NULL,
 upload TEXT NOT NULL,download TEXT NOT NULL,PRIMARY KEY(hour,node_id,user_id)
);
CREATE INDEX IF NOT EXISTS managed_usage_hours_user ON managed_usage_hours(user_id,hour DESC);
CREATE TABLE IF NOT EXISTS managed_usage_coverage (
 day TEXT NOT NULL,node_id TEXT NOT NULL,covered_from TEXT NOT NULL,covered_to TEXT NOT NULL,
 incomplete INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(day,node_id)
);
CREATE TABLE IF NOT EXISTS managed_usage_spans (
 day_from TEXT NOT NULL,day_to TEXT NOT NULL,node_id TEXT NOT NULL,user_id TEXT NOT NULL,
 upload TEXT NOT NULL,download TEXT NOT NULL,PRIMARY KEY(day_from,day_to,node_id,user_id)
);
CREATE INDEX IF NOT EXISTS managed_usage_spans_user ON managed_usage_spans(user_id,day_from,day_to);
