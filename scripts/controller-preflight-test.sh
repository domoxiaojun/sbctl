#!/usr/bin/env bash
# Synthetic Compose output only; never starts Docker, edits a host, or needs root.
set -euo pipefail
cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."
# shellcheck source=ops/controller/bootstrap-controller.sh
source ops/controller/bootstrap-controller.sh
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
export SITE="$work/site" OTHER="$work/other" CALLED="$work/exec"
export SNAPSHOT=sbctl-20261216T020000Z-42 RECORDED="$work/recorded"
TEST_IMAGE="sha256:$(printf '%064d' 1)"
export TEST_IMAGE
mkdir -p "$SITE/data/control" "$OTHER/data/control" "$work/bin" "$SITE/backups/$SNAPSHOT" "$SITE/config"
printf 'fixture, never a real key\n' > "$SITE/config/master.key"
unset SBCTL_COMPOSE_FILE SBCTL_ENV_FILE SBCTL_AGENT_LISTEN SBCTL_IMAGE SBCTL_ROOT SBCTL_TAILSCALE_IP
# If the Compose plugin is installed, also validate the real template model.
# "config" only resolves the YAML and variables, without creating any services.
if command -v docker >/dev/null && docker compose version >/dev/null 2>&1; then
  printf 'SBCTL_ROOT=%s\nSBCTL_TAILSCALE_IP=100.64.12.3\nSBCTL_IMAGE=sbctl:canary-test\n' "$SITE" > "$SITE/.env"
  actual=$(unset COMPOSE_PROJECT_NAME; controller_target "$SITE" "$SITE/.env" ops/controller/compose.yaml)
  [[ "$actual" == $'sbctl-control\tsbctl:canary-test\t100.64.12.3:18100' ]]
  echo 'PASS resolved ops/controller/compose.yaml'
fi
export PATH="$work/bin:$PATH"
cat > "$work/bin/ip" <<'SH'
#!/bin/sh
echo '3: tailscale0 inet 100.64.12.3/32 scope global tailscale0'
SH
cat > "$work/bin/docker" <<'SH'
#!/usr/bin/env bash
set -eu
case "$*" in
  'compose '*' config --format json')
    jq -n --arg root "${MODEL_ROOT:-$SITE}" --arg ip "${SBCTL_AGENT_LISTEN:-${SAVED_LISTEN:-100.64.12.3:19800}}" \
      --arg image "${SBCTL_IMAGE:-test:pinned}" '
      {name:"sbctl-control", services:{
        api:{image:$image, command:["serve","--agent-listen",$ip], volumes:[
          {target:"/data/control",source:($root+"/data/control")},
          {target:"/data/traffic",source:($root+"/data/traffic")},
          {target:"/run/secrets/master.key",source:($root+"/config/master.key")},
          {target:"/opt/sbctl/config/server.toml",source:($root+"/config/server.toml")}]},
        subscriptions:{image:$image}}}'
    ;;
  'image inspect test:pinned') exit 0 ;;
  'image inspect test:missing') exit 1 ;;
  'container ls -aq --filter label=com.docker.compose.project=sbctl-control') echo "${MEMBERS-abcdef012345}" ;;
  'container inspect '*working_dir*) echo "${OWNER:-$SITE}" ;;
  'container inspect '*/data/control*) echo "${CONTROL_DIR:-$SITE/data/control}" ;;
  'container inspect '*/data/backups*) echo "$SITE/backups" ;;
  'container inspect '*/run/secrets/master.key*) echo "$SITE/config/master.key" ;;
  'container inspect '*'.Image'*) echo "$TEST_IMAGE" ;;
  'compose '*' ps -q api') echo abcdef012345 ;;
  "exec abcdef012345 /opt/sbctl/bin/sbctl backup --directory /data/backups --keep ${EXPECT_BACKUP_KEEP:-14}")
    touch "$CALLED"; printf '{"directory":"/data/backups/%s"}\n' "$SNAPSHOT"
    ;;
  'run '*)
    [[ "$*" == *"--network none"* && "$*" == *"--read-only"* && "$*" != *"$SITE/data/control"* &&
       "$*" == *"$SITE/backups/$SNAPSHOT:/verify-backup:ro"* &&
       "$*" == *"$TEST_IMAGE verify-backup --from /verify-backup --to /restore-verify/isolated --key-file /run/secrets/master.key" ]]
    if [[ "${VERIFY_FAIL:-}" == "1" ]]; then echo "simulated isolated restore failure" >&2; exit 1; fi
    echo "${VERIFY_PROOF-v2:fixture-proof}"
    ;;
  "exec -i abcdef012345 /opt/sbctl/bin/sbctl record-backup-verification --directory /data/backups --snapshot $SNAPSHOT --keep 1")
    [[ "$(cat)" == "v2:fixture-proof" ]]
    if [[ "${RECORD_FAIL:-}" == "1" ]]; then echo "simulated record failure" >&2; exit 1; fi
    touch "$RECORDED"
    ;;
  *) echo 'Unexpected Docker command' >&2; exit 1 ;;
