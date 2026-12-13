// HAND-WRITTEN API CONTRACT for the M10 autopilot endpoints (slice S5).
//
// These types and the fetchers below mirror what slice S4 adds to
// docs/openapi.yaml (branch m10-s4-cli: getAutopilotStatus, getInbox,
// resumeAutopilot, approveRelease, discardRelease). This repo has no generated
// TS client, so this ONE file is the single place to check against, or swap for
// generated types, after S4 merges. Nothing else in web/src redeclares them.
//
//   GET  /projects/{p}/initiatives/{id}/autopilot          -> AutopilotStatus
//   POST /projects/{p}/initiatives/{id}/autopilot/resume   -> AutopilotStatus
//   GET  /projects/{p}/inbox[?initiative=<id>]             -> { items: InboxItem[] }
//   POST /projects/{p}/initiatives/{id}/release/approve    {pr} -> MergeOutcome
//   POST /projects/{p}/initiatives/{id}/release/discard    -> 204
import { api, get, HttpError, post, resource } from "./api";

export type AutopilotState =
  | "running"
  | "waiting"
  | "paused"
  | "parked"
  | "complete"
  | "merged"
  | "failed"
  | "off";

export type AutopilotTaskStatus = "waiting" | "running" | "applied" | "parked" | "cancelled";

export interface AutopilotTask {
  code: string;
  title: string;
  // 0 for the tasks that can run first, one more for each level they wait on.
  wave: number;
  status: AutopilotTaskStatus;
  round: number;
  max_rounds: number;
  last_failure: string;
  // "CHG-1", or "" before the task has a change set.
  change_set: string;
  park_reason: string;
}

export interface AutopilotCommit {
  task: string;
  change_set: string;
  sha?: string;
}

export interface AutopilotParked {
  task: string;
  reason: string;
  why: string;
}

export interface AutopilotManualCriterion {
  requirement: string;
  key: string;
  text: string;
  manual_reason?: string;
}

export interface AutopilotMerge {
  merged: boolean;
  skipped_reason: string;
  merge_sha: string;
}

export interface ReportCriterion {
  key: string;
  text: string;
  status: "pass" | "fail" | "needs_you" | "waived" | "unverified";
  command: string;
  exit_code: number | null;
  manual_reason: string;
  /** The newest run on a change set that was not applied, while there is no evidence yet. */
  last_run?: { change_set: string; passed: boolean; exit_code: number; line: string };
}

export interface ReportRequirement {
  code: string;
  title: string;
  status: "verified" | "failed" | "needs_you" | "pending";
  criteria: ReportCriterion[];
}

export interface ReportHotspots {
  suppression?: string[] | null;
  tamper?: string[] | null;
  protected_paths?: string[] | null;
  weak_verify?: string[] | null;
  // Tests added minus tests removed; null while the harness does not measure it.
  test_count_delta?: number | null;
}

// The workflow.AutopilotReport JSON. Go encodes a nil slice as null, so every
// list is read through `?? []`.
export interface AutopilotReport {
  rounds_per_task?: Record<string, number> | null;
  rounds: number;
  parked?: AutopilotParked[] | null;
  replans: number;
  resumes: number;
  agent_minutes: number;
  spend_usd: number;
  agent_spend_measured: boolean;
  unmeasured_agent_minutes: number;
  commits?: AutopilotCommit[] | null;
  manual_criteria?: AutopilotManualCriterion[] | null;
  decided?: { kind: "decision" | "question"; item: string; chosen: string }[] | null;
  max_rounds_per_task: number;
  max_rounds: number;
  max_minutes: number;
  branch?: string;
  start_branch?: string;
  requirements?: ReportRequirement[] | null;
  hotspots?: ReportHotspots | null;
  merge?: AutopilotMerge | null;
  inbox_count?: number;
  demo?: boolean;
  commits_unsigned?: boolean;
  warnings?: string[] | null;
  // Also sent at the top level of the report; `hotspots.test_count_delta` is
  // the one the Release page reads.
  test_count_delta?: number | null;
  summary?: string;
}

export interface MergeOutcome {
  merged: boolean;
  skipped_reason: string;
  merge_sha: string;
  pr_url: string;
}

export interface AutopilotStatus {
  // The PROJECT's autopilot setting. It does not say that this initiative is
  // run by autopilot: see `driven`, and isDriven() in autopilot.ts.
  enabled: boolean;
  // True when autopilot is driving THIS initiative (it has an idea/* release
  // branch or any autopilot.* journal event). Every daemon with S4 sends it;
  // isDriven() keeps a fallback only for an older one.
  driven?: boolean;
  state: AutopilotState;
  why: string;
  driver_running: boolean;
  branch: string;
  start_branch: string;
  merge: AutopilotMerge | null;
  tasks?: AutopilotTask[] | null;
  report?: AutopilotReport | null;
}

export type InboxKind =
  | "decision"
  | "question"
  | "finding"
  | "parked_task"
  | "manual_criterion"
  | "release"
  // autopilot.prd_gate / plan_gate: the PRD or plan passed its review and
  // waits for a person's approval.
  | "approval"
  // The run failed outright: the one action retries it.
  | "failed"
  // The run stopped at its spending cap; raising the cap resumes it.
  | "budget"
  // A requirement failed after the initiative completed: verify or waive it.
  | "verification"
  // A change set awaiting a person's review (built by hand, or a gate left on).
  | "change_set";

export interface InboxAction {
  label: string;
  method: string;
  // The full path, `/api/v1/projects/...`.
  path: string;
  // A string value of "<answer>" is a placeholder the person fills in.
  body: Record<string, unknown> | null;
}

