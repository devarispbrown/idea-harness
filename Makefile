.PHONY: build test lint vet e2e web web-build embed-web web-deps-update check-embed docs docs-check api-check api-docs-dist clean api-docs api-docs-check docs-lint claims-check ledger-check enum-check version-check
.PHONY: ci ci-fast ci-no-node ci-test ci-smoke ci-web-test web-size-check

# Serial, always. Several targets read what another one writes without saying
# so as a prerequisite -- web-size-check and check-embed read embed-web's
# web/dist, e2e and ci-smoke start daemons -- so `make -j ci` would race them.
# The whole-file form, because the per-target form needs GNU make 4.4 and
# macOS ships 3.81. It also governs the $(MAKE) sub-invocations below.
.NOTPARALLEL:

BINARY := bin/idea
MODULE := github.com/devarispbrown/idea-harness

# Version and commit are stamped into the binary so `idea version` and the
# daemon's /api/v1/version can name the build. VERSION comes from the current
# tag when there is one; a `go install` from a checkout has no stamp and falls
# back to the toolchain's own vcs.revision (see internal/buildinfo).
VERSION ?= $(shell git describe --tags --exact-match 2>/dev/null)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null)
LDFLAGS := -X '$(MODULE)/internal/buildinfo.version=$(VERSION)' -X '$(MODULE)/internal/buildinfo.commit=$(COMMIT)'

# The binary embeds the real UI at compile time. The UI is committed, so a clean
# `go install` and `go build` embed it too, with no Node toolchain; `make build`
# just rebuilds it fresh.
build: embed-web
	go build -trimpath -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/idea

# Build the web UI and copy the dist into the Go embed directory.
#
# --frozen-lockfile so a build cannot silently resolve past pnpm-lock.yaml and
# produce different bytes than the lockfile that was reviewed. Bumping a
# dependency is `make web-deps-update`, which shows up as a lockfile diff.
#
# CI=true makes pnpm non-interactive. Without it, a node_modules directory
# installed before web/package.json pinned packageManager makes pnpm ask for
# confirmation to purge it and then abort with ERR_PNPM_ABORTED_REMOVE_MODULES_DIR_NO_TTY,
# which fails the build on any developer machine that predates the pin.
embed-web:
	cd web && CI=true pnpm install --frozen-lockfile && pnpm build
	rm -rf internal/web/dist && cp -r web/dist internal/web/dist

# The web UI's size budget (web/scripts/check-build-size.mjs): raw and gzip -9
# bytes per page and group, the whole embedded dist, and the rule that the app
# never loads the API reference's code. It does not build -- run it after
# `make embed-web` or `pnpm build`, as check-embed runs after embed-web. Raise a
# budget only with a fresh measurement in the commit (the script's header).
web-size-check:
	node web/scripts/check-build-size.mjs web/dist

# Resolve new dependency versions on purpose, updating pnpm-lock.yaml.
web-deps-update:
	cd web && pnpm install --no-frozen-lockfile

# Fails when the committed UI is stale: run after `make embed-web`, a non-empty
# diff means a frontend change landed without a rebuilt dist. CI runs the two
# together (see check-embed in .github/workflows/ci.yml).
check-embed:
	@git diff --exit-code -- internal/web/dist/ || { \
		echo "internal/web/dist is stale: it does not match the web source."; \
		echo "Run 'make embed-web' and commit the result."; \
		exit 1; }

# Regenerate the command table in docs/cli.md from the CLI's own table
# (internal/cli/cli.go, via `idea help --format=md`). Prose outside the
# generated-block markers is left alone.
docs:
	go run ./internal/docsgen

# Fails when docs/cli.md no longer matches the command table — a new command
# cannot ship undocumented (CI runs this; see .github/workflows/ci.yml).
docs-check:
	go run ./internal/docsgen -check

# Fails when docs/openapi.yaml and the daemon's route table disagree: a route
# with no operation in the spec, or an operation no route serves. The spec is
# hand-written, so this is the only thing standing between it and quiet drift.
#
# It reads the patterns out of internal/daemon's AST rather than grepping, and
# only compares paths under /api/ — the spec-serving endpoints (/openapi.yaml,
# /openapi.json, /api-reference) sit outside the auth boundary and outside the
# API surface the spec describes.
api-check:
	go run ./internal/docsgen -api-check

api-docs:
	go run ./internal/docsgen -api-docs

api-docs-check:
	go run ./internal/docsgen -api-docs-check

docs-lint:
	go run ./internal/docsgen -docs-lint

claims-check:
	go run ./internal/docsgen -claims-check

ledger-check:
	go run ./internal/docsgen -ledger-check

# Two checks in one target. Without VERSION it runs the staleness half only --
# info.version must not be older than the newest released CHANGELOG heading --
# which is cheap enough for every `make ci`. With VERSION (the release job passes the
# tag) it additionally requires an exact match.
#
# VERSION is already defined above from `git describe --exact-match`, which is
# empty off a tag; that is the staleness-only case and is not an error.
version-check:
	go run ./internal/docsgen -version-check $(if $(VERSION),-version=$(VERSION))

