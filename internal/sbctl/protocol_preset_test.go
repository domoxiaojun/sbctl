package sbctl

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestPresetCreationRequiresNegotiationAndProtectsKeys(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	p := ProtocolChange{Action: "create", Tag: "fresh-proxy", Listen: "::", Port: 14443, BaseHash: stringsRepeatHash(), Username: "local_guest", UUID: uuid.NewString(), PresetSecret: base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("s", 32))), Preset: &ProtocolPreset{Kind: "vless_reality", HandshakeServer: "example.org", HandshakePort: 443, ShortID: "0123456789abcdef"}}
	input := NodeJobInput{Kind: "protocol_change", Draft: draftFor(c), Change: &p}
	submit := func() M { return c.SubmitNodeJob("admin", "preset-creation-0001", input) }
	if err := Attempt(func() { submit() }); err == nil || PublicFault(err).Code != "NODE_UPGRADE_REQUIRED" {
		t.Fatalf("missing negotiation: %v", err)
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		catalog := ProtocolCatalog{NodeID: "node_hk", Hash: p.BaseHash, SupportsPresets: true, Items: []ProtocolItem{}}
		d.Exec("INSERT OR REPLACE INTO node_catalog(node_id,catalog_json,checked_at) VALUES (?,?,?)", "node_hk", string(canonical(catalog)), now())
	})
	job := submit()
	if submit()["job_id"] != job["job_id"] {
		t.Fatal("retry created another job")
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		raw := str(d.Value("SELECT input_json FROM node_jobs WHERE id=?", job["job_id"]))
		if strings.Contains(raw, p.PresetSecret) || strings.Contains(raw, p.UUID) {
			t.Fatal("unencrypted preset secret")
		}
		want := p
		want.PublicHost = "example.test" // The job freezes the registered host without changing the idempotency input.
		if p.PublicHost != "" || digest(decodeNodeInput(c, raw).Change) != digest(want) {
			t.Fatal("preset changed after storage")
		}
	})
	for _, change := range []func(*ProtocolChange){func(v *ProtocolChange) { v.SourceTag = "another" }, func(v *ProtocolChange) { v.Action = "delete" }, func(v *ProtocolChange) { v.PresetSecret = "bad" }, func(v *ProtocolChange) { v.Preset = &ProtocolPreset{Kind: "other"} }} {
		bad := p
		change(&bad)
		if err := Attempt(bad.Validate); err == nil {
			t.Fatal("invalid preset accepted")
		}
	}
}
