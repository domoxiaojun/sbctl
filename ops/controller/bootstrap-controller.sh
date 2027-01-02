#!/usr/bin/env bash
# Bootstrap a containerized sbctl controller on a Linux host without installing a host sbctl binary.
set -euo pipefail

# Inspect the same Compose model that will run. Never source an operator's .env
# as shell code. Only return the project, image and API listen address.
controller_target() {
  local root=$1 env_file=$2 compose_file=$3
  docker compose --project-directory "$root" --env-file "$env_file" -f "$compose_file" config --format json |
    jq -er --arg root "$root" '
      .services.api as $api |
      ($api.command | index("--listen")) as $idx |
      ($api.volumes | map({key: .target, value: .source}) | from_entries) as $mounts |
      select($idx != null and ($api.image | length) > 0 and
        $api.image == .services.subscriptions.image and
        $mounts["/data/control"] == ($root + "/data/control") and
        $mounts["/data/traffic"] == ($root + "/data/traffic") and
        $mounts["/opt/sbctl/config/server.toml"] == ($root + "/config/server.toml") and
        $mounts["/run/secrets/master.key"] == ($root + "/config/master.key")) |
      [.name, $api.image, $api.command[$idx + 1]] | @tsv'
}

check_controller_target() {
  local root=$1 env_file=$2 compose_file=$3 target persisted project image listen members id owner
  target=$(controller_target "$root" "$env_file" "$compose_file") || {
    echo 'Check Compose controller mounts, image and API listener against SBCTL_ROOT.' >&2; return 1;
  }
  persisted=$(unset SBCTL_IMAGE SBCTL_LISTEN SBCTL_SUBSCRIPTIONS_LISTEN SBCTL_ROOT COMPOSE_PROJECT_NAME
    controller_target "$root" "$env_file" "$compose_file") || {
    echo 'The saved .env must work without shell overrides.' >&2; return 1;
  }
  [[ "$target" == "$persisted" ]] || {
    echo 'Compose project, image or API listener differs from .env; update .env or unset the override before retrying.' >&2; return 1;
  }
  read -r project image listen <<< "$target"
  local host="${listen%:*}" port="${listen##*:}"
  [[ -n "$project" && -n "$image" && -n "$host" && "$host" != "0.0.0.0" && "$host" != "[::]" && "$host" != "::" && "$port" =~ ^[1-9][0-9]{0,4}$ && "$port" -le 65535 ]] || {
    echo 'The Compose API listener must bind an explicit non-wildcard host:port (e.g. 127.0.0.1:18100).' >&2; return 1;
  }
  # Host networking and a fixed project name mean a different root does not
  # isolate a second deployment. Check stopped containers as well.
  members=$(docker container ls -aq --filter "label=com.docker.compose.project=$project") || return 1
  while read -r id; do
    [[ -n "$id" ]] || continue
    owner=$(docker container inspect --format '{{index .Config.Labels "com.docker.compose.project.working_dir"}}' "$id") || return 1
    [[ "$owner" == /* && "$owner" -ef "$root" ]] || {
      echo "Refusing to replace Compose project $project owned by another directory." >&2; return 1;
    }
  done <<< "$members"
  printf '%s\t%s\n' "$image" "$listen"
}

format_toml_string_array() {
  local raw=$1 item out=''
  IFS=',' read -r -a items <<< "$raw"
  for item in "${items[@]}"; do
    item="${item#"${item%%[![:space:]]*}"}"
    item="${item%"${item##*[![:space:]]}"}"
    [[ -n "$item" ]] || continue
    [[ "$item" =~ ^[0-9a-fA-F.:/]+$ ]] || {
      echo "Invalid IP/CIDR entry: $item" >&2; return 1;
    }
    [[ "$item" != "0.0.0.0/0" && "$item" != "::/0" ]] || {
      echo "Refusing wildcard CIDR entry: $item" >&2; return 1;
    }
    [[ -z "$out" ]] || out+=', '
    out+="\"$item\""
  done
  printf '[%s]\n' "$out"
}

check_local_image() {
  local image=$1
  [[ "$image" == "${SBCTL_IMAGE:-}" && "${image##*/}" == *:* && "$image" != *:latest ]] || {
    echo 'SBCTL_LOCAL_ONLY=1 requires an explicit SBCTL_IMAGE tag (not latest) or digest.' >&2; return 1;
  }
  docker image inspect "$image" >/dev/null || {
    echo 'Controller image not found locally; build or load the exact candidate first.' >&2; return 1;
  }
}

# The preflight functions are also exercised without root or Docker in CI.
if [[ "${BASH_SOURCE[0]}" != "$0" ]]; then return 0; fi

