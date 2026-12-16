#!/usr/bin/env bash
set -euo pipefail
umask 077

BIN="${1:-./sbctl}"
if [[ ! -x "$BIN" ]]; then
  echo "error: executable binary not found: $BIN" >&2
  exit 1
fi
command -v jq >/dev/null || { echo "error: jq is required for the smoke test" >&2; exit 1; }

WORK=$(mktemp -d)
API_PID=""
SUB_PID=""

cleanup() {
  local rc=$?
  if [[ -n "$API_PID" ]]; then kill "$API_PID" 2>/dev/null || true; wait "$API_PID" 2>/dev/null || true; fi
  if [[ -n "$SUB_PID" ]]; then kill "$SUB_PID" 2>/dev/null || true; wait "$SUB_PID" 2>/dev/null || true; fi
  if [[ $rc -ne 0 && -f "$WORK/api.log" ]]; then
    echo "--- api.log ---" >&2
    tail -n 40 "$WORK/api.log" >&2 || true
  fi
  if [[ $rc -ne 0 && -f "$WORK/sub.log" ]]; then
    echo "--- sub.log ---" >&2
    tail -n 40 "$WORK/sub.log" >&2 || true
  fi
  rm -rf -- "$WORK"
  exit "$rc"
}
trap cleanup EXIT

API_PORT=$((22000 + 3 * ($$ % 3000)))
SUB_PORT=$((API_PORT + 1))
AGENT_PORT=$((API_PORT + 2))
BASE="http://127.0.0.1:${API_PORT}"
SUB_BASE="http://127.0.0.1:${SUB_PORT}"
AGENT_BASE="http://127.0.0.1:${AGENT_PORT}"
PASS="smoke-admin-password-2026"

mkdir -p "$WORK/publication/subscriptions" "$WORK/backups" "$WORK/telemetry" "$WORK/inventory" "$WORK/discovery"

cat > "$WORK/server.toml" <<TOML
public_base_url = "https://subscriptions.test.invalid"
allowed_origins = ["$BASE"]
agent_control_url = "$AGENT_BASE"
secure_cookie = false
control_db = "$WORK/control.db"
traffic_db = "$WORK/traffic.db"
traffic_snapshot = "$WORK/telemetry/traffic.json"
key_file = "$WORK/key"
public_dir = "$WORK/publication/subscriptions"
public_access_dir = "$WORK/access"
backup_dir = "$WORK/backups"
inventory_file = "$WORK/inventory/nodes.json"
discovery_file = "$WORK/discovery/tailscale.json"
TOML

echo "[1/6] Initializing controller..."
SBCTL_CONFIG="$WORK/server.toml" "$BIN" initialize --password-stdin <<<"$PASS" >/dev/null

echo "[2/6] Starting serve & subscriptions..."
SBCTL_CONFIG="$WORK/server.toml" "$BIN" serve --listen "127.0.0.1:${API_PORT}" --agent-listen "127.0.0.1:${AGENT_PORT}" >"$WORK/api.log" 2>&1 &
API_PID=$!
SBCTL_PUBLIC_DIR="$WORK/publication/subscriptions" SBCTL_ACCESS_DIR="$WORK/access" "$BIN" subscriptions --listen "127.0.0.1:${SUB_PORT}" >"$WORK/sub.log" 2>&1 &
SUB_PID=$!

CURL=(curl --noproxy '*' -fsS --max-time 8)
"${CURL[@]}" --retry 25 --retry-connrefused --retry-delay 1 "$BASE/healthz" >/dev/null
"${CURL[@]}" --retry 25 --retry-connrefused --retry-delay 1 "$SUB_BASE/healthz" >/dev/null
"${CURL[@]}" --retry 25 --retry-connrefused --retry-delay 1 "$AGENT_BASE/healthz" >/dev/null
for wrong_route in "$BASE/api/v1/agent/poll" "$AGENT_BASE/readyz"; do
  status=$(curl --noproxy '*' -sS --max-time 5 -o /dev/null -w '%{http_code}' "$wrong_route")
  [[ "$status" == 404 ]] || { echo "unexpected route on split listener: $wrong_route ($status)" >&2; exit 1; }
