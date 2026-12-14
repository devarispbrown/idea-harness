# MCP or CLI

`idea mcp` is a stdio MCP server over the same daemon the CLI uses, so every rule the daemon
enforces applies to a tool call. It is optional: everything here can be done with the CLI.

## Use MCP when

- you want **structured, bounded** answers while you work: `status`, `next_step`, `list_findings`,
  `show_change_set`, `gaps` return JSON plus a compact text form, take `response_format`
  (`concise` default, `detailed`) and `limit`/`offset`, and say how to fetch what they cut;
- you are recording a **judgment** the human already made: `answer_question`, `resolve_decision`,
  `review_change_set`;
- you want errors that tell you what to call next: every tool error ends in a `Next:` line, and a
  refusal's remedies are offered as the matching tool call.

## Use the CLI when

- you are **running work**: `idea run`, `idea run --until-done`, `idea new` (the MCP
  `new_initiative` starts one but does not drive it), `idea watch`;
- you are approving or rejecting the **PRD or plan** (`idea approve PRD`, `idea approve PLAN`),
  handling a parked task, or doing the **release** (`idea release approve`): these are not exposed
  as tools on purpose;
- you need **exit codes** for a script ([exit codes](exit-codes.md));
- no MCP server is connected. Do not ask the user to set one up just for this.

## Tool to CLI map

| MCP tool | CLI |
| --- | --- |
| `status` | `idea status` |
| `next_step` | `idea run` names it; the tool only reads |
| `list_questions`, `list_decisions`, `list_findings` | `idea inbox --kind questions`, `--kind decisions`, `--kind reviews` |
| `show_prd` | `idea show prd` |
| `list_tasks` | `idea show tasks` |
| `list_change_sets`, `show_change_set` | `idea show change`, `idea show change CHG-n --diff` |
| `gaps` | `idea gaps` |
| `answer_question`, `resolve_decision` | `idea resolve <id> "<answer>"` |
| `review_change_set` | `idea approve CHG-n` (`accept_findings` is `--accept-findings`), `idea reject CHG-n`, `idea review CHG-n rerun` |
| `verify` | runs the gate and records no evidence; `idea verify <REQ> --pass` records evidence and stays a CLI action |
| `apply_change_set`, `revert_change_set` | `idea approve CHG-n --apply`, `idea revert CHG-n` (only when the server was started with `--allow-apply`) |

## Tiers

`idea mcp --read-only` exposes reads only; the default adds judgment tools; `--allow-apply` also
exposes apply and revert, because those change the working tree. A tool outside the server's tier is
absent from the tool list, and calling it names the flag that enables it.

## Connect it

Claude Code: `claude mcp add idea -- idea mcp`, run in the project directory. Codex and Cursor:
see the MCP guide, `docs/mcp.md`.
