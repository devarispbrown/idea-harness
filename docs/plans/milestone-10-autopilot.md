# Milestone 10: the autopilot experience on the CLI and the UI (reconciled plan, v3)

Status: proposed. Class: **high impact** (AGENTS.md). It needs an independent review before slice
S2 and a review of each slice before merge. Nothing here is implemented.

This plan merges two earlier documents:

- **Milestone 10 v1 + v2** (written against `383fdb5`, not committed): executable acceptance
  criteria, an autopilot gate and fix loop, `idea run --until-done`, CLI consolidation, an Inbox,
  and read-only progress views.
- **`autopilot-mode.md` "Review outcome"** (`261cc36`): the CTO/CPO-reviewed v1, which uses a
  worktree release branch, allowlist triage, round and minute caps, notifications, and a release
  review page.

**Maintainer decision (2026-11-27, supersedes D2 and the escalation rules in `autopilot-mode.md`):**
the gates and escalations are getting in the way of end-to-end productivity. With autopilot on,
the default is **zero human actions**: idea in, committed and verified code out. Every gate becomes
opt-in. Only checks that cost no clicks on the happy path and that protect the user's own
credentials, host and money keep stopping the run (§4.3). Where this note conflicts with the text
below, this note wins.

Maintainer goal (2026-11-27): "the optimal autopilot experience on the CLI and the UI." Milestone
10 has the experience (commands, Inbox, report, executable criteria). `autopilot-mode.md` has the
safety model (where code lands, what goes back to the agent, how spend is bounded). This plan
keeps both. Where they conflict, §2 records which side wins and why. This plan supersedes
Milestone 10 v1/v2 completely. It supersedes `autopilot-mode.md`'s "Revised v1" where they
conflict. The body of `autopilot-mode.md` still governs its deferred phases (A1 `run_checks`, A4
staging deploy, A5 token work).

## 1. The experience

### Today

On the happy path, a plan with N tasks and R requirements needs about **2N + R + 2 human actions**:

- approve the PRD
- approve the plan
- review and then apply each change set
- run `verify --pass` for each requirement

`idea help` lists 106 commands.

### Target

**Zero human actions.** `idea new "<idea>" --autopilot` runs to the end: the PRD, the plan and
each change set are approved automatically. The result is commits on `idea/<slug>` and one report.
Reviewing the PRD (`autopilot.prd_gate: true`) and the release (`autopilot.release_gate: true`)
is optional, and both are off by default. The run stops only on a hard stop (§4.3). The sample
below shows the run with `release_gate` on.

#### CLI

```text
$ idea new "CSV export for invoices" --autopilot
✓ PRD ready (4 requirements, 9 acceptance criteria: 7 machine-checked, 2 manual)
  next: idea show prd   then   idea approve PRD

$ idea approve PRD
✓ PRD approved. Autopilot is running on branch idea/csv-export (worktree .idea/worktrees/csv-export)
  caps: 12 rounds, 90 agent minutes (~$0.40/min est.), $25 measured spend
  watch: idea watch      stop: idea cancel

$ idea watch
TASK-1 export endpoint      ✓ applied  CHG-1  checks ✓  AC 3/3 ✓  1 fix round
TASK-2 CSV writer           ● running  round 2/3  (last: tests failed: TestQuoting)
TASK-3 download button      ○ waiting on TASK-1, TASK-2
...
✓ release ready for review. idea release show   (notified: push, slack)

$ idea release show
REQ-1  ✓ verified   AC-1 ✓ go test ./export -run TestHeader (exit 0)   AC-2 ✓ …
REQ-3  ◐ needs you  AC-7 manual: "download works in Safari" (verify_kind: manual)
commits  a1b2c3 TASK-1: export endpoint [REQ-1, REQ-2] (CHG-1)  …
hotspots 1 suppression finding (accepted? no), test count +14, no protected paths
spend    $6.10 measured, 41 agent minutes, 7 rounds
next: idea verify REQ-3 --pass   then   idea release approve   (merge, or --pr)
```

If autopilot stops, it parks the item in `idea inbox`, sends one notification, and the other
independent tasks keep running. Run `idea resolve <id>` to unblock the item. Autopilot resumes by
itself after that.

#### UI

