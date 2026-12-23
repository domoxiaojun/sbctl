#!/usr/bin/env bash
# Run only on an ephemeral hosted Linux runner. The dummy interface supplies
# private test addresses. No tailnet identity or production host is involved.
set -euo pipefail
umask 077
fail() {
  printf '%s\n' "$*" >&2
  [[ -n ${container:-} ]] && sudo -n docker logs "$container" >&2 || true
  [[ -n ${work:-} && -f "$work/controller.log" ]] && tail -n 50 "$work/controller.log" >&2 || true
  exit 1
}
[[ ${GITHUB_ACTIONS:-} == true && ${RUNNER_OS:-} == Linux && ${RUNNER_ENVIRONMENT:-} == github-hosted ]] || fail 'Requires a disposable GitHub-hosted Linux runner.'
controller=${1:?controller binary required}
base=http://127.0.0.1:18891
agent_base=http://10.200.35.1:18891
container=sbctl-compose-ci
project=/opt/sbctl/node-deployment
config=/opt/sbctl/managed/compose-ci
state=/var/lib/sing-box/sbctl
# shellcheck source=scripts/release-gate.sh
source scripts/release-gate.sh
expected_image=$(release_pair_image internal/sbctl/node_bootstrap.go)
for path in "$project" "$state" "$config"; do
  sudo -n test ! -e "$path" || fail "Unexpected existing path: $path"
done
if ip link show dev sbctl0 >/dev/null 2>&1; then fail 'The runner already has a sbctl0 interface.'; fi
work=$(mktemp -d)
server_pid=''
interface_created=false
# shellcheck disable=SC2329 # Invoked by the EXIT trap.
cleanup() {
  if sudo -n test -f "$project/compose.yaml"; then
    sudo -n docker compose --env-file "$project/.env" -p sbctl-node -f "$project/compose.yaml" down >/dev/null 2>&1 || true
  fi
  if [[ -n $server_pid ]]; then kill "$server_pid" 2>/dev/null || true; wait "$server_pid" 2>/dev/null || true; fi
  if [[ $interface_created == true ]]; then sudo -n ip link del sbctl0; fi
  rm -rf -- "$work"
}
trap cleanup EXIT
sudo -n ip link add sbctl0 type dummy
interface_created=true
sudo -n ip addr add 10.200.35.1/32 dev sbctl0
sudo -n ip link set sbctl0 up
export SBCTL_CONFIG="$work/server.toml"
cat > "$SBCTL_CONFIG" <<TOML
public_base_url = "https://subscriptions.test.invalid"
allowed_origins = ["$base"]
agent_control_url = "$agent_base"
agent_allowed_cidrs = ["10.200.35.1/32"]
secure_cookie = false
control_db = "$work/control.db"
traffic_db = "$work/traffic.db"
traffic_snapshot = "$work/traffic.json"
key_file = "$work/master.key"
public_dir = "$work/public"
inventory_file = "$work/inventory.json"
discovery_file = "$work/discovery.json"
TOML
"$controller" initialize --password-file "$work/password" >/dev/null
"$controller" serve --listen 127.0.0.1:18891 --agent-listen 10.200.35.1:18891 >"$work/controller.log" 2>&1 &
server_pid=$!
http=(curl --noproxy '*' -fsS --max-time 8)
"${http[@]}" --retry 15 --retry-connrefused --retry-delay 1 "$base/readyz" >/dev/null
"${http[@]}" --retry 15 --retry-connrefused --retry-delay 1 "$agent_base/healthz" >/dev/null
http+=(-H "Origin: $base" -b "$work/cookies" -c "$work/cookies")
csrf=$(jq -Rs '{login_name:"admin", password:rtrimstr("\n")}' "$work/password" | "${http[@]}" --json @- "$base/api/v1/session" | jq -er .csrf_token)
http+=(-H "X-CSRF-Token: $csrf")
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 1 -subj /CN=compose.test.invalid \
  -addext subjectAltName=DNS:compose.test.invalid -keyout "$work/key.pem" -out "$work/cert.pem" >/dev/null 2>&1
