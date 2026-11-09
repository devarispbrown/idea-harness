# Notification robustness and structured CLI events

Status: proposed. Covers backlog items #8 (notification robustness) and #11 (structured event
output for long-running `idea` commands). Each item starts with an audit of what the repository
already does, with file:line evidence. Only the gaps are planned. Line numbers are from `main` at
`383fdb5`.

Source of the ideas: another project's build-status push relay and the `local-ci` CLI. They were
read as ideas only. No code or text is copied.

## Review outcome (2026-11-08)

CTO and CPO adversarial reviews. Verdict: approve with changes. These changes override the body
below where they conflict.

- **Keep N2, N1, N5, in that order (CPO).** N2 (drop superseded pushes) fits the user who judges
  work from a phone; a stale push is a wasted trip to the screen.
- **Say the metric is a proxy (CPO).** There is no open tracking; "actionable when opened" is
  measured only by log lines.
- **Cut N4** (most browsers send `expirationTime` as null) **and C3** (`idea watch --json`).
- **Defer N3** (schema migration for an edge case).
- **P2 (CTO): C1 and C2 ship together or not at all.** The exit code applies only under `--json` on
  waiting commands, which C1 introduces; today those commands reject `--json` (`docs/cli.md:85`).
  **CPO:** defer both until real demand is shown; MCP already gives agents a structured interface.

## 0. Product judgment

**Who benefits.**
- #8: a person who runs the daemon and leaves the room or the desk. They rely on a phone or
  browser push to learn that an initiative needs their judgment, and on the web UI to show the
  current state. A missed, stale or duplicated push wastes a trip to the screen. A UI that looks
  current but is not can lead to a wrong decision.
- #11: scripts and coding agents that drive `idea` (CI jobs, `idea mcp` users, wrappers around
  `idea next --until-human`). Today they must parse prose to learn why a long command stopped.

**Primary metrics.**
- #8: share of push notifications that are still actionable when they are opened. That is, the
  initiative is still in the state the notification announced. Proxy: the count of outbox rows
  dropped as superseded, compared with the count delivered (both are logged after N2).
- #11: zero prose parsing in our own e2e harness and examples. Every scripted wait in
  `web/e2e` fixtures and in `docs/cli.md` examples branches on an exit code or an NDJSON field.

**Non-goals.** No new notification channel. No mobile app. No change to the Slack, Linear or email
subscribers beyond what they inherit from the shared dispatcher. No new daemon API route for #11:
the CLI relays what the API already exposes.

## 1. Audit — #8 notification robustness

### 1.1 Already done (drop from scope)

| Idea | Status | Evidence |
|---|---|---|
| First poll is a baseline; no notification storm after start | already done | `Dispatcher.Init` puts a new subscriber's cursor at the end of the event log: `internal/integrations/dispatcher.go:125-148`. Test: `TestInitStartsAtTheEndOfTheLog`, `internal/integrations/dispatcher_test.go:195`. |
| Restart resumes, does not replay or skip | already done | Cursors persist, and a subscriber that has a cursor is left alone (`dispatcher.go:129-131`). Outbox rows carry an idempotency key (`internal/integrations/event.go:104`) that is UNIQUE (`internal/store/migrate.go:879`). Test: `TestOutboxIdempotencyAcrossRestart`, `dispatcher_test.go:218`. |
| A failed fetch is not an empty result (server side) | already done | A translate failure commits only the rows that translated, and retries the failed row next tick. The cursor does not move past it (`dispatcher.go:199-209`). An ingest error is kept per subscriber and surfaced (`dispatcher.go:163-180`). |
| A failed fetch is not an empty result (web UI) | already done | Loaders write state only on success. A failure only feeds the daemon-down decision: `web/src/App.tsx:207-214`, `231-250`; `web/src/daemonStatus.ts:36-38`. |
| Ignore out-of-order or older updates | already done (by construction) | The daemon is the single writer of an append-only event log, and delivery is strictly in log order per subscriber: `dispatcher.go:69-72`, `237-275`. No external source can deliver an older state after a newer one. |
| Bounded retry with backoff on transient failures | already done | 8 attempts, 2 s doubling to 5 m, then dead letter: `dispatcher.go:19-27`, `287-312`. A server's `Retry-After` is honoured and capped at 1 h: `dispatcher.go:55-57`, `internal/webpush/sender.go:222-250`. Test: `TestRetryBackoffAndDeadLetter`, `dispatcher_test.go:263`. |
| Invalid endpoint (404/410) stops delivery | already done | `sender.go:159` returns `*GoneError`. `internal/integrations/push/notifier.go:151-155` dead-letters the row and calls `OnGone`. `internal/daemon/push.go:113-118`, `127-138` deletes the subscription. |
| Subscription renewal when the push service rotates it | already done | `pushsubscriptionchange` path with a renewal token: `internal/daemon/push.go:315` onward, `internal/store/push.go:28-31`; documented in `docs/ui.md:698-711`. |
| On-device coalescing | already done | Each payload carries a `tag` of `<kind>:<initiative or change set>` (`notifier.go:91`, `115`). The service worker passes it to `showNotification` (`web/public/sw.js:85-87`), so a newer notification replaces the older one on the device. |
| Slack and email share these semantics | already done | Push "has the same delivery semantics as a Slack post" (`internal/daemon/push.go:28-33`); all subscribers run through the same `Dispatcher`. |
| SSE reconnect with resume and backoff | already done | `web/src/useEventStream.ts:6-22` (resume by cursor, 1 s to 30 s jittered backoff, fallback to polling). |
| External CI/GitHub status poller | not applicable | No such poller exists. The only tickers are the dispatcher, the SSE loops, automations and the OpenHands executor (`grep NewTicker internal`). |

