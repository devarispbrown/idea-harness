---
name: idea
description: Drive idea-harness, a local-first control plane that turns a product idea into a reviewed PRD, an execution plan and reviewed change sets applied to a git repository, using the `idea` CLI or its MCP server. Use when the user wants to start a project or initiative with idea-harness, check what it is waiting on, answer its questions or decisions, review, approve, apply or revert a change set, run it to the end, release the result, or diagnose why `idea` is failing. Also use when a repository has a `.idea-harness/` directory.
license: Apache-2.0
compatibility: Needs the `idea` binary on PATH (macOS or Linux) and a project directory. Works with any agent that can run shell commands; the MCP server is optional.
---

# Driving idea-harness

idea-harness takes an idea through a governed loop: **PRD -> execution plan -> change sets ->
verification -> release**, each stage adversarially reviewed. The human is the reviewer of record.
You read, run and report; you do not make their judgments for them unless they told you to.

## 1. Check it works (always first)

```sh
idea version
idea doctor
```

`idea doctor` exits non-zero when something is wrong and says what. Fix what it names, then
re-run it. No `idea` binary: see [install](references/install.md). No project yet: `idea init`
in the project directory (autopilot turns on only inside a git repository with a commit).

## 2. Find out where things stand

```sh
idea status           # the current initiative and what it is waiting on
idea inbox            # everything that needs a person, each with the command that resolves it
idea status --json    # the same, for parsing
```

`idea status` and `idea inbox` are your loop's compass. Run one before acting and after every
change. Anything they print as a command is a real command you can run.

## 3. Start work

```sh
idea new "<the idea, one sentence or a paragraph>" --autopilot
```

`--autopilot` follows the run to the end without per-step approvals (PRD, plan and change sets
approved by the driver, built on a branch `idea/<slug>` in a worktree, your checkout untouched).
Without it, `idea new` stops at each human gate. With no provider key it runs on a free demo
provider and labels the output `DEMO`; real model calls spend the user's money, so confirm before
setting a key or running against a paid provider.

## 4. Move it forward

```sh
idea run                 # run the next step (stops at each human gate unless autopilot is on)
idea run --until-done    # run to the end
idea watch               # follow a run live
```

When it stops for a person, `idea inbox` says why. The usual stops and their commands are in
[workflow](references/workflow.md): resolve a decision or question, approve or reject the PRD,
the plan or a change set, review findings.

## 5. Finish

```sh
idea release show        # the run report: what was verified and how
idea release approve     # merge the finished branch (add --pr to open a pull request instead)
```

Merging, applying a change set (`idea approve CHG-n --apply`) and `idea release approve` change the
user's repository: do them only when the user asked for them.

## Exit codes

A script or agent can branch on the code instead of parsing text. `0` success; `2` bad command
line; `3` not found; `4` state conflict; `5` a gate is unmet or the run parked on a human step
(not a crash: run `idea inbox`); `6` daemon unreachable (`idea doctor`); `8` invalid config
(`idea config validate`); `9` work failed (`idea status`, then `idea run --retry`). Full table and
the next step for each: [exit codes](references/exit-codes.md).

## MCP or CLI

If an MCP server named `idea` is connected (`idea mcp`), prefer its tools for reading state and
recording a judgment: they return structured data, are bounded in size and every error ends in a
`Next:` step. Use the CLI for running work, approving the PRD or plan, and release. Details and
the tool-by-tool mapping: [MCP or CLI](references/mcp-or-cli.md).

## Rules that keep this safe

- Read before you record a judgment: `idea show change CHG-n --diff` and `idea inbox` before
  `idea approve CHG-n`. Say what you are about to approve.
- Never invent a metric value, an answer or a verification result. `idea verify <REQ> --pass`
  records the human's word; only run it for evidence you or they actually observed.
- On a non-zero exit, read the message: it names the next command. Do not retry the same call.
