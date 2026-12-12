package sbctl

import "strings"

// Match the same binding when building a profile and when explaining pending work.
func subscriptionEndpoint(row M) M {
	for _, endpoint := range endpointMaps(row["endpoints_json"]) {
		if endpoint["inbound_id"] == row["inbound_id"] || (str(row["inbound_id"]) == "" && endpoint["protocol"] == row["protocol"]) {
			return merge(endpoint, M{"node_id": row["node_id"], "node_name": row["node_name"], "credential_generation": row["generation"]})
		}
	}
	return nil
}

func recordPublication(d *DB, user string, revision int64, generation any, kind string, at any, entries []M) {
	d.Exec(`INSERT INTO subscription_publications(user_id,revision,generation,kind,published_at,entries_json) VALUES(?,?,?,?,?,?)`, user, revision, generation, kind, at, string(canonical(entries)))
}

func (p PublicStore) livePublication(key string) (revision any, known bool) {
	err := Attempt(func() {
		if entry := p.Current()[key]; entry != nil {
			rev := integer(mapping(entry)["revision"])
			if rev < 1 {
				fail("PUBLICATION_INVALID", "订阅索引版本无效", 503)
			}
			revision = rev
		}
	})
	return revision, err == nil
}

func (c *Control) withdrawPublicationWithBatch(d *DB, user string, sub M, live M, batch *PublicIndexBatch) {
	key := str(sub["token_hash"])
	rev := integer(sub["publish_revision"])
	if len(live) == 0 && d.Value(`SELECT 1 FROM subscription_publications WHERE user_id=? AND revision=? AND generation=? AND kind='published'`, user, rev, sub["generation"]) == nil {
		return
	}
	// The public entry may already be gone after an interruption before SQLite committed.
	rev = max(rev, integer(live["revision"])) + 1
	recordPublication(d, user, rev, sub["generation"], "withdrawn", now(), []M{})
	d.Exec("UPDATE subscriptions SET publish_revision=? WHERE user_id=?", rev, user)
	if len(live) != 0 {
		if batch != nil {
			batch.StageRevoke(key)
			return
		}
		c.Public.Revoke(key)
	}
}

func (c *Control) withdrawPublication(d *DB, user string, sub M, live M) {
	c.withdrawPublicationWithBatch(d, user, sub, live, nil)
}

func publicationKey(entry M) string { return str(entry["node_id"]) + "/" + str(entry["inbound_id"]) }

func publicationIndex(entries []M) map[string]M {
	index := make(map[string]M, len(entries))
	for _, entry := range entries {
		index[publicationKey(entry)] = entry
	}
	return index
}

func publicationDiff(before, after []M) M {
	old, current := publicationIndex(before), publicationIndex(after)
	added, removed, changed := []M{}, []M{}, []M{}
	for _, entry := range after {
		previous := old[publicationKey(entry)]
		if previous == nil {
			added = append(added, entry)
		} else if digest(previous) != digest(entry) {
			changed = append(changed, M{"before": previous, "after": entry})
		}
	}
	for _, entry := range before {
		if current[publicationKey(entry)] == nil {
			removed = append(removed, entry)
		}
	}
	return M{"added": added, "removed": removed, "changed": changed}
}

func readPublication(d *DB, user string, revision int64) M {
	row := d.One(`SELECT revision,generation,kind,published_at,entries_json FROM subscription_publications WHERE user_id=? AND revision=?`, user, revision)
	if row != nil {
		var entries []M
		decode([]byte(str(row["entries_json"])), &entries)
		delete(row, "entries_json")
		row["entries"] = entries
	}
	return row
}

func pendingPublicationEntries(d *DB, user string, live M, unknown bool) []M {
	var active map[string]M
	if live != nil {
		active = publicationIndex(live["entries"].([]M))
	}
	pending := []M{}
	intended := map[string]bool{}
	for _, row := range d.Rows(`SELECT c.node_id,n.name AS node_name,c.inbound_id,c.protocol,c.generation,c.verified_revision,n.endpoints_json
		FROM credentials c JOIN nodes n ON n.id=c.node_id WHERE c.user_id=? AND c.revoked=0 ORDER BY c.node_id,c.inbound_id`, user) {
		item := pick(row, "node_id", "node_name", "inbound_id", "protocol")
		endpoint := subscriptionEndpoint(row)
		item["tag"] = ""
		intended[publicationKey(item)] = true
		reason := "missing_binding"
		if endpoint != nil {
			item["tag"], item["inbound_id"] = endpoint["tag"], endpoint["inbound_id"]
			intended[publicationKey(endpoint)] = true
			previous := active[publicationKey(endpoint)]
			switch {
			case row["verified_revision"] == nil:
				reason = "awaiting_verification"
			case unknown:
				continue // The old release has no verified inventory to compare against.
			default:
				alpn := strings.Join(stringsOf(endpoint["alpn"]), ", ")
				if endpoint["protocol"] == "tuic" && alpn == "" {
					alpn = "h3"
				}
				fields := []string{"protocol", "server", "port", "sni", "credential_generation"}
				if previous != nil && previous["alpn"] == alpn && digest(pick(endpoint, fields...)) == digest(pick(previous, fields...)) {
					continue
				}
				reason = "awaiting_publication"
			}
		}
		item["reason"] = reason
		pending = append(pending, item)
	}
	if live != nil {
		for _, entry := range live["entries"].([]M) {
			if !intended[publicationKey(entry)] {
				item := pick(entry, "node_id", "node_name", "inbound_id", "tag", "protocol")
				item["reason"] = "awaiting_removal"
				pending = append(pending, item)
			}
		}
	}
	return pending
}

func (c *Control) SubscriptionPublications(user string, revision int64) M {
	var out M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		sub := d.One("SELECT token_hash,generation,publish_revision FROM subscriptions WHERE user_id=?", user)
		if sub == nil {
			fail("NOT_FOUND", "用户订阅不存在", 404)
		}
		liveRevision, indexKnown := c.Public.livePublication(str(sub["token_hash"]))
		latest := integer(sub["publish_revision"])
		selected := revision
		if selected == 0 {
			selected = latest
		}
		version := readPublication(d, user, selected)
		if revision != 0 && version == nil {
			fail("NOT_FOUND", "该用户没有此版本的发布明细", 404)
		}
		live := version
		if liveRevision == nil {
			live = nil
		} else if integer(liveRevision) != selected {
			live = readPublication(d, user, integer(liveRevision))
		}
		if live != nil && (live["generation"] != sub["generation"] || live["kind"] != "published") {
			live = nil
		}
		out = M{"index_known": indexKnown, "live_revision": liveRevision, "latest_revision": latest, "version": version, "previous_revision": nil, "next_revision": nil, "diff": nil,
			"pending": pendingPublicationEntries(d, user, live, !indexKnown || liveRevision != nil && live == nil)}
		if version == nil {
			return
		}
		previous := d.Value("SELECT max(revision) FROM subscription_publications WHERE user_id=? AND revision<?", user, selected)
		out["previous_revision"] = previous
		out["next_revision"] = d.Value("SELECT min(revision) FROM subscription_publications WHERE user_id=? AND revision>?", user, selected)
		if previous != nil && integer(previous) == selected-1 {
			before := readPublication(d, user, integer(previous))
			out["diff"] = merge(publicationDiff(before["entries"].([]M), version["entries"].([]M)), M{"link_reset": before["generation"] != version["generation"]})
		}
	})
	return out
}
