package sbctl

import (
	"bytes"
	"encoding/json"
	"io"
	"runtime/debug"
	"strings"
	"time"
)

func acceptanceRevokeVerified(op M, userID string) bool {
	if op["kind"] != "disable_user" || op["user_id"] != userID || op["state"] != "completed" || op["subscription_state"] != "revoked" {
		return false
	}
	for _, raw := range array(op["targets"]) {
		if mapping(raw)["state"] != "verified" {
			return false
		}
	}
	return true
}

func acceptanceTargetsCover(actual, expected []any) bool {
	verified := map[string]bool{}
	for _, raw := range actual {
		row := mapping(raw)
		if id := str(row["node_id"]); identityRE.MatchString(id) && row["state"] == "verified" {
			verified[id] = true
		}
	}
	for _, raw := range expected {
		if !verified[str(mapping(raw)["node_id"])] {
			return false
		}
	}
	return true
}

func acceptanceVersion(s string) string {
	s = strings.TrimPrefix(s, "v")
	if match(`^[0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6}(-rc\.[1-9][0-9]{0,5})?$`, s) {
		return s
	}
	return ""
}

type acceptanceOperatorEvidence struct {
	ControllerVersion     string            `json:"controller_version"`
	ControllerRevision    string            `json:"controller_source_revision"`
	ControllerImageID     string            `json:"controller_image_id"`
	ControllerIndexDigest string            `json:"controller_index_digest"`
	AgentDigests          map[string]string `json:"agent_digests"`
}

func acceptanceBuildEvidence(info *debug.BuildInfo, before, after string, aliases map[string]string, raw []byte) M {
	out := M{
		"cli_source_revision": "unknown", "controller_api_version": "unknown",
		"controller_source_revision": "unknown", "controller_image_id": "unknown",
		"controller_index_digest": "unknown", "deployment_evidence": "unknown",
	}
	nodes := M{}
	for _, alias := range aliases {
		nodes[alias] = "unknown"
	}
	out["agent_digests"] = nodes
	gitSHA := func(s string) bool { return match(`^[a-f0-9]{40}$`, s) }
	imageSHA := func(s string) bool {
		return strings.HasPrefix(s, "sha256:") && hashRE.MatchString(strings.TrimPrefix(s, "sha256:"))
	}
	if info != nil {
		settings := map[string]string{}
		for _, setting := range info.Settings {
			settings[setting.Key] = setting.Value
		}
		if settings["vcs"] == "git" && settings["vcs.modified"] == "false" && gitSHA(settings["vcs.revision"]) {
			out["cli_source_revision"] = settings["vcs.revision"]
		}
	}
	version := acceptanceVersion(before)
	if version == "" || version != acceptanceVersion(after) {
		return out
	}
	out["controller_api_version"] = version
	var observed acceptanceOperatorEvidence
	reader := json.NewDecoder(bytes.NewReader(raw))
	reader.DisallowUnknownFields()
	if reader.Decode(&observed) != nil || reader.Decode(new(any)) != io.EOF ||
		acceptanceVersion(observed.ControllerVersion) != version ||
		(out["cli_source_revision"] != "unknown" && out["cli_source_revision"] != observed.ControllerRevision) ||
		!gitSHA(observed.ControllerRevision) || !imageSHA(observed.ControllerImageID) || !imageSHA(observed.ControllerIndexDigest) ||
		len(observed.AgentDigests) != len(aliases) {
		return out
	}
	for node := range aliases {
		if !imageSHA(observed.AgentDigests[node]) {
			return out
		}
	}
	for node, alias := range aliases {
		nodes[alias] = observed.AgentDigests[node]
	}
	out["controller_source_revision"] = observed.ControllerRevision
	out["controller_image_id"] = observed.ControllerImageID
	out["controller_index_digest"] = observed.ControllerIndexDigest
	out["deployment_evidence"] = "operator_inspection_not_attested"
	return out
}

func acceptanceTrafficEvidence(report, baseline M, targets []any, measured M, userID string) M {
	// Inbound counters can rise due to unrelated traffic. The fresh, never
	// reused test UID must also have an actual managed-user ledger increment.
	up, down := str(measured["quota_upload_bytes"]), str(measured["quota_download_bytes"])
	state := str(measured["quota_state"])
	if measured["id"] != userID || state == "" || state == "unknown" ||
		bytesInt(up).Sign() <= 0 || bytesInt(down).Sign() <= 0 ||
		!acceptanceTrafficReady(report, baseline, targets) {
		return nil
	}
	nodes := []M{}
	for _, raw := range targets {
		id := str(mapping(raw)["node_id"])
		for _, item := range array(report["nodes"]) {
			n := mapping(item)
			if n["id"] == id {
				sampled, _ := time.Parse(time.RFC3339Nano, str(mapping(n["quality"])["sampled_at"]))
				before, _ := time.Parse(time.RFC3339Nano, str(mapping(acceptanceNode(baseline, id)["quality"])["sampled_at"]))
				nodes = append(nodes, M{"id": id, "quality": M{
					"freshness": "current", "sampled_at": sampled.UTC().Format(time.RFC3339Nano),
					"baseline_sampled_at": before.UTC().Format(time.RFC3339Nano), "ledger_generation": "unknown",
				}})
				break
			}
		}
	}
	return M{
		"nodes":               nodes,
		"node_evidence_scope": "managed_inbound_aggregate",
		"test_user_evidence":  M{"scope": "fleet_aggregate", "upload_bytes": up, "download_bytes": down},
	}
}

func acceptanceNode(doc M, id string) M {
	for _, raw := range array(doc["nodes"]) {
		if node := mapping(raw); node["id"] == id {
			return node
		}
	}
	return nil
}

func acceptanceTrafficReady(report, baseline M, targets []any) bool {
	if len(targets) == 0 {
		return false
	}
	seen := map[string]bool{}
	for _, raw := range targets {
		id := str(mapping(raw)["node_id"])
		if !identityRE.MatchString(id) || seen[id] {
			return false
		}
		seen[id] = true
		node, old := acceptanceNode(report, id), acceptanceNode(baseline, id)
		quality := mapping(node["quality"])
		sampled, err := time.Parse(time.RFC3339Nano, str(quality["sampled_at"]))
		baselineQuality := mapping(old["quality"])
		before, oldErr := time.Parse(time.RFC3339Nano, str(baselineQuality["sampled_at"]))
		if quality["freshness"] != "current" || quality["integrity_state"] != "ok" || baselineQuality["integrity_state"] != "ok" ||
			err != nil || oldErr != nil || !sampled.After(before) {
			return false
		}
		ready := false
		for _, value := range array(node["inbounds"]) {
			inbound := mapping(value)
			if !boolean(inbound["active"]) || !isManagedProtocol(str(inbound["protocol"])) {
				continue
			}
			var prior M
			for _, previous := range array(old["inbounds"]) {
				p := mapping(previous)
				if inbound["protocol"] == p["protocol"] && str(inbound["inbound_id"]) == str(p["inbound_id"]) &&
					(str(p["inbound_id"]) != "" || inbound["tag"] == p["tag"]) {
					prior = p
					break
				}
			}
			ready = ready || prior != nil && bytesInt(inbound["upload_bytes"]).Cmp(bytesInt(prior["upload_bytes"])) > 0 && bytesInt(inbound["download_bytes"]).Cmp(bytesInt(prior["download_bytes"])) > 0
		}
		if !ready {
			return false
		}
	}
	return true
}
