PNPM_VERSION := 12.29.0
PNPM ?= $(shell if command -v pnpm >/dev/null 2>&1 && [ "$$(pnpm --version 2>/dev/null)" = "$(PNPM_VERSION)" ]; then echo pnpm; else echo "npm exec --yes --package=pnpm@$(PNPM_VERSION) -- pnpm"; fi)

.PHONY: help test check build-linux version-check bump script-check web-check check-all

help:
	@printf '%s\n' \
		'Targets:' \
		'  make map                  Refresh the project structure and source index' \
		'  make map-check            Verify source length, structure and module guides (optional BASE=ref)' \
		'  make line-check           Enforce 300 physical lines per code file' \
		'  make test                 Run go test ./...' \
		'  make check                Run go vet and go test -race ./...' \
		'  make script-check         Run shellcheck (if installed), preflight, release-gate and version checks' \
		'  make web-check            Run frontend api:check, test, lint, typecheck and build' \
		'  make check-all            Run full local gate (script-check + check + web-check)' \
		'  make version-check        Verify version consistency across tracked files' \
		'  make bump VERSION=vX.Y.Z  Sync version across all tracked files' \
		'  make build-linux          Cross-compile static linux/{amd64,arm64} binaries'

test:
	go test ./...

check:
	go vet ./...
	go test -race ./...

version-check:
	bash scripts/bump-version.sh --check

bump:
	@test -n "$(VERSION)" || { echo "Usage: make bump VERSION=vX.Y.Z" >&2; exit 2; }
	bash scripts/bump-version.sh "$(VERSION)"

.PHONY: map map-check map-test line-check
map:
	node scripts/check-map.mjs write

line-check:
	node scripts/check-map.mjs lines

map-test:
	node --test scripts/project-map.test.mjs

map-check:
	bash scripts/check-map.sh "$(BASE)"

script-check: version-check map-check map-test
	@if command -v shellcheck >/dev/null 2>&1; then \
		shellcheck -S warning ops/controller/*.sh scripts/*.sh; \
	else \
		echo "shellcheck not found locally; skipping (enforced in CI)"; \
	fi
	bash scripts/controller-preflight-test.sh
	bash scripts/release-gate-test.sh

web-check:
	cd web && $(PNPM) api:check && $(PNPM) test && $(PNPM) lint && $(PNPM) typecheck && $(PNPM) build

check-all: script-check check web-check

build-linux:
	mkdir -p dist/linux-amd64 dist/linux-arm64
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o dist/linux-amd64/sbctl ./cmd/sbctl
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o dist/linux-arm64/sbctl ./cmd/sbctl
