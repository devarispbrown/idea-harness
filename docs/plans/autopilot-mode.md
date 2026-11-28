# Autopilot mode: agents do the work, the human reviews releases (decision + plan)

Status: proposed. Nothing here is implemented. **The Revised v1 below is superseded where it
conflicts by [milestone-10-autopilot.md](milestone-10-autopilot.md) (2026-11-27).** Class: **high impact** (AGENTS.md): it changes the
approval model and the README's core promise, adds a change-set status and two tables, gives the
agent a new tool, and runs a user-supplied deploy command with network and credentials on code no
human approved. It needs an independent review before Phase A1 and of each phase before merge.

Maintainer decision (2026-11-08): the human intervenes too often. Agents should do the work in the
product; the human should review individually testable releases, ideally on staging, with token
and model spend kept in check. This plan designs an opt-in **autopilot** mode in five parts and
challenges the brief where the code disagrees.

## Review outcome (2026-11-08)

CTO and CPO adversarial reviews. **CTO verdict: rework. CPO verdict: approve with changes.** The
direction stands (maintainer decision). The v1 scope below replaces Phases A1–A5 in §8 where they
conflict; the body is kept for the deferred phases.

### Revised v1 (target 4–6 weeks after its prerequisites)

1. **The release candidate is the workspace.** Run the initiative with its workspace root set to a
   harness-made git worktree on a branch such as `idea/rel-<n>`. Autopilot approves and applies each
   change set there through the existing per-change-set flow, so `ApplyChangeSet`, byte-for-byte
   revert and the product graph work unchanged. No `staged` status, no replay-on-approve, no new
   tables (CPO P1; also avoids CTO P2 on the 54 `workspaceRoot` call sites and the up-only
   migrations). "Applied" means applied to the branch; `idea why` and the UI say so. Release
   approval is the user merging the branch or opening a PR.
2. **Refuse a dirty workspace at start** (CTO P1): the worktree comes from `HEAD`, while seeding
   uses `ls-files -co`, so uncommitted or untracked work would be missing. Ignored dependencies such
   as `node_modules` are prepared by the existing `verify.setup.prepare` step, not assumed.
3. **Automatic loop** (A3): implementer, checks, adversarial review, implementer, with structured
   handoffs. Triage uses an **allowlist**: only listed finding codes are sent back to the agent;
   everything else, including existing blocking `protected_path` and `review_open_blocking`,
   escalates by default (CTO P2). Retry once automatically before escalating on: an apply conflict
   on the release branch (rebuild), `review_unavailable` (backoff), `blast_radius` (one re-plan).
   One escalated task does not stop independent tasks (CPO P2).
4. **Check output sent to the agent is data leaving the boundary** (CTO P0). Any check whose output
   reaches the agent runs with no `/repo` mount (today `execute.go:2431` mounts the real workspace
   read-only, so a test can print withheld files such as `.env`). A credential found in that output
   escalates as `secret_sweep`; it is not just redacted. **This also applies to F3.1** in
   `honest-change-sets.md`, which feeds check output into the next run's brief.
5. **Bounds.** Dollar caps count only measured spend; ACP token-only usage stays unmeasured until
   cache-aware pricing lands (`agent-cost-accuracy.md` review). So every v1 run is also bounded by
   rounds and agent minutes. The minute cap is sized by task count and confirmed once at
   `idea autopilot start`, with an estimated cost per minute, instead of a config-only refusal (CPO
   P1). One `max_rounds_per_release` default, `3 × tasks, at most 30`, in both §3.2 and the config
   sketch. Overspend can reach one full round (agent turn plus review), not one call (CTO P2).
6. **Notifications for a hands-off user** (CPO P1): events for ready for review, escalated, paused
   (including a daemon restart, which must resume or notify, never stall silently), cap hit, and a
   no-progress watchdog; added to the default push, email and Slack event lists. Per-change-set
   `ready_for_review` pings are off under autopilot.
7. **Review page** from `git diff base..branch` plus verify, grouped by requirement, with hotspots
   (suppression findings, test-count delta, protected paths) ranked first and a cap on tasks per
   release (CPO P2).
8. **Metric** (CPO P2): human decisions per task, target `2 + escalations` per release (PRD and
   release), plus release-review time from local timestamps. Not decisions per release, which
   larger releases game.

### Deferred from v1

- **A1 `run_checks`** (CTO P0/P1): it gives an agent with egress a fast read of check output; the
  fresh copy follows agent-controlled symlinks on the host (`makeFreshCopy`,
  `internal/workflow/quality.go:415`); and host Unix sockets through Docker Desktop bind mounts are
  unproven. Revisit with a no-`/repo` check sandbox, a copy made inside a container from a `:ro`
  mount, and a tested transport (or a file mailbox in the agent home).