enum-check:
	go run ./internal/docsgen -enum-check

# Build the API reference as static files any host can serve, for people who
# would rather not carry its ~3.7 MiB inside every binary (APIDOCS=0 drops it).
#
# API_REFERENCE_BASE=./ is what makes a subpath deploy work: the default build
# emits absolute /assets/... URLs, correct at a site root and 404 anywhere else.
# The spec is copied in beside the page rather than fetched from a daemon --
# hostOriginGuard 403s any request carrying a non-loopback Origin, so a hosted
# page could not read a local daemon's spec even with CORS headers added, and
# co-hosting also means the page works with no daemon running at all.
API_DOCS_DIST := dist-api-docs

api-docs-dist:
	rm -rf $(API_DOCS_DIST)
	cd web && CI=true pnpm install --frozen-lockfile && API_REFERENCE_BASE=./ pnpm build
	mkdir -p $(API_DOCS_DIST)
	cp web/dist/api-reference.html $(API_DOCS_DIST)/index.html
	cp -R web/dist/assets $(API_DOCS_DIST)/assets
	cp docs/openapi.yaml $(API_DOCS_DIST)/openapi.yaml
	go run ./internal/docsgen -spec-json $(API_DOCS_DIST)/openapi.json
	cp deploy/api-docs/_headers $(API_DOCS_DIST)/_headers
	@echo
	@echo "$(API_DOCS_DIST)/ is ready to publish:"
	@du -sh $(API_DOCS_DIST) | sed 's/^/  /'
	@echo "  scripts/publish-api-docs.sh <cloudflare|aws|fastly> --dry-run"

test:
	go test ./...

# The browser suite (web/e2e): builds the binary with the real UI, starts a
# hermetic demo daemon (isolated state dir, port $${IDEA_E2E_PORT:-19590}, no
# provider keys, so no network beyond localhost), seeds an initiative and
# drives the whole loop in Chromium with an axe check on every page. Needs
# Playwright's Chromium once: `cd web && pnpm exec playwright install chromium`.
e2e: build
	cd web && pnpm exec playwright test

vet:
	go vet ./...

lint:
	golangci-lint run ./... 2>/dev/null || echo "golangci-lint not installed; run 'go vet' instead"

web:
	cd web && pnpm install && pnpm dev

web-build: embed-web

clean:
	rm -rf bin/ .smoke/ .ci/

# ---------------------------------------------------------------------------
# Local CI. GitHub Actions runs .github/workflows/ci.yml only on release tags
# (and workflow_dispatch), so `make ci` is the everyday gate, run by the
# pre-push hook in .githooks/ (install once: git config core.hooksPath .githooks).
#
# It runs what the tag workflow runs, natively, fastest first, stopping at the
# first failure. internal/ciguard fails when a ci.yml step has no counterpart
# in CI_GATES, so the two lists cannot drift. One make invocation, so
# embed-web runs once even though build and e2e depend on it.
#
# Not run here, and printed by scripts/ci-preflight.sh every time: release,
# agent-contract (a 5.4 GB image), the real-model agent tier, and the Intel
# macOS leg. CI_ALLOW_NO_DOCKER=1 accepts a run without Docker (the sandbox
# tests and ci-no-node then skip, by name); CI_ALLOW_TOOL_DRIFT=1 accepts a
# Go, Node or pnpm version other than ci.yml's pins.
CI_DOCS_GATES := docs-check api-check api-docs-check docs-lint claims-check ledger-check enum-check version-check
CI_GATES := $(CI_DOCS_GATES) embed-web check-embed web-size-check vet build ci-test ci-smoke ci-web-test e2e ci-no-node

ci:
	@bash scripts/ci-preflight.sh
	@$(MAKE) --no-print-directory $(CI_GATES)
	@bash scripts/ci-preflight.sh --summary

# For quick iterations: the docs/contract gates, vet and the Go suite. Not the
# gate -- no web build, no smoke, no browser suite, no ci-no-node.
ci-fast:
	@$(MAKE) --no-print-directory $(CI_DOCS_GATES) vet test

# ci.yml's compile-no-node job: build, vet and test with no Node on PATH, then
# serve the UI from the installed binary, in the job's own golang image.
ci-no-node:
	@bash scripts/ci-no-node.sh

# `go test` through scripts/ci-test-summary.py, as the macOS job runs it: go
# test prints nothing for a skipped test, and without Docker the sandbox tests
# skip. The summary names every one.
ci-test:
	@mkdir -p .ci
	@status=0; go test -json ./... > .ci/gotest.json || status=$$?; \
		python3 scripts/ci-test-summary.py .ci/gotest.json $$status

# smoke.sh defaults its Go caches into the repository; point them at this
# machine's own, or every run re-downloads the module graph.
ci-smoke:
	GOPATH="$$(go env GOPATH)" GOCACHE="$$(go env GOCACHE)" GOMODCACHE="$$(go env GOMODCACHE)" bash scripts/smoke.sh

# ci.yml's web job runs `pnpm build` and `pnpm test`; embed-web above already
# ran the install and the build on this tree.
ci-web-test:
	cd web && pnpm test
