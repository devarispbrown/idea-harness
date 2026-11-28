# Developer tooling plan: local CI, web bundle budget, docs screenshots

Status: #10 implemented 2026-11-08 (`make ci`, `.githooks/pre-push`, tag-only `ci.yml`); #12
implemented 2026-11-08 (`make web-size-check`, budgets re-measured at `02a28e9`); #13 proposed. #10 revised 2026-11-08 after CTO/CPO review and a maintainer decision. Three
independent items. Each one ships on its own and can be dropped without affecting the others.
Numbering (#10, #12, #13) follows the tooling backlog that produced this plan.

Goal for #10 (maintainer): stop depending on GitHub Actions for everyday pushes. The repository is
public, so standard hosted runners are free for it; whether any Actions spend comes from this
repository is an open question in #10.

Measurements in this document were taken on 2026-11-03 on an Apple Silicon Mac
(darwin/arm64, Docker server 29.6.2, Node 26.8.1), at commit `383fdb5`. Nothing in #10 has been
run yet; its acceptance criteria say how it is checked.

## Summary

| # | Item | Effort | Priority | Ships as |
|---|---|---|---|---|
| 10 | `make ci` + pre-push hook; Actions on release tags only | S–M | high (maintainer decision) | Makefile targets, `.githooks/pre-push`, `ci.yml` trigger change, ciguard update, CONTRIBUTING/RELEASING/AGENTS.md |
| 12 | Size budget for the web UI bundle | S | medium (cheap chore) | `web/scripts/check-build-size.mjs`, `make web-size-check`, run by `make ci` and the tag workflow |
| 13 | Docs screenshots from fixed fake data | M | deferred (CPO review: contributor-only value) | `make docs-screenshots`, a Playwright spec, `docs/screenshots.md` |

Recommended order: #10, then #12. #13 is deferred.

---

## #10 — Local CI as the everyday gate; GitHub Actions on release tags only

Decision (2026-11-08, maintainer): stop running GitHub Actions on everyday pushes. CI runs on the
developer's machine through `make ci` and a pre-push hook. Actions runs only on release tags (and
manual dispatch), where it runs the full matrix and then `release`.

This replaces the earlier proposal to replay `ci.yml` with redwoodjs/local-ci. That tool was
rejected for this repository: the `backend` job's Docker sandbox tests probably fail under it
(job-container temp dirs are invisible to the shared host Docker socket), the macOS legs need
`tart` and the Intel leg cannot run at all, it has no job-selection flag, and it hands the host
Docker socket to workflow code. `nektos/act` has the same Docker problems; Dagger would mean
rewriting CI; a self-hosted runner on a public repository lets fork pull requests run code on the
maintainer's machine.

### Why native `make ci`

Almost every `ci.yml` step already calls a Makefile target or a script (`make docs-check`,
`api-check`, `api-docs-check`, `docs-lint`, `claims-check`, `ledger-check`, `enum-check`,
`version-check`, `embed-web`, `check-embed`, `build`, `go vet ./...`, `go test ./...`,
`scripts/smoke.sh`, the web `pnpm build`/`pnpm test`, `make e2e`). Running them natively:

- runs the `backend` sandbox tests against the real host Docker, which is what they need;
- runs the macOS arm64 leg natively on an Apple Silicon Mac;
- needs no new tool, and reuses warm module, pnpm and Playwright caches;
- costs no Actions minutes.

### Change

1. **`make ci`** in `Makefile`. Runs, fastest first, stopping at the first failure:
   docs/contract gates (`docs-check api-check api-docs-check docs-lint claims-check ledger-check
   enum-check version-check`), then `check-embed`, `vet`, `build`, `test`, `scripts/smoke.sh`,
   the web build and unit tests, then `e2e`. Plus **`ci-no-node`**: the compile gate run in the
   same `golang` image `ci.yml`'s `compile-no-node` job uses, via `docker run`, so "builds with no
   Node on PATH" is still checked. Excludes `release`, `agent-contract` (5.4 GB image) and the
   real-model `agent` job. Prints which gates it skipped and why (for example, Docker not running
   skips sandbox tests loudly rather than passing them).
2. **`make ci-fast`**: the docs/contract gates plus `vet` and `test` without `e2e`, for quick
   iterations. Not the gate.
