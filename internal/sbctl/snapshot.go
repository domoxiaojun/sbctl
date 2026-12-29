package sbctl

import (
	"reflect"
	"strings"
)

type Runtime struct {
	ContainerID  string              `json:"container_id"`
	StartedAt    string              `json:"started_at"`
	Running      bool                `json:"running"`
	Paused       bool                `json:"paused"`
	Restarting   bool                `json:"restarting"`
	ConfigHash   string              `json:"config_hash"`
	SemanticHash string              `json:"semantic_hash,omitempty"`
	NodeRevision int64               `json:"node_revision"`
	Users        []string            `json:"users"`
	ImageDigest  string              `json:"image_digest"`
	Statistics   *StatisticsManifest `json:"statistics,omitempty"`
}

func (r Runtime) Epoch() string { return r.ContainerID + "@" + r.StartedAt }
func (r Runtime) Stable(s Runtime) bool {
	return reflect.DeepEqual(r, s) && r.Running && !r.Paused && !r.Restarting && r.ContainerID != "" && r.StartedAt != ""
}

type LedgerInbound struct {
	Tag        string `json:"tag"`
	Protocol   string `json:"protocol"`
	Upload     string `json:"upload_bytes"`
	Download   string `json:"download_bytes"`
	Port       int    `json:"port"`
	StartedAt  string `json:"started_at"`
	Active     bool   `json:"active"`
	InboundID  string `json:"inbound_id,omitempty"`
	HistoryTag string `json:"history_tag,omitempty"`
}

type LedgerOutbound struct {
	Tag       string `json:"tag"`
	Upload    string `json:"upload_bytes"`
	Download  string `json:"download_bytes"`
	StartedAt string `json:"started_at"`
	Active    bool   `json:"active"`
}

func (i LedgerInbound) identity() string {
	if i.InboundID != "" {
		return i.InboundID
	}
	return legacyInboundID(Endpoint{Protocol: i.Protocol, Tag: i.Tag})
}
func (i LedgerInbound) historyKey() string {
	return inboundHistoryKey(i.Tag, i.InboundID, i.HistoryTag)
}
func inboundHistoryKey(tag, id, originTag string) string {
	if originTag != "" {
		return originTag
	}
	if id != "" {
		return "inbound>>>" + id
	}
	return tag
}

type LedgerLocalUser struct {
	Name      string `json:"name"`
	Upload    string `json:"upload_bytes"`
	Download  string `json:"download_bytes"`
	StartedAt string `json:"started_at"`
	Active    bool   `json:"active"`
}

// TrafficConnection is a bounded connection lifecycle record exported by the
// native sing-box statistics socket. It intentionally contains routing
// metadata and byte counters, never credentials or payload data.
type TrafficConnection struct {
	Sequence             uint64   `json:"sequence,omitempty"`
	ID                   string   `json:"id"`
	InboundID            string   `json:"inbound_id,omitempty"`
	Inbound              string   `json:"inbound,omitempty"`
	InboundType          string   `json:"inbound_type,omitempty"`
	Network              string   `json:"network,omitempty"`
	Domain               string   `json:"domain,omitempty"`
	Destination          string   `json:"destination,omitempty"`
	DestinationIP        string   `json:"destination_ip,omitempty"`
	DestinationPort      int      `json:"destination_port,omitempty"`
	RequestedDestination string   `json:"requested_destination,omitempty"`
	DomainSource         string   `json:"domain_source,omitempty"`
	Source               string   `json:"source,omitempty"`
	Outbound             string   `json:"outbound,omitempty"`
	OutboundType         string   `json:"outbound_type,omitempty"`
	Chain                []string `json:"chain,omitempty"`
	Rule                 string   `json:"rule,omitempty"`
	Upload               string   `json:"upload_bytes"`
	Download             string   `json:"download_bytes"`
	StartedAt            string   `json:"started_at"`
	ClosedAt             string   `json:"closed_at,omitempty"`
}
type DataQuality struct {
	Integrity string `json:"integrity_state"`
	HasGap    bool   `json:"has_historical_gap"`
	Gaps      int64  `json:"gap_count"`
}
type Snapshot struct {
	SchemaVersion  int                 `json:"schema_version"`
	NodeID         string              `json:"node_id"`
	LedgerID       string              `json:"ledger_id"`
	Seq            int64               `json:"snapshot_seq"`
	StartedAt      string              `json:"started_at"`
	SampledAt      *string             `json:"sampled_at"`
	SourceEpoch    *string             `json:"source_epoch"`
	ConfigHash     *string             `json:"config_hash"`
	Inbounds       []LedgerInbound     `json:"inbounds,omitempty"`
	Outbounds      []LedgerOutbound    `json:"outbounds,omitempty"`
	LocalUsers     []LedgerLocalUser   `json:"local_users,omitempty"`
	ManagedUsers   []LedgerLocalUser   `json:"managed_users,omitempty"`
	Connections    []TrafficConnection `json:"connections,omitempty"`
	ConnectionSeq  uint64              `json:"connection_sequence,omitempty"`
	ConnectionFeed bool                `json:"connection_feed,omitempty"`
	TotalInbounds  int                 `json:"total_inbounds,omitempty"`
	Quality        DataQuality         `json:"data_quality"`
	Checksum       string              `json:"checksum"`
}