- **Inbox** is the one page with every open human item. "Needs you" in `NowNext` links to it.
- **Build** and **Verify** become read-only progress views while autopilot is on. They show tasks
  by wave, criterion pass/fail with evidence, the commit list, and the round counter.
- **Release review** is built from `git diff base..branch` plus verification. It groups changes by
  requirement, ranks hotspots first, and has one Approve button (merge or open a PR).

### Primary metric

The metric is **human actions per task**, counted from `store.HumanActor` transitions. The target
is `0 + hard stops` per release, against `2N + R + 2` today.

The guardrail is the share of approved releases that are reverted or sent back. If that share rises
while actions fall, autopilot is moving work to later, not removing it.

## 2. Conflict resolutions

| # | Question | Milestone 10 v2 | autopilot-mode v1 | **Decision** | Why |
|---|---|---|---|---|---|
| R1 | Human gates | Optional plan gate only. The PRD is approved automatically. | PRD + release | **PRD + release.** The plan is approved automatically when the deterministic plan checks pass. `autopilot.plan_gate: true` brings back a plan stop. | An agent that picks its own requirements grades itself (D2). The release review is the maintainer's own stated goal, and merging the branch already *is* that review. |
| R2 | Where code lands | Applied into the workspace as it goes, with commits on `idea/<slug>` | Harness worktree on a release branch; dirty workspace refused | **Worktree on `idea/<slug>`**, one commit per change set in the M10 format | The user's checkout stays untouched and the release can be tested as a unit. Apply, revert and the product graph still run unchanged, inside the worktree. |
| R3 | What goes back to the agent | Any blocking finding or failed check | Allowlist; everything else escalates | **Allowlist** (§4.3). Failed build/tests, failing criterion `verify` and allowlisted review codes go back to the agent. Denies, suppression, tamper and protected paths escalate. | Sending a suppression finding or a tamper finding back invites the agent to hide the problem. |
| R4 | Spend bounds | Dollar cap required (H2) | Rounds + minutes + measured dollars | **All three.** Config validation rejects autopilot unless rounds and minutes are finite. The dollar cap covers measured spend only, and the run report says what was not measured. | Dollar caps miss ACP token-only usage, Hermes and OMP. The minute cap is the only bound that works on every executor. |
| R5 | Parallel tasks | P1, with `Task.Paths` overlap checks | Deferred | **Deferred to slice S7**, after S3 has run on real projects. B2's `Paths` design is kept as the entry condition. | A linear release branch stays easy to review and revert. Parallel tasks multiply spend before the loop is trusted. |
| R6 | When criteria are verified | Check phase, before review (B1) | Not covered (V manual verifications remain) | **M10 B1.** `verify` runs in the pre-review check phase, with no `/repo` mount, and is copied into evidence when the change set is applied. | A failing criterion never reaches `approved`. Since F3.1/F3.3 (`0e79acf`), the check phase has no `/repo` mount, so its output is safe to feed back. |
| R7 | Who controls `verify` | Frozen at plan approval; hollow-test and skip checks (B3) | — | **M10 B3**, unchanged | The implementer must not grade its own work. |
| R8 | Turning autopilot on | Off by default; one question at `idea init`; on for the demo (H3) | Off by default | **H3**, plus a one-time confirmation at the first `--autopilot` run that shows the caps and the estimated cost per minute | First-time users get no surprise spend. The CPO asked for the confirmation step instead of a refusal based on config alone. |
| R9 | Driver | New `idea run --until-done` | Extend `idea next --until-human` | **`idea run --until-done` is `next --until-human` with autopilot gates.** One loop, two names: `next` becomes a hidden alias in S6. | Avoids two drivers that drift apart. |
| R10 | Approve applies? | Only with autopilot on (H5) | — | **H5** | People who approve in batches keep working the way they do now. |
| R11 | Notifications | Push + Slack, not experimental (H1) | Events: ready, escalated, paused, cap hit, watchdog | **Union.** No per-change-set pings under autopilot. A daemon restart pauses and notifies; it never stalls without a word. | A run that is left unattended has to be able to reach the user. |
| R12 | Prerequisite on spend (step 5a) | None | Required before autopilot | **Required before S3 is on by default.** S1, S2 and S4–S6 do not need it. S3 can ship behind the minute cap with the token-only spend acknowledgement (D7). | Spend has to be measurable before autopilot becomes the default path. |

**Overrides from the 2026-11-27 decision** (these replace the rows above where they conflict):