[[ ${EUID:-$(id -u)} -eq 0 ]] || { echo "Please run as root (need chown 10001/10003 and Docker access)." >&2; exit 1; }
command -v jq >/dev/null || { echo "jq is required to validate the Compose model." >&2; exit 1; }
# Host paths and interface checks below refer to this machine, not a remote context.
unset DOCKER_CONTEXT
export DOCKER_HOST=unix:///var/run/docker.sock
command -v docker >/dev/null || { echo "docker is required." >&2; exit 1; }
docker compose version >/dev/null || { echo "docker compose v2 plugin is required." >&2; exit 1; }

SCRIPT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
ROOT=$(realpath -m -- "${SBCTL_ROOT:-/opt/sbctl}")
[[ "$ROOT" != / ]] || { echo "Refusing to install at filesystem root." >&2; exit 1; }
IMAGE=${SBCTL_IMAGE:-ghcr.io/domoxiaojun/sbctl:latest}
DOMAIN=${SBCTL_DOMAIN:-}
PUBLIC_BASE_URL=${SBCTL_PUBLIC_BASE_URL:-${DOMAIN:+https://$DOMAIN}}
AGENT_CONTROL_URL=${SBCTL_AGENT_CONTROL_URL:-${DOMAIN:+https://$DOMAIN}}
API_LISTEN=${SBCTL_LISTEN:-127.0.0.1:18100}
SUB_LISTEN=${SBCTL_SUBSCRIPTIONS_LISTEN:-127.0.0.1:18101}
AGENT_ALLOWED_CIDRS_TOML=$(format_toml_string_array "${SBCTL_AGENT_ALLOWED_CIDRS:-}")
TRUSTED_PROXIES_TOML=$(format_toml_string_array "${SBCTL_TRUSTED_PROXIES:-127.0.0.1,::1}")

[[ -n "$DOMAIN" ]] || { echo "Set SBCTL_DOMAIN (e.g. panel.example.com) before running." >&2; exit 1; }
[[ "$DOMAIN" =~ ^[A-Za-z0-9.-]+$ ]] || { echo "Invalid SBCTL_DOMAIN format: $DOMAIN" >&2; exit 1; }
[[ -n "$PUBLIC_BASE_URL" ]] || { echo "Set SBCTL_PUBLIC_BASE_URL (e.g. https://panel.example.com)." >&2; exit 1; }
[[ "$PUBLIC_BASE_URL" =~ ^https?://[A-Za-z0-9._:/-]+$ ]] || { echo "Invalid SBCTL_PUBLIC_BASE_URL format: $PUBLIC_BASE_URL" >&2; exit 1; }
[[ "$AGENT_CONTROL_URL" =~ ^https?://[A-Za-z0-9._:/-]+$ ]] || { echo "Invalid SBCTL_AGENT_CONTROL_URL format: $AGENT_CONTROL_URL" >&2; exit 1; }
for _val in "$ROOT" "$IMAGE" "$API_LISTEN" "$SUB_LISTEN" "${SBCTL_TRUSTED_PROXIES:-}"; do
  [[ "$_val" != *$'\n'* && "$_val" != *$'\r'* ]] || { echo "Control characters/newlines are not allowed in bootstrap env values." >&2; exit 1; }
done
COMPOSE_SRC=${SBCTL_COMPOSE_FILE:-$SCRIPT_DIR/compose.yaml}
[[ -f "$COMPOSE_SRC" ]] || { echo "Missing compose.yaml at $COMPOSE_SRC" >&2; exit 1; }

mkdir -p -- "$ROOT"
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

env_file="$ROOT/.env"
if [[ ! -f "$env_file" ]]; then
  env_file=$(mktemp "$ROOT/.env.init.XXXXXX")
  trap 'rm -f -- "$env_file"' EXIT
  cat > "$env_file" <<EOF
SBCTL_ROOT=$ROOT
SBCTL_IMAGE=$IMAGE
SBCTL_LISTEN=$API_LISTEN
SBCTL_SUBSCRIPTIONS_LISTEN=$SUB_LISTEN
SBCTL_TRUSTED_PROXIES=${SBCTL_TRUSTED_PROXIES:-127.0.0.1,::1}
SBCTL_BACKUP_DIR=$ROOT/backups/controller
EOF
fi
target=$(check_controller_target "$ROOT" "$env_file" "$COMPOSE_SRC")
read -r init_image api_listen <<< "$target"
pull_args=()
case "${SBCTL_LOCAL_ONLY:-0}" in
  0) ;;
  1) check_local_image "$init_image"; pull_args=(--pull never) ;;
  *) echo 'SBCTL_LOCAL_ONLY must be 0 or 1.' >&2; exit 1 ;;
esac
if [[ "$env_file" != "$ROOT/.env" ]]; then
  chown 0:10001 "$env_file"
  chmod 0640 "$env_file"
  mv -- "$env_file" "$ROOT/.env"
  trap - EXIT
fi

install -d -m 0755 "$ROOT/config" "$ROOT/backups"
install -d -m 0710 -o 0 -g 10001 "$ROOT/data"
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

if [[ ! -f "$ROOT/config/server.toml" ]]; then
  cat > "$ROOT/config/server.toml" <<EOF
public_base_url = "$PUBLIC_BASE_URL"
allowed_origins = ["https://$DOMAIN"]
agent_control_url = "$AGENT_CONTROL_URL"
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
session_seconds = 7776000
max_users = 100
stale_seconds = 180
sync_seconds = 15
agent_allowed_cidrs = $AGENT_ALLOWED_CIDRS_TOML
trusted_proxies = $TRUSTED_PROXIES_TOML
connection_retention_days = 90
max_connection_rows = 500000
tls_auto_check_hours = 24
EOF
  chown 0:10001 "$ROOT/config/server.toml"
  chmod 0640 "$ROOT/config/server.toml"
fi

if [[ ! -f "$ROOT/data/control/control.db" ]]; then
  umask 077
  init_out="$(mktemp -d "$ROOT/data/control/.init.XXXXXX")"
  cleanup_init() {
    # Never delete the only copy of the key if initialization was interrupted.
    rmdir "$init_out" 2>/dev/null || echo "Initialization failed; preserve $init_out and both databases for offline recovery." >&2
  }
  trap cleanup_init EXIT
  chown 10001:10001 "$init_out"
  chmod 0700 "$init_out"
  docker run --rm "${pull_args[@]}" --user 10001:10001 \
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

# Run Compose strictly from the persisted .env so one-shot bootstrap shell vars
# (such as SBCTL_AGENT_ALLOWED_CIDRS) are never baked into containers over server.toml.
(
  unset SBCTL_ROOT SBCTL_IMAGE SBCTL_LISTEN SBCTL_SUBSCRIPTIONS_LISTEN \
    SBCTL_AGENT_ALLOWED_CIDRS SBCTL_TRUSTED_PROXIES SBCTL_UPDATER_URL \
    SBCTL_UPDATER_SECRET SBCTL_BACKUP_DIR COMPOSE_PROJECT_NAME
  docker compose --env-file "$ROOT/.env" -f "$ROOT/compose.yaml" up -d "${pull_args[@]}"
)

sub_listen=$(
  unset SBCTL_ROOT SBCTL_IMAGE SBCTL_LISTEN SBCTL_SUBSCRIPTIONS_LISTEN \
    SBCTL_AGENT_ALLOWED_CIDRS SBCTL_TRUSTED_PROXIES SBCTL_UPDATER_URL \
    SBCTL_UPDATER_SECRET SBCTL_BACKUP_DIR COMPOSE_PROJECT_NAME
  docker compose --project-directory "$ROOT" --env-file "$ROOT/.env" -f "$ROOT/compose.yaml" config --format json 2>/dev/null |
    jq -r '.services.subscriptions as $sub | ($sub.command | index("--listen")) as $idx | if $idx != null then $sub.command[$idx + 1] else empty end' 2>/dev/null || true
)
[[ -n "$sub_listen" ]] || sub_listen=$SUB_LISTEN

probe_ready=false
for _ in $(seq 1 30); do
  if docker compose --env-file "$ROOT/.env" -f "$ROOT/compose.yaml" exec -T api /opt/sbctl/bin/sbctl healthcheck "http://${api_listen}/readyz" >/dev/null 2>&1 \
    && docker compose --env-file "$ROOT/.env" -f "$ROOT/compose.yaml" exec -T subscriptions /opt/sbctl/bin/sbctl healthcheck "http://${sub_listen}/healthz" >/dev/null 2>&1; then
    probe_ready=true
    break
  fi
  sleep 1
done

if [[ "$probe_ready" == "true" ]]; then
  printf 'sbctl controller is ready at http://%s (subscriptions: %s)\n' "$api_listen" "$sub_listen"
  if [[ -f "$ROOT/config/admin.initial" ]]; then
    printf 'Initial admin password file: %s/config/admin.initial (change after first login and delete the file)\n' "$ROOT"
  fi
  exit 0
fi

echo "Controller started, but health checks did not become ready in time. Check logs:" >&2
docker compose --env-file "$ROOT/.env" -f "$ROOT/compose.yaml" logs --tail 50 api subscriptions >&2 || true
exit 1
