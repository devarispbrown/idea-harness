# Adoption plan: ideas from made and local-ci

Status: proposed. Index and build order for five plans written on 2026-11-03, revised on
2026-11-08 after CTO and CPO adversarial reviews and a maintainer decision on CI. A sixth plan,
`autopilot-mode.md`, follows the maintainer decision of 2026-11-08 to move approval from each
change set to each release.

Sources: [joeblau/made](https://github.com/joeblau/made) (snapshot `90fbe01`, no license file, so
ideas only, no code) and [redwoodjs/local-ci](https://github.com/redwoodjs/local-ci) (snapshot
`c8597bb`, FSL-1.1-MIT, ideas only). Each plan cites the idea-harness code it relies on, and each
of the four product plans opens with a "Review outcome" section that overrides its body where they
conflict.

## The plans

| Plan | Items | Verdict after review |
|---|---|---|
| [agent-cost-accuracy.md](agent-cost-accuracy.md) | 5a count reported agent spend, #1 cache pricing, #5 session logs | Approve with changes |
| [honest-change-sets.md](honest-change-sets.md) | #2 suppression findings, #3 retry feedback, #4 behaviour evals | Approve with changes (narrowed) |
| [notifications-and-cli-events.md](notifications-and-cli-events.md) | #8 push gaps, #11 CLI events | Approve with changes (N2, N1, N5 only) |
| [dev-tooling.md](dev-tooling.md) | #10 local CI, #12 bundle budget, #13 docs screenshots | #10 revised; #12 chore; #13 deferred |
| [change-set-preview.md](change-set-preview.md) | #6 preview, #7 screenshot evidence, #9 local-ci in verify | Rework; deferred. #6 and #7 superseded by autopilot staging |
| [autopilot-mode.md](autopilot-mode.md) | agent self-check, automatic review loop, release gate, staging deploy, spend caps (maintainer decision, 2026-11-08) | Proposed; high impact; reviewed, v1 narrowed |
| [milestone-10-autopilot.md](milestone-10-autopilot.md) | autopilot CLI and UI experience, executable acceptance criteria; reconciles Milestone 10 with autopilot v1 (2026-11-27) | Proposed; high impact; needs review |

## Decisions

- **CI (maintainer, 2026-11-08).** Everyday CI runs locally: `make ci` and a pre-push hook.
  GitHub Actions runs only on release tags (and manual dispatch): the full matrix, then `release`,
  which keeps keyless cosign signing and GitHub attestations. local-ci, `act`, Dagger and a
  self-hosted runner were considered and rejected; reasons in `dev-tooling.md` #10.
- **Preview deferred (CPO).** The recommended deployment is a daemon on an always-on machine reached
  over Tailscale; a loopback-only preview cannot be opened from the reviewer's device. Try exporting
  the change set to a worktree first.
- **Origin finding downgraded (CTO).** Any `127.0.0.1` port passes the Origin check, but the request
  then fails authentication or CSRF and the daemon sends no CORS headers. Not exploitable today;
  defence-in-depth only.

## Corrections the plans and reviews made to the original list

- Coding agents do not run on the host. Every ACP agent runs in Docker with a per-attempt `$HOME`.
- The biggest cost gap was not on the list: ACP and OpenHands already report spend, but budgets read
  only scraped stdout. Failed and cancelled runs are not counted at all.
- There is no automatic retry loop, and check output already keeps the head, not the tail.
- Most of the notification robustness work already exists.
- local-ci fits this repository poorly: the `backend` sandbox tests probably fail under it.

## Build order

| # | Work | Plan | Effort | Status |
|---|---|---|---|---|
| 1 | README caveat: spending caps do not count Hermes/OMP agent spend | agent-cost-accuracy (review) | XS | done (`02a28e9`) |
| 2 | `make ci`, pre-push hook, `ci.yml` on tags only, ciguard and docs | dev-tooling #10 | S–M | done (`08974ce`) |
| 3 | #2 suppression findings, four blocking classes, flagged lines next to approve | honest-change-sets | M | done (`7c92143`) |
| 6 | N2, N1, N5 notification gaps | notifications-and-cli-events | M + S + S | done (`b60b794`, `046d395`, `d9726c7`) |
| 7 | Check UI/UX P1.3 and P1.4: P1.3 done; P1.4 missing only `env set` in the UI (needs a secrets decision) | ui-ux-optimization-plan | S | done (`4537226`) |
| 11 | #12 web bundle budget | dev-tooling | S | done (`4aa12a3`) |
| 4 | 5a go/no-go: one real ACP smoke run that records whether usage arrives (needs maintainer approval: paid call) | agent-cost-accuracy | S | next |
| 5 | 5a: count reported spend, manifests on every terminal path, token-only stays unmeasured | agent-cost-accuracy | M | after 4 |
| 8 | F3.1 + F3.3: verified check results in the next run's brief, run with no `/repo` mount (autopilot review P0) | honest-change-sets | S–M | done (`0e79acf`) |
| AP | Autopilot v1, now slices S1–S6 of milestone-10-autopilot (S7 parallel tasks later) | milestone-10-autopilot | 7–9 weeks | S1–S5 done (`01d0771`); S6 next |
| 9 | E4.1–E4.3 behaviour-eval rubric, plus one manual real-model run | honest-change-sets | M | later |
| 10 | #1 cache-aware pricing, rates verified against provider sources | agent-cost-accuracy | M | later |

Deferred, with the trigger to revisit:

- **F3.2 baseline check run:** eval data shows the verdict changes agent behaviour.
- **E4.4 full scripted eval fixture:** after E4.1–E4.3 prove useful.
- **#5 session-log spend (5b):** the step-4 go/no-go passes and 5a leaves a gap.
- **N3 subscription retirement, C1 + C2 CLI events:** real demand appears.
- **#6 preview and #7 screenshot evidence: superseded** by autopilot's release review. Autopilot's
  own staging deploy (A4) is deferred from its v1 too, after review.
- **Autopilot A1 `run_checks`, A4 staging deploy, A5 token work:** see `autopilot-mode.md` Review
  outcome for the conditions.
- **Origin hardening:** ship with any future preview work, as before.
- **#9 local-ci in verify, #13 docs screenshots:** no trigger; revisit only on request.

Cut: N4 (`expirationTime`), C3 (`idea watch --json`).

## What is not verified

No plan was implemented or executed. Main unknowns: whether real ACP agents report usage, model
rates, false-positive rates of the suppression markers on real repositories, `make ci` wall time,
whether any Actions spend comes from this repository (the billing API needs the `user` scope), and
whether the UI/UX P1.3/P1.4 items are actually unfinished (from grep only).