- **A4 staging deploy** (CTO P1): source-mode deploys run agent-edited build hooks with
  often org-scoped tokens, and artifact mode does not fit the `fly deploy` example. If revived:
  artifact-only, or deploy only on a human click from the review page.
- **A5 token work**, the `staged` status and replay, partial release approval.

### Other corrections

- README: "you hold every decision in between" and the Guardrails row change when autopilot ships;
  autopilot on Hermes has no dollar cap and the README must say so (CPO P2).
- §9's "down migration" does not exist (`internal/store/migrate.go` is up-only); v1 adds no tables,
  and rollback is turning autopilot off and deleting the branch.
- Effort: the original A1–A5 estimate of 7–9 weeks was optimistic (CTO: 10–12). The revised v1 is
  4–6 weeks after 5a and F3.1.

## 0. Decision record

| # | Decision | Instead of |
|---|---|---|
| D1 | Autopilot is a per-initiative mode, off by default. Without it, behaviour is unchanged. | Making it the default |
| D2 | The human keeps two gates: **PRD approval** (what to build) and **release approval** (what ships). Every hard deny and every escalation rule in §3.2 also stops the loop for a human. | Removing the PRD gate as well |
| D3 | `run_checks` is an **MCP tool with no arguments**, served by the harness. It runs the configured checks on a **fresh copy** of the work root in the existing no-network check sandbox. v1 supports `acp` only. | An ACP client method, `terminal: true`, or a toolchain in the agent image |
| D4 | The loop sends back only **structured handoffs**: a findings list, diff stats and the first error. It never sends transcripts. The loop is bounded by round, time and dollar caps. Escalation triage is deterministic, not a model call. | A cheap model triaging findings |
| D5 | A release candidate (RC) is a git worktree on branch `idea/rel-<n>`. Change sets are applied there with a new status, `staged`. The user's workspace is untouched until release approval, which replays them through the existing `ApplyChangeSet`. | Merging the branch with git, or applying to the workspace as it goes |
| D6 | `release.deploy` runs in a container, never on the host. It is off by default, takes credentials only through `value_env`, and runs only when every precondition in §3.4 holds. It replaces `change-set-preview.md` Phases 1–4. | A loopback live preview |
| D7 | Autopilot **refuses to start** when agent spend cannot be measured, unless the user acknowledges it. The acknowledgement forces a hard cap on agent minutes. Step 5a (cost plan) and its go/no-go smoke are prerequisites. | Counting only the pipeline's own spend |

## 1. What the code does today (verified at `da1f885`)

1. **One change set per `idea execute`.** Checks run at `internal/workflow/execute.go:944`; a
   failed check, credential, blocking risk signal or blast radius sets `rejected` (`:1118`) and
   reopens the task (`:1243`). Otherwise the adversarial review runs once (`:1200`) and the change
   set waits in `review_required` for a human.
2. **A rejected run gives the next run no feedback.** `priorReviewNote` (`:4089`) returns only a
   human's `ReviewNote`; an orchestrator rejection has none, so the agent never learns which check
   failed. `honest-change-sets.md` F3.1 (step 8) closes this, and the loop depends on it.
3. **`idea next --until-human` already chains automatable steps**, stopping at review, apply,
   verify and every `needs_human_judgment` reason (`internal/workflow/next.go:16-100`). Autopilot
   extends it rather than adding a second driver.
4. **Dependencies need applied change sets** (`taskDependenciesApplied`, `execute.go:277`;
   `ImplementsTask`, `internal/domain/types.go:754`). Seeding, check detection and `/repo:ro` all
   read `e.workspaceRoot` (`detectCheckCommands`, `toolchain.go:180`). Batching without touching
   the workspace needs a per-release root and a status between `approved` and `applied`: that is
   why D5 is a schema change.
5. **The check sandbox** (`internal/executor/sandbox.go:80-120`): `--network none`, `--read-only`,
   `--cap-drop ALL`, 2 GB, 256 pids; the work root mounted **read-write** at `/work`, the workspace
   at `/repo:ro`. Commands come only from config or detection (`runDeterministicChecks`,
   `execute.go:2285`). Default timeout 10 minutes (`:2408`); evidence capped at 2000 bytes, more
   for tests (`:2465`).
