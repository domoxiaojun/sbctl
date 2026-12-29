#!/usr/bin/env bash
set -euo pipefail

[[ "$DIGEST" =~ ^sha256:[a-f0-9]{64}$ ]]
docker pull --platform "linux/$ARCH" "$IMAGE@$DIGEST"
docker tag "$IMAGE@$DIGEST" sbctl:candidate
printf '%s@%s\n' "$IMAGE" "$DIGEST" > "release/image-$ARCH.txt"
printf '%s\n' "$COMMIT" > "release/commit-$ARCH.txt"
test "v$(docker run --rm --network none sbctl:candidate version | jq -r .version)" = "$GITHUB_REF_NAME"
sub_tmp="$(mktemp -d)"
ctrl_tmp="$(mktemp -d)"
cleanup_smoke() {
  local rc=$?
  if [ "$rc" -ne 0 ]; then
    {
      echo "=== docker ps -a ==="
      docker ps -a || true
      echo "=== docker logs sbctl-smoke ==="
      docker logs sbctl-smoke 2>&1 || true
      echo "=== docker logs sbctl-serve-smoke ==="
      docker logs sbctl-serve-smoke 2>&1 || true
    } >&2
  fi
  docker rm -f sbctl-smoke sbctl-serve-smoke >/dev/null 2>&1 || true
  rm -rf "$sub_tmp" "$ctrl_tmp" || true
}
trap cleanup_smoke EXIT
wait_healthz() {
  local name="$1" url="$2" resp=""
  for _ in $(seq 1 30); do
    if resp="$(curl --fail --silent --max-time 2 "$url" 2>/dev/null)" && [ -n "$resp" ]; then
      jq -e --arg version "${GITHUB_REF_NAME#v}" '.status == "ok" and .version == $version' <<< "$resp" >/dev/null
      return 0
    fi
    if [ "$(docker inspect -f '{{.State.Running}}' "$name" 2>/dev/null || echo false)" != "true" ]; then
      echo "Container $name exited prematurely" >&2
      return 1
    fi
    sleep 0.5
  done
  echo "Timed out waiting for $url" >&2
  return 1
}

sub_tok="smoke-sub-token-0123456789abcdef0123456789"
sub_key="$(printf '%s' "$sub_tok" | sha256sum | awk '{print $1}')"
mkdir -p "$sub_tmp/subs/data/$sub_key/1" "$sub_tmp/access"
printf 'proxies:\n  - name: smoke\n' > "$sub_tmp/subs/data/$sub_key/1/mihomo.yaml"
mihomo_hash="$(sha256sum "$sub_tmp/subs/data/$sub_key/1/mihomo.yaml" | awk '{print $1}')"
jq -nc --arg k "$sub_key" --arg h "$mihomo_hash" '{($k): {revision: 1, files: {"mihomo.yaml": $h}}}' > "$sub_tmp/subs/index.json"
chmod 0755 "$sub_tmp"
chmod -R a+rX "$sub_tmp/subs"
chmod 0777 "$sub_tmp/access"

docker run -d --name sbctl-smoke --read-only --cap-drop ALL -u 10003:10003 -p 127.0.0.1:18081:8080 \
  -v "$sub_tmp/subs:/data/subscriptions:ro" \
  -v "$sub_tmp/access:/data/subscription-access" \
  -e SBCTL_PUBLIC_DIR=/data/subscriptions \
  -e SBCTL_ACCESS_DIR=/data/subscription-access \
  -e SBCTL_TRUSTED_PROXIES="127.0.0.1,::1,172.16.0.0/12,192.168.0.0/16,10.0.0.0/8" \
  sbctl:candidate subscriptions --listen :8080
wait_healthz sbctl-smoke http://127.0.0.1:18081/healthz
sub_body="$(curl --fail --silent -H 'X-Forwarded-For: 203.0.113.5' "http://127.0.0.1:18081/s/$sub_tok/mihomo.yaml")"
grep -q 'name: smoke' <<< "$sub_body"
access_log="$sub_tmp/access/$sub_key.jsonl"
for _ in $(seq 1 50); do
  if [ -s "$access_log" ]; then break; fi
  sleep 0.1
done
jq -e 'select(.ip == "203.0.113.5" and .format == "mihomo.yaml")' "$access_log" >/dev/null
test "$(curl --silent --output /dev/null --write-out '%{http_code}' http://127.0.0.1:18081/api/v1/users)" = 404

mkdir -p "$ctrl_tmp"/{etc,control,traffic,telemetry,publication/subscriptions,access,inventory,discovery}
printf '%s\n' \
  'control_db = "/data/control/control.db"' \
  'traffic_db = "/data/traffic/traffic.db"' \
  'traffic_snapshot = "/data/telemetry/traffic.json"' \
  'public_dir = "/data/publication/subscriptions"' \
  'public_access_dir = "/data/subscription-access"' \
  'key_file = "/data/control/master.key"' \
  'public_base_url = "https://smoke.example.test"' \
  'allowed_origins = ["https://smoke.example.test"]' \
  'inventory_file = "/data/inventory/nodes.json"' \
  'discovery_file = "/data/discovery/tailscale.json"' \
  > "$ctrl_tmp/etc/config.toml"
chmod 0755 "$ctrl_tmp" "$ctrl_tmp/etc" "$ctrl_tmp/discovery"
chmod 0644 "$ctrl_tmp/etc/config.toml"
chmod 0777 "$ctrl_tmp/control" "$ctrl_tmp/traffic" "$ctrl_tmp/telemetry" "$ctrl_tmp/publication" "$ctrl_tmp/publication/subscriptions" "$ctrl_tmp/access" "$ctrl_tmp/inventory"

