# Agent cost accuracy plan

Status: proposed. Supersedes nothing. Covers two requested items: #1 (pricing
for cached tokens) and #5 (exact agent spend from session logs). Reading the
code changed #5. The ACP and OpenHands agents already report usage over their
own protocols, but those numbers never reach `/costs` or the budget. Phase 1
below (5a) wires them in. It is a prerequisite for the rest and costs less than
anything else here.

Class (AGENTS.md): Standard for every item. Each one changes budget
enforcement behavior and adds fields to the API, but none changes the schema,
auth or architecture. 5b also reads agent-written files on the host, so it
needs a security review against `docs/security-model.md` before merge.

Inspiration: a Swift app's `AgenticUsagePricing.swift` and
`AgenticUsageLoader.swift`. They are unlicensed and untrusted. We take ideas
from them (rate shape, bounded line streaming, dedupe by message id) and copy
no code and no numbers.

## Review outcome (2026-11-08)

CTO and CPO adversarial reviews. Verdict: approve with changes. These changes override the body
below where they conflict.

- **P1 (CTO): failed and cancelled runs are never counted.** The run manifest is written only on
  the success path (`internal/workflow/execute.go:1274`), and `ListAgentRunStats` joins on
  `run_manifests` (`internal/store/runrepo.go:499`). Runs that failed, timed out or were stopped
  spent money but vanish from the count and the sum. 5a must write the manifest, with any
  `Result.Usage`, on every terminal path, and its acceptance tests must include a failed run.
- **P1 (CTO): token-only usage is not "measured".** ACP usage carries only input and output tokens
  (`internal/executor/acp_events.go:103`), which undercounts cached input. Until cache-aware pricing
  (Phase 2) lands, only an agent-reported dollar figure counts as measured; token-only results stay
  `agent_not_counted`. Sum usage across every `session/prompt` turn, since steering adds turns.
- **P1 (CPO): go/no-go before 5a, not only before 5b.** No one has confirmed that
  `claude-code-acp` sends usage at all. Start 5a with one real ACP smoke run that records whether
  usage arrives.
- **P1 (CPO): Hermes, the default executor, stays unmeasured.** State this as a non-goal of 5a, and
  keep the caveat visible wherever caps are shown.
- **P1 (CPO): README overclaims "spending caps"** (README "Why idea-harness" and "Guardrails"). Add
  the caveat that caps do not count agent spend for Hermes and OMP now, independent of this plan.
- **CPO:** add a release note and a "raise budget" path for initiatives that start stopping on
  `budget_exceeded` once 5a counts spend.
- **Order:** 5a first (with the changes above), Phase 2 cache pricing later (the harness's own
  calls only over-count today, the safe direction), 5b only if the go/no-go passes.

## 0. What the code does today (evidence)