6. **ACP** advertises only `fs.readTextFile`/`fs.writeTextFile`; `terminal` is false and
   `terminal/*` answers method-not-found (`internal/executor/acp.go:46`, `:648`).
   `executor.mcp_servers` goes in `session/new` (`:454`); http/sse need the agent's
   `mcpCapabilities` (`:812`). A turn is bounded at 840 s (`:109`). `hermescfg.go`, `agent.go` and
   `openhands*.go` have no MCP wiring.
7. **Suppression findings merged** (`7c92143`): `test_skip`, `test_focus`, Go `test_removed` and
   `check_cmd_edited` are high with **no deny code** and are signed off by `--accept-findings`
   (`internal/workflow/deny.go:116`, `:152`). Autopilot triages them by `category: suppression`.
8. **Hard denies:** `secret_sweep`, `pii`, `path_escape`, `host_exec`, `blob_digest_mismatch`,
   `trust_deny`, `review_open_blocking`, `blast_radius` (`internal/domain/enums.go:576-588`).
9. **Per-role models:** `models.<role>` (`internal/config/config.go:339`), including `implementer`
   (`engine.go:771`) and `adversarial_reviewer` (`engine.go:56`).
10. **Spend:** stdout-scraped only; Hermes, OMP and failed runs are not counted
    (`agent-cost-accuracy.md` Review outcome). The harness never requests prompt caching (E4).

## 2. Product judgment

- **Who.** The ICP in `docs/icp-and-channels.md`: a solo technical builder or a small team's tech
  lead, short on time, who judges from anywhere. Today that person makes 2 + 2N + V decisions per
  initiative: PRD, plan, then review and apply for each of N tasks, plus V manual verifications.
  Most of those decisions are rubber stamps on clean change sets.
- **Job.** "Turn an approved PRD into a release I can try on staging, and interrupt me only when
  a judgment is genuinely mine."
- **Primary metric (local, no telemetry):** **human decisions per accepted release**. It is
  counted from transitions recorded with `store.HumanActor`, so it can be computed from
  `state.db`. Target: 1 + escalations, against 2 + 2N + V today. Guardrail: **share of accepted
  releases that are reverted or sent back** (from release and revert rows). If autopilot cuts
  decisions but this share rises, it is moving work to later, not removing it.
- **Alternatives.** (a) `idea next --until-human` plus "auto-approve clean change sets": cheaper,
  but every change set lands in the workspace, so nothing is testable as a unit (it is A2's first
  slice anyway). (b) Batch approval in the UI: faster clicks, still N packages to read. (c) Drop
  the PRD gate: rejected; an agent that picks its own requirements grades itself.
- **Non-goals.** Production deploys; auto-merge into the user's branch; `internal`/`container`
  executors; concurrent tasks in a release (v1 is serial); `run_checks` beyond `acp` in v1;
  model-based triage; staging teardown. **Failure modes:** §3.6.

## 3. Design

### 3.1 Agent self-check: `run_checks` (part 1)

**How the agent reaches it.** Four options, checked against the code:

| Option | Verdict |
|---|---|
| ACP client method (`_idea/run_checks`) | **Rejected.** ACP client methods are called by the agent *implementation* (for fs and terminal), not by the model. No agent exposes an arbitrary client method as a model tool. |
| `terminal: true`, routing `terminal/create` to the sandbox | **Rejected.** Agents that are offered a client terminal send *all* their commands there. That would change every agent command's semantics, and the sandbox has no network for the agent's own tools. |
| Toolchain in the agent image | **Rejected** in `docs/agents.md` "Toolchains": unbounded commands in an egress-enabled container. |
| **MCP tool served by the harness** | **Chosen.** `session/new` already carries `mcpServers`, and the model sees MCP tools natively. |

**Transport.** Preferred: a **stdio shim**, a small static binary bind-mounted read-only into the
agent container, relaying one tool over a Unix socket in the per-attempt `$HOME` (cost plan E11:
created and deleted per attempt). No listener, no port, no dependency on `mcpCapabilities.http`.
Fallback: an http MCP endpoint on the Docker bridge gateway with a per-attempt bearer token; it
needs `mcpCapabilities.http`, and on Linux a container cannot reach the daemon's loopback. A0
decides (U1: do Unix sockets work across Docker Desktop bind mounts?).

**The tool.** `run_checks` takes **no arguments** and returns
`{status, build, tests, first_error, calls_left}`:

1. Copy the live work root to a fresh directory (`makeFreshCopy`,
   `internal/workflow/quality.go:415`, with the seed `isSecret` filter per `change-set-preview.md`
   P2). The work root is mounted read-write, so checking it in place would put build artifacts in
   the diff and let the agent edit files mid-check.
2. Run `checkCommand` for build and tests, unchanged: config or detected commands, same image,
   `--network none`.
