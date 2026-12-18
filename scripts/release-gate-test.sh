#!/usr/bin/env bash
# Pure offline fixtures. In particular, never runs Docker or gh.
set -euo pipefail
cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."
# shellcheck source=scripts/release-gate.sh
source scripts/release-gate.sh
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
amd=sha256:$(printf '%064x' 1)
arm=sha256:$(printf '%064x' 2)
candidate=sha256:$(printf '%064x' 3)
previous=sha256:$(printf '%064x' 4)
another=sha256:$(printf '%064x' 5)
commit=$(printf '%040x' 123)
version=v1.2.3
agent=$(release_pair_image internal/sbctl/node_bootstrap.go)
[[ "$agent" == "$paired_agent_repo"@sha256:* ]]

jq -n --arg amd "$amd" --arg arm "$arm" '
  {manifests: [
    {digest:$amd,platform:{os:"linux",architecture:"amd64"}},
    {digest:$arm,platform:{os:"linux",architecture:"arm64"}},
    {digest:$amd,platform:{os:"unknown",architecture:"unknown"},annotations:{"vnd.docker.reference.type":"attestation-manifest"}}
  ]}
' > "$work/manifest.json"
platforms=$(release_candidate_platforms "$work/manifest.json")
jq -e --arg amd "$amd" --arg arm "$arm" '. == {"linux/amd64":$amd,"linux/arm64":$arm}' <<< "$platforms" >/dev/null
jq 'del(.manifests[1])' "$work/manifest.json" > "$work/single.json"
[[ "$(release_arch_manifest "$work/single.json" amd64 "$candidate")" == "$amd" ]]
jq -n --arg d "$amd" '{schemaVersion:2,config:{digest:$d},layers:[]}' > "$work/raw.json"
[[ "$(release_arch_manifest "$work/raw.json" arm64 "$arm")" == "$arm" ]]

jq -n --arg v "$version" --arg sha "$commit" --arg image "$release_image@$candidate" --arg agent "$agent" --argjson p "$platforms" '
  {version:$v,commit:$sha,image:$image,agent_image:$agent,platforms:["linux/amd64","linux/arm64"],platform_manifests:$p}
' > "$work/release.json"
jq --arg v "$version" --arg sha "$commit" --arg image "$release_image@$candidate" --arg old "$previous" --arg agent "$agent" '
  .version=$v | .commit=$sha | .image=$image | .agent_image=$agent | .previous_latest=$old |
  .approved_for_latest=true | .checked_at="2026-12-16T00:01:01Z" | .checks |= map_values("passed")
' ops/controller/evidence/stable.example.json > "$work/evidence.json"

reject() {
  if "$@" > "$work/rejected.log" 2>&1; then
    echo "Unexpected success: $*" >&2
    exit 1
  fi
}
accept() {
  release_assert_promotion "${1:-$version}" "${2:-$commit}" "${3:-$candidate}" "$previous" \
    "${4:-$work/release.json}" "${5:-$work/manifest.json}" "${6:-$work/evidence.json}"
}
accept "$version" "$commit" "$candidate"
reject accept v1.2.3-rc.1
reject accept "$version" "$(printf '%040x' 999)"
reject accept "$version" "$commit" "$another"
reject accept "$version" "$commit" "$candidate" "$work/release.json" "$work/single.json"
reject accept "$version" "$commit" "$candidate" "$work/release.json" "$work/manifest.json" "$work/missing.json"
reject release_arch_manifest "$work/single.json" arm64 "$candidate"
for assertion in '.approved_for_latest=false' '.checks.paired_native="skipped"' '.checks.two_node_canary="failed"' \
  'del(.checks.compose_arm64)' '.previous_latest="absent"' '.agent_image="wrong"'; do
  jq "$assertion" "$work/evidence.json" > "$work/rejected-evidence.json"
  reject accept "$version" "$commit" "$candidate" "$work/release.json" "$work/manifest.json" "$work/rejected-evidence.json"
done
jq '.platform_manifests["linux/amd64"] = .platform_manifests["linux/arm64"]' "$work/release.json" > "$work/rejected-release.json"
reject accept "$version" "$commit" "$candidate" "$work/rejected-release.json"

release_assert_exact_tag absent "$candidate"
release_assert_exact_tag "$candidate" "$candidate"
reject release_assert_exact_tag "$previous" "$candidate"
release_assert_predecessor "$previous" "$previous" "$candidate"
release_assert_predecessor "$candidate" "$previous" "$candidate" # Reconcile a partially completed promotion.
reject release_assert_predecessor "$another" "$previous" "$candidate"
reject release_assert_predecessor absent "$previous" "$candidate"
release_assert_forward absent v1.2.3
release_assert_forward v1.2.3 v1.2.3
release_assert_forward v1.2.9 v1.2.10
reject release_assert_forward v1.9.0 v1.8.99
reject release_assert_forward v1.2.3 v1.2.4-rc.1

# Use a function, not a live binary or registry.
docker() {
  case "${REGISTRY_FIXTURE:-}" in
    present) printf 'Name: sbctl\nDigest: %s\n' "$candidate" ;;
    missing) printf 'ERROR: %s: not found\n' "${*: -1}" >&2; return 1 ;;
    unauthenticated) printf 'ERROR: access denied\n' >&2; return 1 ;;
    broken) printf 'ERROR: command not found\n' >&2; return 1 ;;
    garbled) printf 'no digest\n' ;;
    *) return 99 ;;
  esac
}
[[ $(REGISTRY_FIXTURE=present release_registry_digest "$release_image:$version") == "$candidate" ]]
status=0
REGISTRY_FIXTURE=missing release_registry_digest "$release_image:$version" || status=$?
[[ "$status" == 4 ]]
for fixture in unauthenticated broken garbled; do
  status=0
  REGISTRY_FIXTURE=$fixture release_registry_digest "$release_image:$version" > "$work/lookup" 2>&1 || status=$?
  [[ "$status" == 1 ]]
done

# API fixtures cover tag movement, ancestry and both main push workflows.
GH_REPO=fixture/sbctl
gh() {
  local workflow
  case "$2" in
    */commits/refs/tags/*) echo "${tagged_fixture:-$commit}" ;;
    */compare/*) echo "${base_fixture:-$commit}" ;;
    */actions/workflows/*)
      workflow=${2#*/workflows/}
      workflow=${workflow%%/*}
      jq -nc --arg workflow "$workflow" --arg sha "$commit" --arg mode "${mode:-ok}" '
        {id:123, head_sha:$sha, head_branch:"main", event:"push", status:"completed",
         path:(".github/workflows/" + $workflow), conclusion:"success"} |
        if $workflow == "ci.yml" then [if $mode == "ci-failed" then .conclusion="failure" else . end] else
          .id=456 |
          if $mode == "empty" then []
          elif $mode == "stale" then [.head_sha="wrong"]
          elif $mode == "pending" then [.status="in_progress"]
          elif $mode == "failed" then [., (.id=457 | .conclusion="failure")]
          elif $mode == "branch" then [.head_branch="other"]
          else [.] end end | {total_count:length, workflow_runs:.}'
      ;;
    *) return 1 ;;
  esac
}
[[ $(release_verify_candidate "$version" "$commit") == '{"ci":123,"compose":456}' ]]
tagged_fixture=wrong reject release_verify_candidate "$version" "$commit"
base_fixture=wrong reject release_verify_candidate "$version" "$commit"
for mode in ci-failed empty stale pending failed branch; do
  reject release_verify_candidate "$version" "$commit"
done
echo 'PASS release and promotion gates (offline)'