| # | Finding | Where |
|---|---|---|
| E1 | `Pricing` has only `InputUSD`/`OutputUSD`. `CostUSD(model, in, out)` is the only pricing function. | `internal/model/pricing.go:9-12`, `:156-162` |
| E2 | `CostUSD` has five callers: the three providers, the stdout token scraper, and nothing else. | `anthropic.go:200`, `openai.go:205`, `gemini.go:201`, `internal/projection/costs.go:119` (plus `ParseAgentCostUSD` at `:101`, which takes dollars verbatim) |
| E3 | No provider response struct reads a cache field. Anthropic's struct has only `input_tokens`/`output_tokens`. OpenAI's has only `prompt_tokens`/`completion_tokens`. Gemini's has only `promptTokenCount`/`candidatesTokenCount`. `model.Usage` has no cache fields. A repo-wide grep for `cache_read`, `cache_creation`, `cached_tokens`, `cachedContentTokenCount` and `cache_control` finds nothing. | `anthropic.go:110-113`, `openai.go:125-128`, `gemini.go:101-104`, `model.go:54-58` |
| E4 | The harness never asks for Anthropic prompt caching (`cache_control` is never sent). For its own direct Anthropic calls, `input_tokens` is therefore the whole prompt and the cost is correct today. | grep, E3 |
| E5 | Two budget paths read model cost: `Engine.chargeUSD` (the `review.max_cost_usd` ceiling) and `BudgetStatus`/`checkBudget` (the initiative cap, which reads `projection.BuildCosts`). | `internal/workflow/engine.go:233`, `:608`, `:2285`; `internal/workflow/budget.go:91-143`, `:146` |
| E6 | Agent spend in `/costs` and the budget comes **only** from regex-scraping `change_sets.agent_output`. | `internal/projection/costs.go:84-136` |
| E7 | ACP already parses `usage_update` (a running dollar cost) and `session/prompt` `usage` (input/output tokens) into `RunEventCost` events. OpenHands parses `accumulated_cost` and token totals the same way. | `internal/executor/acp_events.go:103-117`, `:259-271`; `internal/executor/openhands_events.go:188-209`, `openhands.go:1060-1091` |
| E8 | Those cost events are summed only by the run report. `BuildCosts` never reads them, so a run can show a dollar figure in its run report while `/costs` says "agent spend not measured" and the budget sets `agent_not_counted`. | `internal/workflow/runreport.go:149-174` vs `costs.go` |
| E9 | Summing `run_events` would not fix E8. The store keeps 5,000 events per run (oldest dropped first) and only the newest 50 runs per project. | `internal/store/runevent.go:25-26`, `:104-117` |
| E10 | `executor.Result.Usage` exists but no executor fills it. The agent run manifest records only `DurationMS`. | `internal/executor/executor.go:133`; `internal/workflow/execute.go:1279` |
| E11 | **No coding agent kind runs on the host.** `acp` runs `docker run -i --rm` with a fresh per-attempt agent home bind-mounted as `$HOME`. The home is created next to the work root and deleted when the attempt finishes. Hermes gets the same mount. OMP keeps its image home. OpenHands runs on its agent server. | `internal/executor/acp.go:25-33`, `:973`, `:1085-1096`, `:897`; `agent.go:243-245`, `:274-317`; `docs/agents.md` "How a run works"; `docs/security-model.md` (agent home bullets) |

### Under-count or over-count today?

The answer depends on which path the cost takes.

- **Harness model calls, Anthropic direct:** exact. No caching is requested (E4).
- **Harness model calls, OpenAI / OpenRouter / Gemini:** over-count. These
  providers cache long repeated prompts automatically. OpenAI's
  `prompt_tokens` includes `prompt_tokens_details.cached_tokens`, and Gemini's
  `promptTokenCount` includes `cachedContentTokenCount`. The harness bills the
  cached part at the full input rate. That is conservative for a budget, but
  `/costs` overstates spend. *(Field semantics are the providers' documented
  behavior. Confirm them against a recorded response when implementing.)*
- **Coding agent, stdout scrape (E6):** this is where the error is large, and
  its direction depends on how the agent prints usage.
  - If the agent prints Anthropic-shaped usage, `input_tokens` excludes cache
    reads and writes. The scraper prices only the uncached tail, so it
    **under-counts**. This is the dangerous direction, because the budget lets
    the run go past its cap.
  - If it prints OpenAI-shaped usage, `prompt_tokens` includes the cached
    tokens. The scraper prices all of them at the full input rate, so it
    **over-counts**.
- **Coding agent, ACP / OpenHands:** counted as zero against the budget
  (E8), even when the agent reported an exact dollar figure.

**Worked example.** One coding-agent run on `claude-sonnet-5`, whose table
row is $2.00 in / $10.00 out per 1M tokens (`pricing.go`). An agentic session
re-reads its context every turn. Assume 50k uncached input, 4.0M cache-read,
200k cache-write (5 minute), and 60k output. Anthropic's published multipliers
are 0.1x input for reads and 1.25x for 5-minute writes (the same convention the
inspiration file uses). Re-verify them when implementing.

| Component | Tokens | Rate ($/1M) | Real cost |
|---|---:|---:|---:|
| uncached input | 50,000 | 2.00 | $0.10 |
| cache read | 4,000,000 | 0.20 | $0.80 |
| cache write (5m) | 200,000 | 2.50 | $0.50 |
| output | 60,000 | 10.00 | $0.60 |
| **total** | | | **$2.00** |

- Anthropic-shaped scrape (`input_tokens=50000`, `output_tokens=60000`):
  `CostUSD` gives 0.10 + 0.60 = **$0.70**. That is a 65% under-count, and the
  budget misses $1.30 per run.
- OpenAI-shaped scrape (`prompt_tokens=4250000`): 4.25 × 2.00 + 0.60 =
  **$9.10**, a 4.5x over-count.