3. Sweep the output for secrets (the existing check-output sweep), redact, and put the first error
   first (F3.1's extractor: `--- FAIL`, `file:line:col:`, jest's `●`, else the head); trim to 4 KB.
4. Record a run event and `executor.self_checks` on the manifest. The result is **advisory**: the
   authoritative checks still run after the turn, and a self-check pass is never evidence.

**Bounds.** At most `executor.run_checks.max_calls_per_turn` calls (default 5), run one at a time.
Each call's timeout is min(`check_timeout_seconds`, remaining turn time minus 60 s). The 10-minute
check default exceeds the 840 s turn, so without this rule one call could consume the whole turn.
Total self-check time is capped at 50 % of the turn. Past a cap the tool answers
`{status: "limit"}` and does not run. Self-checks spend no model money, but they cost wall time,
which counts toward the release's time cap.

**Why the boundary holds** (`docs/security-model.md`): no new command source (the agent cannot
choose what runs); no network, key or toolchain added to either container; the check container
keeps today's flags, on a copy; the agent learns only what the change set's findings would tell
it after the turn, sooner. The new surface is a socket (or port) reachable only by the attempt's
own container, whose untrusted input is limited to one method; the worst case is burning the
bounded call budget. `security-model.md` gains an execution-gateway row for it.

**Executor support.**

| Kind | v1 | Why |
|---|---|---|
| `acp` | yes | `mcpServers` already wired |
| `hermes` | no | The harness writes no MCP config. Hermes's own MCP support is unverified against the pinned image (verify it the way `--usage-file` was verified, U2). |
| `omp` | no | Opaque CLI with no MCP wiring |
| `openhands` | no | The workspace is remote. Checks would need a mid-run download. |

The loop in §3.2 works for every kind without `run_checks`. It just takes more rounds.

### 3.2 Automatic review loop (part 2)

Each task in the release runs rounds. A round is one Execute:

```text
implement (agent; run_checks if supported) → checks + sweeps + suppression → adversarial review (once)
   → triage → stage on the RC | send back to the implementer | escalate to a human
```

**Structured handoff to the implementer** (the round note, delivered where `priorReviewNote` is):
`findings[]` (code or category, severity, `path:line`, one line, recommendation; blocking first;
≤ 10 items, ≤ 2 KB), `first_error` (F3.1's excerpt, ≤ 2000 bytes), `diff_stats` (files, +/−,
test-count delta), and rounds used and left. The previous round's files are carried into the new
work root (the existing carried-over mechanism), so the agent fixes rather than rewrites.
Transcripts, full diffs and reviewer reasoning are never sent.

**Structured handoff to the reviewer.** It gets the same inputs as today, plus, from round 2, the
previous round's blocking findings, so it can confirm whether each was fixed. This is the
convergence pattern the PRD loop already uses (`docs/configuration.md` "Review convergence").

**Triage (deterministic, by finding fields):**

| Outcome | Findings |
|---|---|
| **Send back** (auto-resolve) | A failed build or test check. Adversarial-reviewer findings at `high`/`critical` with no deny code. `review_unavailable`, once (rerun) |
| **Stage** | No blocking finding. Medium and low findings and advisory suppression go into the release package, not back to the agent. |
| **Escalate** (pause the release) | Any hard deny in §1.8 (`secret_sweep`, `pii`, `path_escape`, `host_exec`, `blob_digest_mismatch`, `trust_deny`, `blast_radius`, which means the plan needs splitting). Any blocking `suppression` finding. A change touching `release.deploy.protected_paths`. `review_unavailable` twice. A conflict applying to the RC. Any `needs_human_judgment` reason. A cap hit (below). |

**No-progress and flapping rules** (escalate): the same patch digest twice in a row; the same first
error two rounds running; or a blocking finding whose fingerprint (the `dedup.go` near-duplicate
match) reappears after a round whose note asked for it to be fixed.

**Caps** (all required to be finite; config in §3.5): `autopilot.max_rounds_per_task` (default 3),
`autopilot.max_rounds_per_release` (default 3 × tasks, at most 30), `autopilot.max_release_usd`,
and `autopilot.max_release_minutes` (wall time, including self-checks). Every check runs at the
existing `checkBudget` points, before each model call and agent dispatch.

**Actors.** Transitions are recorded as a new `store.ActorAutopilot`, never `HumanActor`.
Autopilot never uses `--accept-findings`, `not_a_secret`, `accepted_risk` or `waive`. **Escalation**
goes out on the integration bus and push (`release.escalated`) as a deep link, never an action
button (context-before-action, `icp-and-channels.md`); after resolving, `idea autopilot resume`.