printf 'SmokeAdminPass!2026\n' | docker run --rm -i \
  -e SBCTL_CONFIG=/etc/sbctl/config.toml \
  -v "$ctrl_tmp/etc/config.toml:/etc/sbctl/config.toml:ro" \
  -v "$ctrl_tmp/control:/data/control" \
  -v "$ctrl_tmp/traffic:/data/traffic" \
  -v "$ctrl_tmp/telemetry:/data/telemetry" \
  -v "$ctrl_tmp/publication:/data/publication" \
  -v "$ctrl_tmp/access:/data/subscription-access" \
  -v "$ctrl_tmp/inventory:/data/inventory" \
  -v "$ctrl_tmp/discovery:/data/discovery:ro" \
  sbctl:candidate initialize --login-name admin --password-stdin

docker run -d --name sbctl-serve-smoke --read-only --cap-drop ALL --tmpfs /tmp:size=32m,mode=1777 -p 127.0.0.1:18080:8080 \
  -e SBCTL_CONFIG=/etc/sbctl/config.toml \
  -v "$ctrl_tmp/etc/config.toml:/etc/sbctl/config.toml:ro" \
  -v "$ctrl_tmp/control:/data/control" \
  -v "$ctrl_tmp/traffic:/data/traffic" \
  -v "$ctrl_tmp/telemetry:/data/telemetry" \
  -v "$ctrl_tmp/publication:/data/publication" \
  -v "$ctrl_tmp/access:/data/subscription-access:ro" \
  -v "$ctrl_tmp/inventory:/data/inventory" \
  -v "$ctrl_tmp/discovery:/data/discovery:ro" \
  sbctl:candidate serve --listen :8080
wait_healthz sbctl-serve-smoke http://127.0.0.1:18080/healthz
test "$(curl --silent --output /dev/null --write-out '%{http_code}' http://127.0.0.1:18080/)" = 200
smoke_login="$(curl --fail --silent --show-error -D "$ctrl_tmp/login.headers" \
  -H 'Origin: https://smoke.example.test' -H 'Content-Type: application/json' \
  -d '{"login_name":"admin","password":"SmokeAdminPass!2026"}' \
  http://127.0.0.1:18080/api/v1/session)"
smoke_csrf="$(jq -er '.csrf_token' <<< "$smoke_login")"
smoke_cookie="$(tr -d '\r' < "$ctrl_tmp/login.headers" | sed -n 's/^[Ss]et-[Cc]ookie: sbctl_session=\([^;]*\);.*/\1/p' | head -n1)"
test -n "$smoke_cookie"
smoke_enroll_code="$(curl --silent --output "$ctrl_tmp/enroll.json" --write-out '%{http_code}' \
  -H 'Origin: https://smoke.example.test' \
  -H "Cookie: sbctl_session=$smoke_cookie" \
  -H "X-CSRF-Token: $smoke_csrf" \
  -H 'Idempotency-Key: smoke-tz-enroll-0001' \
  -H 'Content-Type: application/json' \
  -d '{"draft":{"id":"node_tz_smoke","name":"TZ Smoke","region":"us","location":"Los Angeles","group_id":"grp_us","group_name":"US Group","connection":{"address":"100.70.0.88"}},"billing":{"quota_bytes":"107374182400","reset_day":1,"accounting_mode":"both","warn_percent":80,"source":"inbounds","cycle_timezone":"America/Los_Angeles"},"control_url":"http://100.64.0.1:18100"}' \
  http://127.0.0.1:18080/api/v1/nodes/enroll)"
test "$smoke_enroll_code" = 201
jq -e '.node_id == "node_tz_smoke"' "$ctrl_tmp/enroll.json" >/dev/null

# 验证 /readyz、--agent-listen 隔离、/metrics 回环鉴权及完整生产冒烟脚本
docker rm -f sbctl-smoke sbctl-serve-smoke >/dev/null 2>&1 || true
docker run -d --name sbctl-serve-smoke --read-only --cap-drop ALL --tmpfs /tmp:size=32m,mode=1777 \
  -p 127.0.0.1:18080:8080 -p 127.0.0.1:18090:8090 \
  -e SBCTL_CONFIG=/etc/sbctl/config.toml \
  -v "$ctrl_tmp/etc/config.toml:/etc/sbctl/config.toml:ro" \
  -v "$ctrl_tmp/control:/data/control" \
  -v "$ctrl_tmp/traffic:/data/traffic" \
  -v "$ctrl_tmp/telemetry:/data/telemetry" \
  -v "$ctrl_tmp/publication:/data/publication" \
  -v "$ctrl_tmp/access:/data/subscription-access:ro" \
  -v "$ctrl_tmp/inventory:/data/inventory" \
  -v "$ctrl_tmp/discovery:/data/discovery:ro" \
  sbctl:candidate serve --listen :8080 --agent-listen :8090
wait_healthz sbctl-serve-smoke http://127.0.0.1:18080/healthz
curl --fail --silent http://127.0.0.1:18080/readyz | jq -e '.status == "ready"' >/dev/null
test "$(curl --silent --output /dev/null --write-out '%{http_code}' http://127.0.0.1:18080/api/v1/agent/poll)" = 404
curl --fail --silent http://127.0.0.1:18090/healthz >/dev/null
docker exec sbctl-serve-smoke /opt/sbctl/bin/sbctl healthcheck http://127.0.0.1:8080/metrics
test "$(curl --silent --output /dev/null --write-out '%{http_code}' -H 'X-Forwarded-For: 203.0.113.9' http://127.0.0.1:18080/metrics)" = 403
bash scripts/production-smoke.sh "dist/linux-$ARCH/sbctl"