func (s Snapshot) ComputedHash() string {
	m := objectTrusted(canonical(s))
	delete(m, "checksum")
	return digest(m)
}
func (s *Snapshot) Seal() { s.Checksum = s.ComputedHash() }

func (s Snapshot) Verify() {
	validIdentity(s.NodeID)
	validIdentity(s.LedgerID)
	if s.SchemaVersion != 1 || s.Seq < 1 || len(s.Inbounds) > 4096 || len(s.LocalUsers) > 10000 || len(s.ManagedUsers) > 10000 || len(s.Connections) > 100000 || s.TotalInbounds < 0 || s.TotalInbounds > 4096 || !contains([]string{"ok", "counter_error", "state_lost"}, s.Quality.Integrity) || s.Quality.Gaps < 0 {
		fail("SNAPSHOT_INVALID", "快照字段无效")
	}
	if s.Checksum != s.ComputedHash() {
		fail("SNAPSHOT_HASH", "统计快照摘要不匹配")
	}
	seenInbound, activeTags, historyKeys := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, in := range s.Inbounds {
		if in.InboundID != "" {
			validIdentity(in.InboundID)
		}
		if !validStatName(in.Tag) || !match(`^[a-zA-Z0-9_-]{1,32}$`, in.Protocol) || seenInbound[in.identity()] || historyKeys[in.historyKey()] || (in.Active && activeTags[in.Tag]) || in.Port < 0 || in.Port > 65535 {
			fail("DUPLICATE_COUNTER", "统计快照包含重复入口")
		}
		if in.HistoryTag != "" && (!validStatName(in.HistoryTag) || in.InboundID != legacyInboundID(Endpoint{Protocol: in.Protocol, Tag: in.HistoryTag})) {
			fail("SNAPSHOT_INVALID", "入口历史归属无效")
		}
		seenInbound[in.identity()], historyKeys[in.historyKey()] = true, true
		activeTags[in.Tag] = activeTags[in.Tag] || in.Active
		stamp(in.StartedAt)
		for _, value := range []string{in.Upload, in.Download} {
			counter(value)
			if len(value) > 1 && strings.HasPrefix(value, "0") {
				fail("COUNTER_INVALID", "入口流量计数格式无效")
			}
		}
	}
	seenOutbound := map[string]bool{}
	for _, out := range s.Outbounds {
		if !validStatName(out.Tag) || seenOutbound[out.Tag] {
			fail("DUPLICATE_COUNTER", "出站标签无效或重复")
		}
		seenOutbound[out.Tag] = true
		stamp(out.StartedAt)
		for _, value := range []string{out.Upload, out.Download} {
			counter(value)
			if len(value) > 1 && strings.HasPrefix(value, "0") {
				fail("COUNTER_INVALID", "出站流量计数格式无效")
			}
		}
	}
	seenLocal := map[string]bool{}
	for _, u := range s.LocalUsers {
		if !validStatName(u.Name) || seenLocal[u.Name] {
			fail("DUPLICATE_COUNTER", "本地用户名称无效或重复")
		}
		seenLocal[u.Name] = true
		stamp(u.StartedAt)
		counter(u.Upload)
		counter(u.Download)
	}
	seenManaged := map[string]bool{}
	for _, u := range s.ManagedUsers {
		if !validStatName(u.Name) || seenManaged[u.Name] {
			fail("DUPLICATE_COUNTER", "受管用户名称无效或重复")
		}
		seenManaged[u.Name] = true
		stamp(u.StartedAt)
		counter(u.Upload)
		counter(u.Download)
	}
	seenConnections := map[string]bool{}
	for _, c := range s.Connections {
		if c.ID == "" || len(c.ID) > 128 || strings.ContainsAny(c.ID, "\x00\r\n") {
			fail("SNAPSHOT_INVALID", "连接身份无效")
		}
		if seenConnections[c.ID] || c.StartedAt == "" {
			fail("DUPLICATE_CONNECTION", "统计快照包含重复连接")
		}
		seenConnections[c.ID] = true
		for _, value := range []string{c.Upload, c.Download} {
			counter(value)
		}
		stamp(c.StartedAt)
		if c.ClosedAt != "" {
			stamp(c.ClosedAt)
			if stamp(c.ClosedAt).Before(stamp(c.StartedAt)) {
				fail("SNAPSHOT_INVALID", "连接关闭时间早于创建时间")
			}
		}
	}
}
func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