### 3.3 Release candidate and gates (part 3)

**Gates:**

| Gate today | In autopilot |
|---|---|
| PRD approval (`idea approve`) | **Stays human.** Autopilot starts from `approved`. |
| Plan approval (`idea approve-plan`) | Auto when the plan review has no blocking finding and dependencies resolve; otherwise escalate. `autopilot.approve_plan: false` keeps it human. The plan is in the package. |
| Change-set review (`idea review … approve` / request changes) | Autopilot, by §3.2 triage. It approves onto the RC only. |
| `--accept-findings`, secret and PII dispositions | **Stay human** (escalation) |
| Apply (`idea apply`) | Autopilot applies to the RC worktree (status `staged`). The workspace is untouched. |
| Verify, automatic dimensions | Run on the RC after the last task |
| Verify `--pass` / `--fail` / `--waive` (manual evidence) | **Stay human.** They are listed as `needs_manual` in the package and decided at release review. |
| Raising a budget | **Stays human** |
| **Release approve / send back / reject** | **New, human** |
| Enabling `release.deploy` | **Human** (config) |

**The RC** is a `git worktree` under the project's state directory, on branch `idea/rel-<n>` from
the workspace's `HEAD` (non-git projects are refused in v1). Each task's work root is seeded from
the RC. Each staged change set is applied there with the existing apply code and committed with
`git -c core.hooksPath=/dev/null commit --no-verify`, or a tracked hooks directory the agent
edited (`.husky`) would run on the host. Schema: `releases` (`REL-n`, initiative, status, base
commit, branch, round and spend counters, staging URL, deploy status) and `release_change_sets`;
change-set status `staged` (`approved → staged → applied | superseded | rejected`, covered by
`make enum-check`). `taskDependenciesApplied` accepts `staged` from the same release.

**The review package** (one page, plus `idea release show REL-n [--json]`): a summary (§3.5);
per-requirement evidence from verify on the RC, with `needs_manual` items marked; the quality
scorecard; the diff (`git diff base..idea/rel-<n>`) with per-change-set links; every non-blocking
finding and advisory suppression; rounds, spend (or "not measured" with agent minutes) and
self-check counts; the staging URL and a deploy log excerpt.

**Approve** replays the staged change sets in order onto the workspace through `ApplyChangeSet`,
keeping its stale-base protection against outside edits (`docs/cli.md`), its apply-time secret
re-sweep and its `path_escape` check. Each is recorded as applied by the approving human. The
first conflict stops the replay (`conflicted`): rebuild the RC on the new `HEAD`, or revert what
was applied. The harness never merges the branch; it stays for inspection.

**Send back with a note** (optionally pinned to requirements or change sets) reopens the named
tasks and their dependents. `REL-n+1` is built from the same base by replaying the kept change
sets, with the note in each reopened task's round note; the old release is `superseded`. Caps
reset per release; the initiative budget does not. **Reject** removes the worktree, keeps the
branch as `idea/rel-<n>-rejected` and rejects the staged change sets. **Revert after approval**
(`idea release revert REL-n`) uses the existing byte-for-byte revert in reverse order, stops at
the first conflict, reports what was and was not reverted, and never forces.

### 3.4 Staging deploy (part 4)

```yaml
release:
  deploy:
    enabled: false                      # default; read from the canonical workspace's harness.yaml only
    image: ghcr.io/you/deployer:1       # required; the command runs in this container
    mode: artifact                      # artifact (recommended) | source
    build: ["make", "dist"]             # artifact mode: runs in the no-network check sandbox → /artifact
    command: ["sh", "-c", "fly deploy --config fly.staging.toml --image-label rel"]
    env:
      - name: FLY_API_TOKEN
        value_env: STAGING_FLY_TOKEN    # the NAME of a variable; never the token
    timeout_seconds: 600
    protected_paths: [fly.staging.toml, Dockerfile, scripts/deploy/**]
```

