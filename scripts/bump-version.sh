#!/usr/bin/env bash
# Sync or verify the sbctl version string across all tracked release files.
# Usage:
#   bash scripts/bump-version.sh --check
#   bash scripts/bump-version.sh v0.15.1
set -euo pipefail

cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."

usage() {
  cat >&2 <<'EOF'
Usage:
  bash scripts/bump-version.sh --check
  bash scripts/bump-version.sh <vX.Y.Z|X.Y.Z|vX.Y.Z-rc.N>
EOF
  exit 2
}

version_re='^[0-9]+\.[0-9]+\.[0-9]+(-rc\.[1-9][0-9]*)?$'

extract_common_version() {
  awk -F'"' '/^const Version = "/ { print $2; exit }' internal/sbctl/common.go
}

check_versions() {
  local expected
  expected="$(extract_common_version)"
  if [[ ! "$expected" =~ $version_re ]]; then
    printf 'invalid version in internal/sbctl/common.go: %s\n' "$expected" >&2
    return 1
  fi

  local failed=0
  check_match() {
    local file=$1 pattern=$2
    if ! grep -Fq -- "$pattern" "$file"; then
      printf 'version mismatch in %s (expected substring: %s)\n' "$file" "$pattern" >&2
      failed=1
    fi
  }

  check_match contracts/openapi.json "\"version\": \"$expected\""
  check_match ops/controller/Dockerfile "ARG BUILD_VERSION=$expected"
  check_match web/src/demo/transport.ts "version: '$expected'"
  check_match web/tests/contracts.test.ts "expect(health.version).toBe('$expected')"
  check_match docs/management.md "当前（v${expected}）"

  # Ensure every version occurrence in web/src/demo/transport.ts matches.
  local demo_count
  demo_count="$(grep -Fc -- "version: '$expected'" web/src/demo/transport.ts || true)"
  if [[ "$demo_count" -lt 3 ]]; then
    printf 'expected at least 3 version occurrences in web/src/demo/transport.ts, found %s\n' "$demo_count" >&2
    failed=1
  fi

  if [[ "$failed" -ne 0 ]]; then
    return 1
  fi
  printf 'OK: all tracked files match version %s\n' "$expected"
}

replace_literal() {
  local file=$1 old=$2 new=$3 tmp
  tmp="$(mktemp)"
  awk -v old="$old" -v new="$new" '
    {
      out = ""
      s = $0
      while ((idx = index(s, old)) > 0) {
        out = out substr(s, 1, idx - 1) new
        s = substr(s, idx + length(old))
      }
      print out s
    }
  ' "$file" > "$tmp"
  cat "$tmp" > "$file"
  rm -f "$tmp"
}

if [[ $# -ne 1 ]]; then
  usage
fi

if [[ "$1" == "--check" ]]; then
  check_versions
  exit 0
fi

next="${1#v}"
if [[ ! "$next" =~ $version_re ]]; then
  printf 'invalid version format: %s\n' "$1" >&2
  usage
fi

current="$(extract_common_version)"
if [[ ! "$current" =~ $version_re ]]; then
  printf 'could not determine current version from internal/sbctl/common.go\n' >&2
  exit 1
fi

if [[ "$current" == "$next" ]]; then
  printf 'version is already %s; verifying consistency...\n' "$next"
  check_versions
  exit 0
fi

replace_literal internal/sbctl/common.go "const Version = \"$current\"" "const Version = \"$next\""
replace_literal contracts/openapi.json "\"version\": \"$current\"" "\"version\": \"$next\""
replace_literal ops/controller/Dockerfile "ARG BUILD_VERSION=$current" "ARG BUILD_VERSION=$next"
replace_literal web/src/demo/transport.ts "version: '$current'" "version: '$next'"
replace_literal web/tests/contracts.test.ts "expect(health.version).toBe('$current')" "expect(health.version).toBe('$next')"
replace_literal docs/management.md "当前（v${current}）" "当前（v${next}）"

check_versions
printf 'Updated version from %s to %s. Next: update CHANGELOG.md and run make check-all.\n' "$current" "$next"
