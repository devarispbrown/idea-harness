# Wire a real coding agent

This guide explains which executor `idea run` uses by default, how to choose a real coding
agent (Hermes, OMP, any Agent Client Protocol agent, or an OpenHands Agent Server), and — critically — the security tradeoff
you accept when you do.

## Quick start: pick an agent

All four go through one command. Copy the line that matches your agent, and add `--smoke` to
verify it with a trivial task first (it uses `--model`, or your configured default model):

| Agent | One command | Needs |
|---|---|---|
| **Hermes** (default) | `idea setup executor --model anthropic/claude-sonnet-5 --yes` | Docker + that provider's key |
| **Claude Code** (via ACP) | `idea setup executor --kind acp --image ghcr.io/you/claude-acp:1 --acp-command 'env ANTHROPIC_MODEL={bare_model} claude-agent-acp' --model anthropic/claude-sonnet-5 --yes` | Docker + a built image |
| **OMP** | `idea setup executor --kind omp --image ghcr.io/you/omp:latest --model anthropic/claude-sonnet-5 --yes` | Docker + a built image |
| **OpenHands** (remote) | `idea setup executor --kind openhands --url https://agents.example.com --model anthropic/claude-sonnet-5 --yes` | A running Agent Server |

Not sure you're ready? `idea doctor` says what the next run would use and exactly what is missing
(no model, key unset, Docker down, …). Every agent's security tradeoff is the same shape and is
spelled out in [Security / trust tradeoff](#security--trust-tradeoff---read-this-before-wiring-an-agent).

## The default: `auto`, with a loud placeholder fallback

Out of the box, `harness.executor.kind` is unset, which means `auto`. Each run resolves it:

- **Docker reachable and the coding model's provider key set** → `hermes`, on the digest-pinned
  image (see [Select OMP or Hermes](#select-omp-or-hermes)). Docker pulls the image on the first
  run if it is not present.
- **Anything else** → `internal`, the placeholder executor, with a warning that starts
  `NO REAL CODE WILL BE WRITTEN` and says why (no model configured, the key missing from both the
  daemon's environment and `.env`, Docker not running, or a keyless provider such as Ollama, which
  auto never picks) and how to fix it.

The warning is not silent anywhere: `idea run` prints it in red, `idea doctor`
prints it as `⚠ executor:` (a warning; doctor still exits 0), the Build page's guidance carries it
as `executor_resolution.warning`, `GET /executors` carries it on the row that will run, the change
set's agent output starts with it, and the run manifest records `requested: auto, resolved:
internal` with the warning text.

The internal executor is deterministic and hermetic: no model calls, no network I/O, no external
services. It writes a placeholder file into the isolated work root so the change-set pipeline
(snapshot → diff → review → apply → revert) runs end to end, but it does **not** write real code.
To keep it on purpose — a demo, a CI run — set `executor.kind: internal`; runs then print only a
one-line note instead of the warning.

**Projects created before auto existed** have `kind: internal` written into `harness.yaml` by
`idea init`, so they keep the placeholder. Delete the line (or set `kind: auto`) to opt in.

To choose a specific agent, select its executor kind below.

## Select OMP or Hermes

Two coding agents are wired behind the same executor interface: **OMP** and **Hermes** (Nous
Research). Both run inside an isolated Docker container, never as a host subprocess, and both write
files into the mounted work root; the engine snapshots that directory before/after to compute the
diff.

### One command (recommended)

```bash
# Hermes (default) — auto-downloads the pinned official image
idea setup executor --model anthropic/claude-sonnet-5 --yes

# Hermes with a custom/self-built image
idea setup executor --image ghcr.io/your-org/hermes:latest --model anthropic/claude-sonnet-5 --yes

# OMP (bring your own image — there is no canonical OMP image)
idea setup executor --kind omp --image ghcr.io/your-org/omp:latest --model anthropic/claude-sonnet-5 --yes
```

`idea setup executor` verifies the agent CLI is present in the image (hardened, no network, no
pull), prints the security tradeoff, and writes `executor.kind/image/model` to `harness.yaml`.
For **Hermes** `--image` is optional: when omitted it downloads the pinned official image
(`nousresearch/hermes-agent:<version>@sha256:<digest>`) and prints the pulled image id. The
default is pinned by **digest**, not only by tag: a tag can be re-pointed at different bytes, a
digest cannot. After the pull, the image's `RepoDigests` must contain that digest for that
repository, or setup refuses it (a registry mirror rewriting images is the usual cause). Any
`--image` given as `repo[:tag]@sha256:…` gets the same check; a tag-only `--image` is used as
given. For **OMP** `--image` is
required. `--model` is optional if a default model is already configured. There is **no silent
fallback** — pass `--kind omp` explicitly to choose OMP.

Add `--smoke` to also run a trivial coding task through the agent and assert it
produces a real file change — this verifies the agent CLI contract end-to-end, not just that the
binary exists. `--smoke` runs `--model`, or the configured default model when `--model` is omitted
(so a model already chosen with `idea setup model set` need not be named twice):

```bash
idea setup executor --kind hermes --model anthropic/claude-sonnet-5 --smoke --yes
idea setup executor --smoke --yes          # smokes the configured default model
```

### Choose a provider and model

Hermes works with all six providers. Pass the model as `provider/model`. The agent receives only
that provider's key. The daemon reads it from its own environment, then from the project's `.env`,
the same way it does for every other model call. If a keyed provider's key is set in neither place,
the run stops before the agent starts, and the error names the variable.

| Provider | `--model` example | Key the agent receives | Verified |
|---|---|---|---|
| OpenAI | `openai/gpt-5.6-luna` | `OPENAI_API_KEY` | smoke passed, 20 s |
| Anthropic | `anthropic/claude-sonnet-5` | `ANTHROPIC_API_KEY` | smoke passed, 15 s |
| Google Gemini | `gemini/gemini-3.6-flash` | `GOOGLE_API_KEY` | smoke passed, 17 s |
| DeepSeek | `deepseek/deepseek-v4-pro` | `DEEPSEEK_API_KEY` | smoke passed, 16 s |
| OpenRouter | `openrouter/anthropic/claude-sonnet-5` | `OPENROUTER_API_KEY` | smoke passed, 16 s |
| Ollama (local) | `ollama/qwen3.8:latest` | none | smoke passed, 46 s to 7 min |

"Verified" means `idea setup executor --kind hermes --model <that> --smoke --yes` produced a
real file on 2026-09-17, against the pinned image `nousresearch/hermes-agent:v2026.5.16` (since
pinned by its index digest, `sha256:b6e41c15…`; the bytes are the same). Times
are for the whole command, with the image already pulled. Ollama's depends on the machine and on
whether the model is already loaded: two runs on the same machine took 46 s and 429 s. Any
model the provider serves works; these are the ones measured.

How each provider reaches the agent. idea-harness writes a Hermes config that pins the agent to one
endpoint, instead of relying on Hermes's own provider names. Those names do not match: Hermes maps
`openai` to OpenRouter and does not know `ollama`, so an OpenAI key would go unused while
OpenRouter was billed. Each provider is declared explicitly, with the base URL from
`.idea-harness/harness.yaml` and the name of its key variable. An entry under `providers:`
applies to the agent as it does to every other call. For example, an Ollama moved to another port,
or an OpenAI key held in a project-specific variable. `--smoke` uses the same resolved provider,
custom providers included.

Two providers need more than a base URL:

- **Gemini.** Its configured base URL is Google's native API. The agent speaks the
  OpenAI-compatible protocol, so it uses Google's compatible endpoint (`…/v1beta/openai`).
- **Ollama.** Its base URL is `localhost:11434`, and inside a container `localhost` is the
  container. The agent uses `host.docker.internal` instead, and the container gets a mapping for
  that name. Ollama must be running on the host, with the model already pulled.

  On Linux, `host.docker.internal` is the Docker bridge address, not `127.0.0.1`, and Ollama
  listens only on `127.0.0.1` by default. Start it with `OLLAMA_HOST=0.0.0.0` (or the bridge
  address) so the container can reach it. That also exposes Ollama, which has no authentication,
  to your network unless a firewall blocks port 11434. Docker Desktop on macOS and Windows needs
  neither step.

  A small local model can be slow and weak at tool use. Larger tasks take longer than the smoke.
  Local models get longer limits by default: one agent attempt may run 60 minutes instead of 15
  (`executor.timeout_minutes` sets it, up to 240), and one model call 30 minutes instead of 5.
  "Local" means the provider's base URL is loopback: the `ollama` preset, or any provider pointed
  at `localhost`. In a real run a 35B Ollama model spent 13 minutes writing and reviewing the PRD
  and over 15 minutes on one coding round, which failed the run under the old fixed limit.
  The pinned Hermes image has no Go (or other project) toolchain, so the agent cannot run the
  project's tests itself; it writes code by inspection and learns what failed only from the
  harness's checks between rounds. In real run 22 a 35B Ollama model's two rounds failed the same
  acceptance tests and the task parked. A stronger model, or an agent image with the toolchain
  (`--executor acp` with your own image), does better on test-driven tasks.

**Model ids go stale.** On 2026-09-17 Google returned 404 for `gemini-2.5-flash` and
`gemini-2.5-pro` ("no longer available to new users"), while its model listing still showed them.
A dead model id makes the agent exit without writing anything, and `--smoke` prints the provider's
own error when that happens. Run `--smoke` whenever you change the model. Both ids have since been
removed from the bundled catalog (`internal/model/catalog.go`) so a new project cannot pick them up
as a default; a real API call to any model id, dead or otherwise, now names the model in the error
and says how to change it (`idea setup model set <provider>/<model>`, or Settings → Providers).

### Hermes declares the model's context window explicitly

Hermes Agent refuses to start below 64,000 tokens of context
([FAQ](https://hermes-agent.nousresearch.com/docs/reference/faq)). Left to guess, it resolves a
model's context window through its own chain — a config override, then a custom provider's
per-model setting, a cached prior discovery, its own `/v1/models` query against the endpoint, and
finally a model-family pattern falling back to 128K. Every provider here is wired into Hermes as an
explicit `custom_provider` (see `hermescfg.go`'s own comment on why idea-harness does not rely on
Hermes's built-in provider names), which gives that chain the least to go on — and for
`openai/gpt-4.1-mini` its family-pattern guess landed under the 64k floor even though the model's
real window is roughly 1M tokens, the same failure mode as
[NousResearch/hermes-agent#24000](https://github.com/NousResearch/hermes-agent/issues/24000) (a
custom endpoint falling back to 32,768 tokens). An ICP walkthrough hit exactly this: `hermes` +
`openai/gpt-4.1-mini` failed deterministically, every run, with the agent refusing to start.

The generated config now declares `model.context_length` explicitly instead of leaving Hermes to
guess (`internal/model/catalog.go`'s `ContextWindowFor`, wired into `hermescfg.go`):

- A handful of specific `provider/model` ids have a figure checked against that provider's own
  model documentation (`ModelContextWindows` — `openai/gpt-4.1-mini` and `openai/gpt-4.1` are both
  1,047,576; `openai/gpt-4o` and `openai/gpt-4o-mini` are 128,000; `openai/o3-mini` is 200,000).
- Everything else gets a conservative per-provider default (`contextWindowFallback`): 128,000 for
  OpenAI, DeepSeek and OpenRouter, 200,000 for Anthropic, 1,000,000 for Gemini — each already the
  figure this codebase states in that provider's own `Capabilities.ContextLimit`, not a fresh guess,
  and comfortably above the 64k floor.
- Ollama gets no explicit value, deliberately: a local model's real context ranges from ~2k to over
  1M depending entirely on what the operator pulled, so a blanket number here could just as easily
  understate it (harmless) as overstate it (Hermes then sends a prompt the local server truncates or
  rejects — a new, different failure). Ollama's endpoint can report its real context directly,
  which is why Hermes's own docs single it out as the one case its auto-detection is actually
  reliable for — so it is left to that.

### Known executor/model compatibility

`idea setup executor`, the Build page's run-readiness check, and `idea run` itself all run a
small, data-driven table (`internal/executor/compat.go`) before spending an image pull or a paid
call on a model×executor combination already known not to work. As of this fix the table is empty:
investigating `hermes` + `openai/gpt-4.1-mini` found the fixable root cause above rather than a
genuine incompatibility, so it is not refused — it still gets the same "untested" advisory below,
since nobody has actually run it through `--smoke` yet.

| Kind | Model | Verdict | Why |
|---|---|---|---|
| `hermes` | any of the "Verified" models in the table above | OK | Smoke-tested (the agent wrote a real file) on 2026-09-17. The full pipeline — execute → review → apply → a real file diff — is exercised end to end in CI for Anthropic since v0.7.1 (`scripts/agent-smoke.sh`, opt-in). |
| `hermes` | anything else | Warned | Not verified — run `--smoke` before relying on it. |
| `acp` | `anthropic/claude-sonnet-5` with `claude-agent-acp` and `ANTHROPIC_MODEL={bare_model}` in the command | OK | Claude Code over ACP (`@agentclientprotocol/claude-agent-acp` 0.95.0) passed `--smoke` on 2026-11-29 and ran a full autopilot release to a merge. |
| `acp` | anything else | Warned | Not verified — run `--smoke` (with `--image` and `--acp-command`) first. |
| `openhands` | any | Warned | No Agent Server run has been smoke-tested against a real model yet; run `--smoke` (with `--url`) first. |

A row placed in the table stops `idea setup executor` and `idea run` before anything runs,
naming the model and why — reserved for a combination that turns out to be genuinely, unfixably
incompatible, not a stand-in for "nobody has tried this yet" (that is what the untested warning is
for). An untested combination is a warning, not a block, since most models nobody has run through
`--smoke` yet work fine — `idea setup executor --smoke` and the Build page's **Run smoke test** are
the way to confirm one before a real task depends on it.

### Manual (equivalent)

Edit `.idea-harness/harness.yaml`:

```yaml
# .idea-harness/harness.yaml
executor:
  kind: omp                                       # or hermes
  image: ghcr.io/your-org/omp:latest              # image with the `omp` CLI installed
  model: anthropic/claude-sonnet-5              # coding model (provider/model)
```

For Hermes:

```yaml
# .idea-harness/harness.yaml
executor:
  kind: hermes
  image: ghcr.io/your-org/hermes:latest           # image with the `hermes` CLI installed
  model: anthropic/claude-sonnet-5
```

Then:

```bash
idea config validate
idea daemon stop        # then run any command — the daemon auto-starts and re-reads harness.yaml
```

> Editing `harness.yaml` by hand requires a daemon restart so the cached runtime re-reads the
> config. Configuring the model/providers via `idea setup model …` or the web UI **Settings** reloads it
> for you.

### Fields

| Field | Meaning | Default |
|---|---|---|
| `executor.kind` | `auto` \| `internal` \| `container` \| `omp` \| `hermes` \| `acp` \| `openhands` | `auto` (unset) |
| `executor.image` | Docker image containing the agent (`omp` / `hermes` / `acp`) | the pinned Hermes image for `hermes`; none for `omp`/`acp` (required) |
| `executor.model` | Coding model for the agent, as `provider/model` | falls back to the default-model chain |
| `executor.acp.command` | The ACP agent's argv inside the image; `{model}` / `{bare_model}` are substituted | none (required for `acp`) |
| `executor.acp.key_env` | Name the provider key is exposed under inside an `acp` container | the provider's own variable |
| `executor.acp.timeout_seconds` | Bound on one ACP prompt turn; then `session/cancel`, then kill | `840` |
| `executor.openhands.*` | The Agent Server, its session-key variable and agent (see [OpenHands Agent Server](#openhands-agent-server-kind-openhands)) | none (`url` required for `openhands`) |
| `executor.mcp_servers` | MCP servers handed to an `acp` agent (see [MCP servers](#mcp-servers-acp-only)) | none |

The per-role model map `models.implementer` overrides `executor.model` if both are set.

## Any Agent Client Protocol agent (`kind: acp`)

The `acp` kind drives any agent that speaks the [Agent Client Protocol](https://agentclientprotocol.com)
— JSON-RPC 2.0 over stdio — instead of a CLI with a bespoke argv. That covers Claude Code
(`claude-agent-acp`, from `@agentclientprotocol/claude-agent-acp`, formerly `@zed-industries/claude-code-acp`), Codex (`codex-acp`), Gemini CLI
(`gemini --experimental-acp`), OpenHands (`openhands acp`) and OpenCode. There is no canonical image
for any of them: build one with the agent installed and pass it with `--image`.

```bash
idea setup executor --kind acp --image ghcr.io/your-org/claude-acp:1 \
  --acp-command 'env ANTHROPIC_MODEL={bare_model} claude-agent-acp' --model anthropic/claude-sonnet-5 --yes

# argv with arguments: whitespace-separated words, or a JSON array when an argument has a space
idea setup executor --kind acp --image ghcr.io/your-org/gemini:1 \
  --acp-command "gemini --experimental-acp -m {bare_model}" --acp-key-env GEMINI_API_KEY \
  --model gemini/gemini-3.6-flash --yes
```

Setup verifies the image the ACP way: it starts the command in the hardened container with no
network and no key (the probe's isolation is in [`security-model.md`](security-model.md)), sends
`initialize`, and requires a protocol-version-1 answer (an ACP
adapter need not implement `--version`, so the CLI-presence probe Hermes and OMP use does not
apply). `--smoke` then runs the same trivial task Hermes's smoke runs, through the agent.

How a run works. The agent runs in the same hardened container as Hermes and OMP (see the security
section below), attached with `docker run -i --rm`, and the harness is its ACP client:

1. `initialize` — the harness advertises `fs.readTextFile` and `fs.writeTextFile`, and nothing else.
   `terminal` is **false**: the agent runs its own commands inside its own container, and a client
   terminal would run them on the host. An agent that calls `terminal/*` anyway gets
   method-not-found. A protocol version other than 1 fails the run.
2. `session/new` with `cwd: /work` and the configured `mcpServers`.
3. `session/prompt` with the implementation brief. The run succeeds on `stopReason: end_turn`; any
   other stop reason, an agent that exits, or a JSON-RPC error fails it with the reason.

While the turn runs:

- **`fs/read_text_file` and `fs/write_text_file` are confined to the work root.** The path must be
  absolute and under `/work`; it is cleaned (`/work/../etc/passwd` is refused) and then resolved on
  the host, symlinks included, so a link inside the work root pointing out of it is refused too.
  Refusals answer `-32602` and are written to the agent output.
- **`session/request_permission` is answered without asking anyone**: `allow_once` when offered,
  else `allow_always`, else `reject_once`/`reject_always`, else `cancelled`. The container is the
  boundary, exactly as Hermes's `--yolo` and OMP's `--auto-approve` are. Every request and its answer
  is recorded on the run manifest (`executor.permissions`), so nothing approved on your behalf is
  invisible. With the command guard on, `allow_always` is never chosen for a command (the agent
  would stop asking, and the guard would stop seeing its commands): `allow_once` is preferred, and a
  command with no `allow_once` offered is refused so the agent asks per call. An agent that never
  offers `allow_once` for commands has all of them refused; set `executor.acp.disable_command_guard`
  for such an agent.
- **The one exception is the command guard.** A request for a clearly destructive shell command
  (`rm -rf` outside `/work`, a force push to `main`, `curl ... | sh`, `DROP DATABASE`, a write
  into `.git`, ...) is answered with the agent's reject option instead (or `cancelled`, when it
  offers none), the agent is told why as its next prompt turn, and the refusal is recorded with the
  deny code `command_blocked` (a `permission` run event with status `blocked`, and an
  `executor.permissions` entry with the rule and the redacted command). Likewise `fs/write_text_file` into `.git` is refused with `-32602` and the reason. This
  only covers what the agent *asks* about: an agent in an auto-approve mode never sends
  `session/request_permission`, and a command it runs that the guard would have refused is recorded
  as `not_asked` after the fact, not stopped. `executor.acp.disable_command_guard: true` turns it
  off. What it matches, how it parses, and its limits are in
  [`security-model.md`](security-model.md#command-guard-pre-execution).
- **Output** — the agent's messages, tool-call titles, permission answers, file writes and stderr —
  feeds the same live view and change-set `agent_output` as the other agents. Thought chunks are
  not kept. Known secret values (the key, MCP `value_env` values) are redacted.
- **Timeout and cancel.** After `executor.acp.timeout_seconds` (default one minute under
  the engine's attempt limit, `executor.timeout_minutes`: 840 s, or 59 minutes for a local model), or when the run is stopped, the harness sends `session/cancel`, waits 10 s for
  the agent to answer `cancelled`, then kills the container.

**The model.** ACP has no standard way to choose a model, so `executor.model` does two things: it
picks which provider key is forwarded (the same resolution as Hermes), and it is substituted into
`executor.acp.command` wherever `{model}` (`provider/model`) or `{bare_model}` appears. An agent
that reads its model from its own config or environment ignores it. The agent talks to its own
vendor's API directly; a `providers:` base URL override does not apply to it.

**The key's name.** The provider key is forwarded under the provider's own variable unless
`executor.acp.key_env` renames it — Gemini CLI reads `GEMINI_API_KEY`, not the `GOOGLE_API_KEY` the
`gemini` provider uses. Docker reads the value from its own environment (`-e NAME` with no value), so
it never appears in the `docker run` argv.

**What is verified.** The protocol handling is tested against a fake ACP agent (handshake, file
writes, permission requests, path-escape refusal, timeout, cancel), and the production transport
against a real Docker container running a shell ACP agent. One real agent has been run end to end:
Claude Code over ACP (`@agentclientprotocol/claude-agent-acp` 0.95.0, in a locally built image)
with `anthropic/claude-sonnet-5` passed `--smoke` on 2026-11-29 and ran a full autopilot release
to a merge, with this command:

```yaml
executor:
  kind: acp
  image: <your claude-agent-acp image>
  model: anthropic/claude-sonnet-5
  acp:
    command: [env, "ANTHROPIC_MODEL={bare_model}", claude-agent-acp]
```

`claude-agent-acp` reads its model from `ANTHROPIC_MODEL`, so the command sets it from
`executor.model`. The agent reports its running cost in ACP `usage_update` messages, so its spend is
counted in the initiative's costs, the budget cap and the run report (real run 11: $0.27 for two
agent runs). The check matches the agent and the model variable in `executor.acp.command`, not the model
alone: another ACP agent with the same model, or `claude-agent-acp` without `ANTHROPIC_MODEL`, is
still reported as untested. Run `--smoke` before relying on one.

### MCP servers (acp only)

`executor.mcp_servers` hands MCP servers to an ACP agent in `session/new`, in ACP's own shape:

```yaml
executor:
  kind: acp
  image: ghcr.io/your-org/claude-acp:1
  acp:
    command: [claude-code-acp]
  mcp_servers:
    - name: github                     # stdio: runs INSIDE the agent's container
      command: github-mcp-server
      args: [stdio]
      env:
        - name: GITHUB_PERSONAL_ACCESS_TOKEN
          value_env: GITHUB_TOKEN      # the NAME of a variable; never the token itself
        - name: LOG_LEVEL
          value: info                  # a literal, for a non-secret setting
    - name: docs                       # http (or sse): reached by the agent over the network
      type: http
      url: https://docs.example.com/mcp
      headers:
        - name: Authorization
          value_env: DOCS_MCP_AUTH
```

The trust tradeoff, which you take on per server:

- **A stdio server runs inside the agent's container**, as the agent's child — with the same
  isolation, the same unrestricted egress, and the same auto-approved permissions. Its binary must
  be in the image. It is as trusted as the agent itself.
- **An http/sse server is reached by the agent**, which sends it whatever its `headers` carry. The
  agent must advertise `mcpCapabilities.http` (or `sse`); if it does not, the run fails rather than
  silently dropping the server.
- **Secrets are never inline.** Each `env`/`headers` entry is either `value` (a literal) or
  `value_env` (the name of a variable). `harness.yaml` is committable, so a literal whose name looks
  like a credential (`*_TOKEN`, `*_KEY`, `Authorization`, …) or whose value matches a known credential
  format is refused when the config loads. `value_env` is resolved like a provider key — the
  daemon's environment, then the project's `.env` — and one that is set in neither stops the run
  before the container starts, naming the variable. The resolved values travel to the agent in the
  `session/new` message on its stdin, never in argv, and are redacted from its output.
- The agent can use every server you list, for anything, with nobody approving the call. List only
  servers whose reach you would grant the agent directly.

`mcp_servers` on any kind other than `acp` is reported by `idea config validate` and `idea doctor`
as unused, rather than ignored silently.

### API key

The executor resolves the *name* of the key's environment variable from the model's provider — a
built-in preset (e.g. `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`) or a custom
`providers.<name>.api_key_env`. It then reads that variable the same way the model registry does for
every other model call: **the daemon's own process environment first, then the project's `.env`**
(`internal/workflow/execute.go`'s `lookupKey`, wired into the executor via `SetKeyLookup`). The value
is forwarded into the container via a `0600` env-file, so the secret never appears in the `docker
run` argv and is never written to state.

> An earlier revision of this page said `.env` **does not reach the agent** — true before
> `979e0d0`, and stale ever since: since that commit, a key that lives only in `.env` is enough,
> with no separate step for the agent. If a keyed provider's key is set in neither the daemon's
> environment nor `.env`, the run stops before the container starts, naming the variable. The easy
> path is `idea setup key set <provider>` (prompts, writes `.env`, reloads — no restart, no shell
> history). If you set or change the environment variable itself (rather than `.env`), the daemon
> still needs a restart to pick it up:
>
> ```bash
> export ANTHROPIC_API_KEY=...   # before the daemon starts
> idea daemon stop               # then any command restarts it with the variable set
> ```
>
> If the provider cannot be resolved at all, the run stops before the container starts, naming the
> model it could not resolve — it never falls back to some other provider's key.

## OpenHands Agent Server (`kind: openhands`)

The `openhands` kind hands the agent run to an [OpenHands Agent
Server](https://docs.openhands.dev/sdk) — a separate execution plane, usually on another machine —
while idea-harness stays the control plane: the task, the change set, its review, approval and
apply never leave here. It is **opt-in only**. `auto` never resolves to it, because the work root
and (unless withheld) the provider key leave the machine; what exactly leaves, and what is checked
on the way back, is in [`security-model.md`](security-model.md#the-remote-execution-plane-openhands).

```bash
export OPENHANDS_API_KEY=...          # the server's session key (or put it in .env)
idea setup executor --kind openhands --url https://agents.example.com \
  --model anthropic/claude-sonnet-5 --yes

# an ACP agent the server's image carries (claude-agent-acp, codex-acp, gemini-cli)
idea setup executor --kind openhands --url https://agents.example.com \
  --agent acp --acp-command claude-agent-acp --model anthropic/claude-sonnet-5 --yes
```

Setup refuses a plain-http URL to another host, checks that `GET /server_info` answers and that
the session key is accepted (an authenticated `GET /api/conversations/count`), prints what leaves the
machine, and writes:

```yaml
executor:
  kind: openhands
  model: anthropic/claude-sonnet-5     # passed to the server's agent as its LiteLLM model
  openhands:
    url: https://agents.example.com
    api_key_env: OPENHANDS_API_KEY     # the variable's NAME; default shown
    agent: openhands                   # or acp, with acp_command
    # workspace_dir: /workspace/idea-harness
    # withhold_provider_key: true      # the server supplies its own model key
    # max_iterations: 100
    # timeout_seconds: 840
```

`--smoke` runs the shared trivial task on the server. `idea doctor` re-checks the server and key on
every run (a warning, not a failure). Field reference: [configuration.md](configuration.md).

**The model.** For the server's own agent, `executor.model` becomes the agent's LLM: the six
built-in providers already use LiteLLM's prefixes (`anthropic/…`, `openai/…`, `gemini/…`,
`deepseek/…`, `openrouter/…`, `ollama/…`), and a custom OpenAI-compatible provider goes through
`openai/<model>` with its `base_url`. An Ollama at `localhost` only works when the server runs on
this machine — the server's localhost is its own. An ACP agent on the server chooses its model its
own way; its provider key reaches it as a conversation secret under the provider's variable name.

### How a run works

1. **Up.** The work root — the seeded copy of the workspace — is packed as one tar.gz of exactly
   the files the engine's own snapshot sees, uploaded (`POST /api/file/upload`), and unpacked on
   the server into `<workspace_dir>/<conversation-id>` with one `tar -xzf`
   (`POST /api/bash/execute_bash_command`).
2. **Run.** `POST /api/conversations` creates the conversation with that directory as its
   workspace and the implementation brief as its initial message, which starts the agent. The
   confirmation policy is left at the server's default, `NeverConfirm` — the same auto-approve the
   local agent kinds run with.
3. **Follow.** A watcher ingests events through `GET /api/conversations/{id}/events/search` from a
   stored cursor, and the event websocket (`/sockets/events/{id}`) only wakes it up; without the
   socket it polls every 2 s. Agent messages, tool calls, failing tool results and errors become
   compact, redacted lines — the live view and the change set's agent output — and thoughts are not
   kept. `finished` completes the run; `error`, `stuck`, a pause or a confirmation request nobody
   here will answer fail it, with the agent's own error text.
4. **Down.** `GET /api/file/archive?format=tar.gz` brings the directory back. It is unpacked into a
   staging directory and validated before anything in the work root changes, then mirrored in: a
   file is deleted locally only if it was uploaded and is gone on the server (a file the archive
   route's default excludes leave out is fetched on its own, not read as deleted). From here the
   pipeline is the one every agent uses: snapshot, diff, secret sweep, checks, review.

Why a tarball: per-file transfer is thousands of requests and leaves a half-copied tree on a crash;
the archive route's `git-delta` format needs a repository on the server (the work root has no
`.git`, deliberately) and a patch applier here, when the engine computes its own diff anyway; and
the bash route returns only the last 1 MiB of output, so it cannot carry files back.

### Durable runs: idempotency, restarts, cancel

Every run is a row in `remote_runs` (the project's `state.db`): local id, remote conversation id,
server URL, status, event cursor, idempotency key, timestamps, and the compact progress log.
`idea runs remote [<initiative>] [--all] [--json]` (listed in `idea help` once `experimental.openhands` is set; it works either way) lists them (task, status, attempt, server,
conversation id, last event, error), as do `GET …/initiatives/{id}/remote-runs` and the run panel's
**Remote runs** when the run's executor is `openhands`.

- **Idempotent dispatch.** The key is a hash of (task, attempt), where the attempt number counts
  the task's runs that are already over, so a retry after a crash computes the same key and finds
  the same row. The conversation id is derived from the key, and the server treats a create with an
  existing id as "return it" — so a crash between "create sent" and "id recorded" still cannot
  start a second conversation. Every dispatch step is idempotent (the unpack starts with `rm -rf`).
- **Daemon restart.** Stopping the daemon fails the Execute operation, as for any kind, but does
  **not** stop the remote run: the daemon lets go of it first. The next daemon re-attaches to every
  run not yet over (once per project, in the background), catches up on the events it missed from
  the cursor — each exactly once — and follows it to the end. A finished run waits for the task's
  next `idea run`, which collects its files instead of starting again — as long as the freshly
  seeded work root still matches what was uploaded; if the workspace changed meanwhile, the stale
  run is retired (and interrupted on the server) and a new attempt starts.
- **Vanished.** A conversation the server no longer has (deleted, or a server restarted without
  persistence) fails the run with that reason; the next execute starts a new attempt.
- **Cancel.** `idea cancel` / Stop marks the run cancelled, interrupts it on the server
  (`/interrupt`, then `/pause` as the fallback), and brings back what the agent had written so
  the next run can continue from it, as Stop does for a local agent.
- **Retries.** Network errors, timeouts, 408/429 and 5xx are retried with exponential backoff
  (up to 5 tries per call; a watcher keeps retrying until the run's timeout). 401/403 and 404 are
  answers, not outages, and are never retried.
- **Timeout.** `timeout_seconds` (default one minute under the engine's attempt
  limit, `executor.timeout_minutes`: 840 s, or 59 minutes for a local model) is
  measured from dispatch; past it the run is interrupted on the server and failed.
- **The engine lock.** `idea run` holds the engine's lock while it waits on its own run, as it
  does for every kind. Reconciliation and the watchers never take it: they write only their own
  `remote_runs` rows.

### API version, and what is confirmed

Written against **openhands-agent-server v1.54.0** (OpenHands/software-agent-sdk, released
2026-10-09; image `ghcr.io/openhands/agent-server:1.54.0-python`), from the server's own routers
(`openhands-agent-server/openhands/agent_server/*_router.py`, `sockets.py`) and the SDK's remote
client. Setup and doctor report a server on another version as a warning, not a refusal.

| Part | Status |
|---|---|
| `X-Session-API-Key`; websocket first-frame auth; 401 on a wrong key | Confirmed from source |
| `GET /server_info`, `GET /api/conversations/count`, `GET /api/conversations/{id}`, `execution_status` values | Confirmed from source |
| `POST /api/conversations` with a client-chosen `conversation_id` (201 new / 200 existing), `initial_message.run` starting the agent, default `NeverConfirm` | Confirmed from source |
| `Agent` spec: `llm.model/api_key/base_url`, tools by registered name (`terminal`, `file_editor`, `task_tracker`); `ACPAgent` with `acp_command` | Confirmed from source |
| `/interrupt`, `/pause`; `events/search` parameters and `{items, next_page_id}` shape | Confirmed from source |
| `POST /api/file/upload?path=` (field `file`), `GET /api/file/download?path=`, `GET /api/file/archive?format=tar.gz`, `POST /api/bash/execute_bash_command` | Confirmed from source |
| `events/search` `page_id` starts a page **at** that event (inclusive) | Confirmed against the real image |
| Archive entries rooted under the directory's base name, plus an `archive_manifest.json` of metadata the route appends at the root (left out of the work root; a real file of that name is fetched on its own) | Confirmed against the real image |
| `tar` present in the server image; a missing file answering 404 on download; `interrupt` on an unknown conversation answering 400, not 404 | Confirmed against the real image |
| A wrong session key refused; a conversation with a bad model key settling as `error` with the provider's own message | Confirmed against the real image |
| A conversation secret serialised as `{"kind": "StaticSecret", "value": …}` (only `agent: acp` sends one) | Assumed (`acpSecrets`) |

**What is verified, and what is not.** The behaviour is tested against a fake Agent Server
(`internal/executor/ohfake`, which mimics the real archive layout): the file round trip, idempotent
re-dispatch, a restart with reconciliation, a stale base, a vanished conversation, cancel, 5xx
retries, auth failure, plain-http refusal, timeout, redaction, archive safety, and an `idea run`
whose returned files go through the secret sweep. The protocol is also tested against the real
`ghcr.io/openhands/agent-server:1.54.0-python` image with no LLM key
(`TestOpenHandsAgainstRealAgentServer`, skipped unless the image is present locally): session-key
auth, upload and unpack, idempotent create, event ingestion, the run settling on the provider's
auth error, and the archive round trip. No run with a real model — an agent actually editing files
on a real server — has been made, so every `openhands` combination is reported as untested; run
`--smoke` before relying on one.

## Smoke test

**From the web UI:** Settings → Executor → **Run smoke test**. The daemon runs a trivial task
through the configured agent, which must write one file. It uses the daemon's own configuration and
keys (its environment, then the project's `.env`), so it tests what a real run will use. It makes
one small real model call. The last result stays on the Settings page. The same test is
`POST /api/v1/projects/{projectId}/executors/smoke`.

**From the CLI:** `idea setup executor --kind hermes --model <provider/model> --smoke --yes`
runs it in your terminal's environment, which is not always the daemon's. `--model` is optional
here too: omit it and the smoke uses the configured default model.

**In CI:** [`scripts/agent-smoke.sh`](../scripts/agent-smoke.sh) runs a real Hermes coding task end-to-end in
the isolated container and asserts that it produces a real file diff. It is **opt-in**: it requires
`HERMES_IMAGE` and `AGENT_MODEL` (plus a model API key), which are repository variables/secrets
rather than CI defaults — so it runs manually (workflow_dispatch), not on every push. Setting
`ACP_IMAGE` and `ACP_COMMAND` (a YAML flow sequence such as `[claude-code-acp]`, optionally
`ACP_KEY_ENV`) instead runs the same task through an ACP agent.

**A whole autopilot run, any model:** [`scripts/autopilot-real.sh`](../scripts/autopilot-real.sh)
runs one release end to end on a small Go project in a throwaway state directory (`idea new
--autopilot`, then `next`, `status`, `inbox`, `run`, `release approve`, and the project's own tests).
Every model is chosen per run: `--model <provider/model>` for every role, `--agent-model` for the
coding agent, and `--role <role>=<provider/model>` (repeatable) for one role, such as a hosted
`adversarial_reviewer` over a local default. `--list [provider]` prints a provider's live models
(Ollama by default: what is installed), and with no `--model` on a terminal it offers the installed
Ollama models to pick from. A local Ollama run costs nothing and needs no key:

```bash
scripts/autopilot-real.sh --list                                # installed Ollama models
scripts/autopilot-real.sh --model ollama/qwen3.8:latest         # all local, Hermes agent
scripts/autopilot-real.sh --model ollama/qwen3.8:latest \
  --role adversarial_reviewer=anthropic/claude-sonnet-5 --cap 1   # local, one hosted reviewer
```

The agent is Hermes unless `--executor acp --acp-image … --acp-command …` names an ACP agent.
`--cap` (default $2) bounds hosted spend; `--minutes` defaults to 90 for an Ollama agent and 30
otherwise. `auto_merge` is off unless `--auto-merge`, so the run stops at the release and the
script approves it. It is not part of `make ci`.

## Watching and stopping a run

While the agent runs, the Build page's running card shows the **run panel** (see
[ui.md](ui.md#run-panel)): what the agent is doing now, its tool calls, the files it has written
with line counts, the permissions answered for it, tokens, cost and elapsed time, and any error. It
is fed by the run's normalized event stream ([api.md](api.md#run-events)), which every executor
produces at the grain it can:

| Executor | Where its events come from |
|---|---|
| `acp` | The agent's own `session/update` notifications (messages, tool calls and their updates, plans, thought markers), its `fs/write_text_file` calls with +/- counts against the previous content, and every permission answer. |
| `openhands` | The Agent Server's events, ingested by the run's watcher from the same cursor as the progress log (so exactly once, across daemon restarts): actions, observations, the agent's messages, errors, status, and a `stats` update's running cost turned into deltas. |
| `hermes`, `omp`, `container` | Coarse: each new line of the agent's output tail is an action, a work-root scan (size and mtime, every 2 s) reports files as they change, and status changes become events. |
| `internal` | A few synthetic events: started, one per phase, the placeholder file. |

Whatever the executor, once the agent finishes the engine adds the authoritative file list from its
own diff, with +/- counts, then the checks and review stages and the change set it produced. The
agent's raw output (the last 100 lines, secrets redacted) is still there under "Agent output", and
stays on the change set when the run finishes.

### Steering a running agent

The run panel's note box sends a note to the agent while it runs (`POST …/runs/{runId}/steer`).
What happens depends on the executor:

| Executor | Steering | How |
|---|---|---|
| `acp` | Yes | Queued and sent as the agent's next `session/prompt` turn, in the same session, once its current turn ends. ACP defines no concurrent prompts in a session ("once a prompt turn completes, the Client may send another `session/prompt`"), so a note is never sent mid-turn. **Interrupt the current step** ends the turn first with `session/cancel` - which the agent must answer with `stopReason: cancelled` - then sends the note at once. |
| `openhands` | Yes | Sent into the conversation as a user message (`POST /api/conversations/{id}/events`, `SendMessageRequest` with `run: true`); the agent reads it at its next step. Sent once, never retried, so it cannot arrive twice. |
| `internal`, `container`, `hermes`, `omp` | No | The reply is `steering not supported by <kind>`. The note is held and appended to the task's **next** run's brief, the same way the rerun note on execute is. |

A note sent while an agent is finishing (its session already over) is held for the next run too.
Every note is recorded as a run event and on the run manifest's executor provenance. Held notes are
stored in the project's state (redacted), so a daemon restart keeps them, and the next run of the
task takes each one exactly once; until then the run panel lists them. **Stop** is the running
card's Stop button (the operation's cancel), unchanged.

From a terminal, the same two things:

```sh
idea watch --events current --follow        # the run panel's events, tailed live until the run ends
idea steer current "also update the README" --interrupt
```

`current` is the initiative's running agent run, else its most recent one (the newest initiative,
or name one after it); a run id works too. `idea watch --events` pages what is stored, then with
`--follow` streams the rest, resuming after its last event when the connection drops; `--json`
prints one event object per line. `idea steer` prints what became of the note (`delivered`,
`queued` or `next_run`); a run that is not running is a conflict (exit 4) whose hint is
`idea run --note`, which carries a note on the task's next run.

### Open in OpenHands

An Agent Server serves no UI of its own. If you also run an OpenHands web UI that shows the server's
conversations, set `executor.openhands.ui_url` and the run panel links each run to
`<ui_url>/conversations/<conversation id>`. Without it there is no link; the address is never
guessed.

### Run report

**Report (JSON)** / **Report (MD)** on the run panel download the run written down - its events,
the files it changed with line counts, the findings on its change set, cost, and the steering notes
- from `GET …/runs/{runId}/report?format=json|md|zip`. Everything in it is redacted.

**Stop keeps what the agent wrote.** When a run ends without a change set, the files the agent had
written are kept. That covers Stop, a failure, a timeout and the daemon stopping. The next run of the
same task continues from them: the Run button reads "Continue TASK-n (N files from the stopped
run)". Carried files are applied only where your workspace has not changed since the stopped run.
The change set's `carried_over` finding lists what was carried and what was skipped.

Choose **Start over** to discard them and begin from the workspace. Over the API, that is
`DELETE …/initiatives/{id}/partial-work`. Kept files are also discarded when the next task is a
different one, and when a phase is reopened or the plan revised. Files that look like they hold a
secret are never kept, and the Build page says so.

The timeline's entry for a Stop reads "Run stopped: Execute initiative — Stopped by you" — never the
raw `context canceled` the daemon's own log records internally (review defect F: the two used to be
the same text, and "Execute initiative — context canceled" reads exactly like a crash for what was
actually your own action). `daemon.log` and `GET /operations/{id}` still carry the real underlying
error for debugging; only the timeline's human-facing detail is replaced.

## Agent spend

`GET .../initiatives/{id}/costs` reports the deterministic pipeline's model-call spend precisely
(every phase call goes through the harness's own model registry, which always knows the price). The
coding agent's own spend is different: OMP/Hermes run as an opaque subprocess in a container, and the
harness only has whatever that subprocess printed to stdout (redacted, kept as the change set's
`agent_output`) to work with.

First, the cost the agent run reported itself as structured events: an ACP agent's `usage_update`
(`cost.amount`, a running total; `claude-agent-acp` sends its `total_cost_usd`) and an OpenHands
watcher's metrics are stored as `cost` run events. When every agent run of the initiative reported
a dollar cost this way, their sum is the agent spend. A run whose events carry only token counts
does not count. The figure is the agent's own claim and is not verified (an event above $100 is not
believed); see [security-model.md](security-model.md).

Otherwise the harness tries two things, in order, against that text:

1. An explicit dollar figure ("cost: $0.42", "total cost: $1.20") — used verbatim.
2. Failing that, a reported token count (`input_tokens`/`output_tokens`, or the OpenAI-shaped
   `prompt_tokens`/`completion_tokens`) — priced against the model catalog's own per-token rates
   (`internal/model/pricing.go`, the same table `review.max_cost_usd` enforcement uses), via
   `model.CostUSD`.

None is guaranteed: an agent that reports none leaves `agent.usd: null` with
`agent.note: "agent spend not measured"` (`idea status` and the UI both show this as a caveat next
to the total, not as a silent zero — review defect #5). A run's total cost is only ever reported
once EVERY agent run in the initiative was priced one of these ways; a partial sum would
understate the real spend, which is worse than admitting it is not measured.

**Spending caps count only what is measured.** A [budget](configuration.md#budget) is checked
before the agent starts, for every kind, so a cap that is already reached stops the run before it
is dispatched. But an agent run whose spend was not measured adds nothing to the meter: with Hermes
or OMP the cap bounds the pipeline's own model calls, not the agent's, and the budget view says so
(`agent_not_counted`). Any agent whose output carries a cost line or its token counts (the two
rules above) is counted, whatever its kind.

**Verified (no flag to wire).** `--usage-file` was checked against the real pinned image
(`nousresearch/hermes-agent:v2026.5.16`): `hermes chat --help` lists no such flag, and neither
`cli.py` nor `hermes_cli/` in the image contain `usage-file`/`usage_file`/`usage file` at all. It
is not a `hermes chat` option in this version, so the stdout-scraping above is not a placeholder —
it is the only thing the pinned image offers, and it stays.

## Live output during a run: what "silent for minutes" is, and is not

A real founder-journey run watched the live output view (`GET .../agent-output`, backed by `docker
logs --tail N` against the agent's own container — see `SandboxedAgentExecutor.tailLogs` in
`internal/executor/agent.go`) go silent for 3.5+ minutes while Hermes was generating code, then Stop
was clicked. This was investigated as a possible Hermes stdout-buffering problem — the concern being
that a CLI built for an interactive terminal (spinners, progress lines) might fully buffer its output
when stdout is a pipe rather than a TTY, so nothing reaches `docker logs` until the process exits or
an internal buffer fills.

Checked against Hermes's own published CLI reference
(`https://hermes-agent.nousresearch.com/docs/reference/cli-commands` and `.../faq`), as this document
insists on for every other Hermes argv detail after the `--in`/`--usage-file` incidents above:

- Real, documented `hermes chat` flags exist for output verbosity and format: `-v`/`--verbose`,
  `-Q`/`--quiet` (suppresses cosmetic output), and `--format stream-json` (structured JSONL "for
  machine consumption"). A `display.tool_progress` setting (`off`/`new`/`all`/`verbose`) also exists,
  but only in `~/.hermes/config.yaml` — there is no CLI flag for it.
- **None of Hermes's own documentation describes any flag, including these, as affecting output
  buffering or flush timing when stdout is redirected to a pipe or file rather than a TTY.** The docs
  distinguish TTY vs. non-TTY only for one thing — whether `hermes chat` stays interactive or answers
  and exits — never for I/O buffering.

Given that, wiring in `--format stream-json` (the most plausible-sounding candidate, since a
machine-consumption format is likely to be written incrementally) would be exactly the kind of
argv guess that has broken this integration silently before (`--in`, above). It would also be a much
larger change than this one question needs: `agent_output`'s consumers today — `scrubAgentLog`'s
noise filtering, the cost-scraping regexes above, and the plain-text UI/CLI rendering — all assume
free text, not JSON Lines, and switching formats would need to touch all three.

The 3.5-minute silence is equally, and more mundanely, explained by the agent genuinely having
nothing to show: `docker logs` only ever reflects what the container actually printed, and a coding
agent mid-generation between tool calls (or waiting on its own model's response) prints nothing to
print. The captured live-output snapshot from that exact run showed the agent still in its read/
search phase (`search_files`, `read_file`, `session_search`) with no write yet at the moment of Stop
— consistent with slow generation, not a buffering bug caught in the act.

**Verified (not a bug).** Confirmed against the real pinned image's source
(`nousresearch/hermes-agent:v2026.5.16`): Hermes force-flushes its output — `sys.stdout.flush()`,
`out.flush()` and a `_flush_stream()` path in `cli.py` — and `hermes chat --help` exposes no
`--format stream-json` or other buffering-adjacent flag. The "silent for minutes" is the agent
genuinely printing nothing mid-generation (waiting on its model between tool calls), not a flush
defect, so no flag is added.

## Toolchains: the agent's image doesn't need one, and shouldn't install one

The OMP/Hermes agent image only needs to contain the agent CLI itself. It does **not** need a Go,
Node, Python, or Rust toolchain: the harness runs its own build/test checks after every task, in a
*separate*, network-isolated sandbox (`check.image`, `internal/executor/sandbox.go`) — never inside
the agent's own container. `network: disabled` in `harness.yaml` does not change this either way; see
[`configuration.md`](configuration.md#harnessyaml) for what that setting actually governs.

A real run surfaced the failure mode this invites: given network egress (which the agent container
has, deliberately, to reach its own model API — see
[`security-model.md`](security-model.md#what-this-does-not-protect-against)) but no toolchain, an agent asked to
verify its own Go code ran `go build`/`go test` by downloading a full Go toolchain into the
workspace. That toolchain (~14,300 files under `.tools/`) then got swept up as though it were part
of the change set, which is a separate, now-fixed defect (see the `.gitignore`-aware collector and
sanity cap in `internal/fsdiff`). The right fix is upstream of that: the implementation brief
(`runPlanner`, `internal/workflow/execute.go`) now names the harness's own detected (or configured)
build/test commands and tells the agent not to install a toolchain, compiler, or SDK to verify its
own work — the harness already will, right after.

**Deliberate, not a gap.** Giving the agent container a toolchain (a read-only bind mount of the
check image's toolchain, or running the agent from the check image's base) is *not* implemented on
purpose: it would hand the auto-approving agent the very thing it must not have — a way to run its
own unbounded build/test/compiler commands inside its egress-enabled container, re-introducing the
downloaded-toolchain bloat and undermining the "the harness runs checks in its own network-isolated
sandbox" split that this section exists to preserve. The primary mitigation stands: the
implementation brief names the harness's own build/test commands and tells the agent not to install
a toolchain. Revisit only if a real run shows the agent still installing one despite the brief. A
project that decides otherwise can opt in with an image it builds itself; see
[Adding a toolchain to the agent image](#adding-a-toolchain-to-the-agent-image-opt-in).

### Adding a toolchain to the agent image (opt-in)

The default stays as described above. But a weaker model, a local one especially, writes better code
when it can compile and run its own tests, and the pinned Hermes image has no Go, Node or Python.
If you choose to give it one, build a **derived image of your own** — nothing is installed at run
time, and nothing in the harness changes — and point `executor.image` at it. This is an explicit
trade: the agent can then run its own build and test commands inside its egress-enabled container,
which the section above argues against. Do it knowingly, for a project whose code you would let
the agent run anyway.

A Go project, on the pinned Hermes image (read the current pin from `defaultHermesImage` in
`internal/executor/verify.go`, or from `idea setup executor` output):

```dockerfile
FROM nousresearch/hermes-agent:v2026.5.16@sha256:b6e41c155d6bfce5ad83c5d0fec670086db8a43250e4511c9474134be5482d33
COPY --from=golang:1.25-bookworm /usr/local/go /usr/local/go
ENV PATH=/usr/local/go/bin:$PATH \
    TMPDIR=/tmp/agent-home \
    GOCACHE=/tmp/agent-home/.gocache \
    GOPATH=/tmp/agent-home/go \
    GOTOOLCHAIN=local \
    GOFLAGS=-buildvcs=false
```

```bash
docker build -t idea-local/hermes-go:v2026.5.16-go1.25 .
docker run --rm --entrypoint go idea-local/hermes-go:v2026.5.16-go1.25 version   # prints the Go version
idea setup executor --image idea-local/hermes-go:v2026.5.16-go1.25 --model <provider>/<model> --yes
```

Three settings are not decoration. The agent container's root is read-only and its `/tmp` is a
`noexec` tmpfs, so `go test` cannot run the binaries it builds there; `/tmp/agent-home` is the
writable bind mount the executor gives a Hermes agent as its `HOME`, so Go's temp files and caches
go under it. `GOTOOLCHAIN=local` stops `go` downloading another toolchain the way the section above
describes, and `-buildvcs=false` avoids the "dubious ownership" git error from the host-uid mount.
For another language, copy its toolchain in the same way and give it a cache and temp directory
under `/tmp/agent-home`.

`scripts/autopilot-real.sh --agent-toolchain go` does exactly this for a real autopilot run: it
builds `idea-local/hermes-go:<hermes version>-go1.25` from the pinned image, checks that `go
version` runs in it, and sets `executor.image`. The first build pulls the Hermes image (several GB).
`idea doctor` warns when the project has a `go.mod` and the configured agent image, already pulled,
has no `go`; it never pulls the image to find out.

The same brief also tells the agent that when a build or test check fails it must fix the cause,
and not skip, delete, focus or weaken tests or checks, or add lint/type-check suppressions to make
one pass. That is the warning; the gate is the `suppression` finding the harness raises when a
change set does it anyway ([security-model.md](security-model.md#suppression-markers-need-an-explicit-sign-off)).

### What the next run is told when a check failed

When a change set is rejected because its `build` or `tests` check failed, the task's next run gets
the failure in its brief, so the agent can fix it without you relaying it. The brief gains one
section, "Result of the previous attempt (CHG-n), verified by the harness", after the plan and
before any `--note` (`priorCheckFeedback`, `internal/workflow/checkfeedback.go`). It is separate
from the note: the run's recorded note is still only what a person wrote. The run view shows it as
one harness message, "Check results from CHG-n". Per failed check it has:

- the verdict, `build: FAIL (exit code 1)`, followed by "Baseline not measured", because the
  harness does not run the check on the code before the change (an opt-in baseline run is
  deferred), so it cannot say whether the failure is new;
- an excerpt that starts at the root cause: for `go test -json`, the failing tests' own output
  (build failures first); otherwise the first compiler, `tsc`, `FAIL`, `●`, `panic:` or
  `Traceback` line with the lines around it, then later matches; with no match, the start of the
  output. At most 3 KiB per check and 6 KiB in all, shown as fenced data the agent is told is not
  an instruction;
- "The previous attempt added <kinds>; do not do that again." when that change set also has
  `suppression` findings.

The excerpt is cut from the finding's stored Evidence, which has already passed the credential
sweep and the redactor, so the brief never carries more than the finding stores. That evidence is
capped when it is written: a build check keeps the first 2000 bytes of its output, so a build
excerpt can be no better than that, and a tests check keeps the first 2 MiB. Only the newest
change set counts, and a change set rejected for blast radius or a secret in its content ran no
checks and adds no section.

Output is passed on only if the check ran with no `/repo` mount and the credential sweep found
nothing in it; otherwise the section says the check failed and why the output is withheld. The
reasons are in [security-model.md](security-model.md#check-output-in-the-next-runs-brief) and the
recovery in [failure-modes.md](failure-modes.md#6-a-build-or-tests-check-failed).

## Security / trust tradeoff — read this before wiring an agent

The coding-agent container is sandboxed for **filesystem and process** isolation. The argv below is a summary; [`security-model.md`](security-model.md) is the canonical table of every executor kind against what each one actually passes:

- read-only root filesystem (`--read-only`); only the mounted `/work` and a `/tmp` tmpfs are writable
- `--cap-drop ALL`
- `--security-opt no-new-privileges`
- never as root: the daemon's own UID/GID; when the daemon runs as root, the UID/GID that owns the
  project root, or a fixed unprivileged `65532:65532` if that owner is root (the work root is
  handed to that user for the run and back afterwards — details in
  [`security-model.md`](security-model.md))
- bounded resources: `--memory 2g`, `--pids-limit 256`

But it is **not network-isolated**. The agent needs egress to reach its model API, so
`--network none` is deliberately omitted — see [`security-model.md`](security-model.md).
Concretely, the agent container:

- can reach the network,
- receives **its own provider API key** (forwarded in via env-file; for `acp`, via the docker CLI's
  environment), and
- runs in auto-approve mode — OMP with `--auto-approve`, Hermes with `--yolo`, an ACP agent by
  having every permission request answered `allow_once` — so it writes files and runs commands
  without asking you first. Of these, only `acp` has a pre-execution command guard (it refuses
  clearly destructive commands the agent asks about); OMP, Hermes and `openhands` have none, so for
  them the container is the only boundary. See
  [`security-model.md`](security-model.md#command-guard-pre-execution).

**A compromised or malicious agent image, or a prompt-injection attack through the task content,
could exfiltrate that API key or the generated data it can reach** — the sandbox does not block
network egress ([`security-model.md`](security-model.md) records this under what the execution
gateway does *not* protect against), and auto-approve means it acts without a human gate. Only wire agent images (and, for
`openhands`, Agent Servers) you trust, and prefer a scoped, rotatable API key you can revoke.

The canonical statement of what each executor kind isolates, and what none of them do, is
[`security-model.md`](security-model.md#what-this-does-not-protect-against). This page repeats the
agent-specific part because it is where you decide whether to wire one.

The deterministic `internal` executor has none of this exposure (no network, no key, no real code).
It is no longer the silent default: an unset `executor.kind` runs Hermes once a model key and
Docker are both present, so having both is the opt-in. Set `executor.kind: internal` if you want
the placeholder regardless.