done

echo "[3/6] Verifying /readyz..."
READY_BODY=$("${CURL[@]}" "$BASE/readyz")
grep -q '"status":"ready"' <<<"$READY_BODY" || { echo "unexpected /readyz: $READY_BODY" >&2; exit 1; }

# A blocked synthetic request exercises the public process without a live token.
blocked=$(curl --noproxy '*' -sS --max-time 5 -A 'TelegramBot' -o /dev/null -w '%{http_code}' "$SUB_BASE/s/synthetic/mihomo.yaml")
[[ "$blocked" == 403 ]] || { echo "expected crawler rejection" >&2; exit 1; }
for _ in {1..40}; do
  metrics=$("${CURL[@]}" "$BASE/metrics")
  if grep -Fxq 'sbctl_subscription_requests_total{format="mihomo.yaml",status="blocked_bot"} 1' <<<"$metrics"; then break; fi
  sleep 0.25
done
grep -Fxq 'sbctl_subscription_metrics_up 1' <<<"$metrics"
grep -Fxq 'sbctl_subscription_requests_total{format="mihomo.yaml",status="blocked_bot"} 1' <<<"$metrics"

echo "[4/6] Logging in & checking /api/v1/system/health..."
LOGIN_BODY=$(printf '{"login_name":"admin","password":"%s"}' "$PASS" | "${CURL[@]}" -c "$WORK/cookies" -H "Origin: $BASE" -H "Content-Type: application/json" -d @- "$BASE/api/v1/session")
CSRF=$(jq -er '.csrf_token | select(length > 0)' <<<"$LOGIN_BODY")

HEALTH_BODY=$("${CURL[@]}" -b "$WORK/cookies" "$BASE/api/v1/system/health")
grep -q '"journal":"wal"' <<<"$HEALTH_BODY" || { echo "unexpected health body: $HEALTH_BODY" >&2; exit 1; }

echo "[5/6] Registering two simulated Agents and backing up via API..."
# No node installer is executed. Both clients talk to the private listener on
# loopback, while only the admin listener receives the session cookie.
admin=("${CURL[@]}" -b "$WORK/cookies" -H "Origin: $BASE" -H "X-CSRF-Token: $CSRF" -H 'Content-Type: application/json')
for n in 1 2; do
  id="node_smoke_$n"
  region=us
  if [[ "$n" == 2 ]]; then region=sg; fi
  jq -n --arg id "$id" --arg ip "100.64.10.$n" --arg region "$region" \
    '{draft:{id:$id,name:$id,region:$region,location:$region,group_id:"grp_smoke",group_name:"Smoke",connection:{address:$ip}}}' |
    "${admin[@]}" -H "Idempotency-Key: smoke-enroll-node-$n" -d @- "$BASE/api/v1/nodes/enroll" |
    jq -e --arg id "$id" 'select(.node_id == $id) | {node_id,registration_code,public_key:("local-smoke-synthetic-public-key-" + $id)}' |
    "${CURL[@]}" -H 'Content-Type: application/json' -d @- "$AGENT_BASE/api/v1/agent/register" |
    jq -er --arg id "$id" 'select(.node_id == $id and (.agent_token | length) > 0) | "Authorization: Bearer " + .agent_token' > "$WORK/$id.header"
done
for id in node_smoke_1 node_smoke_2 node_smoke_1; do
  "${CURL[@]}" -H "@$WORK/$id.header" "$AGENT_BASE/api/v1/agent/poll?wait=0" |
    jq -e --arg id "$id" '.node_id == $id' >/dev/null
done