### 1.2 Gaps

| Id | Gap | Evidence |
|---|---|---|
| N1 | Pushes are not coalesced at the push service. While a phone is offline, every queued push is kept for 24 h and all of them arrive on reconnect. | `Message.Topic` exists (`sender.go:50-52`, `211-216`) but the notifier never sets it (`notifier.go:146`). The default TTL is 24 h (`sender.go:18`). |
| N2 | A push can be delivered after it stopped being true. A row that waited out a backoff (up to about 10 min), or that was still pending when the daemon stopped, is sent even if the initiative has since moved on. | `deliver` sends the head row with no check that it is still current (`dispatcher.go:249-258`). |
| N3 | A subscription that always fails with a permanent 4xx is never removed. A 400/401/403/413 dead-letters each row (`sender.go:169-173`, `notifier.go:157-161`), but the subscription stays. Example: a VAPID key file was deleted (`docs/configuration.md:990`). Every later event then fails the same way. | Only `GoneError` triggers removal (`notifier.go:151`). `RecordPushResult` stores the last error, not a count (`internal/store/push.go:204-213`). |
| N4 | No hard expiry. The browser's `PushSubscription.expirationTime` is not accepted or stored. | The subscribe body reads only `endpoint` and `keys` (`internal/daemon/push.go:252-256`). `store.PushSubscription` has no expiry field (`internal/store/push.go:17-32`). |
| N5 | The UI does not say when its data is stale. When the stream is not live, the UI polls every 2.5 s. If those polls fail with HTTP errors (not network errors), or the tab was asleep, nothing tells the user that the data is old. | `useProjectChanges` returns only a `live` boolean (`web/src/useEventStream.ts:235-260`). `App.tsx:442-447` uses it only to pick the timer interval. `daemonDown` is set only for network errors (`daemonStatus.ts:36-38`). No "updates delayed" or "last updated" string exists in `web/src`. |

## 2. Plan — #8

### N1. Set the Web Push `Topic` from the notification tag — Effort S

**Change.** In `push.Notifier.Deliver` (`internal/integrations/push/notifier.go:136-166`), set
`webpush.Message.Topic` from the payload `Tag`. The topic must be 32 characters or fewer, from the
base64url alphabet (`sender.go:211-216`), so use the first 24 bytes of the SHA-256 of the tag,
base64url-encoded without padding (32 characters). Do not set a topic for `outcome.drifted`. Each
drift is its own fact. Keep the default TTL.

**Acceptance criteria.**
- Two `needs_judgment` events for the same initiative produce two sends with the same `Topic`
  header. Events for different initiatives produce different topics.
- The `Topic` header always passes `Message.headers()` validation.

**Tests.** Extend `TestDeliverErrorMapping`'s fake sender in
`internal/integrations/push/notifier_test.go` to record headers. Add a table test for the topic
derivation.

**Docs.** `docs/configuration.md` "Push notifications" (`:981-991`): one sentence saying a newer
notification about the same item replaces an undelivered older one.

### N2. Drop superseded pushes at delivery time — Effort M

