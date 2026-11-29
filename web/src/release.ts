// Pure Release-page logic (M10 S5, AC-25): the diff grouped by requirement,
// the hotspots ranked first, the spend summary and the merge outcome. No DOM.
import type { AutopilotReport, AutopilotStatus } from "./autopilotApi";
import { dollarsMeter, minutesMeter, unmeasuredNote } from "./autopilot";

export interface ReleaseTask {
  id: string;
  code: string;
  requirement_ids: string[];
}

export interface ReleaseChangeSet {
  id: string;
  human_id: string;
  task_id: string;
  status: string;
}

export interface ReleaseRequirement {
  id: string;
  code: string;
  statement: string;
  status?: string;
}

export interface ReleaseFinding {
  id: string;
  category: string;
  finding: string;
  evidence?: string;
  advisory?: boolean;
  disposition?: string;
  target_type?: string;
  target_id?: string;
}

export interface RequirementGroup {
  // "other" is the group for changes whose task implements no requirement.
  key: string;
  code: string;
  statement: string;
  changeSets: ReleaseChangeSet[];
}

// The change sets that are part of the release: applied ones. A reverted,
// rejected or still-pending change set is not in the branch.
export function releaseChangeSets<T extends ReleaseChangeSet>(changeSets: T[]): T[] {
  return changeSets.filter((c) => c.status === "applied");
}

// groupByRequirement keys each applied change set by the requirement ids of
// the task that produced it. A change set whose task implements two
// requirements shows under both; one whose task implements none (or whose
// task is unknown) lands in "Other changes", so no change is ever unshown.
// Requirements with no change are left out: the page is about what changed.
export function groupByRequirement(
  tasks: ReleaseTask[],
  changeSets: ReleaseChangeSet[],
  requirements: ReleaseRequirement[],
): RequirementGroup[] {
  const taskById = new Map(tasks.map((t) => [t.id, t]));
  const reqById = new Map(requirements.map((r) => [r.id, r]));
  const groups = new Map<string, RequirementGroup>();
  const other: ReleaseChangeSet[] = [];
  for (const cs of releaseChangeSets(changeSets)) {
    const ids = (taskById.get(cs.task_id)?.requirement_ids ?? []).filter((id) => reqById.has(id));
    if (ids.length === 0) {
      other.push(cs);
      continue;
    }
    for (const id of ids) {
      const r = reqById.get(id)!;
      const g = groups.get(id) ?? { key: id, code: r.code, statement: r.statement, changeSets: [] };
      g.changeSets.push(cs);
      groups.set(id, g);
    }
  }
  const out = [...groups.values()].sort((a, b) => a.code.localeCompare(b.code, undefined, { numeric: true }));
  if (other.length > 0) out.push({ key: "other", code: "Other changes", statement: "Not tied to a requirement.", changeSets: other });
  return out;
}

export type HotspotKind = "suppression" | "tamper" | "test_delta" | "protected_path" | "weak_verify" | "manual";

export interface Hotspot {
  kind: HotspotKind;
  title: string;
  detail: string;
}

const HOTSPOT_ORDER: HotspotKind[] = ["suppression", "tamper", "test_delta", "protected_path", "weak_verify", "manual"];

const TAMPER = /tamper|hollow/i;

function isOpen(f: ReleaseFinding): boolean {
  return !f.disposition;
}

// findingHotspotKind classifies a finding the release should surface, or null.
// Suppression and verify-tamper findings are the ones an agent could use to
// hide a problem; a protected-path touch is a change to files the project
// fenced off.
export function findingHotspotKind(f: ReleaseFinding): HotspotKind | null {
  if (f.category === "suppression") return "suppression";
  if (f.category === "protected_path") return "protected_path";
  if (f.category === "acceptance" && TAMPER.test(`${f.finding} ${f.evidence ?? ""}`)) return "tamper";
  return null;
}

