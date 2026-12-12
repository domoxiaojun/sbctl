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

compose_args=(-f "$COMPOSE_FILE")
if [[ -f "$ENV_FILE" ]]; then
  compose_args=(--env-file "$ENV_FILE" "${compose_args[@]}")
fi

result=$(docker compose "${compose_args[@]}" exec -T api /opt/sbctl/bin/sbctl backup --directory /data/backups --keep "$KEEP")
printf '%s\n' "$result"

if [[ "$VERIFY" == "true" ]]; then
  backup_dir=$(printf '%s\n' "$result" | awk -F'"directory":"' 'NF>1 { split($2,a,"\""); print a[1]; exit }')
  if [[ -z "$backup_dir" || ! "$backup_dir" =~ ^/data/backups/[A-Za-z0-9._-]+$ ]]; then
    echo "Refusing to verify unexpected backup directory: $backup_dir" >&2
    exit 1
  fi
  backup_name=$(basename -- "$backup_dir")
  host_backup_root=${SBCTL_BACKUP_DIR:-}
  if [[ -z "$host_backup_root" && -f "$ENV_FILE" ]]; then
    host_backup_root=$(awk -F= '/^SBCTL_BACKUP_DIR=/{print substr($0, index($0,$2)); exit}' "$ENV_FILE" || true)
  fi
  host_backup_root=${host_backup_root:-$ROOT/backups/controller}
  host_backup_dir="$host_backup_root/$backup_name"
  [[ -d "$host_backup_dir" ]] || { echo "Host backup directory not found: $host_backup_dir" >&2; exit 1; }

  image=${SBCTL_IMAGE:-}
  if [[ -z "$image" && -f "$ENV_FILE" ]]; then
    image=$(awk -F= '/^SBCTL_IMAGE=/{print substr($0, index($0,$2)); exit}' "$ENV_FILE" || true)
  fi
  image=${image:-ghcr.io/domoxiaojun/sbctl:latest}

  verify_args=(
    --rm --read-only --cap-drop ALL --security-opt no-new-privileges:true
    --user 10001:10001 --network none --tmpfs "/tmp:size=32m,mode=1777"
    -v "$host_backup_dir:/verify-backup:ro"
    -v "$ROOT/config/master.key:/run/secrets/master.key:ro"
    --entrypoint /bin/sh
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

  docker run "${verify_args[@]}" "$image" -ceu '
    /opt/sbctl/bin/sbctl restore --from /verify-backup --to /restore-verify/isolated --key-file /run/secrets/master.key
    SBCTL_CONFIG=/restore-verify/isolated/server.toml /opt/sbctl/bin/sbctl doctor
    rm -rf /restore-verify/isolated
  '
  printf 'Restore dry-run verification succeeded for %s\n' "$host_backup_dir"
fi