**Preconditions** (all must hold, checked just before the run): the release's tasks are all
staged; the RC's authoritative checks are green; there are no undisposed blocking findings and no
escalation; the last reviewer pass passed; the RC's apply-time secret sweep is clean; no staged
change touched `protected_paths`, `harness.yaml` or the build/deploy command's own files
(`check_cmd_edited`'s rule, extended); `enabled: true`; and every `value_env` resolves.

**How it runs:** a `ContainerSandbox` with `Network: true` (bridge), every other restriction kept.
Credentials go in through a `0600` env-file, as provider keys do, never argv, and are redacted
from output; secret-looking literals in `harness.yaml` are refused at load, as for `mcp_servers`.
**Artifact** mode gives the deploy container only `/artifact:ro`, built offline in the check
sandbox, never the source; **source** mode gives it a fresh copy of the RC. The URL is the last
stdout line matching `^IDEA_STAGING_URL=(https?://\S+)$`, stored and shown as a link and **never
fetched by the daemon** (no SSRF). A failed deploy (exit, timeout, no URL) does not block review:
the package shows the first error, and `idea release deploy REL-n` retries on request. No
automatic retries, since deploys have side effects.

This **supersedes `change-set-preview.md` #6 (Phases 1–4) and #7**. Staging on the user's own
infrastructure answers that plan's Review outcome P1: a loopback preview cannot be opened from the
reviewer's device in the recommended Tailscale deployment.

### 3.5 Spend and tokens (part 5)

**Prerequisite.** Step 5a (`agent-cost-accuracy.md`) with its go/no-go smoke. After 5a: manifests
are written on every terminal path, failed runs are counted, and reported dollars reach the
budget. Before 5a, an autopilot loop's failed rounds, which are its common case, would be invisible
to every cap. When autopilot starts, it computes **measurability** for the configured executor:

| Executor (after 5a) | Measured? | Autopilot |
|---|---|---|
| `acp` reporting dollars, `openhands` | yes | starts |
| `acp` token-only (until cache pricing #1) | no | refuses unless acknowledged |
| `hermes` (the default), `omp` | no | refuses unless acknowledged |

**Acknowledgement:** `autopilot.unmeasured_agent_spend: allow` plus a required
`autopilot.max_agent_minutes` per release, counted from the manifest's `DurationMS` (written on
every path after 5a); the package and meter say "agent spend not measured; bounded by N
agent-minutes". The real cost: on the default executor autopilot needs this opt-in, because the
cost plan makes Hermes measurement a non-goal of 5a.

**Token plan:**

1. **Structured handoffs** (§3.2): a 2–4 KB round note, prior-round findings for the reviewer, and
   carried-over work, so nothing is regenerated.
2. **Model per role.** Triage is deterministic and free. The summary uses a new
   `models.release_summarizer` role (falling back to `default_model`): the place for a cheap model.
   **Challenge to the brief:** do *not* move the adversarial reviewer to a cheaper model. It is now
   the gate that replaces the human per change set, so a weaker one turns savings into escaped
   defects. `models.adversarial_reviewer` stays settable; the docs will say this.
3. **Prompt caching** of the shared prefix (constitution, requirements, plan, policy) across
   reviewer rounds, **only after cost plan #1 (step 10)**. Once `cache_control` is sent,
   Anthropic's `input_tokens` excludes cache reads and writes, and the harness reads only
   `input_tokens` (cost plan E3), so caching first would make every budget *undercount*. The coding
   agent's own caching is its own business.
4. **Caps** per task (rounds), per release (rounds, USD, minutes) and per turn (self-checks).

**Config sketch:**

```yaml
autopilot:
  enabled: false
  approve_plan: true
  max_rounds_per_task: 3
  max_rounds_per_release: 12
  max_release_usd: 15          # required when enabled
  max_release_minutes: 180
  # unmeasured_agent_spend: allow
  # max_agent_minutes: 90      # required with the line above
executor:
  run_checks: {enabled: true, max_calls_per_turn: 5}
```

### 3.6 Failure modes

- **Runaway loop.** Caps, no-progress rules, and a spend check before every dispatch. The worst
  case is `max_release_usd`, or agent minutes when spend is unmeasured.
- **The agent games the tests.** Blocking suppression findings always escalate; the package shows
  the test-count delta; `run_checks` is advisory; the brief says "fix the cause"
  (`execute.go:407`). Residual: a test weakened in a way no marker catches, left to the reviewer
  and the release review.
- **Flapping reviewer.** Fingerprint repetition escalates; the reviewer sees the prior round.
- **Deploy failure.** The release stays reviewable without staging (§3.4).
- **Daemon restart mid-loop.** Release state is durable (phase, current task). On startup a
  `running` release becomes `paused` (`interrupted`) and is **never auto-resumed in v1**, since
  resuming spends money. `idea autopilot resume` continues from the last durable step: triage if a
  change set exists, else re-execute with carried-over files. OpenHands runs re-attach as today.
  The startup sweep removes self-check copies; a missing worktree pauses with `rc_missing`.
- **Workspace moved during the release.** Caught at replay (stale base); the package shows commits
  on `HEAD` since the base.
- **Empty states.** No runnable tasks, an unsupported executor or a non-git project: autopilot
  refuses to start, naming the reason and fix (`idea doctor` gains an autopilot line).

## 4. Threat model

| # | Threat | Mitigation | Residual |
|---|---|---|---|
| T1 | Agent abuses `run_checks` (a DoS, or probing) | No arguments, config commands, a copy, call and time caps, one method on the socket | Bounded wall-time burn |
| T2 | Self-check output leaks a secret to the agent | The existing check-output secret sweep, then redaction, before return | A secret format the sweep does not know (as today after the turn) |
| T3 | Autopilot approves something a human would not | It approves onto the RC only. The workspace changes only on human release approval. Hard denies and suppression escalate. | Human reviewing a large release less carefully. Watch the guardrail metric. |
| T4 | **Deploy runs unapproved code with credentials and network** | Off by default. A container, not the host. Artifact mode keeps source out. Protected paths. All preconditions. Staging-scoped credentials only, via `value_env`. Documented as a written exception in `security-model.md` with a per-project warning. | In source mode, any build hook in the RC (`postinstall`, Makefile) runs with the deploy credentials. The deployed app itself runs agent code against staging data and secrets. Use staging-only credentials and data. |
| T5 | Git hooks or config run on the host when the harness commits to the RC | `core.hooksPath=/dev/null`, `--no-verify`. `.git/` is a control-plane directory that is never in a change set (`internal/fsdiff/fsdiff.go:62`). | A `.gitattributes` filter needs config the agent cannot write. Confirm in review. |
| T6 | A prompt injection in task content steers the loop | Same as today, plus the caps. The loop never widens permissions. | As today (`security-model.md` "what this does not protect against") |
| T7 | A staging URL is used for phishing or SSRF | Strict `https?://` match. Shown as a link, never fetched. | User clicks a malicious link that the user's own deploy printed |
| T8 | Unmeasured spend overruns | Refusal by default. Required agent-minute cap. | Dollar cost per minute is unknown |

## 5. Alternatives considered (beyond §2 and §3.1)

Rejected: autopilot as a scheduled automation (starting is a spend decision for the person who
approved the PRD); auto-merging the RC branch (bypasses the apply protections and the
applied-change-set graph behind `idea why` and `idea impact`); model-based triage (deterministic
fields decide every row of §3.2, and a model call adds spend and nondeterminism to a safety
decision). Deferred: parallel tasks per release (serial order keeps the RC linear and caps
predictable).

## 6. Positioning and docs

The README's promise, "with you deciding at every point that matters" (line 5), stays true for the
default mode and becomes **"with you deciding what to build and what ships"** once autopilot ships.
The comparison table's **You decide** row becomes "approve the PRD and each release (autopilot), or
the PRD, plan and every change set". **Guardrails** gains "round, time and spend caps on
autopilot". These change in the same release as Phase A3, not before. Each phase updates, in the same change:
`docs/agents.md` (run_checks; Toolchains keeps its decision), `docs/security-model.md` (gateway
rows, T4's exception), `docs/configuration.md` (`autopilot.*`, `release.*`), `docs/openapi.yaml`,
`docs/cli.md` (generated: `idea autopilot start|resume|stop`, `idea release
show|approve|send-back|reject|revert|deploy`), `docs/ui.md` (Release page),
`docs/icp-and-channels.md` (release review joins "Judge") and CHANGELOG.

## 7. Dependencies and build order

Relative to `adoption-from-made-and-local-ci.md`. Step 3 (suppression findings) merged at
`7c92143`. Steps 4–5 (5a) are pending.

| Phase | Needs |
|---|---|
| A0 spikes | none |
| A1 `run_checks` (acp) | A0. F3.1's extractor (step 8), or a local copy of it |
| A2 RC + staged + package (stops at the first finding) | step 3 ✓, 5a go/no-go (step 4) |
| A3 loop, caps, escalation, resume, positioning | A2, step 5 (5a), step 8 (F3.1 + F3.3) |
| A4 staging deploy | A3, a security review of T4 |
| A5 token work: caching, summarizer role | step 10 (cache pricing) for caching |

## 8. Phased plan

**A0: spikes (S, 2–3 days).** U1: a Unix socket across a bind mount on Docker Desktop (macOS) and
Linux. Does `claude-code-acp` call a stdio MCP tool passed in `session/new`? U2: Hermes MCP in the
pinned image. Git worktree cost on a large repository. Acceptance: a written answer for each, and
the transport decision recorded here.

**A1: `run_checks` for acp (M, 1 week).** Shim, socket server, fresh copy, bounds, extractor,
events, manifest, `executor.run_checks`, docs. Acceptance: a fake ACP agent gets the first failing
test; a 6th call answers `limit`; a check writing `bin/` stays out of the diff; `docker inspect`
shows `NetworkMode=none`; a planted secret in check output is redacted. Tests: unit, fake-agent,
Docker-tagged integration, `go test ./...`, `make vet`, `make build`; one real `claude-code-acp`
smoke records whether the model uses the tool.

**A2: release candidate (L, 2–3 weeks).** Migration (`releases`, `release_change_sets`, `staged`,
`ActorAutopilot`), per-release workspace root, RC commits, replay-on-approve, reject, release
revert, package page, API, CLI, UI. Autopilot stages *clean* change sets and pauses on any finding
(no loop yet). Acceptance: three tasks staged with the workspace byte-identical; approve applies
all three; an outside edit stops replay as `conflicted`; revert restores bytes; non-git refused.
Tests: migration up/down, handlers, an e2e journey, `make api-check enum-check version-check
docs-check claims-check e2e`.

**A3: automatic loop (L, 2 weeks).** Triage, round notes, reviewer prior-round input, caps,
no-progress and flapping rules, measurability refusal, `paused`/`resume`, escalation events, and
the positioning docs. Acceptance: a scripted executor fails then passes in two rounds; each row of
§3.2 is exercised (a planted `t.Skip` escalates, a planted key escalates, the cap escalates); a
daemon kill mid-round resumes on command; spend never exceeds the cap plus one call. Tests: the
`eval-scripted` executor via the Go-only override (`honest-change-sets.md` Review outcome),
`go test ./...`, `make e2e`, and one manual real-model release.

**A4: staging deploy (M, 1–1.5 weeks).** Config validation, artifact and source modes, the
preconditions, URL capture, retry, `security-model.md` exception. Acceptance: a fixture deploy
prints a URL that is recorded; a release touching a protected path never deploys; a literal token
in `harness.yaml` is refused; the deploy runs only after every precondition.

**A5: tokens (S–M).** The `release_summarizer` role (S, any time after A2). Anthropic
`cache_control` on the reviewer's stable prefix, only after step 10, with a test that cached reads
are priced.

Total: about 7–9 weeks, excluding prerequisites.

## 9. Rollback and recovery

- **Off switches** (all default off): `autopilot.enabled` (turning it off pauses running releases
  and keeps the RC), `release.deploy.enabled`, and `executor.run_checks.enabled` (drops the MCP
  entry from `session/new`).
- **Before approval the workspace is untouched**, so rejecting a release is a full rollback. After
  approval: `idea release revert`.
- **Code rollback.** The migration is additive. Before a downgrade, `idea release discard` moves
  `staged` change sets to `rejected` (an older binary does not know the status); the down
  migration does the same and fails if a replay is in progress. Staging is the user's to tear down.
- **Crash recovery:** §3.6. The startup sweep removes self-check copies and deploy containers by
  label.

## 10. Independent review (required, then fill "Review outcome")

Reviewers should try to disprove: (1) that `run_checks` adds no capability (socket input
handling, copy versus TOCTOU, output-sweep coverage); (2) that T4's residual risk is acceptable
even off by default, and that artifact mode fits the ICP's stacks; (3) that replay through
`ApplyChangeSet` equals the RC's content (ordering, deletes, NoOp change sets); (4) that `staged`
does not break `ImplementsTask` consumers (`idea gaps`, `idea why`, verify linking); (5) that the
caps bound spend when 5a counts only reported dollars, with no off-by-one round; (6) that D2's two
gates lower the primary metric without raising the guardrail; (7) for the CPO, whether refusing on
Hermes makes the feature unusable for most users, and whether A3 should wait for a measured
default executor.

## 11. Open questions

Unix socket or http transport (U1), and Hermes MCP support (U2). Should independent tasks continue
while one is escalated (v1: the whole release pauses)? Is a `release.teardown` command needed?
Should send-back rerun dependents whose code did not change (v1: yes; simpler, costs more)? Should
plan auto-approval default to on (proposed: on, with the knob)? Should `max_release_usd` default to
the minimum of itself and `budget.default_initiative_usd`?

## 12. What this plan did not verify

Nothing was implemented or run. These were not checked: whether any real ACP agent uses a
harness-provided MCP tool; whether Unix sockets survive Docker Desktop bind mounts; whether Hermes
or OMP accept MCP config; worktree performance on large repositories; the claim that a
`.gitattributes` filter cannot run without config; real round counts and spend per release; and
the baseline of today's human decisions per initiative (to be computed from `state.db` before A3
so the metric has a baseline). Line references are against `da1f885`, after `7c92143` merged
suppression findings mid-writing.
