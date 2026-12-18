#!/usr/bin/env bash
# Invoked by http-lifecycle-smoke from its disposable working directory.
set -euo pipefail
[[ ${GITHUB_ACTIONS:-} == true && ${RUNNER_ENVIRONMENT:-} == github-hosted && ${RUNNER_OS:-} == Linux ]]
[[ "$PWD" == "${TMPDIR:-/tmp}"/sbctl-http-lifecycle-* ]]
case "${0##*/}" in
  previous) image=ghcr.io/domoxiaojun/sbctl@sha256:ef6ba3ff035459875eddf0aecace56f4007bbafb711e170b032291044e549b78 ;; # v0.13.5
  candidate) image=${DRILL_IMAGE:?} ;;
  *) exit 2 ;;
esac
# Host networking keeps all three listeners on runner loopback. The mount is
# limited to synthetic state. No SSH keys, registry credentials or host config.
exec docker run --rm -i --network host --user "$(id -u):$(id -g)" \
  --mount "type=bind,src=$PWD,dst=$PWD" --workdir "$PWD" \
  -e SBCTL_CONFIG -e SBCTL_PUBLIC_DIR -e SBCTL_ACCESS_DIR "$image" "$@"