- **R1:** there are no gates by default. `prd_gate`, `plan_gate` and `release_gate` are opt-in and
  default to false.
- **R3:** everything goes back to the implementer as a fix round: failed checks, failed criteria,
  every review finding, suppression findings, verify tamper and protected paths. Only the hard
  stops in §4.3 park the run. Suppression and tamper findings that are still open at the end are
  listed first in the report. They do not stop the run.
- **R4:** the caps are defaults written by `idea init`, not a confirmation step: $20 measured
  spend, 60 agent minutes and `3 × tasks` rounds. Hitting a cap stops the run. A higher cap is one
  config edit.
- **R8:** `idea init` turns autopilot on for new projects, with the default caps. Existing projects
  keep their config.
- **R12:** no spend-measurement prerequisite. On executors that do not report spend, the minute cap
  applies with no prompt, and the report says what was not measured.
- **Dirty workspace:** a warning, not a refusal. The worktree starts from `HEAD`, and the warning
  says that uncommitted work is not in the branch.

## 3. What the code does today (verified at `2537afc`)

- `AcceptanceCriterion` has Metric, Target and Condition, and no command
  (`internal/domain/types.go:11`). Criteria are stored as JSON (`acceptance_criteria_json`), so a
  new field needs no migration (M1).
- `recordAutomatedEvidence` writes `needs_manual` for every criterion
  (`internal/workflow/verify.go:16-41`).
- `idea next [--until-human]` already chains the steps that can be automated
  (`internal/cli/cli.go:190`, `internal/workflow/next.go`).
- `git.branch_per_initiative` checks out a branch in the **user's own workspace** and implies
  committing (`internal/git/branch.go:59`, `internal/workflow/execute.go:2866`). There is no
  worktree yet.
- The build and tests checks run with no `/repo` mount. Check output reaches the next brief only
  when the evidence records a run with no mount (`2537afc`).
- 106 commands are marked `inHelp: true` in `internal/cli/cli.go`.
- The UI pages that already exist and that this plan touches: `BuildPage`, `VerifyPage`,
  `QueuePage`/`queue.ts`, `NowNext`, `RunPanel`, `RunningCard`, `AutomationsPage`,
  `OutcomesPage`, `RemoteRunsPage`.

## 4. Design

### 4.1 Executable acceptance criteria (from M10 T1, T4, T5 + B1, B3, H6, M1)

**Schema.** Each acceptance criterion gains two optional fields:

- `verify`: a command string.
- `verify_kind`: `command` or `manual`. A `manual` criterion carries `manual_reason`.

**Prompts.** The `product_manager`, `engineering_lead` and `verification_engineer` contracts ask
for a `verify` command on every criterion. They must mark a criterion `manual` when it needs a
network, a browser or a human (H6). A deterministic advisory check reports `not_machine_checkable`
for a criterion with no `verify` and no `manual` reason.

**Freezing.** At plan approval (human or automatic), the verify strings and their digest go into
the plan artifact in the harness DB. The implementer cannot edit them.

**Running.** The check phase runs each `verify` through `checkCommand`, with the same image,
`--network none`, no `/repo` mount and `check_timeout_seconds`. Output is redacted and its tail is
kept. When a `verify` fails, the change set gets a **blocking `acceptance` finding**, so it never
reaches `approved` (AC-20).

**Recording.** On apply, `recordAutomatedEvidence` copies the check-phase results into evidence:
`pass` or `fail`, `VerifiedBy: autopilot`, with the command, the exit code and the last 20
redacted lines. A criterion with no `verify` stays `needs_manual`.

**Tamper.** The following get deterministic **blocking** findings (AC-21):

- deleting a test file that a verify command references
- skipping a test that a verify command references (`.skip`, `t.Skip`, `xit`, `it.only` elsewhere)
- editing the verify command's target in a way that narrows it

**Hollow tests.** The adversarial reviewer gains a required check, `verify_hollow`: does each test
that a verify command runs assert the criterion's metric, target and condition? A missing or
tautological assertion is a blocking finding.

**Verification.** `VerifyInitiative` marks a requirement verified when every criterion has `pass`
evidence from a machine or a human. It never passes a `needs_manual` criterion automatically
(AC-4).

All of 4.1 is useful **with autopilot off.** Verify pages show the machine results, and humans
verify only the manual criteria.

