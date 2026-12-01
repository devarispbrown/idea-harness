# CLI / UI parity

Every verb the `idea` CLI accepts, and where the web UI offers the same thing — or an
explicit reason it does not. The CLI is the complete surface; this table is how the UI's
coverage of it stays honest.

The table is machine-checked by `TestUIParityLedger` (internal/cli/ui_parity_test.go). It
fails when:

- a verb in the CLI command table (`commands()` in internal/cli/cli.go, the same table
  `idea help --format=md` prints) has no row here — add one;
- a row names a verb the CLI no longer has — delete it;
- a row's **Status** and **UI surface** disagree: `ui` and `partial` need a `#/…` route in
  the surface cell, `cli-only` needs a cell starting `CLI-only:` with the reason.

A verb is the command word plus any subcommand word (`model set`, `pr checks`). A usage row
that only lists alternatives which each have their own row (`objective add|edit|link`) is
not a separate verb.

Status values:

- `ui` — the UI does what the verb does.
- `partial` — the UI covers part of it; **Notes** says which part is missing.
- `cli-only` — no UI surface. The reason says whether that is by design or a gap.

Routes use the UI's hash router (web/src/router.ts); `<id>` is an initiative id.

<!-- ui-parity:begin -->
| Verb | Status | UI surface | Notes |
| --- | --- | --- | --- |
| `init` | cli-only | CLI-only: creates `.idea-harness/` in a directory and starts the daemon the UI is served by — there is no UI before it runs | |
| `new` | ui | `#/` — New initiative form on the product home | |
| `status` | ui | `#/i/<id>/<phase>` — phase nav status chips and the phase header pill | |
| `changed` | ui | `#/i/<id>/changed` — What changed view; compact timeline panel in the shell | |
| `decisions` | ui | `#/i/<id>/define` — decision cards; `#/i/<id>/decision/<DEC>` for one decision | |
| `questions` | ui | `#/i/<id>/define` — open questions; answered ones, with their answer, under Resolved | |
| `answer` | ui | `#/i/<id>/define` — Answer on a question card | |
| `resolve` | ui | `#/i/<id>/define` and `#/i/<id>/decision/<DEC>` — option buttons / free-text resolution | |
| `reopen-decision` | ui | `#/i/<id>/define` — Reopen on a resolved decision | |
| `accept-recommendations` | ui | `#/i/<id>/define` — Accept all recommendations, with resolved / skipped / untouched-question counts | |
| `triage` | ui | `#/i/<id>/define` — ranked "needs your judgment" ordering of the judgment cards | |
| `reviews` | partial | `#/i/<id>/define`, `#/i/<id>/plan`, `#/i/<id>/build` — findings scoped to each phase | no single list of every finding across phases |
| `disposition` | ui | `#/i/<id>/define` — disposition buttons on a finding card (Fix it / Accept risk / Not applicable / Defer, and the rest under …) | |
| `model` | ui | `#/settings` — Models: current default and curated set | |
| `model list` | ui | `#/settings` — provider list with readiness | |
| `model ls` | ui | `#/settings` — live model list per provider | |
| `model set` | partial | `#/settings` — default model chips / custom model id | `--role` (per-role model) has no UI control |
| `model add` | ui | `#/settings` — Add provider | |
| `reject` | ui | `#/i/<id>/define` — Revise PRD; `#/i/<id>/plan` — Ask for a revision… with a note; `#/i/<id>/build` — Request changes… / Reject | Reject takes no note in the UI (`reject CHG-n --note` is CLI-only) |
| `show` | partial | `#/i/<id>/doc/<artifact>` — Read on the PRD and plan document rows; `#/i/<id>/plan` — task list; `#/i/<id>/build` — change sets | `show explain` and `show diff` are CLI-only gaps (see `explain`, `diff`) |
| `setup` | partial | `#/settings` — Models, Providers and Executor sections | writing an API key or an environment variable is CLI-only (see `setup key`, `setup env`) |
| `setup model` | ui | `#/settings` — Models: current default, provider list, live model list, Add provider | `--role` (per-role model) has no UI control |
| `setup key` | partial | `#/settings` — Providers: each provider's key variable and set/unset | CLI-only: `setup key set` prompts for the key and writes it to `.env` |
| `setup env` | partial | `#/i/<id>/build` — "Required environment variables" card lists the plan's declared vars | CLI-only: `setup env set` prompts and writes to `.env` |
| `setup executor` | partial | `#/settings` — Executor profile (see `setup executor`) | pulling the image is CLI-only |
| `ui` | cli-only | CLI-only: prints the web UI's address, starting the daemon first if it is not running | |
| `key set` | cli-only | CLI-only: prompts for the key and writes it to `.env`; Settings → Providers shows set/unset but does not write it | |
| `key list` | ui | `#/settings` — Providers: each provider's key variable and set/unset | |
| `env` | partial | `#/i/<id>/build` — "Required environment variables" card lists the plan's declared vars (name, how, URL) | the card is read-only; writing a value is CLI-only |
| `env set` | cli-only | CLI-only: prompts (prints how + URL) and writes to `.env`; the Build card shows the variable but does not write it | |
| `prd` | ui | `#/i/<id>/doc/<artifact>` — Read on the PRD document row (Define) | |
| `explain` | cli-only | CLI-only: gap — the Current Understanding (`GET …/understanding`) is not rendered anywhere in the UI yet | |
| `export` | partial | `#/i/<id>/explore` — download an artifact as markdown | Explore lists artifacts for download; no kind picker like `export [kind]` |
| `advance` | ui | `#/i/<id>/define` — Proceed to design & plan | |
| `approve` | ui | `#/i/<id>/define` — Approve as-is at `prd_review`, Approve PRD at `prd_gate` (`approve PRD`); `#/i/<id>/plan` — Approve plan (`approve PLAN`); `#/i/<id>/build` — Approve, then Apply (`approve CHG-n`) | `--apply` / `--no-apply` have no UI control: Apply is its own button |
| `revise` | ui | `#/i/<id>/define` — Revise PRD | |
| `approve-plan` | ui | `#/i/<id>/plan` — Approve plan | |
| `revise-plan` | ui | `#/i/<id>/plan` — Ask for a revision… with a note (`--note`) | reports "same plan: still vN" when nothing changed |
| `plan` | ui | `#/i/<id>/plan` — Read on the execution plan document row | |
| `tasks` | ui | `#/i/<id>/plan` — ordered task list (edit, split, merge, reorder, dependencies) | |
| `add-task` | ui | `#/i/<id>/plan` — Add task | |
| `merge-tasks` | ui | `#/i/<id>/plan` — merge two tasks | |
| `split-task` | ui | `#/i/<id>/plan` — split a task | |
| `depends-on` | ui | `#/i/<id>/plan` — set or clear task dependencies | |
| `reorder` | ui | `#/i/<id>/plan` — reorder tasks | |
| `why` | ui | `#/i/<id>/lineage/<type>/<ref>` — Why tree; **Why / Impact** panel on requirements, tasks, change sets, decisions, objectives and metrics | |
| `impact` | ui | `#/i/<id>/lineage/<type>/<ref>` — Impact tree with staleness; **Why / Impact** panel | |
| `trace` | ui | `#/i/<id>/lineage/<type>/<ref>` — full edge trace; reached from Explore's per-document trace and every lineage node | |
| `gaps` | partial | `#/i/<id>/gaps` — full report with kind/severity filters; top 8 on `#/i/<id>/health` | `--fail-on` exit gating is a CI concern with no UI equivalent |
| `assumption` | ui | `#/i/<id>/gaps` — Accept / Dispute / Retract on unvalidated-assumption gaps | |
| `objectives` | ui | `#/i/<id>/define` — Objectives section | |
| `objective add` | ui | `#/i/<id>/define` — Objectives: add objective | |
| `objective edit` | ui | `#/i/<id>/define` — Objectives: Edit (statement, rationale, owner, status) | |
| `objective link` | ui | `#/i/<id>/define` — Objectives: link a requirement; × unlinks one (`--unlink`) | |
| `budget` | ui | `#/settings` — Budget: project default cap; `#/i/<id>/build` — spending meter with Raise cap / Clear; meter in the initiative header on every phase | |
| `metrics` | ui | `#/i/<id>/define` — metrics under each objective; drift on `#/i/<id>/health` | |
| `metric add` | ui | `#/i/<id>/define` — Objectives: add metric | |
| `metric edit` | ui | `#/i/<id>/define` — Objectives: Edit on a metric (name, direction, baseline and guardrail incl. clearing them, target, unit, cadence, definition, source: by hand, command, or URL + JSON pointer, and the objective it measures) | |
| `metric record` | ui | `#/i/<id>/define` — Objectives: record a value | |
| `metric measure` | ui | `#/i/<id>/outcomes` — Measure for command/url sources; `#/automations` — scheduled measurement and Run now | |
| `diff` | cli-only | CLI-only: gap — the structured requirement/decision diff (`GET …/diff`) is not shown; `#/i/<id>/diff/<from>/<to>` is the text diff of two artifact versions, a different thing | |
| `execute` | ui | `#/i/<id>/build` — Run TASK-n / Start over, with the Note to the agent field (`--note`) | |
| `reopen-phase` | ui | `#/i/<id>/design` — Reopen on a design phase | |
| `retry` | ui | `#/i/<id>/<phase>` — Retry on the failed banner, with model and note (`--model`, `--note`) | |
| `changes` | ui | `#/i/<id>/build` — change set list | |
| `change` | ui | `#/i/<id>/build` — change set card, diff and agent output | |
| `apply` | ui | `#/i/<id>/build` — Apply | |
| `revert` | ui | `#/i/<id>/build` — Revert | |
| `pr` | ui | `#/i/<id>/build` — open a pull request | |
| `pr checks` | ui | `#/i/<id>/build` — PR checks list | |
| `review` | ui | `#/i/<id>/build` — Approve / Approve, accepting n findings / Request changes… with a note (`--note`) / Reject / Re-run review | Reject takes no note in the UI (`reject --note` is CLI-only) |
| `verify` | ui | `#/i/<id>/verify` — run the gate, Pass / Fail / Waive with a note, confirm passing tests | |
| `next` | partial | `#/i/<id>/<phase>` — the phase header's primary action is the next step | no "keep going until a human is needed" (`--until-human`) loop |
| `risk` | ui | `#/i/<id>/health` — risk profile | |
| `executors` | ui | `#/settings` — Executor section | |
| `executors setup` | partial | `#/settings` — Executor profile: kind, image, model, ACP command/key env/timeout, OpenHands server/agent/key withholding/UI link, MCP servers, smoke test | pulling the image (`setup` pulls it) is CLI-only |
| `integrations` | ui | `#/settings` — Integrations panel: health, and Slack/Linear settings editable (token variable names only) | |
| `integrations test` | ui | `#/settings` — Integrations panel Test buttons | |
| `watch` | ui | `#/i/<id>/build` — the run panel streams the running agent's events live and resumes after a reload | |
| `run events` | ui | `#/i/<id>/build` — the run panel shows the current run's events live (`--follow`) and resumes after a reload; the last run stays under Last agent run | |
| `runs remote` | ui | `#/runs` — Remote runs: every initiative's, newest first, each linking to its initiative (`--all`), with Only runs not yet over; `#/i/<id>/build` — Remote runs on the run panel, when the run's executor is openhands: task, status, attempt, server, conversation id, last event, error | An initiative whose current run used another executor has no panel; its rows are on `#/runs` |
| `steer` | ui | `#/i/<id>/build` — Send a note on the run panel, with Interrupt the current step (`--interrupt`) | |
| `cancel` | ui | `#/i/<id>/<phase>` — Cancel on the running card | |
| `config` | partial | `#/settings` — providers and executor settings are written to harness.yaml | no view of the whole config file |
| `config validate` | cli-only | CLI-only: validates harness.yaml on disk with a non-zero exit, for scripts and CI | |
| `doctor` | ui | `#/i/<id>/health` — doctor checks | |
| `docs` | ui | `#/i/<id>/explore` — context documents list | |
| `docs add` | ui | `#/i/<id>/explore` — upload a context document | |
| `logs` | cli-only | CLI-only: operator diagnostics; tailing the daemon log is a terminal task | |
| `daemon` | cli-only | CLI-only: runs the process that serves the UI | |
| `daemon status\|stop` | cli-only | CLI-only: process management of the daemon serving the UI | |
| `dev` | cli-only | CLI-only: starts the daemon and opens the UI | |
| `ui pair` | cli-only | CLI-only: by design — a pairing code is minted with the API token on the daemon's machine; a signed-in browser cannot mint one, so a stolen session cannot outlive its own revocation. `--qr` draws the sign-in address (never the code) as a terminal QR code for the phone to scan | |
| `ui sessions` | ui | `#/settings` — Remote access: every browser session, Revoke on each, Sign out on this one, Sign out everywhere | |
| `remote enable` | cli-only | CLI-only: writes the daemon's allowed-hosts setting and runs `tailscale serve` — listener config, which Settings → Remote access (sessions) does not edit | |
| `remote disable` | cli-only | CLI-only: clears the allowed-hosts setting and stops `tailscale serve` | |
| `remote status` | cli-only | CLI-only: shows the daemon's remote listener and allowed hosts | |
| `capture token` | cli-only | CLI-only: mints a capture token and shows it once — a secret that is never re-readable | |
| `capture list` | cli-only | CLI-only: lists capture tokens as metadata (id, label, last used) | |
| `channel telegram` | ui | `#/settings` — Integrations: the Telegram bot-token env | |
| `channel slack` | ui | `#/settings` — Integrations: the Slack channel, allowed users and token envs | |
| `channel email` | ui | `#/settings` — Integrations: the email SMTP settings | |
| `channel show` | ui | `#/settings` — Integrations: the current channel config | |
| `mcp` | cli-only | CLI-only: stdio server for MCP clients; no UI by design | |
| `eval` | partial | `#/automations` — Scheduled eval: model, per-run cost cap, interval, Run now, history with cost and regressions | ad-hoc flags (`--policy`, `--harness`, `--keep`, scripted runs) are CLI-only |
| `version` | ui | `#/i/<id>/health` — daemon version in the Health footer | |
| `help` | cli-only | CLI-only: the CLI's own command list | |
| `run` | partial | `#/i/<id>/build` and `#/i/<id>/verify` — the autopilot's progress, rounds and caps, read-only | the UI never starts or retries a run: `run`, `run --until-done`, `run --retry` and `run --note` are CLI-only |
| `inbox` | ui | `#/inbox` — every open human item across the project, each with the buttons that resolve it (`GET /inbox`) | `--kind` has no UI control |
| `release show` | ui | `#/i/<id>/release` — the run report: requirements and evidence, commits, hotspots, spend, merge outcome (`GET /initiatives/{id}/autopilot`) | |
| `release approve` | ui | `#/i/<id>/release` — Merge and Open PR (`POST /initiatives/{id}/release/approve`) | |
| `release discard` | ui | `#/i/<id>/release` — Discard, behind a confirmation (`POST /initiatives/{id}/release/discard`) | |
<!-- ui-parity:end -->
