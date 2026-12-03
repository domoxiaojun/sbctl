package sbctl

import (
	"net"
	"net/netip"
	"strconv"
)

// Only an IP literal in the observed endpoint supports IP attribution on legacy rows.
func (c *TrafficConnection) normalizeDestination() {
	host := c.Destination
	if h, p, err := net.SplitHostPort(c.Destination); err == nil {
		host = h
		if port, err := strconv.ParseUint(p, 10, 16); err == nil && port > 0 {
			c.DestinationPort = int(port)
		}
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		c.DestinationIP = addr.Unmap().String()
	} else if addr, err := netip.ParseAddr(c.DestinationIP); err == nil {
		c.DestinationIP = addr.Unmap().String()
	} else {
		c.DestinationIP = ""
	}
	if c.DestinationPort < 0 || c.DestinationPort > 65535 {
		c.DestinationPort = 0
	}
	if !contains([]string{"requested", "routed", "metadata"}, c.DomainSource) {
		c.DomainSource = ""
	}
}

func migrateConnectionTargets(d *DB) {
	d.Exec("ALTER TABLE connections ADD COLUMN destination_ip TEXT NOT NULL DEFAULT ''")
	d.Exec("ALTER TABLE connections ADD COLUMN destination_port INTEGER NOT NULL DEFAULT 0")
	d.Exec("ALTER TABLE connections ADD COLUMN requested_destination TEXT NOT NULL DEFAULT ''")
	d.Exec("ALTER TABLE connections ADD COLUMN domain_source TEXT NOT NULL DEFAULT ''")
	var last int64
	for {
		rows := d.Rows("SELECT rowid AS id,destination FROM connections WHERE rowid>? ORDER BY rowid LIMIT 512", last)
		if len(rows) == 0 {
			return
		}
		for _, row := range rows {
			last = integer(row["id"])
			item := TrafficConnection{Destination: str(row["destination"])}
			item.normalizeDestination()
			if item.DestinationPort != 0 || item.DestinationIP != "" {
				d.Exec("UPDATE connections SET destination_ip=?,destination_port=? WHERE rowid=?", item.DestinationIP, item.DestinationPort, last)
			}
		}
	}
}

// Legacy envelopes can contain detail rows inline. The raw envelope digest still protects sequence replay;
// the independently sealed projection can be archived and exported without extending detail retention.
func connectionFreeSnapshot(s Snapshot) Snapshot {
	if len(s.Connections) > 0 {
		s.Connections = nil
		s.Seal()
	}
	return s
}

func migrateConnectionSnapshots(d *DB) {
	if d.Value("SELECT 1 FROM pragma_table_info('ledger_replacements') WHERE name='source_checksum'") == nil {
		d.Exec("ALTER TABLE ledger_replacements ADD COLUMN source_checksum TEXT NOT NULL DEFAULT ''")
	}
	d.Exec("UPDATE ledger_replacements SET source_checksum=json_extract(document,'$.checksum') WHERE source_checksum=''")
	for _, table := range []string{"snapshots", "ledger_replacements"} {
		var last int64
		for {
			rows := d.Rows("SELECT rowid AS id,document FROM "+table+" WHERE rowid>? AND json_array_length(document,'$.connections')>0 ORDER BY rowid LIMIT 4", last)
			if len(rows) == 0 {
				break
			}
			for _, row := range rows {
				last = integer(row["id"])
				var s Snapshot
				decode([]byte(str(row["document"])), &s)
				d.Exec("UPDATE "+table+" SET document=? WHERE rowid=?", string(canonical(connectionFreeSnapshot(s))), last)
			}
		}
	}
}
