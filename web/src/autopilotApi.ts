// HAND-WRITTEN API CONTRACT for the M10 autopilot endpoints (slice S5).
//
// These types and the fetchers below mirror the S4/S5 shared contract
// (docs/plans/milestone-10-autopilot.md section 4.6). The server side (S4)
// adds the same shapes to docs/openapi.yaml. This repo has no generated TS
// client, so this ONE file is the single place to check against, or swap for
// generated types, after S4 merges. Nothing else in web/src redeclares them.
//
//   GET  /projects/{p}/initiatives/{id}/autopilot          -> AutopilotStatus
//   POST /projects/{p}/initiatives/{id}/autopilot/resume   -> AutopilotStatus
//   GET  /projects/{p}/inbox[?initiative=<id>]             -> { items: InboxItem[] }
//   POST /projects/{p}/initiatives/{id}/release/approve    {pr} -> MergeOutcome
//   POST /projects/{p}/initiatives/{id}/release/discard    -> 204
import { api, get, post, resource } from "./api";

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
  wave: number;
  status: AutopilotTaskStatus;
  round: number;
  max_rounds: number;
  last_failure: string;
  // "CHG-1" or "" when the task has no change set yet.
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

// The existing workflow.AutopilotReport JSON, field names unchanged. Go
// encodes a nil slice as null, so every list is read through `?? []`.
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
  max_rounds_per_task: number;
  max_rounds: number;
  max_minutes: number;
  // Not in the S4 contract today. When the server starts sending the change in
  // the number of tests across the release, the Release page shows it as a
  // hotspot; until then it is simply absent.
  test_count_delta?: number | null;
}

export interface MergeOutcome {
  merged: boolean;
  skipped_reason: string;
  merge_sha: string;
  pr_url: string;
}

export interface AutopilotStatus {
  enabled: boolean;
  state: AutopilotState;
  why: string;
  driver_running: boolean;
  branch: string;
  start_branch: string;
  merge: { merged: boolean; skipped_reason: string; merge_sha: string } | null;
  tasks?: AutopilotTask[] | null;
  report?: AutopilotReport | null;
}

export type InboxKind =
  | "decision"
  | "question"
  | "finding"
  | "parked_task"
  | "manual_criterion"
  | "release";

export interface InboxAction {
  label: string;
  method: "POST";
  // With or without the /api/v1 prefix; see inboxActionPath.
  path: string;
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

// inboxActionPath turns an action's path into one `api()` accepts (it prefixes
// /api/v1 itself). The server may send the path with or without that prefix.
export function inboxActionPath(path: string): string {
  return path.replace(/^\/api\/v1(?=\/)/, "");
}

// runInboxAction performs one action exactly as the server described it.
export function runInboxAction(action: InboxAction): Promise<unknown> {
  return api<unknown>(action.method, inboxActionPath(action.path), action.body ?? undefined);
}
