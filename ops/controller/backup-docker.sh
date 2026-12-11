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
  backup_dir=$(printf '%s' "$result" | sed -n 's/.*"directory":"\([^"]*\)".*/\1/p')
  [[ -n "$backup_dir" ]] || { echo "Could not parse backup directory from output." >&2; exit 1; }
  verify_tmp=$(mktemp -d)
  if [[ "$(id -u)" -eq 0 ]]; then
    chmod 0700 "$verify_tmp"
    chown 10001:10001 "$verify_tmp"
  else
    chmod 0777 "$verify_tmp"
  fi
  trap 'rm -rf -- "$verify_tmp"' EXIT
  docker compose "${compose_args[@]}" run --rm --no-deps -T \
    -v "$verify_tmp:/restore-verify:rw" \
    --entrypoint /bin/sh api -ceu "
      /opt/sbctl/bin/sbctl restore --from '$backup_dir' --to /restore-verify/isolated --key-file /run/secrets/master.key
      SBCTL_CONFIG=/restore-verify/isolated/server.toml /opt/sbctl/bin/sbctl doctor
      rm -rf /restore-verify/isolated
    "
  printf 'Restore dry-run verification succeeded for %s\n' "$backup_dir"
fi