esac
SH
chmod 0700 "$work/bin/ip" "$work/bin/docker"

reject() {
  local message=$1 result
  shift
  if result=$("$@" 2>&1); then echo "Unexpected success: $*" >&2; exit 1; fi
  [[ "$result" == *"$message"* ]] || { echo "Wrong error: $result" >&2; exit 1; }
}
preflight() { check_controller_target "$SITE" "$SITE/.env" "$SITE/compose.yaml" 100.64.12.3; }
backup() { SBCTL_ROOT=$SITE bash ops/controller/backup-docker.sh "$@"; }

SBCTL_IMAGE=test:pinned check_local_image test:pinned
reject 'explicit SBCTL_IMAGE' check_local_image test:pinned
SBCTL_IMAGE=test:latest reject 'explicit SBCTL_IMAGE' check_local_image test:latest
SBCTL_IMAGE=localhost:5000/sbctl reject 'explicit SBCTL_IMAGE' check_local_image localhost:5000/sbctl
SBCTL_IMAGE=test:missing reject 'not found locally' check_local_image test:missing
[[ $(controller_ip '') == 100.64.12.3 ]]
reject 'local Tailscale' controller_ip 100.64.12.4
[[ $(MEMBERS='' preflight) == $'test:pinned\t100.64.12.3:19800' ]]
[[ $(SBCTL_IMAGE=test:pinned preflight) == $'test:pinned\t100.64.12.3:19800' ]]
SBCTL_IMAGE=test:transient reject 'differs from .env' preflight
SBCTL_AGENT_LISTEN=100.64.12.3:18100 reject 'differs from .env' preflight
MODEL_ROOT=$OTHER reject 'controller mounts' preflight
SAVED_LISTEN=100.64.12.4:18100 reject 'Agent listener must match' preflight
SAVED_LISTEN=100.64.12.3:65536 reject 'Agent listener must match' preflight
OWNER=$OTHER reject 'another directory' preflight
OWNER=$OTHER reject 'different Compose project' backup
CONTROL_DIR=$OTHER/data/control reject 'different Compose project' backup --verify
[[ ! -e "$CALLED" ]]
backup >/dev/null
[[ -f "$CALLED" ]]
echo 'PASS controller preflight: local listener, saved image, project ownership, control volume and backup target'

[[ ! -e "$RECORDED" ]]
EXPECT_BACKUP_KEEP=0 VERIFY_FAIL=1 reject 'simulated isolated restore failure' backup --verify --keep 1
EXPECT_BACKUP_KEEP=0 VERIFY_PROOF='not a sealed receipt' reject 'Missing authenticated recovery verification' backup --verify --keep 1
EXPECT_BACKUP_KEEP=0 RECORD_FAIL=1 reject 'simulated record failure' backup --verify --keep 1
[[ ! -e "$RECORDED" ]]
output=$(EXPECT_BACKUP_KEEP=0 backup --verify --keep 1)
[[ "$output" == *'Restore dry-run verification succeeded'* && "$output" != *'v2:fixture-proof'* && -f "$RECORDED" ]]
echo 'PASS synthetic backup verification: exact read-only snapshot, gated private recording, no receipt in output'