# The generated container runs as 0:0 without DAC_OVERRIDE. Keep the
# runner as owner for the host TLS probe and grant only group 0 read access.
sudo -n chgrp 0 "$work/cert.pem" "$work/key.pem"
chmod 0640 "$work/cert.pem" "$work/key.pem"
jq -n --arg container "$container" --arg cfg "$config" --arg cert "$work/cert.pem" --arg key "$work/key.pem" \
  '{draft:{id:"node_compose",name:"Compose",region:"test",location:"test",group_id:"grp_test",group_name:"CI",connection:{address:"10.200.35.1"},config_dir:$cfg,container:$container,public_host:"compose.test.invalid"},anytls:{port:24403,certificate_path:$cert,key_path:$key}}' > "$work/request.json"
"${http[@]}" -H "Idempotency-Key: $(cat /proc/sys/kernel/random/uuid)" --json @"$work/request.json" "$base/api/v1/nodes/enroll" | jq -er '.install_command' > "$work/install.sh"
sudo -n sh "$work/install.sh"
container_id=$(docker container inspect --format '{{.Id}}' "$container")
[[ $(docker container inspect --format '{{.Config.Image}}' "$container") == "$expected_image" ]]
[[ $(docker container inspect --format '{{.Image}}' "$container") == "$(docker image inspect --format '{{.Id}}' "$expected_image")" ]]
api_node="$base/api/v1/nodes/node_compose"
node_online() {
  "${http[@]}" "$api_node" | jq -e '.agent_state == "online" and .live_fresh and (.quality.sampled_at | type == "string")' >/dev/null
}
wait_for() {
  local description=$1
  shift
  for _ in {1..60}; do if "$@"; then return 0; fi; sleep 1; done
  fail "Timed out waiting for $description"
}
wait_for 'Agent registration and first sample' node_online
job=$("${http[@]}" "$api_node/config" | jq -er '.binding.bootstrap_inspection_id')
inspection_ready() {
  local observation
  observation=$("${http[@]}" "$base/api/v1/node-jobs/$job") || return 1
  if jq -e '.state == "failed"' <<< "$observation" >/dev/null; then fail "Inspection failed: $(jq -r .error_code <<< "$observation")"; fi
  jq -e '.state == "completed" and any(.result.endpoints[]; .protocol == "anytls" and .port == 24403)' <<< "$observation" >/dev/null
}
wait_for 'automatic inspection of TLS endpoint' inspection_ready
sudo -n jq -e '.inbounds[0].users == [] and .inbounds[0].tls.enabled' "$config/config.json" >/dev/null
timeout 8s openssl s_client -connect 127.0.0.1:24403 -servername compose.test.invalid -verify_return_error \
  -verify_hostname compose.test.invalid -CAfile "$work/cert.pem" -no_ign_eof </dev/null >/dev/null 2>&1
sudo -n sh "$work/install.sh"
[[ $(docker container inspect --format '{{.Id}}' "$container") == "$container_id" ]] || fail 'Retry replaced a registered container.'
credential_hash=$(sudo -n sha256sum "$state/agent.json" | cut -d' ' -f1)
ledger=$(sudo -n jq -er .ledger_id "$state/ledger.json")
seq=$(sudo -n jq -er .snapshot_seq "$state/ledger.json")
epoch=$(sudo -n jq -er .source_epoch "$state/ledger.json")
sudo -n docker compose --env-file "$project/.env" -p sbctl-node -f "$project/compose.yaml" up -d --force-recreate
[[ $(docker container inspect --format '{{.Id}}' "$container") != "$container_id" ]] || fail 'Compose did not recreate the container.'
recovered() {
  local sampled_at
  sampled_at=$(sudo -n jq -er --arg id "$ledger" --argjson seq "$seq" --arg old_epoch "$epoch" 'select(.ledger_id == $id and .snapshot_seq > $seq and (.source_epoch | type == "string") and .source_epoch != $old_epoch) | .sampled_at' "$state/ledger.json") || return 1
  "${http[@]}" "$api_node" | jq -e --arg stamp "$sampled_at" '.agent_state == "online" and .live_fresh and .quality.sampled_at >= $stamp' >/dev/null
}
wait_for 'same ledger and new sample at the controller' recovered
[[ $(sudo -n sha256sum "$state/agent.json" | cut -d' ' -f1) == "$credential_hash" ]] || fail 'Agent identity changed after recreation.'
printf '%s\n' 'PASS pinned Compose image, real TLS endpoint, registration, automatic inspection, idempotent reinstall and persistent identity/ledger after recreation.'