**Change.**
- Add an optional `Current func(ctx, Event) (bool, error)` field to `push.Notifier`. Before it
  sends, `Deliver` calls it. If it returns false, `Deliver` returns nil (the row is marked
  delivered) and logs `push: skipped superseded notification` with the kind and initiative.
- The daemon wires `Current` in `pushNotifiers` (`internal/daemon/push.go:84-123`) using the
  project DB:
  - `needs_judgment`: the initiative is still `needs_human_judgment`.
  - `changeset.ready`: the change set is still awaiting review.
  - `verify.failed`: the requirement is still failed.
  - `outcome.drifted`: always current.
- An error from `Current` sends anyway. A lookup failure must not lose a notification.
- Push only. Slack threads need every message in order (`dispatcher.go:69-72`), so the
  dispatcher itself does not change.

**Acceptance criteria.**
- An initiative enters and leaves `needs_human_judgment` while its push row is in backoff. When
  the backoff ends, no push is sent and the row is not dead-lettered.
- A lookup error still sends.

**Tests.** A unit test in `notifier_test.go` covering current, superseded and lookup-error. A
daemon test with the fake push service (`pushState.override`, `internal/daemon/push.go:44-45`):
start in judgment, resolve, then tick; expect zero sends.

**Docs.** `docs/configuration.md` "Push notifications"; `docs/integrations.md` if it lists push
delivery rules.

### N3. Retire a subscription after repeated permanent failures — Effort M (schema change)

**Change.**
- A migration adds `consecutive_permanent_failures INTEGER NOT NULL DEFAULT 0` to
  `push_subscriptions`.
- `RecordPushResult` (`internal/store/push.go:204`) becomes `RecordPushResult(ctx, subID,
  errText, permanent bool)`. Success resets the count to 0. A permanent failure increments it. A
  transient failure leaves it unchanged.
- `Notifier.record` passes `permanent` from the `*StatusError` (`notifier.go:157-161`).
- When the count reaches 3, the notifier calls the existing `OnGone` path. That path deletes the
  subscription and re-plans the dispatcher (`internal/daemon/push.go:113-138`). The log line says
  why: `push: subscription rejected 3 times in a row (<status>); removed`.
- Settings already shows `last_error` and drops a removed subscription from the list
  (`docs/ui.md:707-711`), so there is no UI change.

**Acceptance criteria.**
- Three consecutive 403s remove the subscription.
- 403, 403, 200, 403 does not remove it.
- 5xx and network errors never count.

**Tests.** A store test for the counter. A notifier test for the threshold. A daemon test that
removal goes through `removePushSubscription`. A migration test in the existing migration suite.

**Docs.** `docs/configuration.md` "Push notifications" (removal rule).

**Rollback.** The column is additive and defaults to 0. Reverting the code leaves an unused
column. No down-migration is needed.

### N4. Honour `expirationTime` — Effort S