// hotspots ranks what a reviewer should read first: open suppression and
// tamper findings, then the test-count delta (when the server sends one), then
// protected paths, then manual criteria still open. Resolved findings are not
// hotspots. An advisory finding is not blocking, but a suppression one is
// still listed: the plan lists suppression findings first in the report
// whatever happened to them.
export function hotspots(findings: ReleaseFinding[], report: AutopilotReport | null | undefined): Hotspot[] {
  const out: Hotspot[] = [];
  for (const f of findings) {
    if (!isOpen(f)) continue;
    const kind = findingHotspotKind(f);
    if (!kind) continue;
    out.push({ kind, title: f.finding, detail: f.evidence ?? "" });
  }
  // `report.hotspots.test_count_delta` is the field; the report's top-level
  // copy is the fallback for a daemon that only sends that one.
  const delta = report?.hotspots?.test_count_delta ?? report?.test_count_delta;
  if (typeof delta === "number" && delta !== 0) {
    out.push({
      kind: "test_delta",
      title: delta < 0 ? `${-delta} fewer test${delta === -1 ? "" : "s"} than before` : `${delta} more test${delta === 1 ? "" : "s"} than before`,
      detail: "",
    });
  }
  // Weak verify commands: the PRD's frozen command does not check what its
  // criterion says. Advisory (no fix round), so the report is the only place
  // it shows; a PRD revision fixes it.
  for (const w of report?.hotspots?.weak_verify ?? []) {
    out.push({ kind: "weak_verify", title: w, detail: "" });
  }
  for (const m of report?.manual_criteria ?? []) {
    out.push({
      kind: "manual",
      title: `${m.requirement}: ${m.text}`,
      detail: m.manual_reason ?? "",
    });
  }
  return out
    .map((h, i) => ({ h, i }))
    .sort((a, b) => HOTSPOT_ORDER.indexOf(a.h.kind) - HOTSPOT_ORDER.indexOf(b.h.kind) || a.i - b.i)
    .map(({ h }) => h);
}

export const HOTSPOT_LABEL: Record<HotspotKind, string> = {
  suppression: "Suppression",
  tamper: "Verify tamper",
  test_delta: "Test count",
  protected_path: "Protected path",
  weak_verify: "Weak verify command",
  manual: "Manual criterion",
};

// A finding is "about" a change set when its target says so; used to flag
// which change sets in the diff carry a hotspot.
export function flaggedChangeSets(findings: ReleaseFinding[]): Set<string> {
  const ids = new Set<string>();
  for (const f of findings) {
    if (isOpen(f) && findingHotspotKind(f) && f.target_type === "change_set" && f.target_id) ids.add(f.target_id);
  }
  return ids;
}

export interface SpendLine {
  label: string;
  value: string;
}

// spendSummary is the spend block: measured dollars, the agent minutes that
// are NOT in that figure, minutes and rounds against their caps.
export function spendSummary(report: AutopilotReport | null | undefined, capUsd?: number | null): SpendLine[] {
  if (!report) return [];
  const lines: SpendLine[] = [];
  const dollars = dollarsMeter(report, capUsd);
  if (dollars) lines.push({ label: "Measured spend", value: dollars.text });
  const note = unmeasuredNote(report);
  if (note) lines.push({ label: "Not measured", value: note });
  const minutes = minutesMeter(report);
  if (minutes) lines.push({ label: "Agent time", value: minutes.text });
  const cap = report.max_rounds > 0 ? `${report.rounds} of ${report.max_rounds}` : String(report.rounds);
  lines.push({ label: "Rounds", value: cap });
  return lines;
}

export type ReleaseMode = "approve" | "merged" | "pending";

// releaseMode: "approve" when the run finished and nothing has merged (a merge
// was skipped, or release_gate held it); "merged" once it landed (a read-only
// record); "pending" while autopilot is still working or is parked.
export function releaseMode(ap: AutopilotStatus | null | undefined): ReleaseMode {
  if (!ap) return "pending";
  if (ap.state === "merged" || ap.merge?.merged === true) return "merged";
  if (ap.state === "complete") return "approve";
  return "pending";
}

// mergeButtonLabel is the one primary button's text.
export function mergeButtonLabel(startBranch: string | undefined): string {
  return `Merge into ${startBranch && startBranch.length > 0 ? startBranch : "the start branch"}`;
}

// mergeOutcomeText says what happened to the merge, in one line.
export function mergeOutcomeText(ap: AutopilotStatus | null | undefined): string {
  const m = ap?.merge;
  if (!m) return ap?.state === "complete" ? "Not merged yet." : "";
  if (m.merged) return m.merge_sha ? `Merged into ${ap?.start_branch || "the start branch"} at ${m.merge_sha.slice(0, 7)}.` : `Merged into ${ap?.start_branch || "the start branch"}.`;
  if (m.skipped_reason) return `Not merged: ${m.skipped_reason}`;
  return "Not merged yet.";
}