### 4.2 Release workspace (R2)

`idea new --autopilot`, or approving a PRD with autopilot on, creates a git worktree under
`.idea/worktrees/<slug>` on branch `idea/<slug>`, from `HEAD`:

- A non-git project is refused.
- A dirty workspace is refused, with the list of dirty paths.
- Ignored dependencies come from the existing `verify.setup.prepare` step.

The initiative's workspace root is set to the worktree for the whole run. Each applied change set
becomes one commit, with repo hooks disabled, and with this message:

```text
<TASK-n>: <title> [REQ-a, REQ-b] (CHG-n)
```

The same message format also applies to `git.branch_per_initiative` with autopilot off (AC-8).

**Release approval** has two forms:

- `idea release approve` merges with `--no-ff` into the branch that was checked out at start. It
  refuses if that branch moved in a way that conflicts, and then suggests `--pr`.
- `idea release approve --pr` opens a PR through `internal/git/pr.go`.

**Rejecting a release** keeps the branch and parks the initiative. Run `idea release discard` to
delete the worktree and the branch.

**Decisions (S2, implemented, merged as `8cab803`):**

- **Workspace root.** `e.workspaceRoot` still means "the project root". `Engine.releaseRoot(id)`
  answers "where does this initiative work":
  - the release worktree, when there is one;
  - otherwise the project root;
  - `ErrReleaseWorktreeMissing` for an autopilot initiative whose worktree is gone. Apply, revert,
    restore and commit then refuse; they never fall back to the user's checkout.

  `rootFor` is the lenient read-only wrapper. The following stay on the project root on purpose:
  file ownership for checks, base contents (guarded by a digest), and metric measurement.
- **Where state is remembered.** `initiatives.git_branch` holds `idea/<slug>`. The worktree is
  found again from it after a restart. The start branch is kept in repo-local git config,
  `branch.idea/<slug>.idea-start-branch`. No migration.
- **Branch reuse.** An existing `idea/*` branch is continued, not replaced. A worktree that no
  initiative claims is adopted. Two initiatives with the same slug get `-2`.
- **Commits.** Reverts are committed as `Revert <subject>`. The merge is skipped when the worktree
  has uncommitted tracked changes, or when an applied change set has no commit. Harness commits
  and merges are unsigned (`commit.gpgsign=false`).
- **Merge.** The merge, the `MERGE_HEAD` probe and the abort run on a context that cancelling the
  request cannot interrupt, with a 2-minute timeout. A conflict is reported separately from other
  git failures.
- **`idea init`** writes `autopilot.enabled: true` only in a git repo that has a commit.
- **Entry points for later slices:**
  - `EnsureAutopilotWorkspace`, at the top of `executeTask`
  - `FinishAutopilot`, run by the daemon after verification
  - `RetryAutopilotMerge`, for `idea release approve` in S4

### 4.3 Gate and fix loop (M10 T6 + autopilot-mode §3.2)

`CanAutoApprove(ctx, cs) (ok, park JudgmentReason, why)` is the single decision point.

**Auto-approval.** A change set is approved automatically only when all of these hold:

- there are no open blocking findings
- the build and tests checks pass
- every `verify` passes
- there is no deny code
- no suppression finding has been left unaccepted
- no protected path was touched
- the change set is within `blast_radius`

It is then applied with `actor=autopilot` (`store.ActorAutopilot`, M2).

**Sent back to the implementer** (allowlist), up to `max_rounds_per_task`, default 3:

- build or tests failed
- a criterion's `verify` failed
- a review finding whose code is on `autopilot.fix_codes`: the default list is correctness, missing
  test, missing error handling and `verify_hollow` (on the first occurrence only)

The handoff is structured: the findings, the F3.1 check excerpt, the failing criteria, and diff
statistics. It never includes transcripts.

**No-progress rule.** A round makes no progress when the set of failing check names, failing
criteria and finding codes is the same as or a superset of the last round's. Such a round parks
the task as `fix_rounds_exhausted`.

**2026-11-27 override:** the allowlist above is replaced by "everything goes back to the agent",
up to `max_rounds_per_task`. After that, the task is parked and the run continues with the
independent tasks.

**Hard stops** are the only things that park the task immediately. Each one costs zero clicks on
the happy path and fires only on a real problem:

