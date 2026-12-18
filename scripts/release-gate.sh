#!/usr/bin/env bash
# Release validators. Registry helpers are only called from the publisher.
set -euo pipefail

release_image=ghcr.io/domoxiaojun/sbctl
paired_agent_repo=ghcr.io/domoxiaojun/sing-box
release_digest_re='^sha256:[a-f0-9]{64}$'
release_version_re='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'

release_die() { printf '%s\n' "$*" >&2; return 1; }
release_digest() { [[ "$1" =~ $release_digest_re ]]; }

# Do not treat auth, network or a missing CLI as an absent tag.
release_registry_digest() {
  local ref=$1 response digest
  if response=$(docker buildx imagetools inspect "$ref" 2>&1); then
    digest=$(awk '$1 == "Digest:" {print $2; exit}' <<< "$response")
    release_digest "$digest" || { release_die "Invalid registry digest for $ref"; return 1; }
    printf '%s\n' "$digest"
  elif [[ "$response" == "ERROR: $ref: not found" || "$response" == "$ref: not found" ]]; then
    return 4
  else
    printf '%s\n' "$response" >&2
    return 1
  fi
}

release_candidate_platforms() {
  local index=$1
  jq -ec '
    [.manifests[] | select(.annotations["vnd.docker.reference.type"] != "attestation-manifest")] |
    map({key: (.platform.os + "/" + .platform.architecture), value: .digest}) |
    select(length == 2 and all(.[]; (.value | test("^sha256:[0-9a-f]{64}$")))) |
    from_entries | select(keys == ["linux/amd64", "linux/arm64"] and .["linux/amd64"] != .["linux/arm64"])
  ' "$index"
}

# An architecture build can itself be an index when provenance is enabled.
# Resolve its platform descriptor so the final registry index can be compared
# against both exact build artifacts, not merely a list of architecture names.
release_arch_manifest() {
  local index=$1 arch=$2 digest=$3
  jq -er --arg platform "linux/$arch" --arg digest "$digest" '
    if has("manifests") then
      [.manifests[] | select(.annotations["vnd.docker.reference.type"] != "attestation-manifest")] |
      select(length == 1 and .[0].platform.os + "/" + .[0].platform.architecture == $platform) |
      .[0].digest
    elif (.schemaVersion == 2 and (.config.digest? | type) == "string" and (.layers? | type) == "array") then
      $digest
    else empty end | select(test("^sha256:[0-9a-f]{64}$"))
  ' "$index"
}

release_pair_image() {
  local src=$1 repo suffix
  repo=$(sed -nE 's/^const defaultAgentRepo = "([^"]+)"$/\1/p' "$src")
  suffix=$(sed -nE 's/^const bootstrapImage = defaultAgentRepo \+ "@(sha256:[a-f0-9]{64})"$/\1/p' "$src")
  [[ "$repo" == "$paired_agent_repo" ]] && release_digest "$suffix" ||
    { release_die 'No verified paired Agent image in the checked-out release source'; return 1; }
  printf '%s@%s\n' "$repo" "$suffix"
}

