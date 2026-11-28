// Pure autopilot display logic (M10 S5): the status label, the cap meters,
// the "who may act on this" rule for read-only Build/Verify, and what the
// `/next` tokens `gate CHG-n` and `parked` mean. No DOM, so it is unit-testable.
import type { AutopilotReport, AutopilotStatus, AutopilotTask } from "./autopilotApi";

// isDriven is the one question every page asks: is autopilot driving THIS
// initiative? `enabled` is the project's setting and says nothing about one
// initiative, so it is not used for that. The server's `driven` is the answer.
// Until a daemon sends it, an enabled status counts as driving this initiative
// only when there is evidence of a run: tasks, a report, or an `idea/` release
// branch. A missing status is "no", so Build and Verify stay exactly as they
// were against an older daemon.
export function isDriven(ap: AutopilotStatus | null | undefined): boolean {
  if (!ap) return false;
  if (typeof ap.driven === "boolean") return ap.driven;
  if (ap.enabled !== true) return false;
  return (ap.tasks ?? []).length > 0 || !!ap.report || (ap.branch ?? "").startsWith("idea/");
}

// autopilotOn is isDriven under the name the pages already use.
export const autopilotOn = isDriven;

// readOnlyFor is whether a page hides its manual actions. It does when
// autopilot drives the initiative, and also when the status could not be read
// and nothing is known of it (`unavailable` with no last status): a failed
// fetch must never put manual buttons in front of a run that may be driven.
export function readOnlyFor(ap: AutopilotStatus | null | undefined, unavailable: boolean): boolean {
  return isDriven(ap) || (unavailable && !ap);
}

export function tasksOf(ap: AutopilotStatus | null | undefined): AutopilotTask[] {
  return ap?.tasks ?? [];
}

// parkedTasks are the tasks autopilot gave up on, from the task list, with the
// report's own parked list as a fallback for a status that has no task rows.
export function parkedTasks(ap: AutopilotStatus | null | undefined): string[] {
  const fromTasks = tasksOf(ap)
    .filter((t) => t.status === "parked")
    .map((t) => t.code);
  if (fromTasks.length > 0) return fromTasks;
  return (ap?.report?.parked ?? []).map((p) => p.task);
}

export type StatusTone = "ok" | "warn" | "bad" | "idle";

export interface StatusLabel {
  text: string;
  tone: StatusTone;
}

// statusLabel is the sidebar/strip status: one of "Autopilot running",
// "Parked (n)", "Ready for review" or "Merged". `paused` and `failed` have no
// name in the plan; they say what they are rather than read as "running".
// null when autopilot is off.
export function statusLabel(ap: AutopilotStatus | null | undefined): StatusLabel | null {
  if (!ap || !autopilotOn(ap)) return null;
  const merged = ap.state === "merged" || ap.merge?.merged === true;
  if (merged) return { text: "Merged", tone: "ok" };
  switch (ap.state) {
    case "running":
    case "waiting":
      return { text: "Autopilot running", tone: "ok" };
    case "parked": {
      const n = Math.max(1, parkedTasks(ap).length);
      return { text: `Parked (${n})`, tone: "warn" };
    }
    case "complete":
      return { text: "Ready for review", tone: "ok" };
    case "paused":
      return { text: "Autopilot paused", tone: "warn" };
    case "failed":
      return { text: "Autopilot failed", tone: "bad" };
    default:
      return null;
  }
}

export interface CapMeter {
  label: string;
  // Text such as "12 of 60 min" or "$1.20 of $20.00".
  text: string;
  // 0..1; 0 when there is no cap to measure against.
  fraction: number;
  tone: "ok" | "warn" | "over";
}

function tone(fraction: number): CapMeter["tone"] {
  if (fraction >= 1) return "over";
  return fraction >= 0.8 ? "warn" : "ok";
}

function minutes(n: number): string {
  return Number.isInteger(n) ? String(n) : n.toFixed(1);
}

function usd(n: number): string {
  return n !== 0 && Math.abs(n) < 0.01 ? `$${n.toFixed(4)}` : `$${n.toFixed(2)}`;
}

// minutesMeter is agent minutes against the run's minute cap.
export function minutesMeter(report: AutopilotReport | null | undefined): CapMeter | null {
  if (!report) return null;
  const max = report.max_minutes;
  const used = report.agent_minutes ?? 0;
  if (!(max > 0)) return { label: "Minutes", text: `${minutes(used)} min`, fraction: 0, tone: "ok" };
  const fraction = Math.max(0, Math.min(1, used / max));
  return { label: "Minutes", text: `${minutes(used)} of ${minutes(max)} min`, fraction, tone: tone(used / max) };
}