3. **`.githooks/pre-push`**, enabled with `git config core.hooksPath .githooks` (documented as a
   one-time step in `CONTRIBUTING.md`, and checked by `make ci`, which warns when the hook is not
   installed). Runs `make ci`. Skipped only with `git push --no-verify`.
4. **`.github/workflows/ci.yml` triggers**: `push: tags: ['v*']` and `workflow_dispatch`; remove
   the unfiltered `push:` and `pull_request:`. Every existing job stays, so a tag still runs the
   full matrix (including `macos` amd64, which no local Mac can run) before `release`, and keyless
   cosign signing and GitHub attestations keep working (`.goreleaser.yaml`, `RELEASING.md`).
   `release` keeps its `github.event_name == 'push'` guard.
5. **`internal/ciguard`**: its test requires every make target documented in `CONTRIBUTING.md` to
   be run by CI. Keep `ci.yml` steps calling the individual targets (do not collapse them into one
   `make ci` step), add `ci`, `ci-fast` and `ci-no-node` to an explicit local-only allowlist in the
   test with a comment, and add a test that `make ci` covers every target the tag workflow runs, so
   the two lists cannot drift.
6. **Docs in the same change**: `CONTRIBUTING.md` (the new gate, the hook, what CI no longer does),
   `RELEASING.md` (a tag is now the first cloud run; run `make ci` before tagging), `AGENTS.md`
   ("This repository already gates these" gains `make ci`), and README's build-vs-test table if it
   claims per-push coverage.

### Effort: S–M

Makefile targets and hook: S. Trigger change and ciguard work: S. Docs: S. One trial of `make ci`
on a clean checkout to record its wall time: S.

### Acceptance criteria

- `make ci` on a clean checkout with Docker running passes, and fails when any one gate is broken
  (checked by breaking one docs gate, one Go test and one web test in a scratch branch).
- `make ci` with Docker stopped reports the skipped sandbox tests by name and exits non-zero unless
  `CI_ALLOW_NO_DOCKER=1` is set.
- With the hook installed, `git push` of a commit that fails `go test` is refused.
- A push to a branch or to `main` starts no Actions run; pushing a `v*` tag runs every job and
  `release`.
- `go test ./internal/ciguard/...` passes, and fails if a CONTRIBUTING-documented target is
  removed from both `ci.yml` and the local-only allowlist.

### Verification

`make ci` (record wall time in the PR), `go test ./internal/ciguard/...`, `make docs-check`, and a
dry run of the tag trigger with `workflow_dispatch` before the first real tag.

### Risks

- **Nothing independent checks `main` between releases.** `--no-verify` or a missing hook lets a
  red commit land. The tag run catches it before users get it, but later than today. Accepted by
  the maintainer.
- **Intel macOS and Linux-only breakage surfaces at tag time**, not push time. Mitigation:
  `ci-no-node` covers Linux compile; run `workflow_dispatch` before tagging when in doubt.
- **Local environment drift** (different Go, Node or pnpm versions) can pass locally and fail on
  the tag run. Mitigation: `make ci` prints tool versions and fails on a Go or Node major version
  that differs from `ci.yml`'s pins.
- **`make ci` is slow** because of `e2e`. Mitigation: fastest gates first; `ci-fast` for
  iteration.

### Rollback

Restore the `push:` and `pull_request:` triggers in `ci.yml` (one commit). The Makefile targets and
hook can stay; they do no harm.

### Open questions

- Does any GitHub Actions spend come from this repository at all? It is public, and standard
  runners are free for public repositories. If the spend is from private repositories, apply the
  same pattern there. Confirm with `gh auth refresh -h github.com -s user` and the billing usage
  report.
- Should `main` get branch protection that requires the tag workflow to have passed before a
  release tag can be created?

---

## #12 — Size budget for the web UI bundle

### How the UI is built

`make embed-web` runs `pnpm install --frozen-lockfile && pnpm build` in `web/`
(`tsc -b && vite build`, output `web/dist/`, gitignored), then copies the result
to `internal/web/dist/`, which is **committed** and embedded with
`//go:embed all:dist`. `make check-embed` fails when the two drift. Vite has
two entries (`web/vite.config.ts`): `index.html` (the React app) and
`api-reference.html` (Scalar, a Vue app). They are split on purpose so that
the app never ships Scalar. `APIDOCS=0` drops the second entry.

