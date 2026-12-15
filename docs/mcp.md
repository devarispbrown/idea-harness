# MCP server

`idea mcp` serves idea-harness to any [Model Context Protocol](https://modelcontextprotocol.io)
client — Claude Code, Cursor, Codex — so an agent you already work in can read an initiative's
state, answer its questions, and review its change sets without leaving the editor.

It is a stdio server (newline-delimited JSON-RPC 2.0) and a client of the daemon, exactly like the
rest of the CLI: it auto-starts the daemon when none is running, authenticates the same way every
`idea` command does, and never opens the state database itself. Every rule the daemon enforces —
an approval needs a completed adversarial review, apply needs an approved change set — applies to a
tool call because it is the same API call.

An [Agent Skill](skill.md) (`skills/idea`) teaches an agent the loop and the order of commands, and
says when to use these tools and when the CLI; install it alongside the server.

## Setup

Run `idea init` in the project first. `idea mcp` works on the project registered for its working
directory, the same way `idea status` does.

### Claude Code

From the project directory:

```sh
claude mcp add idea -- idea mcp
```

Add `--scope project` to write it to the project's `.mcp.json` so everyone who opens the repository
gets it. To let Claude apply change sets as well (see [Tiers](#tiers)):

```sh
claude mcp add idea -- idea mcp --allow-apply
```

### Cursor

`.cursor/mcp.json` in the project (or `~/.cursor/mcp.json` for every project):

```json
{
  "mcpServers": {
    "idea": {
      "command": "idea",
      "args": ["mcp", "--dir", "/absolute/path/to/your/project"]
    }
  }
}
```

`--dir` is there because a host may launch the server from a directory other than the project's;
it makes `idea mcp` resolve the project from that path instead of its own working directory.

### Codex

`~/.codex/config.toml`:

```toml
[mcp_servers.idea]
command = "idea"
args = ["mcp", "--dir", "/absolute/path/to/your/project"]
```

### Any other client

Launch `idea mcp` as a stdio server. If `idea` is not on the PATH the client sees, give the binary's
absolute path as the command. Diagnostics go to stderr; stdout carries protocol messages only.

## Tiers

| Invocation | Tools exposed |
| --- | --- |
| `idea mcp --read-only` | read tools only |
| `idea mcp` (default) | read tools + judgment tools |
| `idea mcp --allow-apply` | read + judgment + `apply_change_set`, `revert_change_set` |

The default line is drawn at the working tree, not at "writes". Answering a question, resolving a
decision, approving a change set and running the verification gate record a judgment the daemon
keeps — every one can be revisited (`idea resolve --reopen`, a later review) and none changes a file
in your repository. Applying or reverting a change set does change files, so a model can only do it
when whoever configured the server opted in with `--allow-apply`. A tool outside the server's tier
is absent from `tools/list`; calling it anyway returns an error that names the flag that enables it.

A judgment made through a tool is recorded exactly as one typed at the CLI — as the human's. The
daemon cannot tell the two apart: both arrive with the same token. The server's instructions tell
the model that the human is the reviewer of record and to read before it records anything, but
that is a prompt, not a control; the tier you start the server with is.

Tool annotations tell the host what each tool does: reads carry `readOnlyHint`; `review_change_set`,
`apply_change_set` and `revert_change_set` carry `destructiveHint`, which hosts use to ask before
running them.

## Tools

Initiative-scoped tools take an optional `initiative` (an id from `list_initiatives`) and default
to the most recently created initiative — the same default every `idea` command uses.

### Read

| Tool | Answers | CLI equivalent |
| --- | --- | --- |
| `list_initiatives` | every initiative and its status | `idea status --json` |
| `status` | one initiative: status, counts, next action, recommended move | `idea status` |
| `next_step` | what the initiative waits on, and which tool or command moves it (never runs it) | `idea run` |
| `show_prd` | the latest PRD as markdown; `kind` selects another artifact (`execution_plan`, `technical_design`, …) | `idea show prd` |
| `list_tasks` | the execution plan's tasks | `idea show tasks` |
| `list_findings` | review findings | `idea inbox --kind reviews` |
| `list_questions` | questions, with the short ref `answer_question` accepts | `idea inbox --kind questions` |
| `list_decisions` | decisions, with numbered options | `idea inbox --kind decisions` |
| `why` / `impact` / `trace` | the product graph around a requirement, task, decision, artifact, assertion, context doc, objective, metric or change set — up to the objective a requirement serves, and on to the outcome metrics its change sets moved | `idea trace <type> <id>` |
| `gaps` | what the Product Graph is missing or no longer holds — unimplemented or unverified requirements, untested criteria, stale evidence, unvalidated assumptions, invalidated decisions, orphans, stale artifacts, requirements serving no objective, unmeasured or unserved objectives, drifting metrics, verified requirements failing their objective — each with the command that closes it; `kind` filters (comma-separated) | `idea gaps` |
| `list_objectives` | objectives (`OBJ-n`), how many requirements serve each and how many metrics measure it | `idea objectives` (needs `experimental.outcomes`) |
| `list_metrics` | outcome metrics (`MET-n`) with their drift and its reasons, plus the "works but fails its objective" signals and objectives with no metric | `idea metrics` (needs `experimental.outcomes`) |
| `changed` | the initiative's timeline | `idea status --changed` |
| `list_change_sets` | change sets and their review/apply state | `idea show change` |
| `show_change_set` | one change set and its redacted diff (the patch is cut at 16 KiB, or 100 KiB with `response_format: "detailed"`) | `idea show change CHG-n` |
| `get_operation` | a background operation's state, by the `operation_id` a tool returned | — |

### Judgment (default and `--allow-apply`)

| Tool | Does | CLI equivalent |
| --- | --- | --- |
| `new_initiative` | starts an initiative from an idea (`from` seeds an existing initiative's requirements); calls the model provider; returns an `operation_id` | `idea new --no-wait` |
| `answer_question` | records an answer | `idea resolve <question> "<answer>"` |
| `resolve_decision` | resolves a decision by option number or text | `idea resolve` |
| `review_change_set` | `approve`, `reject`, `changes_requested`, or `rerun` (returns an `operation_id`); `accept_findings` with `approve` | `idea approve CHG-n` / `idea reject CHG-n` |
| `record_metric` | records a measured value for an outcome metric, as the human who measured it; returns its drift and how many change sets landed since the previous value | `idea metric record` |
| `verify` | runs the verification gate and reports coverage | `idea verify [<req>]` |

`record_metric` records a number someone observed — the description tells the agent never to
estimate one. `idea metric measure` is not exposed: it runs project commands in the check sandbox,
which is a person's call, like `idea run`.

`verify` runs the gate and records no evidence. `idea verify REQ-n --pass|--fail|--waive` records
evidence as a person's word, so it stays something a person types.

Two behaviours ride on these tools without a separate tool: `resolve_decision` appends the resolution to the project's cross-initiative **memory**, which
later initiatives read as authoritative context; and `list_questions` marks a question
`needs_clarification` when the model flagged it `[NEEDS CLARIFICATION]` instead of guessing —
`approve` (the CLI `idea approve`, or the daemon endpoint) refuses while such a question is open.

`new_initiative` takes an optional `from` (an initiative id from `list_initiatives`), mirroring
`idea new --from`: the source's live requirements seed the new initiative so the PRD revises them
into an added/modified/removed delta.

Not exposed: `idea run` (the design and implementation runs, which spend model budget, and the
autopilot driver), `idea approve`/`idea reject` for the PRD and plan, and the autopilot surfaces
(`idea inbox`, `idea resolve` for parked tasks and manual criteria, `idea release`). `next_step`
names the CLI command when one of those is what the initiative waits on.

### Apply (`--allow-apply` only)

| Tool | Does | CLI equivalent |
| --- | --- | --- |
| `apply_change_set` | applies an approved change set to the working tree; returns an `operation_id` | `idea approve CHG-n --apply` |
| `revert_change_set` | rolls an applied change set back; returns an `operation_id` | `idea revert` |

Long-running work returns an `operation_id` immediately rather than holding the call open; poll
`get_operation` or `status`.

## Resources

Every initiative's latest artifacts are readable as markdown resources:

```text
idea://initiative/{initiative_id}/prd
idea://initiative/{initiative_id}/execution_plan
idea://initiative/{initiative_id}/{kind}
```

`resources/list` enumerates the ones that exist; the three templates are advertised through
`resources/templates/list`. Resources are available in every tier.

## Results and errors

Every tool result carries a concise text answer for the model and the same data as
`structuredContent` (always a JSON object — lists are wrapped, e.g. `{"decisions": [...]}`).

### Tool descriptions

Every description has the same three parts, because a model picks a tool from its description
alone: what the tool does, **Use when** it is the right one (and which neighbouring tool to use
otherwise), and **Returns** what comes back. Arguments carry an example value where the format is
not obvious (`"CHG-1"`, `"REQ-1"`, `"ini-4c1e"`). A test (`TestMCPToolDescriptionsAreComplete`) holds
the shape, and a table of agent tasks mapped to the expected tool and arguments
(`TestMCPAgentTaskEval`) keeps the descriptions carrying the words that make each tool the obvious
pick. Both run with no model in the loop.

### `response_format`, `limit` and `offset`

Tools that return lists or documents take `response_format`:

- `concise` (default): the fields needed to decide the next step, plus ids to fetch more. A list item
  is `{id, code/human_id, title/status, …}`; a gap is `{kind, severity, why, next, nodes}`.
- `detailed`: every field the daemon holds, and larger size limits.

It applies to `list_tasks`, `list_findings`, `gaps`, `list_change_sets` (list shape), `show_prd`
(document cap: 64 KiB concise, 256 KiB detailed) and `show_change_set` (patch cap: 16 KiB concise,
100 KiB detailed). The text answer is the same compact rendering in both.

List tools (`list_tasks`, `list_findings`, `gaps`, `list_change_sets`) also take `limit` (default 50,
maximum 200) and `offset`; `changed` takes `limit` and keeps the most recent entries. A result that
was cut says so in its text and in `structuredContent.note` (`showing 1-50 of 120; call list_tasks
again with offset 50`), and a clipped document names the resource URI or `idea show` command that
returns it whole. `response_format`, `limit` and `offset` are additions: every argument name that
shipped before is unchanged.

### Errors end in a next step

Every `isError` result ends with a line `Next: …` naming what to call or run, so an agent does not
retry blindly:

- a **409 with `remedies`** (the daemon's own list of commands that get out of the refusal) becomes
  the tool call that does the same — `review_change_set {change_set: "CHG-1", verdict: "rerun"}`,
  `verify`, `status` — when this server's tier offers it, else "a person runs `idea approve PRD` in a
  terminal";
- a **404 or a reference that does not resolve** names the list tool with the valid values
  (`list_change_sets`, `list_questions`, `list_decisions`, `list_initiatives`, …) and the enumerated
  argument values where there are any;
- **no project registered** says to run `idea init` (or start the server with `--dir`);
- an **unreachable daemon** or a **5xx** says to run `idea doctor`;
- an **invalid argument** names the tool to call again and says `tools/list` has each argument's
  type, allowed values and example.

`TestMCPEveryToolErrorHasANextStep` fails every tool and asserts the hint, so a new tool cannot ship
without one (`mcpToolHints` in `internal/cli/mcp_agent.go`).

Failures are reported in one of two ways, following the specification:

- **`isError: true` tool results** for anything the model can correct: arguments that fail the
  tool's input schema, and every error the daemon returns — an unknown change set, a `409` such as
  "never finished its adversarial review", "no project registered for /path/to/dir; run
  `idea init` first". The text is the daemon's own message.
- **JSON-RPC errors** for problems in the request itself: unparseable JSON (`-32700`), an unknown
  method (`-32601`), an unknown or disabled tool, non-object arguments, or an unknown resource URI
  (`-32602`), an unsupported protocol version (`-32022`).

## Protocol versions

The server speaks the `2026-07-28` revision (per-request `_meta`, `server/discover`) and the
earlier `initialize`-handshake revisions `2025-11-25`, `2025-06-18`, `2025-03-26` and `2024-11-05`,
choosing per request: a request carrying `io.modelcontextprotocol/protocolVersion` in `_meta` is
served under that revision, and an `initialize` handshake selects the older behaviour. Requests
are answered one at a time, in order. The implementation is in-house (`internal/mcp`) rather than an
SDK: the surface is one transport and eight methods, and the input-schema validator is the JSON
Schema 2020-12 library the module already uses for config validation.
