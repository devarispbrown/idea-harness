# Demo — an existing codebase, start to finish

The same loop as the [greenfield walkthrough](demo-greenfield.md), pointed at a git repository
that already has code in it, with autopilot doing the approving. About three minutes.

**Read this first.** With no model key configured, this walkthrough does *not* modify your
source files. It runs the whole governed loop — grounding, PRD, plan, change set, review,
merge — against your real repository, and the change set it applies is a placeholder file.
Generating real edits to your code needs a coding agent: the default executor (`auto`)
runs one by itself once a model key is set and Docker is running, which is why that is
[a deliberate step](agents.md) covered at the end, not something to do first.

Autopilot builds on its own branch `idea/<slug>` in a worktree, so your checkout is not touched
while it runs. **When it finishes it merges that branch into the branch you started on**
(`auto_merge`, on by default; it never forces, stashes or resets). Run this on a branch or a
scratch clone the first time, as below. Prefer to approve each step yourself? Set
`autopilot.enabled: false` in `.idea-harness/harness.yaml` and follow the
[greenfield](demo-greenfield.md) commands.

Prerequisites: `idea` on your PATH, and a git repository with a commit and some code in it.

The output below was captured from a real run on the demo provider, in a repository with one
file, `src/billing.py`. Ids and the web UI port are trimmed or real as noted by `…`.

---

## Step 1 — initialise inside the repo

`cd` into the repository, on a branch you can throw away, and run:

```bash
git switch -c feature/pricing
idea init
```

```text
✓ initialized project 25c575815fba5c36a7565552f7290dd1 in /…/acme-api
web UI: http://127.0.0.1:…
next: idea new "<your idea>" --autopilot
agent: idea setup executor to wire a real coding agent (until one is usable, runs write a placeholder)
channel: idea channel slack to be notified from anywhere
```

Nothing existing is touched. It adds one directory, and turns autopilot on because this is a git
repository with a commit:

```bash
git status --short
```

```text
?? .idea-harness/
```

**Commit it or ignore it, deliberately.** `.idea-harness/` holds `project.yaml`,
`harness.yaml` and the role definitions — configuration that is portable and worth
committing so a teammate gets the same setup. Runtime state is *not* in there; it lives
under `~/.local/share/idea-harness/`. If you would rather not commit it, add
`.idea-harness/` to `.gitignore` now, before it ends up in a diff by accident.

> **If you have an API key, export it before `idea init`.** The daemon reads your
> environment once, at start, and `idea init` starts it. Otherwise run `idea daemon stop`
> and the next command restarts it with the key.

## Step 2 — ground it on the code you already have, and let it run

This is the step that differs most from greenfield, and the ordering matters. Context docs
attach *to an initiative*, so there has to be one:

```bash
idea docs add src/billing.py     # before any initiative exists
```

```text
idea: no initiatives yet; run `idea new` first
```

Use `--doc` at creation instead (repeatable), so the framing and PRD stages see your actual
code rather than reasoning from the title alone:

```bash
idea new "Add tiered pricing: volume discounts above 10k calls" --doc src/billing.py --autopilot
```

```text
✓ initiative started b89b6661333718f0c4eac595aee90a9b
demo mode — synthetic output. Configure a model with: idea setup model set <provider/model>
working… (--no-wait returns immediately; idea watch follows it)
✓ reviewed PRD ready — autopilot is building it
branch idea/tiered-pricing-volume-discounts-above-10 (from feature/pricing)
TASK-1  Implement Add tiered pricin… ✓ applied  CHG-1
merged: merged idea/tiered-pricing-volume-discounts-above-10 into feature/pricing

Run report
DEMO — the demo provider wrote this; the output is synthetic. Configure a model with `idea setup model set <provider/model>`.
state    merged — merged idea/tiered-pricing-volume-discounts-above-10 into feature/pricing

Requirements
  REQ-1   ◐ needs you  Deliver: Add tiered pricing: volume discounts above 10k calls
      AC-1 ◐ manual: placeholder file written 1 hello.txt exists after the change set is applied (verify skipped: no toolchain detected; set check.image)
      AC-2 ◐ manual: delivered outcome 1 matching the described idea (synthetic demo: a person judges whether the idea was delivered)

Commits  (harness commits are unsigned: commit.gpgsign=false)
  9cf1a2b5  TASK-1 (CHG-1)
…
Merge
  ✓ merged idea/tiered-pricing-volume-discounts-above-10 into feature/pricing (b62f8a107ab5347d1900589003060b966ce7e127)

2 item(s) need you — idea inbox
DEMO — synthetic output
```

