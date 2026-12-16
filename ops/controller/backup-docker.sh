#!/usr/bin/env bash
# Run a consistent SQLite online backup via the running api container, and optionally verify restore in isolation.
set -euo pipefail

ROOT=${SBCTL_ROOT:-/opt/sbctl}
COMPOSE_FILE=${SBCTL_COMPOSE_FILE:-$ROOT/compose.yaml}
ENV_FILE=${SBCTL_ENV_FILE:-$ROOT/.env}
KEEP=${SBCTL_BACKUP_KEEP:-14}
VERIFY=false

while [[ $# -gt 0 ]]; do
  case "$1" in
    --verify)
      VERIFY=true
      shift
      ;;
    --keep)
      KEEP=${2:?missing --keep value}
      shift 2
      ;;
    *)
      echo "Usage: $0 [--verify] [--keep N]" >&2
      exit 1
      ;;
  esac
done
[[ "$KEEP" =~ ^(0|[1-9][0-9]{0,8})$ ]] || { echo "Invalid backup retention count" >&2; exit 1; }

# A bind mount checked on this host cannot validate a remote Docker context.
unset DOCKER_CONTEXT
export DOCKER_HOST=unix:///var/run/docker.sock
compose_args=(-f "$COMPOSE_FILE")
if [[ -f "$ENV_FILE" ]]; then
  compose_args=(--env-file "$ENV_FILE" "${compose_args[@]}")
fi

# Resolve the running writer once. A pending .env edit or a retagged image
# must not change the binary or the host mounts used to verify this snapshot.
api_id=$(docker compose "${compose_args[@]}" ps -q api)
[[ "$api_id" =~ ^[a-f0-9]{12,64}$ ]] || { echo "Expected exactly one running api container" >&2; exit 1; }
# Compose project names are host-wide, not scoped to a working directory.
# Even a non-verify run can prune snapshots; reject the wrong writer first.
owner=$(docker container inspect --format '{{index .Config.Labels "com.docker.compose.project.working_dir"}}' "$api_id")
control_dir=$(docker container inspect --format '{{range .Mounts}}{{if eq .Destination "/data/control"}}{{.Source}}{{end}}{{end}}' "$api_id")
[[ "$owner" == /* && "$owner" -ef "$(dirname -- "$COMPOSE_FILE")" &&
   "$control_dir" == /* && -d "$control_dir" && "$control_dir" -ef "$ROOT/data/control" ]] || {
  echo "Refusing to back up an api container from a different Compose project directory or control volume." >&2; exit 1;
}
if [[ "$VERIFY" == "true" ]]; then
  image=$(docker container inspect --format '{{.Image}}' "$api_id")
  host_backup_root=$(docker container inspect --format '{{range .Mounts}}{{if eq .Destination "/data/backups"}}{{.Source}}{{end}}{{end}}' "$api_id")
  key_file=$(docker container inspect --format '{{range .Mounts}}{{if eq .Destination "/run/secrets/master.key"}}{{.Source}}{{end}}{{end}}' "$api_id")
  [[ "$image" =~ ^sha256:[a-f0-9]{64}$ ]] || { echo "Missing running api image ID" >&2; exit 1; }
  [[ "$host_backup_root" == /* && -d "$host_backup_root" && "$key_file" == /* && -f "$key_file" && -s "$key_file" ]] || {
    echo "Cannot verify the running api backup and master.key mounts on this host" >&2; exit 1;
  }
fi

backup_keep=$KEEP
# Do not let an unverified candidate displace the previous recovery point.
# Verify-mode retention runs only after the authenticated receipt is recorded.
if [[ "$VERIFY" == "true" ]]; then backup_keep=0; fi
result=$(docker exec "$api_id" /opt/sbctl/bin/sbctl backup --directory /data/backups --keep "$backup_keep")
printf '%s\n' "$result"

if [[ "$VERIFY" == "true" ]]; then
  backup_dir=$(printf '%s\n' "$result" | awk -F'"directory":"' 'NF>1 { split($2,a,"\""); print a[1]; exit }')
  if [[ ! "$backup_dir" =~ ^/data/backups/sbctl-[0-9]{8}T[0-9]{6}Z-[0-9]+$ ]]; then
    echo "Refusing to verify unexpected backup directory: $backup_dir" >&2
    exit 1
  fi
  backup_name=$(basename -- "$backup_dir")
  host_backup_dir="$host_backup_root/$backup_name"
  [[ -d "$host_backup_dir" && ! -L "$host_backup_dir" ]] || { echo "Host backup directory not found: $host_backup_dir" >&2; exit 1; }

  verify_args=(
    --rm --pull=never --read-only --cap-drop ALL --security-opt no-new-privileges:true
    --user 10001:10001 --network none --tmpfs "/tmp:size=32m,mode=1777"
    -v "$host_backup_dir:/verify-backup:ro"
    -v "$key_file:/run/secrets/master.key:ro"
    --entrypoint /opt/sbctl/bin/sbctl
  )
  verify_tmp=""
  if [[ "$(id -u)" -eq 0 ]]; then
    verify_tmp=$(mktemp -d)
    chown 10001:10001 "$verify_tmp"
    chmod 0700 "$verify_tmp"
    trap 'rm -rf -- "$verify_tmp"' EXIT
    verify_args+=(-v "$verify_tmp:/restore-verify:rw")
  else
    verify_args+=(--tmpfs "/restore-verify:rw,uid=10001,gid=10001,mode=0700,size=512m")
  fi

  proof=$(docker run "${verify_args[@]}" "$image" verify-backup --from /verify-backup \
    --to /restore-verify/isolated --key-file /run/secrets/master.key)
  [[ "${#proof}" -lt 4096 && "$proof" =~ ^v2:[A-Za-z0-9_-]+$ ]] || {
    echo "Missing authenticated recovery verification; nothing recorded." >&2; exit 1;
  }
  printf '%s\n' "$proof" | docker exec -i "$api_id" /opt/sbctl/bin/sbctl record-backup-verification \
    --directory /data/backups --snapshot "$backup_name" --keep "$KEEP" >/dev/null
  printf 'Restore dry-run verification succeeded for %s\n' "$host_backup_dir"
fi