### Measured (2026-11-03, `383fdb5`, fresh `pnpm build`; identical to committed `internal/web/dist`)

Method: start from each HTML page's `<script src>` and `modulepreload` links,
follow static `import`/`export … from` edges (initial), then dynamic
`import()` edges (deferred). gzip is Node zlib level 9. Bytes are exact.

| Page | Group | Files | Raw bytes | gzip -9 bytes |
|---|---|---|---|---|
| `index.html` (the app) | initial JS (`main-*.js` + modulepreload polyfill) | 2 | 466,515 | 140,329 |
| | deferred JS | 0 | 0 | 0 |
| | CSS (`main-*.css`) | 1 | 92,499 | 16,192 |
| `api-reference.html` | initial JS (`api-reference-*.js` + polyfill) | 2 | 2,982,939 | 907,734 |
| | deferred JS | 86 | 590,370 | 193,985 |
| | CSS | 1 | 253,843 | 39,277 |
| whole `dist/` (embedded in the binary) | all files | — | 4,412,256 | — |

The largest deferred chunks on the reference page are `index-*.js`
(384,700 / 112,312) and `AgentScalarChatInterface.vue-*.js` (143,030 / 42,401).
The other 84 are SVG icon chunks of 0.3–2.1 KB each. No JS file is
unreferenced. Vite's own build output shows `main` at 465.22 kB (140.28 kB
gzip, default level), which is consistent with these numbers.

**`AgentScalarChatInterface.vue-*.js` is not on the app's critical path.** It
is Scalar's "Agent Scalar" AI chat panel from `@scalar/api-reference` 1.67.0.
The reference bundle loads it with `defineAsyncComponent(() => import("./AgentScalarChatInterface.vue-*.js"))`.
It is reachable only from `api-reference.html`, as a deferred chunk, and never
from `index.html`. `web/src/api-reference.ts` already sets
`agent: { disabled: true }`, so the component should never be requested at
runtime. That was **not** verified in a browser. It still costs about 143 KB
in the binary, because embed takes the whole `dist/`. Removing it would need a
post-build prune or a Vite stub alias, which is out of scope here and is
listed as an open question.

The app's main chunk at 140 KB gzip is the number that matters for users. The
reference page is about 3 MB raw by design, is opt-out via `APIDOCS=0`, and is
budgeted mainly so it cannot grow silently.

### Change

1. **`web/scripts/check-build-size.mjs`** (Node built-ins only), modelled on
   made's `check-build-size.mjs` and `script-graph.mjs`:
   - Takes the dist dir as an argument (default `web/dist`), so it also runs
     against `internal/web/dist`.
   - For each page, computes initial JS (script src + modulepreload + static
     import closure), deferred JS (dynamic-import closure minus initial), and
     CSS. It enforces raw and gzip -9 budgets, plus a total-`dist` raw budget
     (binary size). Unreferenced JS is reported but not counted.
   - **Structural assertions**, which matter more than the byte counts:
     (a) no file reachable from `index.html` is also reachable only from
     `api-reference.html`, so Scalar/Vue code can never enter the app graph;
     (b) `AgentScalarChatInterface*` is never in either page's initial set.
   - Prints every file with its group and sizes, so a failure shows what grew.
   - Header comment carries the measured numbers above and the rule: **"Raise a
     budget only with a fresh measurement in the commit."**

2. **Budgets** (about 10–15% headroom over the measurements above):

   | Budget | Raw | gzip -9 |
   |---|---|---|
   | app initial JS | 530,000 | 160,000 |
   | app deferred JS | 60,000 | 20,000 |
   | app CSS | 105,000 | 19,000 |
   | reference initial JS | 3,400,000 | 1,030,000 |
   | reference deferred JS | 670,000 | 220,000 |
   | reference CSS | 290,000 | 45,000 |
   | whole `dist/` | 5,000,000 | — |

   App deferred is 0 today. The small allowance lets someone split a route out
   of `main` without first editing budgets, because a split makes initial
   smaller.

3. **Makefile**: `web-size-check: ; node web/scripts/check-build-size.mjs web/dist`
   (add it to `.PHONY`). It does not build. The caller runs it after a build,
   as `check-embed` runs after `embed-web`.

