# idea-harness

A local-first control plane for AI product development. It takes an idea to verified software:
a reviewed PRD, an execution plan, change sets written by a real coding agent, and verification.
With autopilot on you give it an idea and read the result; every gate is opt-in.

```text
idea → reviewed PRD → execution plan → change set → apply → verify → outcome metrics
```

**Status:** pre-1.0. The whole pipeline runs end to end. With no API key it runs on a built-in
demo provider, so you can try everything before paying for a model call.

- [Why idea-harness](#why-idea-harness)
- [Install](#install)
- [Quick start](#quick-start)
- [Using the web UI](#using-the-web-ui)
- [How it works](#how-it-works)
- [Model providers](#model-providers)
- [Other ways in](#other-ways-in)
- [Documentation](#documentation)
- [Development](#development)

## Why idea-harness

idea-harness is the **control plane around a coding agent, not another coding agent.** Most tools
stop at "generate code." idea-harness runs the whole arc — an idea to a *verified* product with
objectives and outcome metrics — and every decision in between is yours to hold, or to hand to autopilot.

| | **idea-harness** | Coding agents<br>(Claude Code, Cursor, Copilot, Aider) | Autonomous SWEs<br>(Devin, OpenHands) | Text-to-app<br>(v0, Lovable, Bolt) |
|---|---|---|---|---|
| **Scope** | idea → reviewed PRD → plan → change sets → verification → metrics | edit code in a repo | resolve an issue | prompt → first draft |
| **You decide** | nothing short of a hard stop with [autopilot](docs/configuration.md#the-run-no-human-action-by-default) (`idea init` turns it on); or switch it off and approve or revise the PRD, the plan and every change set yourself | accept each edit | approve the PR | accept or regenerate |
| **Traceability** | Product Graph — every requirement, decision, task, and change set is a node: `idea trace`, `idea gaps` | git history only | the issue + PR | none |
| **Verification** | per-requirement evidence + a 7-dimension quality scorecard | your tests | your CI | none |
| **Outcomes** | objectives + metrics, with drift and regressions flagged | — | — | — |
| **Agent** | drives Hermes, Claude Code, Codex (ACP), OMP, or OpenHands — swap without rewriting | is the agent | is the agent | fixed model |
| **Runs on** | your machine, your keys | your machine | cloud | cloud |
| **Guardrails** | hard-deny, secret/PII sweep, no-network sandbox, spending caps (on measured spend), byte-for-byte revert | partial | partial | none |
| **Try first** | built-in demo provider, no key | key or subscription | cloud account | cloud account |

## Install

**Homebrew** (macOS — the release binary, web UI built in):

```bash
brew install devarispbrown/tap/idea-harness
```

**Go install** (macOS/Linux — full CLI + web UI; needs Go 1.25.5+):

```bash
go install github.com/devarispbrown/idea-harness/cmd/idea@latest
```

**From source** (macOS/Linux — needs Go; Node.js + pnpm only to *rebuild* the web UI):

```bash
git clone git@github.com:devarispbrown/idea-harness.git
cd idea-harness
make build                     # builds the binary (web UI is already committed)
export PATH="$PWD/bin:$PATH"   # add to your shell profile to keep it
idea doctor                    # checks your setup
```

Every install path ships the web UI. Windows is not supported.

**Upgrading:** the daemon runs in the background and outlives the binary that started it. After
installing a new build (`brew upgrade idea-harness`, `go install …@latest`, or a rebuild), run
`idea daemon stop`; the next command starts the new one. If you forget, `idea doctor` fails and
names both builds.

Supported platforms, and how to verify a signed release: [`RELEASING.md`](RELEASING.md).

## Quick start

Autopilot needs a git repository with at least one commit, because it builds on its own branch and
merges it back. Then:

```bash
idea init
idea new "<idea>" --autopilot
```

That is the whole run. This is the output of `idea new --autopilot` on the demo provider (no key,
about two minutes), pasted from a real run in a fresh git repository:

```text
✓ initiative started 1d428c5bf78fd5a92d5b6dc0d347ce72
demo mode — synthetic output. Configure a model with: idea setup model set <provider/model>
working… (--no-wait returns immediately; idea watch follows it)
✓ reviewed PRD ready — autopilot is building it
branch idea/a-small-recipe-sharing-cli (from main)
TASK-1  Implement A small recipe sh… ✓ applied  CHG-1
merged: merged idea/a-small-recipe-sharing-cli into main

Run report
DEMO — the demo provider wrote this; the output is synthetic. Configure a model with `idea setup model set <provider/model>`.
state    merged — merged idea/a-small-recipe-sharing-cli into main

Requirements
  REQ-1   ◐ needs you  Deliver: A small recipe sharing CLI
      AC-1 ◐ manual: placeholder file written 1 hello.txt exists after the change set is applied (verify skipped: no toolchain detected; set check.image)
      AC-2 ◐ manual: delivered outcome 1 matching the described idea (synthetic demo: a person judges whether the idea was delivered)

Commits  (harness commits are unsigned: commit.gpgsign=false)
  7e782a79  TASK-1 (CHG-1)

Parked
  nothing

Hotspots  (read these first)
  suppression      none open
  verify tamper    none open
  protected paths  none open
  test count       +0

Spend
  $0.00 measured, 0.0 agent minutes unmeasured (the agent reported no cost)
  1 of 3 rounds, 0 of 60 minutes

Merge
  ✓ merged idea/a-small-recipe-sharing-cli into main (8023c59ec410efae957f7bbbc1f43db096b23044)

2 item(s) need you — idea inbox
DEMO — synthetic output
```

**What happened.** The PRD, the plan and each change set were approved by `autopilot`, not by you.
The work was built in its own worktree on `idea/<slug>`, one commit per change set, so your
checkout was never touched. Anything a check or a review found went back to the agent as a fix
round. The branch was merged into the branch you started on. The run report says what was verified
and how, what is still waiting for you (a criterion only a person can judge), the commits, the
spend and what could not be measured.

The two `◐ manual` criteria above are why the demo run ends with "2 item(s) need you": a default
project has no `check.image` and no toolchain the harness can detect, so a criterion's `verify`
command is skipped and the criterion stays for a person. The report says so in the line itself:
`verify skipped: no toolchain detected; set check.image`. The demo does not set an image because
running the command needs a container image, which a no-key, offline first run does not have. With a `check.image` set in `harness.yaml` (or a toolchain the harness detects), the
criterion that has a `verify` command becomes machine-checked and shows `✓ <command> (exit 0)`.

**What stops it.** A **hard stop** parks a task at once, with no fix round: a credential in the
change set or a check's output, an escape from the workspace, a command that would run on your
machine, or a corrupt blob. Autopilot never approves past a hard deny. A task that still fails
after `max_rounds_per_task` agent runs (3) is parked as `fix_rounds_exhausted`; the tasks that do
not depend on it go on. A **cap** parks the whole run: `max_release_minutes` (60 agent minutes) or
`max_rounds_per_release` (default `3 × tasks`, at most 30), and the `$20` per-initiative budget, which counts
only spend the agent reports (the minute cap works for every agent). Raise a cap and the run
resumes with its rounds kept. Gates are opt-in: `prd_gate`, `plan_gate` and `release_gate` bring
back a stop for you, and `auto_merge: false` leaves the finished branch for `idea release approve`
(or `--pr`). Auto-merge never forces, stashes or resets: if it cannot merge cleanly it skips and
says why in the report.

**What you do.** `idea watch` follows a run live. `idea inbox` lists anything that needs you, each
with its command, and `idea resolve <id>` clears it. `idea release show` prints the report again.
Everything, with the defaults and the reasons:
[configuration → autopilot](docs/configuration.md#autopilot).

**Turning autopilot off.** Set `autopilot.enabled: false` in `.idea-harness/harness.yaml`. The
project then runs the manual loop below, and the UI gives Build and Verify their buttons back.

**Without autopilot** (a folder that is not a git repository, or `autopilot.enabled: false`), you
decide each gate:

```bash
idea init
idea new "Build usage-based billing"   # idea → reviewed PRD
idea run --until-done                  # design → plan → change set, then stops for you
idea approve CHG-1 --apply             # approve the change set and write it to your workspace
idea verify REQ-1 --pass               # record evidence; repeat per requirement
idea run                               # → "✓ initiative complete"
```

`idea run` always takes the next automatic step and stops where a person has to decide, printing
the command to run next. `idea new` waits for the run it starts (`--no-wait` returns at once).
`idea status` shows where things stand. `idea help` lists the 26 commands; a renamed command's old
name still works and prints one line naming its replacement ([alias table](docs/cli.md#deprecated-aliases)).

**With a real model:**

1. Set the key: `idea setup key set <provider>` (prompts, writes `.env`, reloads — never shown, no shell
   history). Or export it **before** `idea init`: `export OPENAI_API_KEY=sk-…`. The daemon reads the
   environment once, when it starts, so an exported key set after `idea init` needs `idea daemon stop`
   to be seen. `idea doctor` asks the **daemon** whether it has the key, so it catches this.
2. Pick a model: `idea setup model set anthropic/claude-sonnet-5`. Only set a model whose key you have.
3. With Docker running too, `idea run` uses a real coding agent automatically.

A real model's reviewer can push back, so the loop may stop earlier and ask you to `idea approve
PRD` or `idea reject PRD`. If `idea approve CHG-1` refuses because of reviewer findings, `idea
inbox --kind reviews` lists them and `idea approve CHG-1 --accept-findings` signs them off.
Requirement codes may not start at `REQ-1`; `idea status` lists the live ones. If an initiative
fails, `idea run --retry` re-runs the phase that failed.

If a *change set* is what's stuck instead — a review that never finished, a secret-sweep
rejection, a revert that refuses — see [`docs/failure-modes.md`](docs/failure-modes.md):
the real command, the real message, and the way out, for each one we've hit.

Step-by-step walkthroughs, with the output at each step:
[new project](docs/demo-greenfield.md), [existing codebase](docs/demo-existing-project.md), and
the [annotated quickstart](docs/quickstart.md), which covers what a real model and agent cost.

## Using the web UI

The daemon serves the UI at **http://127.0.0.1:8787/**. It starts with your first `idea` command,
so open that address in a browser once you have run `idea init`. `idea daemon status` prints the
address if you are not sure. The UI and the CLI share the same state,
so you can switch between them at any point.

![The Build page: a change set waiting for review](docs/images/ui-build.png)

**Getting around.** The sidebar holds the initiative's six phases (**Explore → Define → Design →
Plan → Build → Verify**). Each shows a check when done and highlights the one in progress. Below
them are the Product Graph views (**Gaps**, **Quality**), and at the bottom **Activity**,
**Health** and **Settings**. **Outcomes**, **Automations** and **Remote runs** appear once you turn
on their [experimental flag](docs/configuration.md#experimental) (or already use them). Press **⌘K**
(Ctrl+K) to jump anywhere, including typing a code like `REQ-3` to open its lineage. Press **?**
for every shortcut.

**A typical session:**

1. **Home:** type an idea into "What are you thinking about building?" and press **Start** (or ⌘/Ctrl+Enter; Enter alone adds a new line).
2. **Explore and Define:** read the brief, research and PRD (**Read** opens the document).
   Answer open questions in place (**✨ Suggest** drafts an answer). Approve the PRD or send it
   back.
3. **Design and Plan:** review the architecture and the dependency-ordered tasks, then approve
   the plan.
4. **Build:** while the agent runs, the run panel streams what it is doing. You can stop it, and
   ACP and OpenHands agents also take a note mid-run. When a change set is ready, open **View diff**, then **Approve**,
   **Request changes…** or **Reject**, then **Apply**.
5. **Verify:** mark each requirement **Pass** or **Fail** with evidence, and see the quality
   scorecard.

**Inbox** collects every open decision, question, blocking finding, parked task, manual criterion
and finished release across initiatives, each with the buttons that resolve it (the same items as
`idea inbox`). With autopilot on, **Build** and **Verify** are read-only progress views: the tasks
by wave with "round N of M", the commits, the evidence per criterion; only a parked task keeps its
buttons. **Release** shows the run report and the diff, with **Merge**, **Open PR** and **Discard** for a branch the
run left for you. **Settings** is where you set the model, providers, coding agent, git,
review rigor, spending caps and integrations, so you don't need to edit YAML.

**From your phone.** Push notifications and Slack work out of the box. Signing a phone in to the
UI is [experimental](docs/configuration.md#experimental) (`experimental.remote` and
`experimental.pairing`): turn it on (Tailscale is the recommended way), run `idea ui pair --qr` on
your machine, and sign in on the phone with the pairing code. Setup:
[configuration → remote access](docs/configuration.md#remote-access); keep it running on a box:
[self-hosting](docs/self-hosting.md).

Every screen and route is described in [`docs/ui.md`](docs/ui.md).
[`docs/ui-parity.md`](docs/ui-parity.md) lists which CLI commands have a UI equivalent.

## How it works

idea-harness is not a coding agent itself. It drives one (Hermes, OMP, any Agent Client Protocol
agent such as Claude Code or Codex, or an OpenHands Agent Server) inside its gates. A team of AI
roles (product manager, research analyst, architect, product designer, engineering lead,
verification engineer, adversarial reviewer) moves each initiative through the phases. Every artifact is reviewed before it reaches you.

**Product Graph.** Every objective, requirement, decision, task, change set, test and
verification is a node, with edges recording why it exists and what depends on it.

```bash
idea trace requirement REQ-1    # the evidence behind it, and what goes stale if you change it
idea gaps                       # unbuilt or unverified requirements, refuted assumptions, drifting metrics, …
idea status --changed           # what changed since you last looked
```

**Byte-for-byte revert.** Each applied change set is stored as a content-addressed patch, so
`idea revert CHG-1` restores the exact previous files. Revert works on files, not git history. For
a git commit per change set as well, set `git_commit: true` in `.idea-harness/harness.yaml`.

**Coding agents.** By default (`auto`), `idea run` runs the pinned Hermes agent when Docker
is running and the model's key is set. Otherwise it writes a clearly labelled placeholder instead
of real code. Choose another agent with `idea setup executor`; see [`docs/agents.md`](docs/agents.md).
Tasks run one at a time per initiative, in dependency order.

**Verification.** `idea verify REQ-1 --pass|--fail|--waive` records evidence per requirement, and `idea run` runs the gate. Verification also scores seven quality
dimensions: setup reproducibility, docs, API compatibility, API ergonomics, security, performance
and operational readiness. Anything it could not check is reported as "not measured", never as a
pass. See [configuration → quality dimensions](docs/configuration.md#quality-dimensions-verify).

**Objectives and outcomes** (experimental: `experimental.outcomes`, or already in use). The PRD states objectives (`OBJ-n`) and the outcome metrics that
measure them (`MET-n`). Every requirement says which objective it serves. Record or measure
metric values with `idea metric record` or `idea metric measure`. idea-harness flags a metric that
is off track or regressed after a change landed, and a requirement that is verified but whose
objective is failing. See [configuration → objectives & outcomes](docs/configuration.md#objectives--outcomes).

**Guardrails.** Hard deny rules, protected paths, credential and PII sweeps, a no-network check
sandbox, redacted logs and per-initiative spending caps. See [`docs/security.md`](docs/security.md)
and [`docs/security-model.md`](docs/security-model.md). A cap counts only spend the harness can
measure: its own model calls, plus an agent's spend when the agent prints a cost or token counts.
Hermes and OMP usually print neither, so with them the cap does not bound the coding agent's spend
([details](docs/agents.md#agent-spend)).

**Your own material.** Attach a PRD, spec or mockup and every later stage works from it:
`idea new "…" --doc prd.md`, or `idea docs add spec.pdf` afterwards. Text is swept for credentials
when it is uploaded; images are not
([details](docs/security.md#context-docs-uploaded-source-material)).

## Model providers

Built-in presets: **OpenAI, Anthropic, Google Gemini, DeepSeek, OpenRouter and Ollama** (local).
Any OpenAI-compatible endpoint works too. Configure them in Settings or from the CLI:

```bash
idea setup model                  # list providers and whether each has its key
idea setup model set gemini/gemini-3.6-flash
idea setup model add groq --type openai --base-url https://api.groq.com/openai/v1 --key-env GROQ_API_KEY
```

Keys are always read from environment variables and never stored in config. With no provider
configured, idea-harness runs in demo mode and labels its synthetic output everywhere. More:
[`docs/configuration.md`](docs/configuration.md#supported-providers).

## Other ways in

- **MCP server:** `claude mcp add idea -- idea mcp` drives idea-harness from Claude Code, Cursor or
  Codex ([`docs/mcp.md`](docs/mcp.md)).
- **Agent Skill:** `skills/idea` teaches Claude Code, Codex or any agent that reads the open
  [Agent Skills](https://agentskills.io) format how to drive the CLI: copy it to `~/.claude/skills/`
  or `~/.agents/skills/` ([`docs/skill.md`](docs/skill.md)).
- **Slack and Linear:** notifications and approvals in Slack, two-way Linear issue sync, with no
  public URL needed ([`docs/integrations.md`](docs/integrations.md)). Web push needs nothing set up.
  Telegram and email channels are [experimental](docs/configuration.md#experimental).
- **HTTP API:** everything the UI does ([`docs/api.md`](docs/api.md)). A running daemon serves the
  reference at http://127.0.0.1:8787/api-reference.
- **Evals:** `idea eval` runs a fixed suite of ideas end to end and compares the results against a
  saved baseline ([`docs/cli.md`](docs/cli.md#measuring-the-pipeline-idea-eval)).
  `idea eval --suite review` plants known defects in a change set and scores whether the reviewer
  catches them ([`docs/cli.md`](docs/cli.md#measuring-the-reviewer-idea-eval---suite-review)).

## Documentation

| Start here | Using it | Building on it and trusting it |
|---|---|---|
| [Greenfield demo](docs/demo-greenfield.md) | [Web UI](docs/ui.md) | [HTTP API](docs/api.md) and [OpenAPI spec](docs/openapi.yaml) |
| [Existing-project demo](docs/demo-existing-project.md) | [CLI reference](docs/cli.md) | [Architecture](docs/architecture.md) |
| [Quickstart](docs/quickstart.md) | [Configuration](docs/configuration.md) | [Security](docs/security.md) |
| | [Coding agents](docs/agents.md) | [Security model](docs/security-model.md) |
| | [MCP](docs/mcp.md), [Agent Skill](docs/skill.md) and [integrations](docs/integrations.md) | [Hosting the API reference](docs/api-reference-hosting.md) |
| | [Self-hosting](docs/self-hosting.md) (run it always-on) | |
| | [Experimental features](docs/configuration.md#experimental) (channels, remote access, outcomes, …) | |

Project records: [`CHANGELOG.md`](CHANGELOG.md) (breaking changes and migrations),
[`CONTRIBUTING.md`](CONTRIBUTING.md), [`RELEASING.md`](RELEASING.md),
[`docs/icp-and-channels.md`](docs/icp-and-channels.md) (product direction), and
[`docs/plans/`](docs/plans/), which includes the [deferred items](docs/plans/deferred.md).

## Development

```bash
make test     # Go tests
make vet      # go vet
make build    # web UI + binary
make e2e      # browser tests and accessibility checks
```

Layout: `cmd/idea/` (CLI and daemon), `internal/` (Go packages), `web/` (React UI), `docs/`,
`scripts/`. Pre-1.0, the CLI, API and config may change in any release; `CHANGELOG.md` records
each change. `idea version` prints the build to quote in a bug report. Process:
[`CONTRIBUTING.md`](CONTRIBUTING.md).

## License

[Apache License 2.0](LICENSE). Copyright 2026 DeVaris Brown.
