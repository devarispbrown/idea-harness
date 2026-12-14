# The `idea` Agent Skill

idea-harness ships an [Agent Skill](https://agentskills.io) so a coding agent you already work in
(Claude Code, Codex, and any other agent that reads the open format) knows how to drive it: check
the install with `idea doctor`, start a project, run it, answer what it asks, review and approve
change sets, release, and what each exit code means. It is a folder in this repository:

```text
skills/idea/
  SKILL.md                  # the short entry point the agent loads when the skill triggers
  references/
    install.md              # install, `idea doctor`, common fixes
    workflow.md             # every gate and the command that clears it
    exit-codes.md           # the exit-code table and the next step for each
    mcp-or-cli.md           # when to use the MCP server and when the CLI
```

`SKILL.md` carries only the frontmatter (`name`, and a `description` that says what the skill does
and when to use it) and the core loop. The reference files are read on demand, so the skill costs a
few hundred tokens until the agent needs the detail.

The skill is a teaching document, not a second interface: every `idea` command in it is a real
command, enforced by `make docs-lint` (every verb exists) and `go test ./internal/docsgen` (every
flag is one `docs/cli.md` lists for that command, and the exit-code table equals the CLI's).

## Install

The skill is a folder; installing it is copying that folder to where your agent looks. You need the
repository's copy, since a binary install (`brew`, `go install`) does not include it:

```sh
git clone --depth 1 https://github.com/devarispbrown/idea-harness /tmp/idea-harness
```

### Claude Code

For every project you work on:

```sh
mkdir -p ~/.claude/skills
cp -R /tmp/idea-harness/skills/idea ~/.claude/skills/idea
```

For one project, so everyone who clones it gets the skill, copy it to `.claude/skills/idea` inside
the project instead and commit it. Claude Code loads it when a task matches the description (for
example "start an idea-harness project for this"), or you can name it directly with `/idea`.

### Codex

For every project you work on:

```sh
mkdir -p ~/.agents/skills
cp -R /tmp/idea-harness/skills/idea ~/.agents/skills/idea
```

For one repository, copy it to `.agents/skills/idea` at the repository root and commit it. Codex
scans `.agents/skills` from the working directory up to the repository root.

### Other agents

Any agent that implements the Agent Skills format reads a `skills/<name>/SKILL.md` folder from its
own skills directory; copy `skills/idea` there. The skill itself only needs a shell and the `idea`
binary on the PATH.

## Skill or MCP server

They do different jobs and work together. The skill is instructions: it tells an agent the loop,
the gates and the safe order of commands, and works with nothing but a shell. The
[MCP server](mcp.md) is tools: structured, size-bounded reads and the judgment calls a person has
already made. With both installed the skill's [MCP or CLI](../skills/idea/references/mcp-or-cli.md)
page tells the agent which to reach for.
