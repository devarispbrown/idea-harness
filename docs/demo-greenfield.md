# Demo — a new project, start to finish

A guided walkthrough of the whole loop on an empty directory: idea → reviewed PRD →
execution plan → change set → apply → verify → complete. About two minutes.

This is the **manual** path, where you hold each gate. An empty directory is not a git
repository, so `idea init` leaves autopilot off. In a git repository with a commit, `idea init`
turns autopilot on and the same idea runs unattended; see the
[README quick start](../README.md#quick-start) for that run.

**No API key needed.** Everything below runs on the built-in demo provider, which is
deterministic and offline. Artifacts are synthetic and labelled as such — the point of this
walkthrough is the *machinery*, not the prose the model writes. [Use a real
model](#step-8--point-it-at-a-real-model) at the end if you want.

For an existing codebase, see [`demo-existing-project.md`](demo-existing-project.md).

Prerequisites: `idea` on your PATH (see [Install](../README.md#install)).

The output below was captured from a real run on the demo provider. Paths, ids and the web UI
port are trimmed with `…`.

---

## Step 1 — make a project

```bash
mkdir recipes && cd recipes
idea init
```

```text
✓ initialized project 3215fbcba15e98e718dbca35fab19c97 in /…/recipes
web UI: http://127.0.0.1:…
next: idea new "<your idea>"
agent: idea setup executor to wire a real coding agent (until one is usable, runs write a placeholder)
channel: idea channel slack to be notified from anywhere
```

`idea init` creates `.idea-harness/` here and starts a background daemon. No Git repo is
required. All runtime state — the database, blobs, logs — lives under
`~/.local/share/idea-harness/`, never in this directory. (In a git repository with a commit, `next:`
suggests `--autopilot`; outside one autopilot stays off, so this walkthrough is manual.)

> **If you have an API key, export it before this step.** The daemon reads your environment
> once, when it starts, and `idea init` is what starts it. A key exported afterwards is
> invisible to it until you run `idea daemon stop`.

## Step 2 — state the idea

```bash
idea new "A recipe sharing app for home cooks"
```

```text
✓ initiative started 9e4c0ade344f4826d6839d86d287e78c
demo mode — synthetic output. Configure a model with: idea setup model set <provider/model>
working… (--no-wait returns immediately; idea watch follows it)
✓ reviewed PRD ready — next: idea run --until-done
```

This is M1: framing → research → PRD → adversarial review. Four model calls. The command
waits for the run it started, so the next step has something to work with; pass `--no-wait`
if you would rather get the prompt back and follow along with `idea watch` in another
terminal.

## Step 3 — see where it got to

```bash
idea status
```

```text
demo mode — synthetic output. Configure a model with: idea setup model set <provider/model>

A recipe sharing app for home cooks  ● approved
  requirements: 1 · decisions: 0 · questions: 2
  spend: $0.0000 · time: 0s
  outcomes: 1 metric(s) · 1 no data
  → Proceed to design & execution plan
    The reviewed PRD is ready. Advance to architecture, product design, verification, and an execution plan. Note: 2 question(s) still open and were not required to proceed (quick rigor does not block on them) -- resolve them if they affect this work.
  gaps: 2 medium · 4 low — idea gaps
```

`approved` means the PRD passed adversarial review. Two questions are open — the reviewer
noted things a human should answer. At this project's size the review runs at `quick` rigor,
which does not block on them.

Read the PRD itself with `idea show prd`, and the open questions with `idea inbox --kind questions`.

The PRD states what the idea is *for* as well as what to build: one objective (`OBJ-1`), measured
by one outcome metric (`MET-1`), which `REQ-1` serves. The metric has `no data` until someone
records a value. (The `objectives` and `metrics` commands that list and record them are
[experimental](configuration.md#experimental): they work, but are not in `idea help` until you set
`experimental.outcomes`.)

The last line counts what the Product Graph is missing. `idea gaps` lists each gap with the command
that closes it:

```text
Gaps · 6 (2 medium · 4 low)

unvalidated_assumption · 3
  medium ASM-2  assumption ASM-2 was never validated; 1 live node(s) rest on it (REQ-1)
         → idea resolve ASM-2 accept|dispute|retract
  medium ASM-3  hypothesis ASM-3 was never validated; 1 live node(s) rest on it (REQ-1)
         → idea resolve ASM-3 accept|dispute|retract
  low    ASM-1  assumption ASM-1 was never validated
         → idea resolve ASM-1 accept|dispute|retract

unimplemented_requirement · 1
  low    REQ-1  REQ-1 has no task yet: no execution plan has been generated
         → idea run

untested_acceptance_criterion · 2
  low    REQ-1/AC-1  REQ-1/AC-1 has no pass or fail evidence; nothing implementing REQ-1 is applied yet
         → idea verify REQ-1 --pass|--fail|--waive
  low    REQ-1/AC-2  REQ-1/AC-2 has no pass or fail evidence; nothing implementing REQ-1 is applied yet
         → idea verify REQ-1 --pass|--fail|--waive

Commands act on the newest initiative unless given one; `idea gaps --json` has every node and id.
```

Most of these close as the loop runs. The three unvalidated assumptions come from framing and
research and stay until you judge them (`idea resolve <id> accept|dispute|retract`).

## Step 4 — drive to a change set

```bash
idea run --until-done
```

```text
→ advance …
→ execute …
⚠ NO REAL CODE WILL BE WRITTEN: executor.kind is unset (auto) and no coding model is configured (demo mode), so this run uses the internal placeholder executor. Fix: run `idea setup model set <provider>/<model>` and set that provider's API key. To keep the placeholder on purpose, set executor.kind: internal in .idea-harness/harness.yaml.
Next: review CHG-1
  idea approve CHG-1  review it, and approve if it passes
  idea approve CHG-1 --accept-findings  accept it, findings and all
outcomes: 1 metric(s) · 1 no data
```

`idea run` takes the next automatic step and stops at each point that needs your judgment.
`--until-done` keeps going through the automatic ones instead of stopping after one.

Two steps ran here: **advance** (M2 — architecture, product design, verification design,
execution plan, plan review) and **execute** (M3 — the next ready task becomes a change set).
It stopped at the review, because approving a change set is a human decision.

That warning is honest. With no model configured, the run falls back to the `internal`
executor, which is deterministic and hermetic. It writes a placeholder file, not real code.
Once a model and its key are set and Docker is running, the same unset `executor.kind` runs a
real coding agent instead (see [Wire a real coding agent](agents.md)).

## Step 5 — trace where a requirement came from

Before approving anything, ask why it exists:

```bash
idea trace requirement REQ-1
```

```text
Why REQ-1
  REQ-1 —produced_by→ run 8156d997
  REQ-1 —derived_from→ assumption: We assume "A recipe sharing app for home cooks" is a real need
  REQ-1 —derived_from→ hypothesis: Primary user and core value need validation
  REQ-1 —serves→ OBJ-1 Synthetic demo objective: people get the value of A recipe sharing app for home cooks
  assumption: We assume "A recipe sharing app for home cooks" is a real need —produced_by→ run 01346d47
  hypothesis: Primary user and core value need validation —produced_by→ run 01346d47
  OBJ-1 Synthetic demo objective: people get the value of A recipe sharing app for home cooks —produced_by→ run 8156d997

Impact REQ-1
  TASK-1 Implement A recipe sharing app for home cooks [revalidate] via implements
  CHG-1 [revalidate] via change_set
```

The first block is why the requirement exists; the second is what goes stale if you change it.
`idea trace task TASK-1` shows both for a task. This is the Product Graph, and it is the
reason the tool exists: every node records why it is there.

## Step 6 — approve and apply

```bash
idea approve CHG-1 --apply
```

```text
✓ review recorded CHG-1 → approved
✓ apply started CHG-1
cancel with: idea cancel 854c6c47387ccc79ce8cf4d56abea92b
```

> **If the review blocks.** With a real model the adversarial reviewer may raise a
> blocking finding on the change set, and `idea approve CHG-1` then refuses.
> `idea inbox --kind reviews` lists what it found, and
> `idea approve CHG-1 --accept-findings` accepts the change set findings and
> all — the same judgment call `idea approve PRD` makes on the PRD. A finding raised by
> the credential sweep is not acceptable that way and still refuses.

`--apply` writes the reviewed patch into your working directory and records its pre-image
first, which is what makes the revert in step 9 exact. Without `--apply`, `approve` only
records the verdict.

## Step 7 — verify and finish

```bash
idea verify REQ-1 --pass
idea run
```

```text
✓ evidence recorded for REQ-1
✓ verified status: complete
  REQ-1  2/2 verified
```

```text
✓ initiative complete
outcomes: 1 metric(s) · 1 no data

Run report
DEMO — the demo provider wrote this; the output is synthetic. Configure a model with `idea setup model set <provider/model>`.
state    off — autopilot is off for this project

Requirements
  REQ-1   ✓ verified  Deliver: A recipe sharing app for home cooks
      AC-1 ✓ test -f hello.txt
      AC-2 ✓ passed

Commits  (harness commits are unsigned: commit.gpgsign=false)
  none
…
✓ nothing needs you
DEMO — synthetic output
```

`idea verify REQ-1 --pass` records your judgment against every acceptance criterion of that
requirement; `--fail` and `--waive` are the other two verdicts. Bare `idea run` runs the
verification gate and, once the initiative is complete, prints the run report (trimmed above
at `…`; it is the same report autopilot prints). An unmet gate exits non-zero (`5`,
`gate_unmet` — see [exit codes](cli.md#exit-codes)), so `idea run` is usable in a script.

Verification also measures the work's **quality dimensions** before the gate reads them. Not
here: on a project this small the effective rigor is `quick`, which measures none. On a larger
project, or with `review.rigor: standard` or `thorough`, a `Quality` block follows the
coverage — see [quality dimensions](configuration.md#quality-dimensions-verify).

After completion `idea gaps` still lists the three unvalidated assumptions from step 3: completing
an initiative is about its requirements, and judging what it assumed is a separate call.

## Step 8 — point it at a real model

Everything above was synthetic. To get real output:

```bash
export OPENAI_API_KEY=sk-…          # or ANTHROPIC_API_KEY, GOOGLE_API_KEY, …
idea daemon stop                     # it started at `idea init`, without the key
idea setup model set openai/gpt-5.6-luna
idea doctor
```

The `idea daemon stop` matters — see the note in step 1. If you skip it, `idea doctor` says so
and exits non-zero: it asks the daemon whether it has the key, not the shell you are typing in,
so it can tell "you exported it after the daemon started" from "there is no key anywhere".
`idea setup model set` flags the same thing at the moment you configure the model, which is earlier.

Then start a fresh initiative with `idea new`. Expect 4–8 model calls for M1 and 5 for M2;
`docs/quickstart.md` has the per-stage cost table.

## Step 9 — undo it, byte for byte

```bash
idea revert CHG-1
```

```text
✓ revert started CHG-1
cancel with: idea cancel 0e6f163b0447780f2b0be4368468e0cf
```

Every applied change set is stored as a content-addressed patch alongside its pre-image, so
revert restores exactly what was there — it is file-level, not `git revert`. With
`git_commit: true` in `.idea-harness/harness.yaml`, each apply also makes a git commit
staging only that patch's files.

---

## What to look at next

| Want | Read |
|---|---|
| The same loop on a codebase you already have | [`demo-existing-project.md`](demo-existing-project.md) |
| Real code instead of a placeholder | [`agents.md`](agents.md) |
| An annotated version of this with more detail | [`quickstart.md`](quickstart.md) |
| Every command and flag | [`cli.md`](cli.md) |
| The web UI at `http://127.0.0.1:8787/` | [`ui.md`](ui.md) |