// dollarsMeter is MEASURED spend against the dollar cap. The cap comes from the
// budget endpoint (the report does not carry one); with no cap it is just the
// number. Spend the executor never reported is not in it, and `measured` says
// so, so the figure is never read as the whole bill.
export function dollarsMeter(
  report: AutopilotReport | null | undefined,
  capUsd: number | null | undefined,
): CapMeter | null {
  if (!report) return null;
  const spent = report.spend_usd ?? 0;
  if (capUsd == null || !(capUsd > 0)) return { label: "Measured $", text: usd(spent), fraction: 0, tone: "ok" };
  const fraction = Math.max(0, Math.min(1, spent / capUsd));
  return { label: "Measured $", text: `${usd(spent)} of ${usd(capUsd)}`, fraction, tone: tone(spent / capUsd) };
}

// unmeasuredNote says what the dollar figure leaves out, or "" when nothing.
export function unmeasuredNote(report: AutopilotReport | null | undefined): string {
  if (!report || !(report.unmeasured_agent_minutes > 0)) return "";
  return `${minutes(report.unmeasured_agent_minutes)} agent min not measured in dollars`;
}

// ---- who may act under autopilot -----------------------------------------

// taskOfChangeSet finds the autopilot task that owns a change set (by its
// human id, "CHG-1").
export function taskOfChangeSet(ap: AutopilotStatus | null | undefined, changeSetHumanId: string): AutopilotTask | undefined {
  if (!changeSetHumanId) return undefined;
  return tasksOf(ap).find((t) => t.change_set === changeSetHumanId);
}

// changeSetActionable is whether Approve, Request changes, Apply and the other
// per-change-set buttons show. With autopilot off: always (unchanged). With it
// on: only when the change set's task is parked, because that is the one case
// where autopilot has stopped and a person has to decide.
export function changeSetActionable(ap: AutopilotStatus | null | undefined, changeSetHumanId: string): boolean {
  if (!isDriven(ap)) return true;
  const owner = taskOfChangeSet(ap, changeSetHumanId);
  // No autopilot task owns it (made by hand, before autopilot, or by another
  // run): autopilot is not handling it, so a person has to.
  if (!owner) return true;
  return owner.status === "parked";
}

// ---- /next tokens ---------------------------------------------------------

export interface NextView {
  action: string;
  command?: string;
}

// describeNextToken renders one `GET .../next` token that is NOT a command to
// run: `gate CHG-n` (autopilot's own review step, taken by the daemon) and
// `parked` (nothing automatic is left). Anything else returns null so the
// caller keeps its own copy. Neither case offers a command, because neither is
// something a client runs.
export function describeNextToken(token: string | null | undefined): NextView | null {
  const t = (token ?? "").trim();
  if (t === "parked") {
    return { action: "Autopilot parked work it could not finish. Resolve it in the Inbox." };
  }
  const m = /^gate\s+(\S+)$/.exec(t);
  if (m) return { action: `Autopilot is reviewing ${m[1]}. Nothing for you to do.` };
  if (t === "gate") return { action: "Autopilot is reviewing a change set. Nothing for you to do." };
  return null;
}

// autopilotNext is the strip's "Next" line while autopilot is on.
export function autopilotNext(ap: AutopilotStatus | null | undefined): NextView | null {
  if (!ap || !autopilotOn(ap)) return null;
  const merged = ap.state === "merged" || ap.merge?.merged === true;
  if (merged) return { action: "Merged. Nothing left to do." };
  switch (ap.state) {
    case "running":
    case "waiting":
      return { action: ap.why || "Autopilot is working.", command: "idea watch" };
    case "parked":
      return { action: ap.why || "Resolve the parked work in the Inbox." };
    case "complete":
      return { action: "Review the release and merge it." };
    case "paused":
      return { action: ap.why || "Autopilot is paused.", command: "idea run --until-done" };
    case "failed":
      return { action: ap.why || "Autopilot failed.", command: "idea run --retry" };
    default:
      return null;
  }
}

// roundLabel is "round 2 of 3"; "round 0 of 3" is shown as "not started" so a
// waiting task does not read as having been tried.
export function roundLabel(t: Pick<AutopilotTask, "round" | "max_rounds">): string {
  if (!(t.round > 0)) return "not started";
  return t.max_rounds > 0 ? `round ${t.round} of ${t.max_rounds}` : `round ${t.round}`;
}