(`…` trims the Parked, Hotspots and Spend sections, which read as in the
[README run](../README.md#quick-start).) `idea docs` shows that the file was attached:

```bash
idea docs
```

```text
Context docs
  other billing.py
      """Usage billing for the API."""

RATE_PER_CALL = 0.002


def charge(calls: int) -> float:
    return calls * RATE_PER_CALL
```

The preview is the first 200 characters of the file with one leading indent, so
anything past the first line sits flush left. That is the preview, not the stored
doc. Text formats are credential-swept and redacted at ingest. Images are stored verbatim and
described by a vision model — see [`security.md`](security.md) before uploading a screenshot
that might contain a secret.

## Step 3 — see exactly what moved

```bash
git log --oneline --graph
git status --short
```

```text
*   b62f8a1 Merge idea/tiered-pricing-volume-discounts-above-10: Add tiered pricing: volume discounts above 10k calls
|\
| * 9cf1a2b TASK-1: Implement Add tiered pricing: volume discounts above 10k calls [REQ-1] (CHG-1)
|/
* 650e8d5 Add billing
```

```text
?? .idea-harness/
```

One commit per change set, merged with a merge commit. `hello.txt` is the placeholder, now
committed on `feature/pricing`. **Your existing files are untouched** — `md5 src/billing.py`
(or `md5sum` on Linux) gives the same digest before and after. That is the `internal` placeholder
executor doing exactly what it says: it is deterministic, hermetic, makes no model call and no
network request, and it writes a placeholder so the machinery can be exercised without a coding
agent in the loop. The harness's commits are unsigned (`commit.gpgsign=false`), as the run
report says.

The two `◐ manual` criteria are why the run ends with "2 item(s) need you": no `check.image` is
set, so no criterion's `verify` command could run in the check sandbox, and a person has to judge
them:

```bash
idea inbox
```

```text
2 item(s) need you
  manual:REQ-1#0  REQ-1 needs you: placeholder file written 1 hello.txt exists after the change set is applied (verify skipped: no toolchain detected; set check.image)
      idea resolve manual:REQ-1#0 <1 Mark all criteria of REQ-1 verified | 2 Mark REQ-1 failed>
  manual:REQ-1#1  REQ-1 needs you: delivered outcome 1 matching the described idea
      idea resolve manual:REQ-1#1 <1 Mark all criteria of REQ-1 verified | 2 Mark REQ-1 failed>
```

`idea release show` prints the run report again.

## Step 4 — undo it

The branch is already merged, so undo it with git, the way you would any merge:

```bash
git revert -m 1 --no-edit HEAD
idea release discard
```

```text
✓ discarded the release worktree and its branch (merged work stays in your branch)
```

`git revert` removes `hello.txt` again and leaves `src/billing.py` as it was. `idea release
discard` removes the leftover `idea/<slug>` branch and its worktree; it refuses while the branch
is not merged. If you had set `auto_merge: false`, the run would stop at `idea release show`, and
`idea release approve` (or `idea release approve --pr` for a pull request) merges it. To throw an unmerged branch away, delete it yourself with
`git branch -D idea/<slug>`: `idea release discard` refuses a branch with unmerged commits.

### The manual path on an existing repository

With `autopilot.enabled: false`, steps 2–4 are the greenfield commands, run in your checkout. The
loop stops at the change set:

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
```

`idea approve CHG-1 --apply` then writes the patch into your working directory, so on this path
**the apply writes into your checkout**. `idea revert CHG-1` restores the exact pre-image, file by
file, without git:

```text
✓ revert started CHG-1
cancel with: idea cancel 0e6f163b0447780f2b0be4368468e0cf
```

## Step 5 — generate real code

Everything above ran without a model touching your source. For real edits you need a coding
agent in a container. Once a model key is set (`idea setup model set`, with the key exported
before the daemon starts) and Docker is running, the default `auto` executor already picks the
pinned Hermes agent. Wire it explicitly, and prove it works, before you let it near this
repository:

```bash
idea setup executor --model anthropic/claude-sonnet-5 --yes --smoke
```

That auto-downloads the pinned Hermes image and, with `--smoke`, runs a trivial task through
it and asserts it produced a real file change before you trust it with anything else. Other
agents — OMP, Claude Code or Codex over ACP, an OpenHands Agent Server — are `--kind` choices in
[`agents.md`](agents.md).

**Read [`agents.md`](agents.md) first.** The agent container is sandboxed for filesystem and
process isolation but is deliberately *not* network-isolated — it needs egress to reach its
model API, it receives its own provider API key, and it runs in auto-approve mode. Those are
real tradeoffs and that document sets them out plainly.

After that, `idea new … --autopilot` produces commits containing actual edits to your files on
`idea/<slug>`; read `idea release show` and the diff before you keep the merge.

---

## What to look at next

| Want | Read |
|---|---|
| The loop on an empty directory, approving each step yourself | [`demo-greenfield.md`](demo-greenfield.md) |
| Wiring a coding agent, and its security tradeoffs | [`agents.md`](agents.md) |
| What is redacted, and what is not | [`security.md`](security.md) |
| Every command and flag | [`cli.md`](cli.md) |
