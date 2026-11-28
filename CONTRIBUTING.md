# Contributing

idea-harness is built as a series of vertically-integrated milestones (§65). Development follows
the product constitution: plans are adversarially reviewed before implementation, and every
source ChangeSet is independently reviewed (§14, §75).

## Process

For each milestone (or material change):

1. Read the authoritative artifacts (`docs/plans/`, `docs/architecture.md`).
2. Produce or update the technical execution plan.
3. Adversarially review the plan from multiple perspectives; resolve blocking findings.
4. Decompose into dependency-ordered tasks.
5. Execute in small, explainable units.
6. Run deterministic checks; adversarially review every ChangeSet.
7. Update documentation; verify acceptance criteria.

## Layout

See `docs/architecture.md` for the package map.

## Build & test

```bash
make build     # build web UI + binary (bin/idea)
make test      # go test ./...
make vet       # go vet ./...
make embed-web # rebuild web/dist and copy into internal/web/dist
```

The race detector is not part of `make test` or `make ci`. When you run it on the workflow engine,
raise the timeout past `go test`'s 10-minute default.

```bash
go test -race -timeout 25m ./internal/workflow/
```

Go toolchain requires a workspace-local module cache in the sandboxed environment; the scripts
honor `GOPATH`/`GOCACHE`/`GOMODCACHE` relative to the repo (the Makefile does not set them).

## CI runs on your machine

GitHub Actions does **not** run on pushes or pull requests. `.github/workflows/ci.yml` runs only on
a `v*` tag (and on a manual `workflow_dispatch`), where it runs every job before `release`
publishes. Everyday CI is `make ci`, and a pre-push hook runs it. Install the hook once per clone:

```bash
git config core.hooksPath .githooks
```

```bash
make ci        # the gate: everything the tag workflow runs that this machine can
make ci-fast   # docs/contract gates + vet + go test, for quick iterations; not the gate
```

`make ci` prints the toolchain it found, then runs the gates fastest first and stops at the first
failure. It needs Go, Node, pnpm, python3 and a running Docker. It fails when your Go minor, Node
major or pnpm major differs from what `ci.yml` pins (`CI_ALLOW_TOOL_DRIFT=1` runs anyway, at your
own risk). Without Docker, the container-backed Go tests skip, and `make ci` names each one and
fails at `ci-no-node` unless `CI_ALLOW_NO_DOCKER=1`. It warns when the hook is not installed.

What it does not run, and says so every time: `release`, `agent-contract` (a 5.4 GB image), the
real-model `agent` tier, and the Intel macOS leg. Those run on the tag. Nothing checks `main`
between releases except this gate, so `git push --no-verify` (which skips the hook) is for
emergencies, and the tag run is where a skipped check surfaces. The hook checks each pushed commit
itself: in place when it is the checked-out commit and the tree has no changes and no untracked
files outside `.gitignore`, otherwise in a throwaway `git worktree` checkout of that commit
(slower: a fresh `pnpm install`). An untracked `.go` file would otherwise be compiled into a run
the pushed commit never had. A commit that passed once is not checked again, so tagging it, or
`git push --tags`, is free; deleting a remote ref checks nothing.

`make ci` is these, in order. Each runs on its own too:

```bash
make docs-check api-check api-docs-check docs-lint
make claims-check ledger-check enum-check version-check
make embed-web check-embed build                       # rebuilds web/dist; check-embed fails on a stale commit
make web-size-check                                    # web bundle budget; run after a build
make vet ci-test                                       # ci-test: go test -json, every skipped test named
make ci-smoke                                          # scripts/smoke.sh, end-to-end; ~1 minute
make ci-web-test                                       # the web unit tests (pnpm test)
make e2e                                               # browser suite + axe; ~1 minute
make ci-no-node                                        # compile-no-node: build/vet/test in golang:1.25, no Node
```

`make e2e` needs Playwright's Chromium once (`cd web && pnpm exec playwright install chromium`).
It starts its own demo daemon on port 19590 with an isolated state dir under `web/e2e/.work` and
every provider key unset, so it never touches your own daemon or the network beyond localhost.
`web/src/components.test.tsx` holds the jsdom component tests; they run with `pnpm test`.

The tag workflow's `web` job runs `pnpm build` and `pnpm test`; locally `embed-web` does the build
and `ci-web-test` the tests (`make web` starts a dev server, and `web-build` is `embed-web`).
`internal/ciguard` fails when a `ci.yml` step has no counterpart in `make ci`, so a guard added to
the tag workflow cannot be missing from the everyday gate.

Each guard exists because a specific defect shipped past the ones before it; the comments in
`.github/workflows/ci.yml` say which. Releasing is `RELEASING.md`.

## Conventions

- Enums and invariants live in `internal/domain` (single source of truth).
- State mutations append an event atomically via `store.DB.Apply` (§32).
- Secrets never persist inline; the redaction choke point is `security.Redactor` wired into the
  blob store (§47–§48).
- Structured output goes through `model.DecodeStructured` (§39).
- Role Contracts in `internal/roles/contracts/*.yaml` define staff behavior, not ad-hoc prompts.

## Security

See `docs/security.md`. Never bypass the token auth, redaction, path guard, or trust assignment.