- Through ACP with `usage_update` reporting $2.00: the run report shows $2.00,
  but `/costs` and the budget count **$0** (E8).

Conclusion: for the agent, which is where most of the money goes, today's
numbers are either missing or wrong by a large factor, in both directions.
Pricing cached tokens (#1) only helps once the cached counts reach `CostUSD`.
The highest-value fix is to count what the agents already report (5a).

## 1. Product judgment (both items)

- **User / job:** an operator who sets `budget.default_initiative_usd`,
  `idea budget --set` or `review.max_cost_usd`, and expects the cap to stop
  real spend. They read `/costs` to decide whether an initiative was worth it.
- **Outcome:** recorded agent spend matches the provider's own bill closely
  enough that the cap is trustworthy.
- **Primary metric:** the share of agent runs whose spend is measured, i.e.
  initiatives where `agent_not_counted` is false. Secondary: on the opt-in
  real-model smoke, the absolute error of recorded cost against the provider
  console stays within 10% for one Claude and one OpenAI run.
- **Alternatives considered:** (a) do nothing and keep the
  `agent_not_counted` caveat; it is honest but leaves the cap toothless for
  agents. (b) Route agents through a harness-owned metering proxy; exact for
  every kind, but it is new architecture (High impact), so it is deferred.
  (c) Ask OpenRouter for its per-request `usage.cost`; this only covers
  OpenRouter, so it goes under Open questions.
- **Non-goals:** fast-tier or priority pricing (the harness never asks for
  it), batch discounts, a historical usage dashboard, reading the operator's
  own `~/.claude` or `~/.codex` (see 5b), and invoice reconciliation.
- **Failure modes:** an unknown shape or a missing field must read as
  "not measured", never as $0. A cached count bigger than the prompt count
  must be rejected, not turned into a negative uncached count. A model whose
  cache rate is not verified must not be under-priced. A partial measurement
  across runs keeps today's rule (no total unless every run is measured).

## 2. Phased work items

### Phase 1: count what agents already report

**5a: Persist agent-reported usage on the run manifest and use it in `/costs` and the budget**
- Change:
  - `internal/executor/acp.go`: add a cumulative usage struct to `acpEvents`
    (`acp_events.go`): the last `usage_update` amount and the prompt-response
    `usage`. Return it in `Result.Usage` from `Collect`/`finish`.
    `internal/executor/openhands.go`: return the watcher's running totals
    (`totIn/totOut/totCost`) in `Result.Usage` the same way.
  - `internal/domain/types.go` `RunUsage`: add `CostSource string`
    (`json:"cost_source,omitempty"`). Values: `agent_reported_usd`,
    `agent_reported_tokens`, `output_scrape`, `session_log` (5b). Empty means
    not measured. It is needed because a measured $0 run (a local model) must
    not read as unmeasured.
  - `internal/workflow/execute.go:1279`: write `res.Usage` (tokens, cost,
    source) into the agent manifest next to `DurationMS`. If only tokens came
    back, price them with `model.CostUSD` against the harness's configured
    `modelSpec`. Never price against a model id the agent claims (this keeps
    the rule stated in `costs.go:104-117`).
  - `internal/store/runrepo.go` `ListAgentRunStats`: return per-run usage, not
    just counts.
  - `internal/projection/costs.go` `AgentCostFromRuns`: a run is measured by
    its manifest's `CostSource`. If the source is empty, fall back to the
    existing `agent_output` scrape. Keep "no total unless every run is
    measured", and count runs, not change sets.
  - `internal/workflow/budget.go`: rewrite the notes. "hermes and omp usually
    do not" stays true, but ACP/OpenHands runs that reported usage are now
    counted.
- Effort: M. Depends on: nothing.
- Acceptance: an ACP run that sent `usage_update` totalling $2.00 shows
  `agent.usd = 2.00` in `/costs` and in the budget's `agent_usd`, and
  `agent_not_counted` is false. A run that reported nothing still shows `null`
  with the note. This survives event pruning: test with more than 5,000
  events, and with the run outside the newest 50.
- Tests: `acp_events_test.go` (cumulative usage from a sequence of
  `usage_update` frames, non-USD currency ignored, a decreasing running total
  does not go negative); `openhands_events_test.go` (totals carried into
  `Result`); `projection` tests for mixed measured/unmeasured runs, a measured
  $0 run, and a manifest source preferred over the scrape; a budget test where
  the agent's reported spend crosses the cap and the next call is refused.
- API: additive. `RunUsage.cost_source`, and optionally `AgentCost.source`,
  in `docs/openapi.yaml` (RunUsage, AgentCost, RunReport cost). No route
  changes.
- Docs in the same change: `docs/agents.md` "Agent spend" (three sources, in
  order) and its spending-caps paragraph; `docs/configuration.md` Budget;
  `docs/api.md` where `agent_not_counted` is described; the `budget.go`
  header comment; CHANGELOG.

### Phase 2: price cached tokens

**1.1: Cache-aware `Pricing` and a usage struct that cannot double-count**
- Change:
  - `internal/model/pricing.go`: extend `Pricing` with `CacheReadUSD`,
    `CacheWrite5mUSD`, `CacheWrite1hUSD` and an optional `LongContext` tier
    (`ThresholdTokens`, plus a full set of rates above it). Add
    `CostFor(model string, u TokenUsage) float64`, where `TokenUsage` is
    `{Input (uncached), CacheRead, CacheWrite5m, CacheWrite1h, Output}`.
    `CostUSD(model, in, out)` stays as a thin wrapper
    (`CostFor(model, TokenUsage{Input: in, Output: out})`), so existing
    callers and tests do not change.
  - A tier applies when the **total prompt** (uncached + cache read +
    cache write) is above the threshold. That is how providers that publish
    tiers define it. Each tier row needs a provider source.
  - Rows without a verified cache rate take a **conservative fallback**: cache
    reads at the full input rate, cache writes at the highest published
    multiplier for that provider. Never 0.1x by default. The fallback can only
    over-count. Under-counting is the failure we are fixing.
- Effort: M. Depends on: nothing (it can land in parallel with 5a).
- Acceptance: the worked example above costs $2.00 through `CostFor` with
  verified Sonnet 5 rates. `CostUSD` returns the same values it does today for
  every existing test.
- Tests: `pricing_test.go`: a table test of `CostFor` per component; tier
  boundary at, just under and just over the threshold; fallback for an
  unverified row is never below the input rate. Extend
  `TestEveryCatalogModelIsPriced` (`pricing_test.go:40`) so every non-Ollama
  catalog model either has explicit cache rates or is listed in a named
  allowlist with a reason ("provider does not cache this model").

**1.2: Rates: where they come from and how they are checked**
- Source: the same one the existing comment cites (`pricing.go:18-24`):
  OpenRouter's `GET https://openrouter.ai/api/v1/models`. Its per-model
  `pricing` object carries prompt, completion and cache read/write prices.
  *(Confirm the field names on the day; do not trust this plan's memory of
  them.)* Cross-check each Anthropic, OpenAI and Gemini row against the
  provider's own pricing page, and write a dated source comment per block, as
  `modelMaxOutput` already does (`pricing.go:164-190`). This plan contains no
  rates. The numbers in the worked example are for illustration only.
- Verification: a new `go run ./internal/docsgen -pricing-check` (or a
  `make pricing-check` script) that fetches the OpenRouter models list and
  reports every row whose input, output or cache-read price differs by more
  than 1%. It runs **only by hand and is network-gated**. CI stays offline,
  and the check never rewrites the table automatically.
- Effort: S (data entry + comments) + S (check tool). Depends on: 1.1.
- Acceptance: every row added or changed has a dated source comment, and the
  check passes on the day of the change.

**1.3: Parse cache counts from provider responses (harness model calls)**
- Change:
  - `anthropic.go:110-113`: read `cache_read_input_tokens`,
    `cache_creation_input_tokens`, and `cache_creation.ephemeral_5m_input_tokens`
    / `ephemeral_1h_input_tokens` when present. `input_tokens` is already
    uncached. This is a no-op today (E4), but it becomes correct the day
    caching is turned on.
  - `openai.go:125-128`: read `prompt_tokens_details.cached_tokens`. Uncached
    = `prompt_tokens - cached_tokens`. If cached > prompt, the response is
    malformed: price it all as uncached and log it. Ollama/local stays $0.
  - `gemini.go:101-104`: read `cachedContentTokenCount`, and subtract it the
    same way. Also check whether `thoughtsTokenCount` is billed as output and
    left out of `candidatesTokenCount`. If it is, it is a separate
    under-count. Fix it here with its own test.
  - `model.go:54-58` `Usage`: add `CacheReadTokens` and `CacheWriteTokens`,
    and keep `InputTokens` meaning **uncached** input everywhere. Write that
    rule in the type's doc comment. Add both fields to `domain.RunUsage`
    (omitempty) so manifests and run reports carry them.
- Effort: M. Depends on: 1.1.
- Acceptance: a recorded OpenAI response with 10,000 prompt tokens, 8,000 of
  them cached, is priced as 2,000 at the input rate plus 8,000 at the
  cache-read rate. `chargeUSD` and `BuildCosts` both see the lower, correct
  figure.
- Tests: one fixture test per provider (`*_test.go` next to each provider),
  each with and without cache fields, plus the cached > prompt guard.

**1.4: Cache-aware agent usage**
- Change: `costs.go` `ParseAgentTokenUsage` reads the cache fields only when
  the shape is unambiguous. Anthropic-shaped (`cache_read_input_tokens` /
  `cache_creation_input_tokens` next to `input_tokens`) means add them.
  OpenAI-shaped (`cached_tokens` next to `prompt_tokens`) means subtract.
  Anything mixed or unclear keeps today's behavior. ACP prompt `usage`
  (`acp_events.go:103-106`) gains the cached read/write fields if the ACP draft
  defines them (Open question 2). OpenHands' `accumulated_cost` is already
  computed by the server and is taken as reported.
- Effort: S. Depends on: 1.1, 5a.
- Acceptance: the Anthropic-shaped example above prices at $2.00, not $0.70.
- Tests: `costs_test.go` for each shape, including a mixed or ambiguous output
  that must not double-count.

### Phase 3: session logs, narrowed

**5b: Read the per-attempt agent home's transcripts before it is deleted. Do not read the operator's home.**

The request assumed some ACP kinds run on the host and write to
`~/.claude/projects` or `~/.codex/sessions`. They do not (E11). Every agent
writes its own state under a **per-attempt** `$HOME` that the harness creates
and later deletes. Reading the operator's real `~/.claude` would have two
problems. Privacy: it holds the operator's unrelated sessions. Correctness:
the agent's records are never there, so the reader would attribute someone
else's spend to the run. **That design is rejected.**

The narrowed version is easier: attribution is exact without any session id,
cwd or time-window matching, because everything in that home belongs to this
one attempt.

- Change:
  - New `internal/executor/sessionlog.go`: `ReadAgentSessionUsage(home string)
    (TokenUsage, model string, ok bool)`. It looks at exactly two fixed
    relative roots: `.claude/projects/**/*.jsonl` and `.codex/sessions/**/*.jsonl`.
    It runs in `ACPExecutor.finish` **after the kill and before
    `removeAgentHome`** (`acp.go:886-898`), and its result goes into
    `Result.Usage` with `CostSource: session_log`. It is used only when the
    protocol reported nothing (5a's sources come first).
  - Claude Code records: sum `message.usage` (`input_tokens`,
    `cache_read_input_tokens`, `cache_creation_input_tokens`,
    `output_tokens`), deduped by `message.id` (plus `requestId` when present).
    One API response is written as several lines that repeat the same usage,
    so summing every line multiplies the cost.
  - Codex records: use the **last** cumulative token-count event per session
    file (it is a running total, so do not sum every event).
  - Price with `CostFor` against the harness's configured model, not the
    model ids in the records. The agent can write anything into its own home.
- Hardening (the home is written by an auto-approved agent, so treat it as
  hostile input):
  - Walk with `filepath.WalkDir` and do not follow symlinks. Open only
    regular files (`Lstat` mode check, plus `O_NOFOLLOW` where the OS has
    it). A symlink to `~/.ssh/id_ed25519`, a FIFO or `/dev/zero` is skipped.
    Re-check that each resolved path is under `home`.
  - Bounds: at most 200 files, 64 MiB in total, 1 MiB per line. Over a bound,
    the result is "not measured", not a partial sum. Skip malformed lines but
    count them. If any line was skipped, or no line had the expected usage
    shape, the result is "not measured" (format drift must fail closed, never
    as a silent zero).
  - Store **numbers only**: token counts, cost and source. No prompt text, no
    paths and no tool output from the transcript reaches the database, the
    log, `agent_output` or an event. The home is deleted right after, as
    today.
  - A (path, size, mtime) cache, as the inspiration loader uses, is not
    needed: each file is read once, just before it is deleted.
- Effort: M. Depends on: 5a, 1.1.
  **Gate:** first confirm with a real image (`--smoke`) that
  `claude-code-acp` and `codex-acp` actually write transcripts under `$HOME`
  in ACP mode. If neither does, drop 5b and record that here.
- Acceptance: a smoke run on a real Claude ACP image with no `usage_update`
  records `cost_source: session_log` and a cost within 10% of the provider
  console. A home with a planted symlink, a 2 GiB file, or one malformed line
  reports not measured and reads nothing outside the home.
- Tests: `sessionlog_test.go` with synthetic fixtures (duplicate message ids,
  a cumulative Codex total, a malformed line, an unknown shape, a symlink out
  of the home, a FIFO, over-size); `acp_test.go`: the reader runs before
  removal and the home is still removed when the reader fails.
- Docs in the same change: `docs/security-model.md`. Add a sentence to the
  agent home bullet saying the harness reads the agent's transcript files
  there (bounded, no symlinks, numbers only) before deleting it. That file is
  the canonical statement, so the wording goes there and `agents.md` links to
  it. Also `docs/agents.md` "Agent spend" (the fourth source).

**What not to do (for #5):** do not match operator-home logs by cwd or time
window. Two concurrent runs, or the operator's own Claude Code session in the
same repo, would be double-counted or misattributed. There is no ACP session
id in those files that the harness could trust.

## 3. Verification (every phase)

```bash
go test ./...
make vet
make build
make api-check        # routes only; passes unchanged, but run it
make version-check    # info.version vs CHANGELOG once the additive fields land
make docs-check
make enum-check       # if cost_source becomes a declared enum
make claims-check     # 5b edits security-model.md
make e2e
```

Plus the opt-in real-model agent smoke for one ACP Claude image and one Codex
image (5a and 5b acceptance), compared against the provider console by hand.
Not verifiable in CI: real provider cache counts and real transcript formats.

## 4. Risk and rollback

- **Budgets start biting.** Once agent spend is counted (5a), initiatives that
  ran under a cap only because agent spend was invisible will park on
  `budget_exceeded`. This is the intended behavior, but call it out in the
  CHANGELOG as a behavior change.
- **Over-correction.** A wrong cache multiplier under-prices. The
  conservative fallback (1.1) and the pricing check (1.2) bound this.
- **Double counting** between the protocol, the scrape and the session log.
  Avoid it with a strict precedence (protocol, then session log, then scrape),
  using one source per run, recorded in `cost_source`.
- **Hostile transcripts (5b).** Bounded and fail-closed. A hostile agent can
  still under-report its own spend, exactly as it can today on stdout. The
  budget guards against accidents, not adversaries. Say so in
  `security-model.md`.
- **Rollback.** Every API field is additive and omitempty, so a revert leaves
  old manifests readable. `BuildCosts` falls back to the scrape when
  `cost_source` is empty, so reverting 5a means one commit and no data
  migration. 5b can be turned off by removing the call in `finish`.

## 5. Open questions

1. Does the operator want counting agent spend (5a) to turn on budget
   enforcement for existing initiatives immediately, or behind a release note
   only? (Recommendation: immediately; the current gap is a defect.)
2. Does the current ACP draft define cached read/write token fields on the
   `session/prompt` `usage` object, and do `claude-code-acp` / `codex-acp`
   send `usage_update` at all? None of this has been run against a real
   agent (`docs/agents.md`: "every `acp` combination is reported as
   untested").
3. Do `claude-code-acp` and `codex-acp` persist transcripts under `$HOME`
   when driven over ACP (the 5b gate)?
4. Does Hermes keep a usage record under `HERMES_HOME` that could be read
   the same way? It would make Hermes runs measured too. Not investigated.
5. For OpenRouter, should the harness request `usage.cost` in the response
   and take it verbatim instead of pricing it from the table?
6. Should agent token counts be priced at the configured model even when the
   agent's own records show a cheaper sub-model, such as a Haiku sub-agent?
   This plan says yes (it over-counts, and the agent cannot spoof it).
7. Is Gemini's `thoughtsTokenCount` billed and left out of
   `candidatesTokenCount` for the current catalog models (1.3)?
