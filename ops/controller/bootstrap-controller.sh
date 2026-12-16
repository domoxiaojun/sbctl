#!/usr/bin/env bash
# Bootstrap a containerized sbctl controller on a Linux host without installing a host sbctl binary.
set -euo pipefail

[[ ${EUID:-$(id -u)} -eq 0 ]] || { echo "Please run as root (need chown 10001/10003 and Docker access)." >&2; exit 1; }
command -v docker >/dev/null || { echo "docker is required." >&2; exit 1; }
docker compose version >/dev/null || { echo "docker compose v2 plugin is required." >&2; exit 1; }

SCRIPT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
ROOT=${SBCTL_ROOT:-/opt/sbctl}
IMAGE=${SBCTL_IMAGE:-ghcr.io/domoxiaojun/sbctl:latest}
DOMAIN=${SBCTL_DOMAIN:-}
PUBLIC_BASE_URL=${SBCTL_PUBLIC_BASE_URL:-${DOMAIN:+https://$DOMAIN}}
TAILSCALE_IP=${SBCTL_TAILSCALE_IP:-}

if [[ -z "$TAILSCALE_IP" ]] && command -v tailscale >/dev/null 2>&1; then
  TAILSCALE_IP=$(tailscale ip -4 2>/dev/null | head -n1 || true)
fi
if [[ -z "$TAILSCALE_IP" ]] && command -v ip >/dev/null 2>&1; then
  TAILSCALE_IP=$(ip -o -4 addr show dev tailscale0 2>/dev/null | awk '{split($4,a,"/"); print a[1]}' | head -n1 || true)
fi

[[ -n "$DOMAIN" ]] || { echo "Set SBCTL_DOMAIN (e.g. panel.example.com) before running." >&2; exit 1; }
[[ "$DOMAIN" =~ ^[A-Za-z0-9.-]+$ ]] || { echo "Invalid SBCTL_DOMAIN format: $DOMAIN" >&2; exit 1; }
[[ -n "$PUBLIC_BASE_URL" ]] || { echo "Set SBCTL_PUBLIC_BASE_URL (e.g. https://panel.example.com)." >&2; exit 1; }
[[ -n "$TAILSCALE_IP" ]] || { echo "Set SBCTL_TAILSCALE_IP (tailscale0 IPv4 address of this controller)." >&2; exit 1; }
[[ "$TAILSCALE_IP" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "Invalid SBCTL_TAILSCALE_IP format: $TAILSCALE_IP" >&2; exit 1; }

COMPOSE_SRC=${SBCTL_COMPOSE_FILE:-$SCRIPT_DIR/compose.yaml}
[[ -f "$COMPOSE_SRC" ]] || { echo "Missing compose.yaml at $COMPOSE_SRC" >&2; exit 1; }

install -d -m 0755 "$ROOT" "$ROOT/config" "$ROOT/data" "$ROOT/backups"
command -v flock >/dev/null || { echo "flock is required for exclusive initialization." >&2; exit 1; }
exec 9>"$ROOT/.bootstrap.lock"
flock -n 9 || { echo "Another bootstrap-controller.sh run is already in progress." >&2; exit 1; }

# initialize writes the databases before the staged key and password are
# installed. A retry must not create a new key or open a partial data set.
for pending in "$ROOT/data/control"/.init.*; do
  [[ ! -e "$pending" ]] || { echo "Interrupted initialization at $pending; recover and verify before retrying." >&2; exit 1; }
done
if [[ -e "$ROOT/data/control/control.db" ]]; then
  for required in data/control/control.db data/traffic/traffic.db config/master.key config/server.toml; do
    [[ -f "$ROOT/$required" && -s "$ROOT/$required" ]] || { echo "Incomplete controller state: check $ROOT/$required before startup." >&2; exit 1; }
  done
else
  for existing in config/master.key config/admin.initial data/control/control.db-{wal,shm} data/traffic/traffic.db{,-wal,-shm}; do
    [[ ! -e "$ROOT/$existing" ]] || { echo "Refusing to initialize over $ROOT/$existing without control.db" >&2; exit 1; }
  done
fi

install -d -m 0700 -o 10001 -g 10001 "$ROOT/data/control" "$ROOT/data/traffic" "$ROOT/backups/controller"
install -d -m 0755 -o 10001 -g 10001 "$ROOT/data/publication" "$ROOT/data/publication/subscriptions" "$ROOT/data/inventory" "$ROOT/data/telemetry"
install -d -m 0755 -o 10003 -g 10003 "$ROOT/data/subscription-access"
install -d -m 0755 "$ROOT/data/discovery"

if [[ "$COMPOSE_SRC" != "$ROOT/compose.yaml" ]]; then
  install -m 0644 "$COMPOSE_SRC" "$ROOT/compose.yaml"
fi
if [[ -f "$SCRIPT_DIR/backup-docker.sh" && "$SCRIPT_DIR/backup-docker.sh" != "$ROOT/backup-docker.sh" ]]; then
  install -m 0750 -o 0 -g 0 "$SCRIPT_DIR/backup-docker.sh" "$ROOT/backup-docker.sh"
fi

if [[ ! -f "$ROOT/.env" ]]; then
  cat > "$ROOT/.env" <<EOF
SBCTL_ROOT=$ROOT
SBCTL_IMAGE=$IMAGE
SBCTL_TAILSCALE_IP=$TAILSCALE_IP
SBCTL_AGENT_LISTEN=$TAILSCALE_IP:18100
SBCTL_TRUSTED_PROXIES=${SBCTL_TRUSTED_PROXIES:-127.0.0.1,::1}
SBCTL_BACKUP_DIR=$ROOT/backups/controller
EOF
  chown 0:10001 "$ROOT/.env"
  chmod 0640 "$ROOT/.env"
fi

if [[ ! -f "$ROOT/config/server.toml" ]]; then
  cat > "$ROOT/config/server.toml" <<EOF
public_base_url = "$PUBLIC_BASE_URL"
allowed_origins = ["https://$DOMAIN"]
agent_control_url = "http://$TAILSCALE_IP:18100"
control_db = "/data/control/control.db"
traffic_db = "/data/traffic/traffic.db"
traffic_snapshot = "/data/telemetry/traffic.json"
public_dir = "/data/publication/subscriptions"
public_access_dir = "/data/subscription-access"
backup_dir = "/data/backups"
inventory_file = "/data/inventory/nodes.json"
discovery_file = "/data/discovery/tailscale.json"
key_file = "/run/secrets/master.key"
web_dir = "/opt/sbctl/web"
secure_cookie = true
session_seconds = 28800
max_users = 100
stale_seconds = 180
sync_seconds = 15
trusted_proxies = ["127.0.0.1", "::1"]
connection_retention_days = 90
max_connection_rows = 500000
tls_auto_check_hours = 24
EOF
  chown 0:10001 "$ROOT/config/server.toml"
  chmod 0640 "$ROOT/config/server.toml"
fi

if [[ ! -f "$ROOT/data/control/control.db" ]]; then
  umask 077
  # The operator may already have pinned a different image in .env.
  init_image=$(docker compose --env-file "$ROOT/.env" -f "$ROOT/compose.yaml" config --images api | sort -u)
  [[ -n "$init_image" && "$init_image" != *[[:space:]]* ]] || { echo "Expected one api image from Compose." >&2; exit 1; }
  init_out="$(mktemp -d "$ROOT/data/control/.init.XXXXXX")"
  cleanup_init() {
    # Never delete the only copy of the key if initialization was interrupted.
    rmdir "$init_out" 2>/dev/null || echo "Initialization failed; preserve $init_out and both databases for offline recovery." >&2
  }
  trap cleanup_init EXIT
  chown 10001:10001 "$init_out"
  chmod 0700 "$init_out"
  docker run --rm --user 10001:10001 \
    -v "$ROOT/config/server.toml:/init-config/server.toml:ro" \
    -v "$init_out:/init-out:rw" \
    -v "$ROOT/data/control:/data/control:rw" \
    -v "$ROOT/data/traffic:/data/traffic:rw" \
    -v "$ROOT/data/publication:/data/publication:rw" \
    -v "$ROOT/data/telemetry:/data/telemetry:rw" \
    -v "$ROOT/data/inventory:/data/inventory:rw" \
    --entrypoint /bin/sh "$init_image" -ceu '
      awk "{gsub(\"/run/secrets/master.key\", \"/init-out/master.key\"); print}" /init-config/server.toml > /tmp/init-server.toml
      SBCTL_CONFIG=/tmp/init-server.toml /opt/sbctl/bin/sbctl initialize --password-file /init-out/admin.initial
      rm -f /tmp/init-server.toml
    '
  for generated in "$init_out/master.key" "$init_out/admin.initial" "$ROOT/data/control/control.db" "$ROOT/data/traffic/traffic.db"; do
    [[ -s "$generated" && -f "$generated" ]] || { echo "Incomplete initialization: $generated" >&2; exit 1; }
  done
  install -o 10001 -g 10001 -m 0600 "$init_out/master.key" "$ROOT/config/master.key"
  install -o 0 -g 0 -m 0600 "$init_out/admin.initial" "$ROOT/config/admin.initial"
  rm -rf "$init_out"
  trap - EXIT
fi

docker compose --env-file "$ROOT/.env" -f "$ROOT/compose.yaml" up -d

probe_ready=false
for _ in $(seq 1 30); do
  if docker compose --env-file "$ROOT/.env" -f "$ROOT/compose.yaml" exec -T api /opt/sbctl/bin/sbctl healthcheck http://127.0.0.1:18100/readyz >/dev/null 2>&1 \
    && docker compose --env-file "$ROOT/.env" -f "$ROOT/compose.yaml" exec -T subscriptions /opt/sbctl/bin/sbctl healthcheck http://127.0.0.1:18101/healthz >/dev/null 2>&1 \
    && docker compose --env-file "$ROOT/.env" -f "$ROOT/compose.yaml" exec -T api /opt/sbctl/bin/sbctl healthcheck "http://${TAILSCALE_IP}:18100/healthz" >/dev/null 2>&1; then
    probe_ready=true
    break
  fi
  sleep 1
done

if [[ "$probe_ready" == "true" ]]; then
  printf 'sbctl controller is ready at http://127.0.0.1:18100 (subscriptions: 127.0.0.1:18101, agent: %s:18100)\n' "$TAILSCALE_IP"
  if [[ -f "$ROOT/config/admin.initial" ]]; then
    printf 'Initial admin password file: %s/config/admin.initial (change after first login and delete the file)\n' "$ROOT"
  fi
  exit 0
fi

echo "Controller started, but health checks did not become ready in time. Check logs:" >&2
docker compose --env-file "$ROOT/.env" -f "$ROOT/compose.yaml" logs --tail 50 api subscriptions >&2 || true
exit 1