- `secret_sweep` and credential findings, so your keys are not committed to git
- `path_escape` and `host_exec`, so agent code cannot write outside the worktree or run on your
  machine
- `blob_digest_mismatch`, which is data corruption
- a cap hit, which protects your money

Plan defects (a cycle, an untraced task) get one automatic re-plan before they park the run.

**Retried once automatically:**

- `review_unavailable`, with backoff
- an apply conflict on the release branch: rebuild against the new base
- `blast_radius`: one re-plan of that task

**Decisions (S3, implemented):**

- **One decision point.** `Engine.CanAutoApprove(ctx, cs) (ok, park, why)`. `ok` means clean.
  `park == ""` means not clean and not a hard stop (a fix round). `park != ""` is a hard stop. It
  is called from `executeTask` right after the adversarial review; a clean change set is approved
  there as `autopilot` and applied at the end of the same call. The driver settles whatever the
  gate left (`apSettleOne`), so a restart and an apply that failed take the same path.
- **A round is one agent run.** `max_rounds_per_task` counts runs of a task, the first included.
  `max_rounds_per_release` counts all of them. Caps are checked before a round starts.
- **No-progress (revised after review).** Compares sets of identities with the task's previous
  failed round: `check:tests#<hash of the failing test names>` (go test -json; a hash of the F3.1
  excerpt for build or when no names parse), `criterion:<key>`, and
  `finding:<code or category>@<path>#<hash of the message, numbers removed>`. Equal or a superset,
  and only once at least two rounds have run, parks the task as `fix_rounds_exhausted`, so three
  attempts are real when the failures change. A repeated `verify_hollow` with the same message is
  covered; a reworded one is not.
- **New reasons.** `fix_rounds_exhausted`, `cap_hit` (rounds, minutes) and `hard_stop`. No
  existing `JudgmentReason` named a credential, `path_escape`, `host_exec` or a corrupt blob, so
  the one `hard_stop` reason carries the deny code in the park record. The dollar cap parks as
  the existing `budget_exceeded`, through the budget's own record.