export interface InboxItem {
  id: string;
  kind: InboxKind;
  initiative_id: string;
  title: string;
  detail: string;
  reason: string;
  created_at: string;
  actions?: InboxAction[] | null;
}

export function getAutopilot(projectId: string, initiativeId: string): Promise<AutopilotStatus> {
  return get<AutopilotStatus>(resource(projectId, initiativeId, "autopilot"));
}

// isNotFound is "this daemon has no such endpoint (or resource)". It is the
// ONLY failure that means autopilot is off; every other one is a failed read.
export function isNotFound(e: unknown): boolean {
  return e instanceof HttpError && e.status === 404;
}

// getNextToken reads the machine token from the EXISTING `GET .../next`
// (docs/openapi.yaml getNextAction): `gate CHG-n` and `parked` are the two
// answers autopilot adds, and neither is a command a client runs.
export async function getNextToken(projectId: string, initiativeId: string): Promise<string> {
  const res = await get<{ action?: string }>(resource(projectId, initiativeId, "next"));
  return res?.action ?? "";
}

export async function getInbox(projectId: string, initiativeId?: string): Promise<InboxItem[]> {
  const q = initiativeId ? `?initiative=${encodeURIComponent(initiativeId)}` : "";
  const res = await get<{ items?: InboxItem[] | null }>(`/projects/${encodeURIComponent(projectId)}/inbox${q}`);
  return res?.items ?? [];
}

export function resumeAutopilot(projectId: string, initiativeId: string): Promise<AutopilotStatus> {
  return post<AutopilotStatus>(resource(projectId, initiativeId, "autopilot/resume"), {});
}

export function approveRelease(projectId: string, initiativeId: string, pr: boolean): Promise<MergeOutcome> {
  return post<MergeOutcome>(resource(projectId, initiativeId, "release/approve"), { pr });
}

export function discardRelease(projectId: string, initiativeId: string): Promise<void> {
  return api<void>("POST", resource(projectId, initiativeId, "release/discard"));
}

// ---- inbox actions -----------------------------------------------------------
//
// An inbox item carries the call that resolves it, and this client performs
// it. The server is trusted for WHICH call, not for any call at all: a path
// that is not one the inbox builder can produce is refused, so a bad or
// tampered item cannot make the page POST somewhere else.

const ID = "[^/]+";
const ALLOWED_SUFFIXES: RegExp[] = [
  new RegExp(`^/decisions/${ID}/resolve$`),
  new RegExp(`^/questions/${ID}/answer$`),
  new RegExp(`^/change-sets/${ID}/review$`),
  new RegExp(`^/findings/${ID}/disposition$`),
  new RegExp(`^/initiatives/${ID}/autopilot/resume$`),
  new RegExp(`^/initiatives/${ID}/verify$`),
  new RegExp(`^/initiatives/${ID}/release/approve$`),
  // The approval item's one action: approve the PRD or the plan at a gate.
  new RegExp(`^/initiatives/${ID}/approve$`),
  new RegExp(`^/initiatives/${ID}/approve-plan$`),
  // The failed item's one action: run the initiative again.
  new RegExp(`^/initiatives/${ID}/retry$`),
  // release/discard is deliberately absent: the inbox never offers it, and
  // discarding is a confirmed action on the Release page only.
];

// inboxActionError is "" when the action may be sent, else why not.
export function inboxActionError(action: InboxAction, projectId: string): string {
  if (action.method !== "POST") return `Refused: the inbox sent "${action.method}", and only POST is allowed.`;
  const prefix = `/api/v1/projects/${encodeURIComponent(projectId)}`;
  if (!action.path.startsWith(prefix + "/")) return "Refused: the action is not for this project.";
  const rest = action.path.slice(prefix.length);
  if (rest.includes("..") || rest.includes("?") || rest.includes("#")) return "Refused: the action's path is not valid.";
  if (!ALLOWED_SUFFIXES.some((re) => re.test(rest))) return "Refused: the action is not one the inbox is known to send.";
  // `start_driver_only` restarts the driver and unparks nothing. A resume the
  // inbox offers is the explicit unpark form (it names a task), never that.
  if (rest.endsWith("/autopilot/resume") && action.body?.start_driver_only) {
    return "Refused: an inbox resume must unpark the task, not only restart the driver.";
  }
  return "";
}

export const ANSWER_PLACEHOLDER = "<answer>";

// needsAnswer is an action whose body has a value the person must type.
export function needsAnswer(action: InboxAction): boolean {
  return Object.values(action.body ?? {}).some((v) => v === ANSWER_PLACEHOLDER);
}

// withAnswer fills the placeholder; every other field is sent as given.
export function withAnswer(action: InboxAction, answer: string): InboxAction {
  const body: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(action.body ?? {})) body[k] = v === ANSWER_PLACEHOLDER ? answer : v;
  return { ...action, body };
}

// inboxActionPath turns an action's path into one `api()` accepts (it prefixes
// /api/v1 itself).
export function inboxActionPath(path: string): string {
  return path.replace(/^\/api\/v1(?=\/)/, "");
}

// runInboxAction performs one allowed action exactly as the server described
// it, and throws, sending nothing, for one that is not allowed or still has an
// unanswered placeholder.
export function runInboxAction(action: InboxAction, projectId: string): Promise<unknown> {
  const refusal = inboxActionError(action, projectId);
  if (refusal) return Promise.reject(new Error(refusal));
  if (needsAnswer(action)) return Promise.reject(new Error("Type an answer first."));
  return api<unknown>("POST", inboxActionPath(action.path), action.body ?? undefined);
}
