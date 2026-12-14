# The web UI

idea-harness ships a React web UI, embedded in the `idea` binary and served by the local daemon at
**http://127.0.0.1:8787/**. No separate install or server is needed: the daemon auto-starts on the
first `idea` command. A binary built with `go install` alone serves a "web UI not built" placeholder
— `make build` (or a release binary) embeds the real UI; see the README's
[Install](../README.md#install) section.

The UI and the CLI drive the **same state** — anything you click here is immediately visible to
`idea status` and vice versa.

Two things to know before reading the rest:

- **The shell follows the project's event stream; most pages still poll.** The shell (`App.tsx`:
  initiatives, the What changed and attention badges, the open initiative's data), the running card
  and the queue page refetch when `GET /projects/{id}/events` (SSE) reports a change, with a slow
  timer as a backstop, and fall back to their old timer when the stream cannot be opened
  (`web/src/useEventStream.ts`). The run panel streams its run's events live. The five phase pages
  still re-fetch on a **2.5-second timer** (`setInterval(load, 2500)`), so a change made elsewhere
  shows up there within a few seconds, not instantly.

  **Updates delayed.** When the shell's own lists (initiatives and the attention queue) have not
  been fetched successfully for **2 minutes**, a notice above the page reads "Updates delayed —
  showing data from 14:02." with a **Refresh** button. That covers what the daemon-lost banner does
  not: a daemon that answers with errors (a `500` from one list), or a tab that has just woken from
  sleep. It is checked every 15 s and at once when the tab comes back into view, is never shown in
  a hidden tab, and never together with the daemon-lost banner. One successful refresh clears it
  (`web/src/freshness.ts`). Freshness is measured from the last successful fetch, not from the
  last stream message: a message only says something changed.

  **The other screens do not poll** and go stale until you reload: Health, What changed, Decision,
  the doc reader, the artifact diff, and the Product Graph pages (lineage, Gaps, Outcomes,
  Quality). Each loads once on mount. Settings loads once too, and polls only while a smoke test it
  is showing is still running.
- **One project at a time, switchable.** When the daemon serves more than one project, the
  sidebar's project switcher picks which; links carry the project (`#/p/<projectId>/…`, see
  [Routes](#routes)). With no projects registered it renders "Run `idea init` in a project directory
  to get started"; when the daemon is unreachable it renders "Lost connection to the daemon at
  127.0.0.1:8787".

## Routes

Routing is hash-based (`web/src/router.ts`). Anything that matches none of the shapes below renders
**Page not found** — it no longer falls back to home — and every route that names an initiative
renders **Initiative not found** when that id is not in this project, instead of the page with
nothing in it.

| Hash | Screen |
|---|---|
| `#/` | Home — all initiatives |
| `#/inbox` | **Inbox** — every open human item across the project (`GET …/inbox`): decisions, questions, blocking findings, parked tasks with their reason, manual criteria and a release awaiting approval, each with the buttons that resolve it; reached from the sidebar's "Needs you" rows. `#/i/<initiativeId>/inbox` is the same list for one initiative |
| `#/queue` | The old **Needs you** address. It redirects to `#/inbox` (the Inbox absorbed `QueuePage`) |
| `#/i/<initiativeId>/release` | **Release** — the review of what autopilot built (see [Release](#release)) |
| `#/i/<initiativeId>/<phase>` | A phase page. `<phase>` is one of `explore`, `define`, `design`, `plan`, `build`, `verify` |
| `#/i/<initiativeId>/changed` | **What changed** — the initiative's timeline, grouped by day (`GET …/timeline`, the same narration as `idea status --changed`); the sidebar's **Activity ↗** and the shell's "See full history" both land here |
| `#/i/<initiativeId>/decision/<decisionId>` | Decision discussion (by id or `DEC-n` code; an unknown one renders **Decision not found**) |
| `#/i/<initiativeId>/health` | Graph health |
| `#/i/<initiativeId>/lineage/<type>/<ref>` | One Product Graph node's lineage. `<type>` is a graph node type (`requirement`, `task`, `decision`, `assertion`, `artifact`, `context_doc`, `objective`, `metric`, `change_set`, `quality_result`, `question`, `run`); `<ref>` is its code (`REQ-3`, `CHG-1`), an artifact kind, a quality dimension, or an id |
| `#/i/<initiativeId>/gaps` | Every Product Graph gap |
| `#/i/<initiativeId>/outcomes` | Outcomes dashboard (experimental, see [below](#experimental-features)) |
| `#/i/<initiativeId>/quality` | Quality scorecard and history |
| `#/i/<initiativeId>/doc/<artifactId>[/<version>]` | Document reader |
| `#/i/<initiativeId>/diff/<fromArtifactId>/<toArtifactId>` | Artifact version diff |
| `#/automations` | (experimental) **Automations** — every scheduled background job (Linear inbound polling, metric measurement, eval), each off until enabled, with its schedule, last and next run, history and Run now; reached from the sidebar's **Automations** button and the command palette |
| `#/runs` | (experimental) **Remote runs** — every OpenHands remote run in the project, across initiatives, newest first (`GET …/remote-runs`, at most 200; `idea runs remote --all`), each linking to its initiative's Build; **Only runs not yet over** adds `?active=true`. Reached from the sidebar's **Remote runs** button and the command palette |
| `#/settings` | Settings |

Every route may carry a **project prefix**, `#/p/<projectId>/…` — `#/p/<projectId>/i/<id>/build`
opens that change set in that project, whichever one the reader last chose. A bare `#/…` means the
current project, and the shell rewrites it to the prefixed form in place (`replaceState`, so Back is
unchanged), so a copied address — and every push notification's link — names its project. A prefix
naming a project the daemon does not serve renders **Project not found**.

The daemon additionally serves the API reference at
[`/api-reference`](http://127.0.0.1:8787/api-reference) and the spec at `/openapi.yaml` and
`/openapi.json`. Those are separate pages, not part of this app.

## Experimental features

The deferred features stay out of the way until `experimental.<name>: true` is set in
`.idea-harness/harness.yaml` ([configuration → experimental](configuration.md#experimental)). With a
flag off, the sidebar has no **Outcomes** link (under Product graph), no **Automations** and no
**Remote runs** button; the ⌘K palette does not offer them; Settings → Integrations lists Slack and
Linear but not the Telegram and email channels; and Settings has no **Remote access** section (the
signed-in browsers). The pages themselves still open from a link someone already has, and the API
behind them keeps answering. A project that already uses a feature (an objective exists, a Telegram
channel is configured, a browser is paired, an eval automation is scheduled, the executor is
OpenHands) keeps it listed without the flag; Settings then shows one line suggesting the flag.

The shell reads `GET /projects/{projectId}/experimental` once per project (and again when Settings
is opened). Until it answers nothing experimental is listed; if it cannot be read (an older daemon),
everything is, so a failed request never hides a user's data (`web/src/experimental.ts`).

| Flag | Sidebar, palette and Settings |
|---|---|
| `outcomes` | Outcomes under Product graph; the ⌘K "Outcomes" entry |
| `channels` | Telegram and email in Settings → Integrations |
| `automations` | Automations in the sidebar and the palette |
| `openhands` | Remote runs in the sidebar and the palette |
| `remote`, `pairing` | Settings → Remote access (either one lists it; a paired browser always sees it) |
| `capture` | no UI of its own; `idea capture` only |

Web push and Slack are never gated.

## Layout

A left sidebar (`PhaseNav`) plus a main region.

The sidebar shows:

- the **`ih` logo**, which returns to home;
- the **project switcher** — a labelled select of every project the daemon serves — when there is
  more than one. The choice is remembered in this browser (`localStorage`) and a link naming a
  project wins over it; switching goes to that project's home;
- **Needs you** with a count of everything waiting across the project, when no initiative is open
  (Home, Settings, the Inbox) — on a phone, that is the top bar's way into the Inbox;
- the **initiative button** — its title over `<project name> · #<n> of <total>` — which also returns
  to home (there is no dropdown behind the `▾`);
- **Needs you elsewhere** with a count, shown only while you are inside one initiative and *other*
  initiatives have open decisions, questions or findings (from `GET …/attention`);
- the **autopilot status card**, under the cost line, only when autopilot drives the open
  initiative: one of **Autopilot running**, **Parked (n)**, **Ready for review** or **Merged**
  (`Autopilot paused` and `Autopilot failed` say what they are), the run's one-line reason, and two
  cap meters — agent **minutes** against the minute cap, and **measured dollars** against the
  initiative's dollar cap (`GET …/budget`). Dollars the executor never reported are not in that
  figure; the card says so. **Review release** and **Open Inbox** links appear when they apply. It
  is fed by `GET …/autopilot`, read once by the shell (`useAutopilotData`, the same read as the Inbox; the project event stream
  refetches it, and a timer no faster than every 15 s is the backstop);
- the **Phases** rail (below);
- a footer with the **model chip** — the last segment of `default_model`, or `demo` when none is
  set — which opens Settings; inside an initiative, **Activity ↗** (its What changed timeline) and
  **Health ↗** (Graph health); and a **Settings** button showing the `⌘K` hint.

Above both, on every page, a **Demo mode** banner while no model is selected for the project — "every
document, review and change you see here is synthetic" — linking to Settings. It is the only one;
Settings no longer adds a second. On a screen wide enough for the sidebar column (1000px and up)
the banner stays at the top while the page scrolls, and the sidebar fills the rest of the window
under it, so its footer is always on screen.

The main region renders, above the routed page:

- a **Run failed** banner when the initiative's status is `failed`, showing the failure reason, a
  `provider/model` input, an optional **Note for the retry** and **Retry** (`POST …/retry` with
  `model` and `note` — the note joins the framing prompt, as `idea run --retry --note` does);
- a **running card** whenever an operation for this initiative is `running` or `pending` — the
  operation's name, a live elapsed timer, "you can leave this page", and **Stop**
  (`POST /operations/<id>/cancel`).

## Home

The home screen lists every initiative. Its header carries the `ih` mark, the project's name, a
**Settings** button, and a **+ New idea** button. Below it: the initiative count, a "*n* need you" chip, and a
compose — a **Brief** textarea ("What are you thinking about building?") plus a drop-zone that takes
grounding files (any of the Explore formats), each listed with a `text`/`image` badge. A
**Seed from an existing initiative** selector revises that initiative's live requirements instead of
starting fresh (brownfield `idea new --from`). **Start** creates the initiative
(`POST …/initiatives`, multipart when files are attached) and jumps to its Explore page; the first
non-empty line of the brief becomes the title.

Each initiative is a card with its number, title, a status chip, and six small phase bars:

| Status | Chip |
|---|---|
| `running` | running |
| `needs_human_judgment` | needs you |
| `approved` | approved |
| `plan_approved` | plan approved |
| `complete` | complete |
| `failed` | failed |

## The phase rail

Six phases in fixed order — **Explore → Define → Design → Plan → Build → Verify** — each with one of
**three** states (`phases.ts`): **done** (✓, with a one-line summary of what it produced),
**current** (▶, with a live pill), or **future** (no marker). There are no blocked or locked states,
and no counts are rendered under the rail.

The six phases are grouped under the four **goal-shaped stages** (`PHASE_TO_STAGE` in `phases.ts`),
shown as small headers in the rail: **Shape** (Explore/Define/Design), **Build** (Plan/Build), and
**Ship** (Verify). **Decide** is a state, not a rail entry — it is the live "waiting on you" pill,
not a milestone. The six phases stay URL-addressable (and in the rail) as detail.

## The Now · Needs you · Next strip

Above every initiative view (not Home/Settings) a persistent strip (`NowNext.tsx`) answers the three
questions a user has at any moment:

- **Now** — the current stage (Shape / Decide / Build / Ship) with a live pill
  (`working…` / `waiting on you` / `failed`) and the stage's one-line purpose.
- **Needs you** — the initiative's open item count, linked to `#/i/<id>/inbox`. The count is the
  Inbox's (decisions, questions, findings, parked tasks, manual criteria and a release); against a
  daemon with no Inbox endpoint it falls back to the attention rollup's decisions + questions +
  findings, linked to the phase where those live. Zero when nothing is waiting.
- **Next** — the single next action as an imperative, with the CLI command that performs it
  (`nextAction` in `phases.ts`), e.g. "Approve or revise the plan · idea approve PLAN". When the daemon's `GET .../next` answers, Next
  follows it instead (`review CHG-n`, `apply CHG-n`, `verify`, `release`, `start`), so it names the
  change set to review or the release to merge rather than only the initiative's status.

With autopilot on, **Now** also carries the autopilot status (Autopilot running, Parked (n), Ready
for review, Merged) in place of the manual "working…" pill, and **Next** says what autopilot is
doing (`autopilotNext` in `autopilot.ts`) instead of a command to run by hand.

`GET …/next` can answer `gate CHG-n` (autopilot's own review step, taken by the daemon) and
`parked` (nothing automatic is left). Neither is a command: Build renders them as "Autopilot is
reviewing CHG-n" and "Autopilot parked work it could not finish. Resolve it in the Inbox"
(`describeNextToken`), with no command attached.

It is an `aria-live` region fed by the existing attention rollup and, with autopilot, the same
`GET …/autopilot` the sidebar card reads, so it updates with the page's own poll.

Completion is derived client-side from the initiative's status plus its artifacts, tasks and change
sets:

| Phase | Done when… |
|---|---|
| **Explore** | an idea brief **and** a research brief exist |
| **Define** | status is `approved`, `plan_approved` or `complete`, **or** an execution-plan artifact exists |
| **Design** | a technical design, a design spec **and** a verification plan all exist |
| **Plan** | status is `plan_approved` or `complete` |
| **Build** | there is at least one task and **every** task is `done` or `cancelled`, **and** at least one change set and **every** change set is `applied` or `reverted` |
| **Verify** | status is `complete` |

Done summaries read: `brief + research`, `PRD v<n> approved`, `architecture + spec`,
`<n> tasks approved`, `<n> change sets applied`, `<n> requirements verified`. (The last one counts
the initiative's `verified` requirements: `App.tsx` loads the requirements list and passes
`verifiedRequirementCount` — the same function the Verify page uses — as `verifiedRequirements`.
The home screen's bars use the count from `…/attention`.)

The current phase carries a pill taken from the initiative's status:

| Status | Pill | Note |
|---|---|---|
| `running` | ▶ | working… |
| `needs_human_judgment` | ! | waiting on you |
| `approved` | ✓ | approved |
| `plan_approved` | ✓ | plan approved |
| `complete` | ✓ | shipped |
| `failed` | ✕ | failed |

## Explore

Two sections: **Grounding** (your uploaded material) and **Produced** (the idea brief and research
brief, each with **Read** and **Export .md**).

Grounding accepts a dropped or browsed file, or pasted text. The file picker accepts
`.md .txt .pdf .docx .xlsx .jpg .jpeg .png .gif .webp`; the dropzone reads
"max 2 MiB · *n* of 100 used". Pasted text is filed under a kind you pick from `prd`, `design`,
`tech`, `market`, `other`.

Each uploaded doc is a row with a coloured kind chip, its title and preview, a **trace** button and
a **Download** button. **trace** opens that document's lineage, `#/i/<id>/lineage/context_doc/<docId>`
— the same question as `idea trace context_doc <title-or-id>`.

An image that has not been described yet shows a spinner and "Describing the image with a vision
model — the description is what reaches the design agents." An upload rejected for containing a
credential gets its own card explaining that nothing was stored.

Uploaded docs are injected into **every** downstream stage that compiles a context bundle — design,
planning and PRD revisions among them — not into a single stage.

> **Redaction is not uniform, and this page's own copy overstates it.** Text documents are
> credential-swept and redacted at ingest. **Images are not**: they are stored verbatim, served
> verbatim, and sent unredacted to the vision provider, which is an accepted, documented risk.
> [`docs/security.md` → Context docs](security.md#context-docs-uploaded-source-material) is the
> canonical statement; read it before uploading a screenshot that might contain a secret.

## Define

Where the reviewer's output waits on you. When anything is open the page leads with "*n* things
need your judgment — then the PRD revises to v*n+1* and Design unlocks", followed by three kinds of
card:

- **Decisions** — the recommendation as the primary button, each remaining option beside it, and
  **Write my own…** for a free-text resolution. The `DEC-n` chip is a lineage popover: it fetches
  the node's provenance and dependents and shows "Depends on", "Blocks", and a `blocks n` count.
- **Findings** — a severity chip, the finding, its recommendation, and dispositions **Fix it**,
  **Accept risk**, **Not applicable**, **Defer**, with **Fixed**, **Duplicate** and **Rejected**
  behind the `…` overflow.
- **Questions** — an answer box, plus **✨ Suggest** (`POST …/suggest-answers`) which fills in a
  suggested answer you can accept with **Use**. A question the model flagged `[NEEDS CLARIFICATION]`
  instead of guessing is labelled as such; approving the PRD while one is still open is refused.

**Accept all recommendations** (`POST …/decisions/accept-recommendations`, `idea
accept-recommendations`) appears while a decision is open and resolves every open decision with its
own recommendation, then reports how many it resolved, which it skipped and why, and how many open
questions it did not touch — a question carries no recommendation, so it is never answered for you.
With only questions open, the button is replaced by a line saying exactly that.

Resolved decisions, dispositioned findings and **answered questions — with their answer** — move to
a **Resolved** section; a resolved decision keeps an **Undo** button
(`POST …/decisions/<id>/reopen`).

Under **Produced** the current PRD offers **Read** and, once there is more than one version,
**Diff v*n-1* → v*n***.

**Objectives** lists each objective (`OBJ-n`) with the requirements serving it and the metrics
(`MET-n`) measuring it, and takes every human edit the CLI does:

| Control | CLI |
|---|---|
| **Add objective** (statement, optional rationale) | `idea objective add` |
| **Edit** on an objective — statement, rationale, owner, status (`active`, `achieved`, `abandoned`) | `idea objective edit <OBJ>` |
| **Link a requirement…** / **Link** | `idea objective link <REQ> <OBJ>` |
| **×** beside a serving requirement ("Unlink REQ-1 from OBJ-1") | `idea objective link <REQ> <OBJ> --unlink` |
| **+ Metric** — name, direction, baseline, target, unit | `idea metric add` |
| **Edit** on a metric — the same fields plus guardrail, cadence, definition, source (recorded by hand, a command, or a URL with a JSON pointer) and, with more than one objective, which objective it measures; a baseline or guardrail left blank is cleared | `idea metric edit <MET>` (`--clear-baseline`, `--clear-guardrail`, `--cadence`, `--definition`, `--manual`/`--command`/`--url --pointer`, `--objective`) |
| A value and **Record** | `idea metric record` |

An edit sends only the fields that changed (`PATCH …/objectives/{id}`, `PATCH …/metrics/{id}`), so
saving an untouched form changes nothing. The metric form checks what the API checks before it
sends anything (`outcomes.metricEditBody`): numbers that are numbers, a maintain metric's guardrail
not negative, a cadence `domain.ParseCadence` accepts, a command source with a command, a URL source
with an http(s) URL and a pointer starting with `/`. A changed source is sent whole.

**Requirements** lists the PRD's live requirements, each with its code, statement, status and a
**Why / Impact** disclosure. A requirement revised in place (its derived `change_kind` is
`modified`, e.g. after a brownfield `idea new --from` revision) is marked with a **modified** pill.

The bar at the bottom is the phase's commit action:

| Status | Bar |
|---|---|
| `approved` | "The PRD is reviewed and agreed." → **Proceed to design & plan →** (`advance`) |
| `needs_human_judgment` | "*n* unresolved will use the recommendation." (or "All resolved — regenerate the PRD.") → **Revise PRD to v*n+1* →** (`revise`) |

## Design

Lists the design artifacts — technical design, design spec, verification plan, and a threat model if
one exists — each with **Read**.

When an execution plan exists **and** no change set has been created yet, a **Reopen a design
stage** card offers **Architecture**, **Product design** and **Verification design**. Reopening
re-runs that stage and everything after it, regenerating the plan; it is refused once execution has
begun.

## Plan

The execution plan, editable before you approve it. Each task row shows its code, title, statement,
priority and estimate, with **↑ ↓** to reorder, **Edit**, **Delete** and **Cancel**, plus
**+ Add a task** at the end. The plan artifact appears under **Produced** with **Read** and, once a
revision produced a second version, **Diff v*n-1* → v*n***.

The bottom bar follows the plan's state:

| State | Bar |
|---|---|
| Awaiting approval | "Approving accepts the plan as it stands and unlocks Build…" → **Approve plan →**, with **Ask for a revision…** |
| Parked for another reason (e.g. `plan_dependencies`) | "This plan needs regenerating before it can be approved." → **Ask for a revision…** |
| Approved, nothing built yet | "This plan is approved. Build runs it task by task." → **Ask for a revision…** |
| Approved, Build started | "This plan is approved and Build has started. Revising is closed once a change set exists." → **Go to Build →** |

**Ask for a revision…** opens a note — "What should the revised plan change?" — that joins the
planner's inputs (`POST …/revise-plan {"note"}`, `idea reject PLAN --note`). When the revision
settles the page says what it changed: "Plan revised: v1 → v2 (added TASK-3)", or "The revision
produced the same plan: still v1, tasks unchanged." An identical plan keeps its version, and a task
that kept its title keeps its code. The pill reads **approved** for an approved plan whatever the
viewport and whether or not Build has started.

## Build

The header reads `<executor> executor`, with `· placeholder code` appended only for `internal`.
Above the cards, the next task's **Run TASK-n: <title>** button, and under it a labelled **Note to
the agent for TASK-n** field — appended to the implementer's brief, as `idea run --note` does. A
failed run's banner has its own note field for its **Retry**. The run button and the change-set cards
are what the page leads with; everything about setup sits behind one collapsed **Setup & details**
row, whose summary counts the environment variables still required (`· 2 env variables required`).
It holds the **Spending cap** card, **Required environment variables** and, when
`git.branch_per_initiative` made one, the branch and pull-request card, and it opens by itself while
the initiative is stopped at its cap, because the cap is raised there; a person's own toggle is kept.
The **Spending cap** card shows the initiative's meter — spent against its cap, model
calls and the coding agent split out, and a plain statement when the agent's spend is not counted
(hermes and omp report none) — with a field to set this initiative's own cap (**Set cap**, or
**Raise cap** when it is stopped at one) and **Use project default**; raising a cap past the spend
sends a stopped initiative back to where it stopped; one stopped partway through a step comes back
as **Stopped** with **Retry**, which runs that step again. Below, one card per change set showing
its `CHG-n` code, the task title, the first 12 characters of the patch digest, a status chip, and
**View diff**.

Status chips: draft, checking, review required, rejected, changes requested, superseded, approved,
applying, applied, reverted, conflicted. The chip is always the status; what is also true about the
change set rides beside it as a marker — **demo** for placeholder output (the `internal` executor
or the demo model), **no file changes** for a no-op, **no changes** when the agent produced no
diff. An applied demo change set reads `APPLIED` `DEMO`.

The diff renders per file — an **added** / **modified** / **deleted** badge, the path, the size, and
the file's new content — falling back to the raw patch text when the response is not structured.

Buttons follow the status:

| Status | Buttons |
|---|---|
| `review_required` | **Approve**, **Approve, accepting *n* findings** (only while the reviewer left *n* open blocking findings), **Request changes…**, **Reject** |
| `approved` | **Apply** |
| `applied` | **Revert** — which opens a confirmation card explaining that this restores the exact pre-apply bytes and leaves git history untouched |
| `conflicted` | **Retry apply**, **Reject** |

These are the same gates as `idea approve CHG-n`, `idea approve CHG-n --apply` and `idea revert` — including the refusal:
an adversarial reviewer's blocking finding stops **Approve**, and **Approve, accepting *n*
findings** is `idea approve <CHG-n> --accept-findings`. A finding from the credential sweep
carries a deny code and is not acceptable either way.

When the change set skips, focuses or removes a test, or edits its check command (the blocking
`suppression` finding, [security-model.md](security-model.md#suppression-markers-need-an-explicit-sign-off)),
the flagged lines are listed directly above the buttons, under "Flagged lines — approving accepts
these", as `path:line: class (marker): line`, so they are read where the sign-off is clicked. The
finding itself, in the list above, shows its text and recommendation without repeating them. Type
and lint suppressions are advisory and stay in the collapsed backlog.

**Request changes…** opens "What should change in CHG-n?"; **Send back with this note** records the
verdict with the note (`POST …/review {"verdict":"changes_requested","note"}`, `idea reject <CHG-n>
--changes --note`). The card then shows "You asked: …", and the task's next run gets the
note in its brief, labelled with the change set it came from.

A change set rejected by a deterministic boundary renders instead as a **SYSTEM DENY** card carrying
the deny code: it cannot be approved, overridden or applied, and the task is re-planned.

### With autopilot on (read-only)

"Autopilot on" for these pages means `GET …/autopilot` says autopilot **drives this initiative**
(`driven: true`; `enabled` is the project's setting and is not enough). Until a daemon sends
`driven`, an enabled status counts only when it shows a run: tasks, a report or an `idea/` branch
(`isDriven` in `autopilot.ts`). The shell reads the status once and hands it to Build, Verify and
Release (`useAutopilotData`); only a `404` means off. Any other failed read keeps the last status,
shows "Autopilot status unavailable, retrying…", and never turns the page back into a manual one —
if nothing was ever read, the manual buttons stay hidden until it is.

When autopilot drives the initiative, Build is a progress view and nothing asks for a click
(`AutopilotBuild.tsx`). It shows the run's status and one-line reason, "*n* of *m* tasks applied",
the release branch, and **tasks by wave** — each with its status (`waiting`, `running`, `applied`,
`parked`, `cancelled`), "round *N* of *M*", the change set it produced and **Last failure** — then the
**Commits** list (short sha, task, change set). Waves are labelled by position (the server numbers them from 0). A parked task also says why and links to the Inbox.
The `GET …/next` answer is shown as copy: `gate CHG-n` and `parked` read as autopilot's own step and
as "resolve it in the Inbox" (see the Now · Needs you · Next strip).

The **Run next task** row and its note field are hidden, and a change set's buttons (Approve,
Request changes, Reject, Apply, Revert, Re-apply, Run again) show **only when its task is parked** —
the one case where autopilot has stopped and a person has to decide (`changeSetActionable` in
`autopilot.ts`). The change-set cards, diffs and findings are still there to read. A secret-sweep
deny keeps its own override. With autopilot off, or against a daemon that has no autopilot endpoint,
the page is exactly as described above.

### Run panel

While an execute runs, the running card shows the run panel (`web/src/RunPanel.tsx`). When nothing
is running, the Build page keeps the last run under a collapsed **Last agent run**, with its files,
actions, notes and report. The panel shows:

- **Current action** - a chip with what the agent is doing now: "editing src/x.ts", "running npm
  test", "reading …". It falls back to **Thinking** while the agent reasons (only the fact is
  shown; the reasoning text is never stored).
- **Actions** - tool calls grouped by call, summarized as "7/12 actions" (with the failed and
  cancelled counts), expandable to the list with each call's status. A call still open when the
  run ends — stopped mid-call, or its result never recorded — reads **cancelled** (⊘), never
  "in progress" under a finished run.
- **Files** - the files the agent has written, live, with +/- line counts; replaced by the
  orchestrator's own diff once the agent finishes.
- **Permissions answered for you** - for an ACP agent, every permission it asked for and the answer
  the harness gave.
- **Meter** - elapsed time, tokens and cost where the executor reports them, and the executor.
- **Errors** - surfaced at the top as an alert.
- **Send a note** - steer the running agent (see [agents.md](agents.md#steering-a-running-agent)).
  For an executor that cannot be steered the box says the note will apply to the next run, and
  notes held for the next run are listed. ⌘/Ctrl+Enter sends it.
- **Open in OpenHands** (when `executor.openhands.ui_url` is set) and **Report** downloads.
- **Remote runs** (when the run's executor is `openhands`): every dispatch of this initiative's
  tasks to the Agent Server - status, attempt, server, conversation id, last event, error - read
  when opened (`web/src/RemoteRuns.tsx`; `idea runs remote`). Every initiative's are on
  `#/runs` (`web/src/RemoteRunsPage.tsx`; `idea runs remote --all`).

It reads the run's stored events first, so a reload or a second tab mid-run shows the whole run so
far, then follows the run's SSE stream (`web/src/useEventStream.ts`). A dropped connection
reconnects with backoff (1 s doubling to 30 s) and resumes after the last event it has - never
replaying the run - the stream is closed while the tab is hidden and resumed when it is shown, and
if the stream cannot be opened at all the panel polls instead (and says "polling"). The running
card, the What changed and attention badges and the queue page refetch when the project's event
stream reports a change, with a slow timer as a backstop, instead of polling every few seconds.

## Verify

A coverage meter — "*p* of *t* criteria · *v* of *r* requirements verified", plus "· *w* waived"
when any are — over one card per requirement.

Each card shows the requirement code and statement, a `verified` / `failed` / `waived` pill once it
has one, and a `modified` pill when the requirement was revised in place (its derived `change_kind`
is `modified`, e.g. after a brownfield `idea new --from` revision) — an *n*/*n* criteria count, and
the acceptance criteria as `metric target (condition)`. (`added` shows no pill; `removed`
requirements are not listed here.)
Requirements still awaiting evidence get a note field and **Waive** and **Add verify task** (which
generates a verification task for the requirement); **Pass** and **Fail** appear beside them once a
change set has been built and applied — until then a line above the cards says so, and the buttons
are not shown at all. A waived requirement offers **Un-waive (pass)**.

**Pass** is the equivalent of `idea verify REQ-1 --pass --note "<how you checked>"`, and the note is
recorded as evidence in the Product Graph.

**With autopilot on (read-only).** Each criterion shows **Passed**, **Failed**, **Needs you** or
**Not run yet** (`criterionView` in `verify.ts`), with the evidence that decided it: the command, its
exit code (`go test ./export (exit 1)`) and the tail of its output, falling back to the criterion's
own `verify` command until it has run. A manual criterion shows its `manual_reason` instead. Evidence
is read from an optional `evidence` object on each criterion (`command`, `exit_code`, `passed`,
`tail`); the page works without it. The commit list sits under the cards. **Pass**, **Fail**,
**Waive**, **Add verify task** and **Confirm all with passing tests** are hidden, except on a
requirement with a manual criterion still open. With autopilot off the page is as above.

## Other surfaces

**Graph health** (`#/i/<id>/health`) — the deterministic risk profile with its tier and detected
signals ("Derived deterministically from the patch contents — no model, no score"), a
"Product gaps · *n*" list from `GET …/gaps` (the same report as `idea gaps`: the eight most severe,
each with its why and the command that closes it, and a **See all** link to the Gaps page — see
[architecture.md](architecture.md#asking-the-graph-gaps)), a
"Traceability gaps · *n*" list from the graph audit, a **Quality** card (below), and a daemon row
showing the address and version (not the state directory, which is deliberately not shown). The sidebar's **Health ↗** opens it.

**Quality** card (on Graph health, and on Build once a change set is applied) — the quality-dimension
scorecard (`GET .../quality`): each enabled dimension with its mode (`advisory`/`gate`) and status,
the checks needing attention with their `[deterministic]`/`[model]` method and file:line citation,
which requirements the result is evidence for, whether the gated dimensions meet the gate, and a
**Measure** button (`POST .../quality`). A dimension never measured, or measured against older work,
reads "not measured" / "(stale)" in the warning tone — never green. Hidden when every dimension is
off. See [configuration](configuration.md#quality-dimensions-verify).

**Document reader** (`#/i/<id>/doc/<artifactId>/<version>`) — the artifact body rendered with a
deliberately minimal Markdown renderer (headings, bold, lists, paragraphs; React nodes, never raw
HTML). Below it, comments: add one with an optional section, and **Promote to question** turns a
comment into an open question.

**Artifact diff** (`#/i/<id>/diff/<from>/<to>`) — a line diff of two artifact versions, `+` added,
`-` removed, everything else context.

**Decision discussion** (`#/i/<id>/decision/<decisionId>`) — a thread you can add to, resolve
buttons for the recommendation and each option, a **Why / Impact** panel, and a "What changed"
panel with **Mark seen**, in words ("Plan tasks replaced", "1 stale mark cleared") rather than event
names. Reached from a decision's timeline entry, a decision node's lineage (**Open where it
lives**), or an invalidated-decision gap; an unknown decision renders **Decision not found** with a
way back to Define, not an empty thread.

**What changed** (`#/i/<id>/changed`) — the initiative's timeline in full, grouped by day: change sets
applied, rejected, denied or reverted, decisions changed, stale marks, failed or stopped runs, and
completed phases, each linking to where it happened. The compact panel above every page shows the
newest few.

**Inbox** (`#/inbox`) — the one page with every open human item (`GET /projects/{id}/inbox`, or
`?initiative=<id>` for `#/i/<id>/inbox`). Each item shows its kind, title, detail and reason
(a judgment reason or finding code, e.g. `fix_rounds_exhausted`), and one button per action the
server lists for it, run exactly as described (`method`, `path`, `body`): a decision's resolve, a
parked task's "Give it one more round" (`POST …/autopilot/resume` naming the task — never the
`start_driver_only` form, which only restarts the driver and which the page refuses to send), a
manual criterion's "Mark all criteria of REQ-1 verified", a release's **Merge** and **Open a pull
request** (the inbox offers no Discard; that is on the Release page only), and an approval's
**Approve the PRD** / **Approve the plan**. Item ids are
`<initiative id>:<kind>:<ref>`. The kinds are `approval` (a PRD or plan held at
`autopilot.prd_gate` / `plan_gate` after its review passed), `release`, `parked_task`, `change_set`
(a change set awaiting review), `finding`, `decision`, `question` and `manual_criterion`, and a kind
this client does not know yet still renders. An approval comes first, since it holds the whole run,
then a release, then parked tasks, then change sets, then
the rest, oldest first. A failed action shows its message on that item, and an item's buttons stay
disabled until the list has been reread. After an action, focus moves to the item now in its place
(or the list's heading). Only `POST` to this project's decision resolve, question answer, finding
disposition, change-set review, autopilot resume, verify and release approve paths is sent;
anything else, a discard included, is refused with a message and nothing is posted. An action whose body has an `<answer>` placeholder shows a field and sends what was
typed. When nothing is open the page says "Nothing needs you."; a failed first load shows the error
with **Retry**, and a daemon with no `/inbox` (404) says so. The shell reads the inbox once and
refetches it on the project event stream, with a timer no faster than every 15 s as the backstop.
`#/queue` redirects here.

### Release

`#/i/<id>/release` (`ReleasePage.tsx`) is the review of what autopilot built on the release
branch, in this order:

1. **Merge outcome** — `idea/<slug> → <start branch>` and what happened to the merge: merged (with
   the short sha), or why it was skipped (for example `autopilot.release_gate` is on).
2. **Hotspots** — what to read first, ranked: open suppression and verify-tamper findings, the
   test-count delta when the server sends one (`report.hotspots.test_count_delta`), protected-path findings, then manual criteria still
   open. A change set carrying a hotspot is flagged in the diff below. A resolved finding is not a
   hotspot.
3. **Spend** — measured dollars (against the dollar cap), the agent minutes *not* in that figure,
   minutes against the minute cap, and rounds against the round cap.
4. **Changes by requirement** — the applied change sets grouped under the requirements their task
   implements (`requirement_ids` on the task), each with a lazily loaded diff from the same
   `GET …/change-sets/{id}/diff` Build uses. A change whose task implements nothing is listed under
   **Other changes**, so no change is hidden. Then the commit list.

When the run finished and nothing has merged (a merge was skipped, or `release_gate` held it), the
page has **one primary button, "Merge into `<start branch>`"** (`POST …/release/approve` with
`{"pr": false}`), **Open PR** (`{"pr": true}`; the returned URL is shown as a link) and
**Discard** (`POST …/release/discard`, after a confirmation). Once merged, the same page is a
read-only record with no buttons. While autopilot is still working, or parked, there is no merge
button. With autopilot off the page says so and points at Build. Each data source (tasks, change
sets, requirements, findings, budget) is read and reported on its own: a failed one shows a
warning, and **Merge and Open PR stay disabled** until the tasks, change sets and findings have
loaded — the page never offers a merge on hotspots it could not read. Merge, Open PR and Discard are also disabled while the status says `driver_running`, because the server answers 409 then; a 409 from `release/approve` (`pr: true` on an already-merged or empty branch included) or `release/discard` is shown as the server sent it. The page does not poll the
status; it comes from the shell.

**Command palette** — `⌘K` / `Ctrl-K` opens a filter box over every page: inside an initiative its
six phases, **Gaps**, **Outcomes**, **Quality**, **Activity** (What changed) and **Graph health**;
everywhere **All initiatives**, **Needs you**, **Settings** and each Settings section
(**Settings › Executor** opens Settings with focus on that section). Typing a node code — `REQ-3`,
`TASK-2`, `OBJ-1`, `MET-1`, `DEC-1`, `CHG-1`, any case — puts **Lineage of REQ-3** first, which
opens `#/i/<id>/lineage/<type>/<code>`. Matching is on the label and a few keywords ("timeline"
finds Activity, "drift" finds Outcomes). `↑`/`↓` move, Enter runs, Escape closes and returns focus
where it was. It lives in `web/src/paletteCommands.ts`.

## Product Graph views

The sidebar's **Product graph** group (below the phases; a second row under them on a narrow
screen) opens the three initiative-wide views. Every node in them, and in the panels below, is
written code-first (`REQ-3`, `TASK-2`, `CHG-1`) and links to its own lineage page.

**Lineage** (`#/i/<id>/lineage/<type>/<ref>`) — the answers `idea trace` gives, from the same `GET …/trace`. **Why** is the provenance tree: what the node points
at (derived from, implements, serves, produced by), followed up to its sources. **Impact** is the
dependents tree — everything that points at it, through to the change sets built from its tasks
and the metrics attributed to those change sets — with a count per staleness class (`stale`,
`obsolete`, `to revalidate`); rows are badged only when stale or obsolete. A node resting on a
retracted assertion is `obsolete` in that assertion's impact, and its Why lists the assertion's
`invalidates` edge. A node reachable two ways
is expanded once and marked "(shown above)" elsewhere. **Full trace** is every edge as a table. The
`<ref>` resolves exactly as the CLI resolves it (id, code, kind or title; codes case-insensitively;
a live row before a superseded one), plus an artifact's graph id and an unambiguous id prefix.
**Open where it lives** goes to the page that shows the node; the `idea trace` command is there to
copy.

**Why / Impact panel** — a disclosure on each requirement (Define's **Requirements** list), task
(Plan), change set (Build), the decision page, and each objective and metric (Define's Objectives
section, Outcomes). Nothing is fetched until it is opened. It shows the first ring each way, the
transitive dependent count with how many are stale, and **Full lineage →**.

**Gaps** (`#/i/<id>/gaps`) — the whole `GET …/gaps` report (Health shows the top eight and links
here), grouped by kind with the most severe group first, filterable by kind and severity. Each gap
shows its why, the nodes it is about and its trigger. The closing action is a button where the UI
can take it — **Accept** / **Dispute** / **Retract** on an unvalidated assumption records the
judgment in place (`POST /assertions/{id}/status`); unimplemented requirements and orphan tasks link
to Plan, unverified requirements and untested criteria to Verify, an invalidated decision to its
discussion, and gaps about objectives or metrics to Outcomes. Every gap also shows its `idea …`
command with a **Copy** button, which is the only action for a kind the UI does not know yet.

**Outcomes** (`#/i/<id>/outcomes`) — each objective with its metrics. A metric card shows the latest
value, baseline → target, a progress bar (the share of the way from the effective baseline to the
target; absent for `maintain` metrics or before a value exists), the drift badge (`on track`,
`off track`, `regressed`, `stale`, `no data`) with the daemon's reasons, guardrail and target-met
chips, and an inline-SVG sparkline of the observations against the target (dashed) and baseline
(dotted). **Observation history** lists every reading newest first with its change and the change
sets that landed since the previous one, each linked to its lineage. **Record value** (value and an
optional note) is `idea metric record`; **Measure** appears for command and url sources and is
`idea metric measure`. Above the objectives, **Works, but fails its objective** lists verified
requirements whose objective is drifting; below them, the outcome chain's gaps.

**Quality** (`#/i/<id>/quality`) — the full form of the Quality card. Per enabled dimension: its
mode (`gate`/`advisory`), status (pass, warn, fail, not measured, stale), every check with its
method (`deterministic`/`model`), detail and citations (`path:line`, or a requirement linked to its
lineage), the requirements the result is evidence for, and a strip of its past measurements from
`GET …/quality/history`. Checks that had nothing to judge fold under "*n* not applicable checks".
Dimensions that are off are listed in one line. **Measure** / **Re-measure** starts the same
operation as the card.

**Review convergence** (Define for the PRD review, Plan for the plan review) — one timeline per
review loop from `GET …/review-telemetry`; a human revise starts a new loop. Each cycle shows its
outcome (converged, revised, stalled, hit max cycles, blocked), the open blocking count and how it
moved since the previous cycle, findings raised / new / re-raised / resolved by severity, findings
demoted to advisory by rule, and gating deterministic findings. Hidden until a review has run.

**Graph diagram** (top of Graph health) — the chain objective → requirement → task → change set →
quality evidence as five linked boxes with counts (and how many are on track, verified, done or
applied); each opens the page holding that layer.

## Keyboard and accessibility

Every control is reachable with Tab and operable with Enter or Space; every interactive element
shows a focus ring (`:focus-visible`). Pages pass axe's WCAG 2 A/AA checks in both the light and the
dark colour scheme (see Tests).

### Shortcuts

`?` (outside a text field) opens this list in the app; it comes from `web/src/shortcuts.ts`, so the
two cannot drift. ⌘ on a Mac, Ctrl elsewhere — either works on any platform.

| Keys | Does |
|---|---|
| `⌘K` / `Ctrl+K` | Open the command palette (above) |
| `?` | Show the keyboard shortcuts |
| `⌘Enter` / `Ctrl+Enter` in a note | Send it: the run note (runs the task), Request changes, a plan revision, a retry, a note to the running agent; in an answer or your own resolution, Enter alone works too |
| `Esc` | Close the open dialog, or the inline form focus is in, and return focus to the button that opened it |
| `↑` `↓` `Enter` in the palette | Move, go |
| `Tab` from the top of a page | **Skip to content** |

Each note field with a shortcut says so under it ("⌘ Enter to send it back"), as its description.

### Focus

- **Skip to content** is the first Tab stop on every page and moves focus to the main region.
- **After a route change** focus moves to the new page's `h1` (its first `h2` when it has none,
  else the main region), once the page has rendered it — never on the first load, so the skip link
  stays first. The palette's Settings sections land on that section's heading instead. Every
  route has exactly one `h1` (Settings' is "Settings"; the document reader's is the document's
  title, its own headings one level down; a decision's is "Discussion"), which the browser suite
  checks route by route.
- **Dialogs** — the command palette and the shortcut reference are modal: focus moves in, Tab
  cycles inside, Escape or a click outside closes, and focus returns to what had it. They render
  into `<body>`, outside the app root, and while one is open the app root is `inert` (removed from
  the accessibility tree, the Tab order and pointer hit testing — a screen reader's virtual cursor
  cannot wander behind it); the live region stays outside it, so announcements are still heard.
- **Inline forms** — Request changes, Ask for a revision…, the revert confirmation (an
  `alertdialog`, focus on **Cancel**), Write my own…, and the objective/metric edit and add forms:
  focus moves to the first field, Escape (while focus is inside) closes, and focus returns to the
  button that opened it. Tab is not trapped; the page around them is still live.

### Announcements

One polite live region (`web/src/announce.ts`, rendered once by the shell) says what an async action
did when the only other sign is a chip changing colour: a change-set action landing ("CHG-2
applied.", or its error), the plan approved, an objective or metric saved or (un)linked, an
operation starting and finishing or stopping, an agent run starting. It is deliberately quiet — one
message per completed action or state change, never per streamed run event; the run panel's
current-action chip is not a live region. An agent run's start and its operation's end share a
topic: messages on one topic are held for 0.8s and only the most specific is said, and a less
specific one arriving within 4s of it is dropped — so a run that starts and ends inside one poll,
or a stopped run's panel catching up, is heard once, as "Executing the plan finished/stopped." Errors that block (a failed run's banner, the run's own
errors) are `role="alert"`.

### Reduced motion

Under `prefers-reduced-motion: reduce` spinners, the run chip's pulse and every transition stop.

## Settings

Settings writes the same `.idea-harness/harness.yaml` the CLI edits. The shell's **Demo mode**
banner (see Layout) is the only one here. Demo mode means one thing and not the two this used to
describe: the configured `default_model` does not resolve to a registered provider, so requests
fall through to the built-in one (`internal/daemon/providers.go`, `isDemo`).

Environment variables are not consulted. A key exported with no `default_model` set is still demo
mode; a `default_model` naming a provider you have no key for is **not** demo mode — it is a run
that will fail with a 401, which is why `idea doctor` reports that case separately.

### Model

Pick a **Provider** from the configured list (each labelled "key missing", "refused" or "not
configured" when it is not ready); the model list for that provider loads live, starting with the
default model's provider or, with none, the first ready one. What the load found — the count, or why
that provider cannot be called — is shown in this card, not at the bottom of the page. Filter it,
click a chip, or type any `provider/model` into **Selected model**, then **Save model** — which sets
`default_model` and confirms "Saved — will apply to the next initiative." **Reload models**
re-fetches the list. Leaving it blank auto-selects.

### Providers

Each provider's readiness — **ready**, **missing key**, **refused**, or **not configured** — with
its type, base URL and the environment variable its key is read from. In demo mode a ready provider
the default model does not use reads **ready · not selected**: a working local Ollama does not take
the project out of demo mode until a model is selected.

**refused** is its own state, not a kind of missing key. The daemon rejects an entry that would
send a preset's `api_key_env` somewhere else — an overridden `base_url` on a built-in preset — and
the reason is printed under the provider. The key may well be set; setting it again fixes nothing,
and the file is what needs editing. These were all rendered as "missing key" until the daemon began
reporting `key_set` separately from `ready`.

### Add provider

Six presets: **OpenAI**, **Anthropic**, **Google Gemini**, **DeepSeek**, **OpenRouter** and
**Ollama (local)**. Choosing one fills in its base URL and the environment variable its key is read
from, and saving registers the provider under that preset's name. API keys are read from environment
variables, never stored inline.

The form cannot register a **custom** endpoint: its provider name is always one of the six, and the
daemon refuses a preset whose `base_url` has been changed — that combination would send the preset's
well-known key to an operator-supplied host (the one exception is Ollama moving between loopback
ports). A custom OpenAI-compatible endpoint needs a new provider *name*, so it goes in from the
terminal: `idea setup model add groq --type openai --base-url https://api.groq.com/openai/v1 --key-env
GROQ_API_KEY`.

### Executor

The executor profile — the whole `executor` block — is edited here, with each kind's trust
trade-off stated under the kind (nothing leaves the machine, local with network and your key, or
another machine), the executor/model compatibility advisory as you type ("Known not to work" /
"Untested"), the block's configuration problems, and which referenced variables are set. The
**Parallel execution** field at the bottom sets `execute.max_parallel` — how many independent ready
tasks `idea run` starts at once.

- **Kind** — `auto` (what an unset kind means), `internal` (the placeholder), `container`, `omp`,
  `hermes`, `acp` or `openhands`. The selection is what `harness.yaml` asks for; under `auto` the card also says what
  it resolves to right now — "Requested: auto · resolves to: internal." — with the daemon's
  `NO REAL CODE WILL BE WRITTEN` warning when it fell back to the placeholder (`GET …/executors`'
  `resolution`).
- **Image** — the container image carrying the agent CLI.
- **Model** — the coding model as `provider/model`; empty falls back to the default.
- **ACP agent** (`acp`) — the agent's command inside the image (words, or a JSON array), the name
  the provider key is exposed under, and the turn timeout.
- **OpenHands Agent Server** (`openhands`) — the server URL (https unless loopback), the agent
  (`openhands` or an ACP agent the server carries, with its command), the session key's variable
  name, **Keep the coding model's provider key on this machine**, and the optional web UI link.
- **MCP servers** (`acp`) — each a stdio server (command, arguments, environment) or an http/sse
  server (URL, headers); every variable or header is **from variable** (a name) or **literal**, and
  a literal whose name or value looks like a credential is refused at the field, as the config
  loader refuses it.

**Save executor** sends only what changed. **Run smoke test** runs the saved profile for any coding
agent kind (hermes, omp, acp, openhands), and is disabled while the form has unsaved changes.

The image and key status lines appear only for a kind that has an image or a key to report. The
trade-off line under the kind is the one [`agents.md`](agents.md#security--trust-tradeoff--read-this-before-wiring-an-agent)
states: `internal` writes a placeholder and nothing leaves the machine (and `auto` resolving to it
carries the daemon's `NO REAL CODE WILL BE WRITTEN` warning); `omp` and `hermes` run with network
egress, auto-approve and their provider API key, so only an image you trust; `acp` the same, widened
by its MCP servers; `openhands` uploads the work root — and the provider key unless withheld — to
another machine whose sandbox the harness does not enforce (see
[`security-model.md`](security-model.md#what-this-does-not-protect-against)).

That is the same tradeoff `idea setup executor` prints. Read [`docs/agents.md`](agents.md) before
switching; the one-liner is `idea setup executor --kind hermes|omp --image <img> --model
<provider/model> --yes`.

### Apply

Three cards, in this order:

- **Git** — three opt-in checkboxes: **Commit on apply** (`git_commit: true`; each applied change set
  also creates a git commit staging only the patch's files), **Allow committing on the default
  branch** (the guard that refuses a commit straight onto `main` unless you allow it) and **Branch
  per initiative** (`idea/<name>`, checked out the first time the initiative applies; refused if the
  workspace has unrelated uncommitted changes). Agent commits always run with git hooks disabled.
  The resulting commit SHA is not surfaced anywhere in the UI; revert remains a byte-for-byte file restore,
  not git history.
- **Review rigor** — `auto` (the default), `quick`, `standard` or `thorough`, with one line of explanation per level.
- **Secret exemptions** — every finding marked "not a secret", as a fingerprint (never the value)
  plus path, actor and time, each with **Revoke**. Revoking makes the sweep deny that value again.

### Budget

The project's default spending cap per initiative (`budget.default_initiative_usd`; empty for none),
and every initiative's meter. One initiative's own cap is set on its Build page. When a cap is in
force, a compact meter shows above every phase of that initiative; when the initiative is stopped at
its cap, the meter says so and links to Build.

### Integrations

Health for Slack and Linear, and an editor for each: whether each is configured and running, which token
environment variables are set (never their values), problems such as an empty Slack allowlist or
dropped deliveries, delivery counts, the Socket Mode connection and the Linear poll. A configured
integration has a **Send test message** (Slack) or **Test connection** (Linear) button, the same
check as `idea integrations test`. **Set up** / **Edit settings** opens the integration's section:
Slack's channel ID, the events it posts (with **Reset to the defaults**), who is mentioned when a
human is needed, who may act from Slack, Socket Mode, and the token variable names; Linear's team,
project, inbound polling and label, poll interval and state mapping. Saving writes the section to
`harness.yaml` (validated as a hand edit would be, comments kept, no restart); **Turn off** removes
it. Tokens never pass through the browser — the editor names the variables and says whether each is
set, and refuses a token pasted into any field; see [`integrations.md`](integrations.md).

## Automations

`#/automations` lists the background jobs: **Linear inbound polling**, **Scheduled metric
measurement** and **Scheduled eval**. Each card has an On/Off switch (off by default — nothing runs
until it is turned on), its schedule, when it last ran and runs next, **Run now** (one run, on or
off), and its history — when, trigger (schedule or Run now), status, cost and the result or error.
The measurement card lists the command/url metrics it covers with each one's cadence, last and next
measurement, why the schedule skips one (no cadence, url sources off), and **Measure now**. The eval
card sets the model, the per-run cost cap (required), the interval, and optionally the suite, cases
and baseline; its Run now spends real money up to the cap. See
[`configuration.md`](configuration.md#automations).

### Notifications

Web Push for the project being viewed, per browser. **Turn on notifications on this device** asks
the browser for permission — only then, never on load — subscribes with the daemon's VAPID key and
registers the subscription (`POST …/push/subscriptions`). Each subscribed browser is listed with the
push service it uses (host only), a checkbox per event — *needs your judgment*, *change set ready
for review*, *verification failed*, *outcome drifting* — **Send a test**, and **Turn off** (this
project only; other projects keep theirs). A notification opens the page it is about. Delivery,
retries and what the payload carries: [`configuration.md`](configuration.md#push-notifications).
If the push service replaces this browser's subscription, the service worker re-registers it on its
own, page open or not, using a renewal token kept for it at subscribe time
([`security-model.md`](security-model.md#remote-access)); a browser it cannot renew drops out of the
list once the push service reports the old one gone, and Settings offers **Turn on** again. Unavailable, with the reason, on a page that is not a secure context (HTTPS or `localhost`) or a
browser without push — on an iPhone, add the app to the Home Screen first.

### Remote access

The browsers signed in from other devices, each with **Revoke** (or **Sign out** on this one), and
**Sign out everywhere**. Signing a device in is deliberately not here: `idea ui pair` on the
daemon's machine mints the one-time code. See [`configuration.md`](configuration.md#remote-access).
If pairing codes were burned in the last 7 days — too many wrong codes tried at the sign-in page
while they were outstanding — the panel says how many and when: someone who can reach the daemon
may be guessing ([`security-model.md`](security-model.md#remote-access)).

## Remote use and phones

The same app serves a phone. Turned on and secured as in
[`configuration.md`](configuration.md#remote-access) (`tailscale serve` is the recommended path), a
browser on another device gets the page **without the API token** and a **Sign in** screen asking
for a pairing code from `idea ui pair`; after that it is the full UI, on a session that expires and
can be revoked. If the session ends, the next request returns it to Sign in.

Wrong codes never lock you out. Too many from one device refuse that device for up to 15 minutes.
Too many from anywhere while your code is waiting burn that code, and Sign in says so; run
`idea ui pair` again and the new code works straight away. A signed-in browser is never affected.

At phone widths (≤ 760px) the sidebar is a top bar, and change-set review is built for the thumb:

- **diffs** wrap long lines by default (**Wrap long lines** turns it off, and then each file scrolls
  sideways on its own, never the page); a change set of more than three files opens with only the
  first two expanded, each file header showing `+added −removed`, with **Expand/Collapse all
  files**;
- the **decision bar** — Approve, Request changes…, Reject, and the note form — sticks to the bottom
  of the screen while the diff scrolls. The note can go back as **Send back with this note** or
  **Reject with this note**;
- questions and decisions are answered in place, as on the desk.

**Installable.** The daemon serves a web app manifest and icons, so a browser on a secure context
offers "Install" / "Add to Home Screen". A service worker (`web/public/sw.js`) provides an offline
page when the daemon cannot be reached and caches the content-hashed `/assets/` files. It never
caches the app's HTML (on loopback it carries the token) or anything under `/api/`, and does not even
intercept those requests: no product data is ever stored on the device.

## Tests

- **Component tests** — `web/src/components.test.tsx` renders the components in jsdom (opted in per
  file with `// @vitest-environment jsdom`) against a stubbed daemon (`web/src/testing/fakeDaemon.ts`)
  and asserts what they send and show: the note inputs, the change-set chip, NotFound, Settings'
  executor display. `web/src/settings/settingsComponents.test.tsx` does the same for Settings'
  editors (Executor, Budget, the Slack and Linear editors and the Integrations panel), the budget
  meter and Automations: what each renders from the daemon, what it refuses before a round trip
  (a pasted token or secret-looking literal, a cap of $0, an eval cost cap that is not > 0), what
  it sends, and the daemon's refusal shown (`fail(status, error)` in `fakeDaemon`). `pnpm test`
  runs them with the rest of the unit suite.
- **Browser suite** — `make e2e` (`web/e2e`, Playwright, Chromium) builds the binary, starts a
  hermetic demo daemon (port 19590 or `IDEA_E2E_PORT`, state under `web/e2e/.work`, every provider
  key unset), seeds an initiative, and drives idea → PRD → answer → plan and a no-op revision → run
  with a note → diff → request changes with a note → approve → apply → verify → activity and health,
  plus not-found routes, the queue, the document reader, an objective edit, the keyboard (skip link,
  focus on route change, ⌘K to a node code and a Settings section, `?`, Escape and ⌘/Ctrl+Enter in
  a note form) and Settings. Every page gets an axe (WCAG 2 A/AA) check in **both colour schemes**
  (`prefers-color-scheme: light` and `dark`) that fails on a serious or critical violation; a
  modal is checked with the whole page, which is valid because the page under it is `inert`.
  Accepted exceptions, each with its reason, live in `web/e2e/a11y.ts` (none today).
  `IDEA_E2E_A11Y=report` logs violations instead of failing, and `IDEA_E2E_SHOTS=<dir>` keeps a
  screenshot of each checked page in each scheme.
- **Bundle size budget** — `make web-size-check` (`web/scripts/check-build-size.mjs`, run by
  `make ci` and by the tag workflow's `web` job after a build) walks each page's chunk graph and
  fails when the app's or the API reference's initial JS, deferred JS or CSS passes its raw or
  gzip -9 budget, or the whole embedded `dist/` passes its raw budget. It also fails when the app
  shares any chunk with the API reference but Vite's modulepreload polyfill, so Scalar's Vue code
  can never enter the app, and when Scalar's AgentScalar chunk becomes initial on either page. The
  budgets and the measurement they rest on are in the script's header: raise a budget only with a
  fresh measurement in the commit. `web/scripts/check-build-size.test.mjs` tests the graph walker
  on small fixture dists, under `pnpm test`.
- **Keyboard tests** — `web/src/keyboard.test.tsx` (jsdom) covers ⌘/Ctrl+Enter, Escape and focus
  return, the `?` and ⌘K dialogs, the live region, and the objective/metric edits and unlink.
- **Remote use** — `web/e2e/remote.e2e.ts` adds a second project and checks the switcher (canonical
  `#/p/` addresses, remembered choice, deep links, an unknown project); then a phone on "another
  device" — Chromium resolves `remote.test` to the loopback daemon, which `demo-daemon.sh` allows —
  is served no token, signs in with a code from `idea ui pair`, switches project in the top bar,
  answers a question, reviews a diff and approves and applies from the sticky bar at 390px, and signs
  out from Settings, with an axe check on each page. `remoteUse.test.ts` and
  `remoteUse.components.test.tsx` cover the same logic and components in vitest.
- **Settings and automations** — `web/e2e/settings-automations.e2e.ts` edits an integration,
  switches the executor profile to internal and back, watches a spending cap stop a demo run
  (`demo.cost_per_call_usd`) and raising it send the initiative back, and toggles an automation, runs
  it now and reads its history.
- **Every route, two widths, two schemes** — `web/e2e/views.e2e.ts` runs last, on the state the
  others left, and visits every route (Home, Settings, Automations, Remote runs, Needs you,
  not-found, the six phases, health, activity, gaps, outcomes, quality, a task's lineage, a
  decision, a document, an artifact diff, an unknown initiative) at 390px and 1280px. For the diff
  it seeds a second initiative whose PRD is revised after a person edits `OBJ-1` — the demo
  provider writes the same PRD every time, so only that edit gives the diff added and removed
  lines — and checks both kinds render. On each it checks exactly one `h1`; no horizontal
  overflow in either colour scheme — `scrollWidth <= innerWidth`, and, because `html` and `body`
  clip sideways overflow rather than scroll it, no visible element (collapsed `<details>` opened
  for the check) past the right edge unless a box of its own scrolls or clips it; and axe.
- **Autopilot views** — `web/src/autopilot.test.ts`, `inbox.test.ts`, `release.test.ts`,
  `buildLogic.autopilot.test.ts` and `verify.autopilot.test.ts` cover the pure logic (status labels,
  cap meters, the read-only rule, `/next` tokens, wave grouping, criterion evidence, hotspot ranking,
  grouping by requirement). `inbox.components.test.tsx`, `release.components.test.tsx` and
  `buildLogic.autopilot.components.test.tsx` render `InboxPage`, `ReleasePage`, `BuildPage` and
  `VerifyPage` against `fakeDaemon`. `web/e2e/ui-autopilot.e2e.ts` drives the Inbox, the read-only
  Build and Verify and the Release page in Chromium with the autopilot endpoints answered by
  `page.route` (the suite's demo daemon runs no autopilot), with an axe check on each page.
  `web/e2e/ui-autopilot-live.e2e.ts` is the same pages against a real daemon, no mocks: it starts a
  second hermetic daemon (`autopilot-daemon.sh`), runs `idea new --autopilot` in a repository with a
  commit, and asserts the Inbox holds exactly the one manual criterion, Build is read-only with
  the task applied, Verify shows the machine pass with `test -f hello.txt (exit 0)`, and Release
  shows the merge. It needs Docker and the `alpine:3` image (the verify command runs in the check
  sandbox) and is skipped, by name, without them. The client types for the endpoints are
  hand-written in `web/src/autopilotApi.ts` from `docs/openapi.yaml` (the repo has no TypeScript
  generator); the live test is what checks them against the daemon.
- **CLI/UI parity** — [`ui-parity.md`](ui-parity.md) maps every CLI verb to its UI surface or says
  why it is CLI-only; `TestUIParityLedger` fails when a verb is added without a row.