**Change.**
- The subscribe and renew bodies (`internal/daemon/push.go:252-256`, `347-351`) accept an optional
  `expirationTime` (epoch ms, as the browser's `PushSubscription.toJSON()` emits it). A migration
  stores it as `expires_at` (nullable).
- `pushNotifiers` skips a subscription whose `expires_at` has passed, and the daemon deletes it
  through `removePushSubscription`.
- The web client already posts `toJSON()`. Confirm that it forwards the field.

**Acceptance criteria.**
- A subscription with a past `expirationTime` gets no delivery and is removed on the next
  re-plan.
- A null value means no expiry (most browsers send null today).

**Tests.** A handler test for parsing and storing the field, and for rejecting a malformed value.
A notifier-planning test for skipping an expired subscription.

**Docs.**
- `docs/openapi.yaml`: the subscribe and renew request schemas get `expirationTime`; the
  subscription view optionally gets `expires_at`.
- `docs/configuration.md`.
- Run `make api-check` and `make version-check`.
- `make enum-check` is not affected (no enum).

Ship N3 and N4 in one migration if they land together.

### N5. "Updates delayed" in the web UI — Effort S

**Change.**
- `useProjectChanges` (`web/src/useEventStream.ts:235`) also returns `lastFreshAt`. This is the
  time of the last stream message, stream open, or successful backstop refresh.
- `App.tsx` records a successful `refresh` (loaders already report success through
  `reportOutcome`, `App.tsx:195-200`).
- A small `UpdatesDelayed` notice renders when all three are true:
  - `!daemonDown`, because the daemon-lost screen already covers network failure;
  - the tab is visible;
  - `now - lastFreshAt > 2 min`.
- Text: "Updates delayed — showing data from 14:02." It has a **Refresh** action that calls
  `refresh`. Check every 15 s. When the tab comes back into view, recompute at once, so a laptop
  that wakes from sleep shows the notice until the first refresh succeeds.

**Acceptance criteria.**
- With the stream blocked and `/initiatives` returning 500 for 2 min, the notice appears.
- One successful refresh clears it.
- It never appears together with the daemon-lost screen.

**Tests.** A Vitest test for the staleness rule, as a pure function, like `daemonStatus.ts`. A
Playwright e2e test that routes `/api/v1/projects/*/events` to abort and `/initiatives` to 500,
then advances the clock.

**Docs.** `docs/ui.md` (freshness paragraph near "Live activity"). `docs/cli.md:250` mentions
the backstop timer; no change is needed there.

## 3. Audit — #11 structured events for long-running CLI commands

### 3.1 Already done

| Idea | Status | Evidence |
|---|---|---|
| Machine-readable output on short commands | already done | The `--json` column is a contract, generated from the command table: `docs/cli.md:13-125`, `137-146`. Test: `internal/cli/json_flag_test.go`. |
| Distinct, documented exit codes | already done | 0–9, generated into `docs/cli.md:190-206` from `internal/cli/exitcode.go:69-80`. The `kind` names are a public contract (`exitcode.go:39-41`). Test: `internal/cli/exitcode_test.go`. |
| Errors as one JSON object under `--json` | already done | `docs/cli.md:214-234`. |
| NDJSON relay of a daemon event stream | already done for agent runs | `idea run events <run> --follow --json` passes each daemon run event through as one line (`internal/cli/runevents.go:22-23`, `87`, `183-230`; `docs/cli.md:92`). It uses `GET …/runs/{runId}/events/stream` (`docs/openapi.yaml:5033`). |
| A project event stream the CLI could relay | exists, not relayed | `GET /api/v1/projects/{projectId}/events` (SSE) carries product-graph events and `run_event` messages, and resumes by cursor: `docs/openapi.yaml:4886-4950`. |
| A closed set of "what next" tokens | already done | `GET …/next` returns `advance`, `execute`, `review <CHG>`, `apply <CHG>`, `verify`, `resolve <reason>`, `done`, `failed`, `wait`: `docs/openapi.yaml:900-915`. |

### 3.2 Long-running or human-waiting commands, today

| Command | Waits on | Machine output | Exit when it stops for a human |
|---|---|---|---|
| `idea next --until-human` | operations, then `/next` | none (`docs/cli.md:85`) | 0 (`internal/cli/next.go:68-80`, `229-231`) |
| `idea execute --wait`, `idea advance --wait`, `idea apply --wait`, `idea revert --wait` | one operation (`next.go:157-226`) | none (`docs/cli.md:44`, `74`, `79-80`) | not applicable: they return when the operation ends |
| `idea new` (waits by default) | the first run | none (`docs/cli.md:19`) | 0 |
| `idea watch` | Bubble Tea TUI polling (`internal/cli/watch.go:13-53`) | none; takes no flags (`docs/cli.md:91`) | 0 |

### 3.3 Gaps

| Id | Gap |
|---|---|
| C1 | No NDJSON event output for the waiting commands above. A script cannot tell start, progress, the step that ran, or why the command stopped without reading prose. `waitForOperation` prints progress lines as human text only (`next.go:207-218`). |
| C2 | No exit code for "stopped, waiting for a human". `idea next --until-human` exits 0 both when the initiative is `done` and when it is parked on `resolve prd`, `review CHG-3` or verification evidence. This is by design for humans (`docs/cli.md:150-152`), but a script cannot branch on it. |
| C3 | `idea watch` has no machine mode. The project SSE stream exists but nothing in the CLI relays it. |

## 4. Plan — #11

### C1. `--json` NDJSON events on waiting commands — Effort M

**Scope.**
- `idea next --until-human`.
- `idea execute|advance|apply|revert --wait`.
- `idea new` (only when it waits, that is, without `--no-wait`).

**Change.**
- Add `internal/cli/events.go` with a small `eventWriter` that writes one JSON object per line to
  stdout and flushes after each line. Every event has `type`, `at` (RFC 3339), `initiative_id` and
  `seq` (a CLI-local counter).
- Event types, a closed set kept in one Go slice, like `exitClasses`:
  - `run.start`: `command`, `args`.
  - `step.start`: `action` (the `/next` token), `operation_id`.
  - `step.progress`: `operation_id`, `stage` (the operation's `stage` field, `next.go:178-181`),
    `elapsed_s`. Emitted at the same cadence as today's progress note.
  - `step.finish`: `operation_id`, `status` (`succeeded`, `failed` or `cancelled`), and
    `failure_reason` when the status is `failed`.
  - `run.paused`: `action` (for example `resolve prd`), `reason`, `resume_command` (the command
    that continues, for example `idea next --until-human`), and `human_command` (what the human
    runs, for example `idea review CHG-3`). These come from the same switch that
    `renderNextAction` uses (`next.go:280` onward), so the prose and the event cannot diverge.
  - `run.finish`: `status` (`done`, `paused`, `failed` or `error`), `exit_code`, and `error` (the
    existing error object, `docs/cli.md:214-229`) when the command failed.
- Plumbing:
  - Thread an `events *eventWriter` (nil in human mode) through `runAutomaticStep`,
    `waitForOperation` and `reportStalledAction`.
  - With `--json`, nothing human-readable goes to stdout; the human progress lines move to stderr.
  - Data comes only from routes the CLI already calls (`GET /operations/{id}` and
    `GET …/next`). There is no new daemon route.
- Contract change in `docs/cli.md` "Errors under `--json`": today stdout under `--json` "always
  holds exactly one JSON document" (`docs/cli.md:231-234`). Streaming commands become the named
  exception: stdout is NDJSON, the last line is always `run.finish`, and a failure is that line's
  `error` field, not a separate object.
- In `docs/cli.md`'s generated command table, the `--json` column for these rows changes from
  `no` to a new value, `ndjson`. Update the generator and `command_table_test.go`.

**Acceptance criteria.**
- `idea next --until-human --json | jq -c .type` prints only known types, ends with exactly one
  `run.finish`, and has no non-JSON line on stdout.
- A failed operation ends with `step.finish{status:failed}`, then
  `run.finish{status:failed, exit_code:9, error:{kind:"run_failed"}}`.
- Ctrl-C ends with `run.finish{status:"error"}` when that can be written. Scripts must still treat
  a missing `run.finish` as interrupted.
- Human output without `--json` is byte-identical to today's (the golden help tests and
  `help_golden_test.go` stay green).

**Tests.**
- `internal/cli/events_test.go`: the closed set, and one line per event.
- Table tests that drive `cmdNext` against the existing fake daemon used by `next_wait_test.go`
  and `judgment_loop_test.go`, for the paths succeeded, failed, paused-on-`resolve prd`,
  paused-on-verify and done.
- `json_flag_test.go`: the new `ndjson` rows.

**Docs.** `docs/cli.md` (command table via `make docs`, the new section "Streaming commands
(`--json` NDJSON)", and the amended stdout contract). `docs/mcp.md` only if it tells agents to
parse `idea next` prose.

### C2. Exit code `10` / `awaiting_human` — Effort S

**Change.**
- Add `kindAwaitingHuman errKind = "awaiting_human"` and the row
  `{10, kindAwaitingHuman, "a waiting command stopped because the next step needs a human: a judgment, a review, verification evidence, or a budget raise", "the run.paused event (or `idea next`) names the command"}`
  to `exitClasses` (`internal/cli/exitcode.go:69-80`). This is the next free number, following the
  repo's sequential numbering rather than `77`.
- It is returned only in machine mode, when `--json` is present on a waiting command. Human mode
  keeps exit 0 for a pause, which `docs/cli.md:150-152` promises.
- `done` exits 0. `failed` keeps exit 9.
- `idea status` does not change: it reports state, it does not wait.

**Acceptance criteria.**
- `idea next --until-human --json` parked on any `resolve …`, `review …` or verification-evidence
  stop exits 10, with `run.finish{status:"paused", exit_code:10}`.
- The same command without `--json` exits 0.
- `exitcode_test.go` pins 10.

**Tests.** `exitcode_test.go` (table and classify), plus the C1 table tests (assert the exit code).

**Docs.** The `docs/cli.md` exit-code table is regenerated by `make docs` from `exitcode.go`.
`make docs-check` fails until it is regenerated. Change the "start the daemon on `6`, ask a human
on `5`" sentence (`docs/cli.md:186-188`) so that it mentions `10`. Add a CHANGELOG entry: a new
exit code is a contract addition (`docs/cli.md:208-209`).

### C3. `idea watch --json` — Effort M (optional, after C1)

**Change.**
- Without the TUI, relay `GET /api/v1/projects/{projectId}/events` (`docs/openapi.yaml:4886`) as
  NDJSON, filtered to the initiative.
- Reuse the reconnect and cursor logic of `followRunEvents` (`internal/cli/runevents.go:183-230`),
  passing the `<event seq>.<run event id>` id as `?after=`.
- Each line is `{"type":"graph.event"|"run.event", "id":…, "data":…}`, passed through untouched,
  like `idea run events --json`.
- The command ends with `run.finish` when the initiative reaches `complete` or `failed`. With
  `--until-human`, it also ends at `needs_human_judgment` (exit 10).

**Acceptance criteria.**
- A dropped connection resumes without duplicates (asserted by event seq).
- The command ends on a terminal initiative status.

**Tests.** An SSE fake server test modelled on the run-events follow tests.

**Docs.** `docs/cli.md` (the watch row and the streaming section).

### Gate impact for #11

- `make api-check`: not affected. No route is added or changed.
- `make enum-check`: not affected. It compares `docs/openapi.yaml` named enums with
  `internal/domain/enums.go`. The CLI event types and exit kinds are not API enums.
- `make docs-check`: affected by C1 (command table) and C2 (exit-code table). Regenerate with
  `make docs` in the same change.
- `make version-check`: not affected (no API change).

## 5. Sequencing

1. N1, N5 and C2 are small and independent.
2. C1 depends on C2, so the exit code lands with its first user.
3. N2.
4. N3 and N4 together (one migration).
5. C3 last, and only if C1 is used.

## 6. Risks

- **N2 hides a real notification.** A wrong `Current` predicate makes a live judgment silent. To
  limit this, the predicate fails open on error, there are tests per kind, and a log line is
  written for each skip.
- **N3 removes a subscription that would have recovered.** For example, a transient 403 from a
  push service under maintenance. Three consecutive permanent failures are needed, and any success
  resets the count. The user can turn it on again in Settings.
- **C1 breaks the one-document stdout contract** for a script that already passes `--json` to
  `idea next`. Today that is a usage error (exit 2), because the flag is not accepted. So no
  working script can depend on the old behaviour.
- **C2 surprises a script that treats non-zero as failure.** It applies only under `--json`, which
  is new on these commands, so no existing invocation changes its exit code.

## 7. Rollback

- N1, N2, N5, C1, C2 and C3 are code-only. Revert the commit.
- For C2, the number 10 must then stay reserved and never be reused (`docs/cli.md:208`).
- N3 and N4 add nullable or defaulted columns. Reverting the code leaves them unused. No data is
  rewritten.

## 8. Verification for each change

Run `go test ./...`, `make vet`, `make build`, `make docs-check`, `make claims-check`, and
`make e2e` (N5). Also run `make api-check` and `make version-check` (N4). Review independently
under AGENTS.md, as for a Standard change; N3 and N4 are near High (schema).

## 9. Open questions

1. N2: is "superseded" right for `changeset.ready` when a newer change set for the same task
   supersedes it? Or should only a decided change set count?
2. N3: should the threshold be configurable (`integrations.push.max_permanent_failures`), or
   should it stay a constant until someone asks?
3. C2: gate the exit code on `--json`, or on a separate `--exit-on-pause` flag usable in human
   mode? This plan picks `--json` to avoid a second flag. Confirm.
4. C1: should `idea next --json` without `--until-human` also emit events (one step), or keep its
   current behaviour of rejecting the flag?
5. N5: is 2 min right for a local daemon, where the backstop poll runs every 2.5 s? A shorter
   window (30 s) may fit better. Confirm before tuning.

## 10. Not verified while writing this plan

- Browser support for `PushSubscription.expirationTime` today, and whether the web client's
  subscribe call forwards it (N4).
- Whether Apple's push service honours the RFC 8030 `Topic` header (N1). If it does not, N1 is a
  no-op there and the on-device `tag` stays the only coalescing.
- `docs/integrations.md` and `docs/mcp.md` were not read in full; their exact touch points are
  confirmed during implementation.