release_assert_promotion() {
  local version=$1 commit=$2 digest=$3 old=$4 receipt=$5 manifest=$6 evidence=$7 platforms
  [[ "$version" =~ $release_version_re && "$commit" =~ ^[a-f0-9]{40}$ ]] &&
    release_digest "$digest" && { [[ "$old" == absent ]] || release_digest "$old"; } ||
    { release_die 'Use an exact stable version, full commit, candidate digest and previous latest digest (or absent).'; return 1; }
  platforms=$(release_candidate_platforms "$manifest") || return 1
  jq -e --arg v "$version" --arg sha "$commit" --arg image "$release_image@$digest" --arg agent "$paired_agent_repo" --argjson p "$platforms" '
    .version == $v and .commit == $sha and .image == $image and
    (.agent_image | split("@") | length == 2 and .[0] == $agent and (.[1] | test("^sha256:[0-9a-f]{64}$"))) and
    .platforms == ["linux/amd64", "linux/arm64"] and .platform_manifests == $p
  ' "$receipt" >/dev/null || { release_die 'Release receipt does not match the requested version, commit, digest, paired Agent or platforms.'; return 1; }
  local agent_image
  agent_image=$(jq -er .agent_image "$receipt") || return 1
  jq -e --arg v "$version" --arg sha "$commit" --arg image "$release_image@$digest" --arg agent "$agent_image" --arg old "$old" '
    .schema == 1 and .version == $v and .commit == $sha and .image == $image and .agent_image == $agent and
    .previous_latest == $old and .approved_for_latest == true and
    (.checked_at | test("^20[0-9]{2}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$")) and
    (.checks | type == "object" and keys == ["compose_amd64","compose_arm64","paired_native","restore_rollback","two_node_canary"] and all(.[]; . == "passed"))
  ' "$evidence" >/dev/null || { release_die 'Missing or mismatched approval/evidence: all five checks must pass for this exact candidate and predecessor.'; return 1; }
}

release_assert_predecessor() {
  local current=$1 expected=$2 candidate=$3
  if [[ "$current" != "$expected" && "$current" != "$candidate" ]]; then
    release_die "GHCR latest changed (observed $current), obtain fresh evidence and approval before promotion."
  fi
}

release_assert_exact_tag() {
  local current=$1 candidate=$2
  if [[ "$current" != absent && "$current" != "$candidate" ]]; then
    release_die 'The exact version image already exists with another digest; never overwrite it.'
  fi
}

release_assert_forward() {
  local current=$1 candidate=$2 highest
  [[ "$candidate" =~ $release_version_re ]] || { release_die 'Latest can only select a stable version.'; return 1; }
  [[ "$current" != absent ]] || return 0
  [[ "$current" =~ $release_version_re ]] || { release_die 'Cannot confirm the current GitHub Latest stable version.'; return 1; }
  highest=$(printf '%s\n' "$current" "$candidate" | LC_ALL=C sort -V | tail -n 1)
  [[ "$highest" == "$candidate" ]] || release_die 'Latest promotion cannot move backward; use the pinned deployment rollback procedure.'
}

# Workflow endpoint is scoped by filename. Never filter by success before
# choosing a run: a newer failure or pending rerun invalidates earlier greens.
release_run_id() {
  local commit=$1 workflow=$2
  jq -er --arg sha "$commit" --arg path ".github/workflows/$workflow" '
    select(.total_count > 0 and .total_count == (.workflow_runs | length)) |
    .workflow_runs | select(all(.[]; .head_sha == $sha and .path == $path and .event == "push" and .head_branch == "main"
      and .status == "completed" and .conclusion == "success" and (.id | type == "number" and . > 0 and . == floor))) |
    max_by(.id).id
  '
}

release_verify_candidate() {
  local tag=$1 commit=$2 tagged comparison workflow runs id ci
  [[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-rc\.[1-9][0-9]*)?$ && "$commit" =~ ^[a-f0-9]{40}$ ]] || return 1
  tagged=$(gh api "repos/$GH_REPO/commits/refs/tags/$tag" --jq .sha) || return 1
  [[ "$tagged" == "$commit" ]] || { release_die "Tag moved or mismatched"; return 1; }
  comparison=$(gh api "repos/$GH_REPO/compare/$commit...main" --jq .merge_base_commit.sha) || return 1
  [[ "$comparison" == "$commit" ]] || { release_die "Candidate is outside main"; return 1; }
  for workflow in ci.yml compose-onboarding.yml; do
    runs=$(gh api "repos/$GH_REPO/actions/workflows/$workflow/runs?branch=main&event=push&head_sha=$commit&per_page=100") || return 1
    id=$(release_run_id "$commit" "$workflow" <<< "$runs") || { release_die "Missing or unsuccessful $workflow for $commit"; return 1; }
    if [[ $workflow == ci.yml ]]; then ci=$id; fi
  done
  jq -nc --argjson ci "$ci" --argjson compose "$id" '{ci:$ci,compose:$compose}'
}