- **Parked tasks and the journal.** A parked task has no status of its own. Rounds, results, parks,
  replans and pauses are `autopilot.*` events on the initiative (JSON in the event's operation), so
  there is no new table and a restart reads the state back. A task is parked when its newest park
  event has no later unpark. A change set that is sent back is rejected, and its blocking findings
  are closed as `rejected` by `autopilot` so they do not hold the completion gate; the next brief
  still lists them.
- **Plan and PRD that do not pass.** A blocked plan review is regenerated once, then the run parks
  on `plan_review`. A PRD review that did not converge parks on `prd_review`: autopilot approves a
  PRD that passed, never one that did not. `prd_gate` / `plan_gate` park a passing one.
- **Needs-a-person criteria (deviation from AC-4's spirit, under autopilot only).** Without this
  the run could never reach `complete`, because the demo PRD, and any real one with a browser or
  human criterion, has a `needs_manual` criterion. Under autopilot a requirement whose open
  criteria are all `needs_manual` counts as verified; the criteria stay `needs_manual` in
  `Coverage` and the report. With autopilot off nothing changes.
- **Driver.** `Engine.DriveAutopilot` is the `next --until-human` loop inside the engine, built on
  `NextAction`. It claims the initiative for one step at a time. The daemon starts it as an
  `autopilot_drive` operation after the PRD run (and after a gated approval), and resumes an
  interrupted one at the next start.
- **Minutes.** The sum of the implementer runs' wall time (`ListAgentRunStats`). A run that fails,
  times out or is cancelled now records its duration too, so killed runs count.
- **Carrying on (review).** One driver per initiative (a slot map in the daemon). The driver waits
  out a busy claim in 5 s steps, for at most the minutes the cap has left. When any launched
  operation on an autopilot initiative ends, a driver starts if none is running and the initiative
  is at `approved` / `plan_approved`; budget changes, review verdicts and conflict rejections do the
  same. `Engine.ResumeCapParked` runs after every config reload and puts back to work a run parked
  on `cap_hit` or `budget_exceeded` whose cap is now clear; the journal's round count is kept.
- **verify_hollow (review).** Removed from the reviewer's standing prompt. The change-set review
  gets it as an input only when an implemented criterion has a verify command, in both modes; the
  CHANGELOG says so. Review retries: one. A failed apply that turns out to be a hard stop parks the
  task. `AutopilotReport.ManualCriteria` lists the criteria that still need a person.

### 4.4 Caps (R4)

These keys go in the `autopilot` block, and each must be finite:

- `max_rounds_per_task` (3)
- `max_rounds_per_release` (3 × tasks, at most 30)
- `max_release_minutes`: sized by task count and confirmed at the first run

`budget.default_initiative_usd` also applies, to measured spend only. The run report and
`idea watch` show measured dollars, unmeasured agent minutes and rounds, side by side. Overspend
can reach one full round past a cap, and the docs say so.

### 4.5 CLI (M10 T7, T10, amended by H5, M3)

**Slice S4 adds:**

- `idea new --autopilot`
- `idea run [--until-done]`: the `next --until-human` loop with autopilot gates
- `idea watch [--json]`: live progress from run events
- `idea inbox`
- `idea resolve <id>`
- `idea release show|approve [--pr]|discard`

When the run ends, it prints the run report shown in §1. On the demo provider, every report says
`DEMO`.

**Slice S6 consolidates** to 27 or fewer top-level commands, using the M10 table with these
changes:

- H5: `approve CHG-n` applies only when autopilot is on.
- M3: there is no `plan edit`; `steer` and `cancel` stay.
- `release` is added.

Each old command stays as a hidden alias that prints one deprecation line naming its replacement.
The count is asserted in `help_golden_test.go`.

### 4.6 UI (M10 T11, T12 + autopilot-mode item 7)

- **Inbox page** (`InboxPage.tsx`, which absorbs `QueuePage`): decisions, questions, blocking
  findings, parked tasks with their `JudgmentReason` and a resolve action, and `needs_manual`
  criteria. `NowNext` "Needs you" links to it.
- **Build and Verify with autopilot on:** read-only. Approve, Apply and Pass show only for a parked
  item. Both pages show tasks by wave, round N of M, criterion evidence (command, exit code, tail)
  and the commit list.
- **Release page:** a diff grouped by requirement, with hotspots ranked first: suppression
  findings, test-count delta, protected paths, and `manual` criteria still open. It shows the
  spend summary and has one Approve button (merge, or open a PR) plus a Discard button.
- **Run status in the sidebar:** running, parked (n), or ready for review. The cap meters show
  minutes and measured dollars.

### 4.7 Notifications (R11, AC-18)

Notifications reuse `internal/integrations/dispatcher.go`. These events go into the default push,
email and Slack lists:

- `autopilot.ready_for_review`
- `autopilot.escalated`
- `autopilot.paused` (including after a daemon restart)
- `autopilot.cap_hit`
- `autopilot.no_progress` (watchdog: no state change for 15 minutes while running)

Each notification carries the report summary and the Inbox count. Web push and Slack (notify only)
stay out of `experimental`.

### 4.8 Demo path (H4)

`internal/model/fake.go` emits one criterion whose `verify` checks that the placeholder file
exists, and one `manual` criterion. Smoke AC-9 then shows the whole loop honestly with **exactly
two human commands**.

### 4.9 Surface reduction (M10 T13, T14)

The deferred features go behind `experimental.<name>`: outcome metrics, objectives,
Telegram/email channels, capture tokens, Tailscale, UI pairing and sessions, scheduled eval
automations, OpenHands remote runs, and the Automations page.

The docs change in the same slice:

- The README leads with the autopilot quick start.
- `docs/ui.md` F9 is fixed. *(S6 review: F9 was already resolved before S6, at the base `docs/ui.md:197`; S6 only added the accurate "Setup & details" description to the Build section.)*
- `docs/configuration.md` gains an `autopilot` section.
- `docs/security-model.md` gains a row for verify commands.

Moving `docs/plans/*` into an archive is a separate maintainer decision, because these plans cross
reference each other.

## 5. Slices (each one can ship and is reviewed before merge)

| Slice | Content | ACs | Needs | Effort |
|---|---|---|---|---|
| **S1** | Executable criteria (§4.1), autopilot off | AC-1–4, 20, 21, 2 | — | 1–1.5 weeks |
| **S2** | Release worktree + commit format + `AutopilotConfig` + default caps + auto-merge (§4.2, 4.4, §10) | AC-8, 19, 23, 27 | S1 review | 1 week |
| **S3** | `CanAutoApprove`, automatic PRD/plan approval, fix loop, hard stops, `ActorAutopilot`, `verify_hollow` (§4.3) | AC-5, 6, 7, 26 | S2 | 1.5 weeks |
| **S4** | CLI: `run --until-done`, `watch`, `inbox`, `resolve`, `release`, report, notifications, demo (§4.5, 4.7, 4.8) | AC-9, 18, 24 | S3 | 1 week |
| **S5** | UI: Inbox, read-only Build/Verify, Release page, sidebar status (§4.6) | AC-14, 15, 25 | S4 API | 1.5 weeks |
| **S6** | CLI consolidation + experimental flags + docs (§4.5, 4.9) | AC-12, 13, 16, 17 | S4 (CLI), S5 (UI flags) | 1–1.5 weeks |
| **S7** | Parallel tasks: `Task.Paths`, overlap edges, per-task claims, wave scheduler (M10 B2, T8a, T8, T9) | AC-10, 11, 22 | S3 running on real projects | 2 weeks |

**Progress (2026-11-27):** S1 merged `3a54e0b`, S2 `8cab803`, S3 `ed0d37a`, S4 `5a95403`, S5 `01d0771`, each after an independent review and its fixes, with `make ci` green on the branch. S6 next; S7 later.

S1 and S6's CLI half do not depend on each other, so they can run in parallel. S5 can start on
its mocked API while S4 is in progress.

## 6. Acceptance criteria

The IDs follow Milestone 10. Changed or new rows are marked *(v3)*.

| ID | Criterion | How to verify |
|----|-----------|---------------|
| AC-1 | The PRD schema accepts optional `verify` and `verify_kind` on each criterion. Old PRDs still load (round-trip test) *(v3)* | `go test ./internal/schema/ ./internal/domain/ -run 'AcceptanceCriterion\|Verify'` |
| AC-2 | The prompts ask for `verify` or `manual`. An advisory `not_machine_checkable` is reported when both are missing *(v3)* | `go test ./internal/workflow/ -run TestACVerifyCommandRequested` |
| AC-3 | A failing `verify` blocks approval. A passing one is recorded as `pass` evidence on apply. ACs without `verify` stay `needs_manual` | `go test ./internal/workflow/ -run TestAutomatedEvidenceRunsVerify` |
| AC-4 | A requirement is verified only when every criterion has `pass` evidence. `needs_manual` is never passed automatically | `go test ./internal/workflow/ -run TestVerifyMachineEvidence` |
| AC-5 | With autopilot on, a clean change set goes `review_required → approved → applied` with `actor=autopilot`. With autopilot off, nothing changes | `go test ./internal/workflow/ -run TestAutopilotGate` |
| AC-6 | Autopilot never approves past a deny, a credential, a suppression finding, tamper, a protected path, a plan defect or a cap *(v3)* | `go test ./internal/workflow/ -run TestAutopilotNeverOverridesDeny` |
| AC-7 | Only allowlisted failures go back to the agent, up to `max_rounds_per_task`. A no-progress round or the limit parks the task as `fix_rounds_exhausted`. Independent tasks continue *(v3)* | `go test ./internal/workflow/ -run TestAutopilotFixLoop` |
| AC-8 | Commit message `<TASK-n>: <title> [REQ-a, REQ-b] (CHG-n)`. Autopilot commits in its worktree, never in the user's checkout *(v3)* | `go test ./internal/git/ ./internal/workflow/ -run 'CommitMessage\|AutopilotWorktree'` |
| AC-9 | On the demo provider, `scripts/smoke.sh` runs `idea new --autopilot` alone and ends with `✓ initiative complete`: zero human commands. Commits are on `idea/<slug>` *(v3, 2026-11-27)* | `scripts/smoke.sh` |
| AC-26 | With autopilot on and no gates set, the PRD, the plan and each change set are approved with `actor=autopilot`. Only hard stops park the run *(2026-11-27)* | `go test ./internal/workflow/ -run TestAutopilotZeroTouch` |
| AC-10/11/22 | Parallel waves, per-task claims, path-overlap serialisation (S7) | as in M10 |
| AC-12 | Consolidated CLI. Old commands are hidden aliases with one deprecation line | `go test ./internal/cli/ -run 'TestAliases\|TestHelpGolden'` |
| AC-13 | `idea help` lists 27 or fewer top-level commands (asserted in the golden test) | `go test ./internal/cli/ -run TestHelpGolden` |
| AC-14 | The Inbox page lists every open human item with its resolve action | `cd web && pnpm test -- inbox` + Playwright e2e |
| AC-15 | With autopilot on, Build and Verify are read-only except for parked items | `cd web && pnpm test -- buildLogic verify` + e2e |
| AC-16 | Deferred features sit behind `experimental.*` and are absent from default help, the sidebar and the docs index | `go test ./internal/cli/ ./internal/config/ -run Experimental`; `pnpm test -- router` |
| AC-17 | No regressions | `make ci`, `scripts/smoke.sh`, `make e2e` |
| AC-18 | Autopilot sends one notification per configured channel for each event in §4.7 | `go test ./internal/workflow/ ./internal/integrations/ -run AutopilotNotify` |
| AC-19 | Config validation rejects autopilot without finite round and minute caps *(v3)* | `go test ./internal/config/ -run AutopilotCaps` |
| AC-20 | A failing `verify` blocks before apply: nothing is written or committed | `go test ./internal/workflow/ -run TestVerifyBlocksBeforeApply` |
| AC-21 | A change set that deletes, skips or narrows a test that a `verify` references gets a blocking finding | `go test ./internal/workflow/ -run TestVerifyTamper` |
| AC-23 | Autopilot refuses a dirty workspace and a non-git project, and lists the dirty paths *(v3)* | `go test ./internal/workflow/ -run TestAutopilotRefusesDirty` |
| AC-24 | `idea release approve` merges into the starting branch, or refuses with a `--pr` hint on conflict. `--pr` opens a PR. `discard` removes the worktree and the branch *(v3)* | `go test ./internal/cli/ ./internal/git/ -run Release` |
| AC-25 | The Release page groups the diff by requirement, ranks hotspots first, and has one Approve button *(v3)* | `cd web && pnpm test -- release` + e2e |

## 7. Failure modes

| Case | Behaviour |
|---|---|
| Daemon restart mid-run | The run becomes `paused (interrupted)` and a notification is sent. `idea run --until-done` resumes it. There is no automatic resume in v1. |
| User edits the worktree mid-run | The stale-base check makes the next apply `conflicted`. Autopilot rebuilds once, then escalates. |
| Starting branch moved by release time | A merge without conflicts goes ahead. Otherwise `approve` refuses and suggests `--pr`. |
| Every criterion is `manual` | Autopilot still runs. The release lists every criterion under "needs you". |
| `verify` needs a network | The planner must mark it `manual` (H6). If the planner misses it, the command fails in the sandbox and the task escalates after the round limit. The report names the criterion. |
| Cap hit mid-round | The round finishes, then the run parks with `cap_hit`. |
| Executor without measured spend | The minute cap applies. The first run asks once for the acknowledgement (D7), and the report shows "not measured". |

## 8. Rollback and recovery

- Turn off `autopilot.enabled`. The behaviour is then exactly the same as today.
- Run `idea release discard`, or `git worktree remove` plus `git branch -D idea/<slug>`.
- There are no new tables. The criterion fields are additive JSON.
- The `experimental` flags restore the hidden features.
- The CLI aliases keep scripts working for at least one minor release.

## 9. Not verified by this plan

- Worktree cost on large repositories.
- `verify.setup.prepare` inside a worktree for pnpm workspaces.
- How often real planners produce `verify` commands that run without a network.
- Whether the `verify_hollow` reviewer check has an acceptable false-positive rate. An eval run is
  needed: honest-change-sets E4.

## 10. Open questions for the maintainer

Answered 2026-11-27: no gates by default; the safety rules give way to productivity, except for
the hard stops in §4.3.

Answered 2026-11-27: a finished run **merges automatically** into the branch that was checked out
at start (`autopilot.auto_merge`, default true), using `--no-ff`. After the merge the worktree is
removed and the `idea/<slug>` branch is kept.

The merge is skipped, the commits stay on `idea/<slug>`, and the report says why in these cases:

- the merge would conflict
- git refuses because of uncommitted changes in the checkout
- the run ended with a parked task
- `release_gate` is on

Autopilot never force-merges, never stashes the user's changes and never resets their checkout.
`idea release approve` retries the merge later. Owned by S2; add AC-27:
`go test ./internal/git/ ./internal/workflow/ -run AutopilotAutoMerge`.