4. **CI**: one step in the existing `web` job, after `Build`:
   `run: make web-size-check`. It goes in the `web` job rather than a new job,
   so `internal/ciguard`'s gate-completeness rule (every job gates `release`
   or is exempt) needs no change. `compile-no-node` cannot run it, since it has
   no Node.

5. **Docs**: add `make web-size-check` to the CONTRIBUTING pre-push block.
   This is allowed by `TestEveryDocumentedMakeTargetRunsInCI` because CI runs
   it. Also add one paragraph to `docs/ui.md` near "Browser tests" naming the
   budgets file and the raise-with-measurement rule.

### Effort: S

About half a day, including a unit test of the graph walker on a small fixture
dist.

### Acceptance criteria

1. On the current tree, `make embed-web && make web-size-check` passes and
   prints the numbers above, within a few bytes.
2. Temporarily adding `import "@scalar/api-reference"` to `web/src/main.tsx`
   fails the check on the structural assertion, not only on bytes. Revert
   afterwards.
3. Temporarily adding a 100 KB string constant to the app fails the app
   initial JS budget.
4. The CI `web` job runs the step and fails the job on a breach.
5. `go test ./internal/ciguard/` stays green.

### Verification

Run `make embed-web`, `make web-size-check`, the two deliberate-breach
experiments above (reverted), the walker's unit test, `go test ./internal/ciguard/`,
and `make docs-check`. Confirm the CI step on the PR.

### Risks

- **Regex import scanning on minified output** can miss an edge form.
  Mitigation: the fixture unit test, plus a "no unreferenced JS" report that
  makes a missed edge visible. Alternative: read Vite's `build.manifest`
  (`imports` / `dynamicImports`), which is exact but needs a config change.
  Open question 3.
- **Dependency bumps** such as Scalar move the reference numbers. That is
  intended: the bump PR carries a fresh measurement.
- **gzip level differences** from Vite's report. Document that the budget uses
  level 9.

### Rollback

Remove the CI step, the Make target and the script. No runtime impact.

### Open questions

1. Should the AgentScalar chunk (and any other dead Scalar features) be pruned
   from the embed to save about 143 KB of binary? This is a separate change,
   and it needs a browser check that `/api-reference` still works.
2. Also run the check against the committed `internal/web/dist` in
   `compile-no-node`? It cannot, because that job has no Node. `check-embed`
   already ties the two together.
3. Switch to Vite's build manifest for the graph? It is more exact than
   regexes, but needs `build.manifest: true`, which writes
   `.vite/manifest.json` into `dist/` and then into the embed. Exclude or
   accept that.

---

## #13 — Docs screenshots from fixed fake data (low priority)

### Current state

`docs/images/ui-build.png` (1280×860, light only, added in `861cade` on
2026-10-15) is the only UI image. It is referenced once, from `README.md`. It
was captured by hand, so nothing says how to reproduce it or when it went
stale. The pieces for automation already exist:

- `web/e2e/demo-daemon.sh` starts a hermetic daemon. It uses an isolated state
  dir and port, unsets every `*_API_KEY` and `OLLAMA_HOST`, and so falls back
  to the built-in deterministic **demo** provider (`internal/model/fake.go`).
  It then seeds an initiative through the CLI.
- `web/e2e/a11y.ts` already switches `prefers-color-scheme` light/dark per
  page, and with `IDEA_E2E_SHOTS=<dir>` it saves a full-page screenshot of
  each checked page in each scheme.

Sources of nondeterminism: initiative and other identifiers are
`crypto/rand` (`internal/id.New`), while node codes are sequential and stable
(`internal/id.Code`). Timestamps are real wall-clock values.

### Change

1. **`web/e2e/docs-screenshots.shots.ts`**, a Playwright spec that the e2e
   suite does not pick up (`testMatch` is `*.e2e.ts`). It runs through a
   `docs-screenshots` project in `web/playwright.config.ts`, or through a
   second config. It reuses `demo-daemon.sh` with a fixture idea text and a
   **fictional project** (e.g. "Larkspur Notes", a made-up product) in place
   of the e2e seed. It drives to a fixed list of scenes: Home, Build with a
   change set awaiting review (the current `ui-build.png`), Decide / review
   gate, the change set diff, and Verify with a passed result.