# The overview groups the same live snapshot by registered region.
sampled_at=$(date -u +'%Y-%m-%dT%H:%M:%SZ')
jq -n --arg at "$sampled_at" '{live:{sampled_at:$at,rate_valid:true,upload_bps:10,download_bps:25,active_connections:2}}' |
  "${CURL[@]}" -H "@$WORK/node_smoke_1.header" -H 'Content-Type: application/json' -d @- "$AGENT_BASE/api/v1/agent/telemetry" >/dev/null
jq -n --arg at "$sampled_at" '{live:{sampled_at:$at,rate_valid:false,upload_bps:0,download_bps:0,active_connections:4}}' |
  "${CURL[@]}" -H "@$WORK/node_smoke_2.header" -H 'Content-Type: application/json' -d @- "$AGENT_BASE/api/v1/agent/telemetry" >/dev/null
"${CURL[@]}" -b "$WORK/cookies" "$BASE/api/v1/overview" | jq -e '
  .node_count == 2 and .active_connections == 6 and .rate_node_count == 1
  and ([.regions[].id] == ["sg", "us"])
  and ([.regions[] | select(.id == "us") | .snapshot | select(.upload_bps == 10 and .download_bps == 25 and .rate_node_count == 1 and .active_connections == 2)] | length == 1)
  and ([.regions[] | select(.id == "sg") | .snapshot | select(.fresh_node_count == 1 and .rate_node_count == 0 and .active_connections == 4)] | length == 1)
  ' >/dev/null

BACKUP_HTTP=$(curl --noproxy '*' -sS -w '\n%{http_code}' --max-time 15 -b "$WORK/cookies" -H "Origin: $BASE" -H "X-CSRF-Token: $CSRF" -H "Idempotency-Key: smoke-backup-key-0001" -X POST "$BASE/api/v1/system/backup")
BACKUP_CODE=$(tail -n 1 <<<"$BACKUP_HTTP")
BACKUP_BODY=$(sed '$d' <<<"$BACKUP_HTTP")
if [[ "$BACKUP_CODE" != "201" ]]; then
  echo "expected 201 from backup, got $BACKUP_CODE: $BACKUP_BODY" >&2
  exit 1
fi
BACKUP_DIR=$(jq -er .directory <<<"$BACKUP_BODY")
if [[ -z "$BACKUP_DIR" || ! -f "$BACKUP_DIR/manifest.enc" ]]; then
  echo "backup directory missing manifest.enc: $BACKUP_BODY" >&2
  exit 1
fi

# Exercise only this smoke run's disposable snapshot, never a configured backup directory.
[[ "$BACKUP_DIR" == "$WORK"/backups/sbctl-* ]] || { echo "unexpected backup path" >&2; exit 1; }
grep -q '"incomplete":false' <<<"$BACKUP_BODY" || { echo "healthy backup not recognized" >&2; exit 1; }
mv "$BACKUP_DIR/traffic.db" "$WORK/withheld.db"
HEALTH_BODY=$("${CURL[@]}" -b "$WORK/cookies" "$BASE/api/v1/system/health")
grep -q '"incomplete":true' <<<"$HEALTH_BODY" || { echo "missing traffic.db not flagged" >&2; exit 1; }
mv "$WORK/withheld.db" "$BACKUP_DIR/traffic.db"

echo "[6/6] Running restore & doctor verification..."
kill "$API_PID" "$SUB_PID" 2>/dev/null || true
wait "$API_PID" "$SUB_PID" 2>/dev/null || true
API_PID=""
SUB_PID=""

"$BIN" restore --from "$BACKUP_DIR" --to "$WORK/restored" --key-file "$WORK/key" >/dev/null
DOC_BODY=$(SBCTL_CONFIG="$WORK/restored/server.toml" "$BIN" doctor)
jq -e '.language == "go" and .counts.nodes == 2' <<<"$DOC_BODY" >/dev/null || { echo "unexpected doctor output: $DOC_BODY" >&2; exit 1; }

echo "PASS: split listeners, two simulated Agent registrations and polls, independent region snapshots, online backup and isolated restore of both nodes"