2. **Determinism**: fixed viewport 1280×860 at deviceScaleFactor 2; frozen
   browser clock (`page.clock.setFixedTime("2026-01-15T10:00:00Z")`), timezone
   `UTC`, locale `en-US`; animations disabled (`reducedMotion: "reduce"`). Any
   remaining random identifiers or server timestamps are covered with
   Playwright's `mask` option or kept out of frame. Each scene captures in
   `light` and `dark`.
3. **Where images live**: `docs/images/screens/<scene>-<light|dark>.png`.
   `ui-build.png` becomes `screens/build-light.png`, with a `<picture>` element
   in README so dark-mode readers get the dark image. Keep the old path as a
   copy for one release so external links survive, or accept the break (open
   question 2).
4. **`make docs-screenshots`** (requires `make build` and Playwright Chromium,
   like `make e2e`): regenerates every image. It is a local-only target, so
   the same local-only allowlist as `ci` and `ci-fast` applies (see #10).
5. **`docs/screenshots.md`**: how to capture, the scene list, and an explicit
   **"What is real and what is a fixture"** section. Real: the binary, the UI,
   the daemon, the workflow engine, and the demo provider's code path. Fixture:
   the project, idea text, all model output (demo provider), the clock,
   timestamps, and masked IDs. No real credentials exist in the capture
   environment. The section links `docs/security-model.md` and `docs/ui.md`'s
   existing screenshot note rather than restating either.
6. **Drift detection** (cheap first):
   - (a) The spec asserts each scene's anchor (heading, key button) before
     capturing. When a UI change removes a screen's subject, the next
     regeneration fails loudly rather than producing a misleading image.
   - (b) Check that every `docs/images/screens/*.png` is referenced from some
     doc and every scene in the spec has both images. This is a pure-Go
     addition to `docs-lint`, so it runs in CI with no browser.
   - (c) Not proposed now: pixel comparison in CI (`toHaveScreenshot`). Font
     rendering differs between macOS and Linux runners and would be flaky. If
     wanted later, generate inside the pinned Playwright Linux image in CI only.

### Effort: M

About 1–2 days. Most of it goes into deterministic seeding and masking. It
becomes L if the demo provider needs a fixed-ID or fixed-time mode in Go.
That is not proposed.

### Acceptance criteria

1. `make docs-screenshots` on a clean checkout produces every scene in both
   schemes, with no network access beyond localhost and no provider keys.
2. Two consecutive runs on the same machine produce visually identical images.
   Byte-identical is a stretch goal, because PNG encoders and fonts may differ.
3. The README image comes from the generator, and the light/dark `<picture>`
   renders correctly on GitHub.
4. `docs/screenshots.md` has the "what is real / what is a fixture" section,
   and `make claims-check` passes.
5. The `docs-lint` extension fails when a scene image is missing or orphaned.

### Verification

Run `make docs-screenshots` twice and compare. Then run `make docs-lint`,
`make docs-check`, `make claims-check` and `go test ./internal/ciguard/`, and
review the README rendering on the PR. Also confirm that `make e2e` still
ignores the new spec.

### Risks

- Masks hide a real regression in the masked region. Keep masks small and
  listed in the spec.
- Screenshot churn makes noisy diffs. Regenerate only when a scene's subject
  changes, not on every UI tweak.
- A real secret ending up in an image. The hermetic daemon unsets provider
  keys. Settings is not a scene, and any scene that shows a token or pairing
  code is masked. The security model doc still governs.

### Rollback

Restore `docs/images/ui-build.png` and the README `<img>`, then delete the
spec, the target, `docs/screenshots.md`, the `docs-lint` rule and the
exemption entry.

### Open questions

1. Which scenes earn a place? Proposed: 5 scenes × 2 schemes = 10 images,
   about 1.5 MB at 2× unless downscaled.
2. Keep `docs/images/ui-build.png` as a compatibility copy?
3. Is a demo-provider "fixed clock" flag worth adding in Go, so that server
   timestamps stop needing masks?

---

## What this plan did not verify

- `make ci` has not been written or run, so its wall time is unknown. The
  rejection of local-ci rests on reading its 0.18.1 source, not on a run.
- Whether any GitHub Actions spend comes from this repository was not checked:
  the billing API needs the `user` scope.
- The claim that the AgentScalar chunk is never fetched at runtime (given
  `agent: { disabled: true }`) was not checked in a browser.
- Nothing for #13 was prototyped.
