import { describe, expect, it } from "vitest";
import type { AutopilotReport, AutopilotStatus } from "./autopilotApi";
import {
  findingHotspotKind,
  flaggedChangeSets,
  groupByRequirement,
  hotspots,
  mergeButtonLabel,
  mergeOutcomeText,
  releaseMode,
  spendSummary,
} from "./release";

const tasks = [
  { id: "t1", code: "TASK-1", requirement_ids: ["r1"] },
  { id: "t2", code: "TASK-2", requirement_ids: ["r1", "r2"] },
  { id: "t3", code: "TASK-3", requirement_ids: [] },
];
const reqs = [
  { id: "r2", code: "REQ-2", statement: "Second" },
  { id: "r1", code: "REQ-1", statement: "First" },
  { id: "r9", code: "REQ-9", statement: "Untouched" },
];
const cs = (id: string, task: string, status = "applied") => ({ id, human_id: id.toUpperCase(), task_id: task, status });

describe("groupByRequirement", () => {
  it("groups applied change sets under the requirements their task implements, in code order", () => {
    const groups = groupByRequirement(tasks, [cs("c1", "t1"), cs("c2", "t2")], reqs);
    expect(groups.map((g) => g.code)).toEqual(["REQ-1", "REQ-2"]);
    expect(groups[0].changeSets.map((c) => c.id)).toEqual(["c1", "c2"]);
    // A task that implements two requirements shows under both.
    expect(groups[1].changeSets.map((c) => c.id)).toEqual(["c2"]);
  });

  it("leaves out requirements nothing changed, and change sets that are not applied", () => {
    const groups = groupByRequirement(tasks, [cs("c1", "t1"), cs("cx", "t1", "reverted"), cs("cy", "t1", "review_required")], reqs);
    expect(groups.map((g) => g.code)).toEqual(["REQ-1"]);
    expect(groups[0].changeSets.map((c) => c.id)).toEqual(["c1"]);
  });

  it("never loses a change: one with no requirement, or an unknown task, lands under Other changes", () => {
    const groups = groupByRequirement(tasks, [cs("c3", "t3"), cs("c4", "ghost")], reqs);
    expect(groups).toHaveLength(1);
    expect(groups[0]).toMatchObject({ key: "other", code: "Other changes" });
    expect(groups[0].changeSets.map((c) => c.id)).toEqual(["c3", "c4"]);
  });
});

describe("hotspots", () => {
  const f = (over: Record<string, unknown>) => ({ id: "f", category: "suppression", finding: "skipped a test", ...over });
  const report = (over: Partial<AutopilotReport> = {}): AutopilotReport => ({
    rounds: 1, replans: 0, resumes: 0, agent_minutes: 1, spend_usd: 0, agent_spend_measured: true, unmeasured_agent_minutes: 0,
    max_rounds_per_task: 3, max_rounds: 9, max_minutes: 60, ...over,
  });

  it("ranks suppression and tamper first, then test delta, protected paths, then open manual criteria", () => {
    const spots = hotspots(
      [
        f({ id: "a", category: "protected_path", finding: "touched .github/" }),
        f({ id: "b", category: "acceptance", finding: "verify command was changed after approval (tamper)" }),
        f({ id: "c", category: "suppression", finding: "// @ts-ignore added" }),
      ],
      report({ test_count_delta: -2, manual_criteria: [{ requirement: "REQ-1", key: "k", text: "looks right", manual_reason: "needs a browser" }] }),
    );
    expect(spots.map((s) => s.kind)).toEqual(["suppression", "tamper", "test_delta", "protected_path", "manual"]);
    expect(spots[2].title).toBe("2 fewer tests than before");
    expect(spots[4].detail).toBe("needs a browser");
  });

  it("lists weak verify commands after protected paths and before manual criteria", () => {
    const spots = hotspots(
      [f({ id: "a", category: "protected_path", finding: "touched .github/" })],
      report({
        hotspots: { weak_verify: ["REQ-1 criterion 2 (CHG-1): the command never checks the ASCII case"] },
        manual_criteria: [{ requirement: "REQ-1", key: "k", text: "looks right", manual_reason: "needs a browser" }],
      }),
    );
    expect(spots.map((s) => s.kind)).toEqual(["protected_path", "weak_verify", "manual"]);
    expect(spots[1].title).toContain("ASCII case");
  });

  it("reads the test-count delta from report.hotspots, ahead of the top-level copy", () => {
    const spots = hotspots([], report({ test_count_delta: 5, hotspots: { test_count_delta: -1 } }));
    expect(spots).toEqual([{ kind: "test_delta", title: "1 fewer test than before", detail: "" }]);
    expect(hotspots([], report({ hotspots: { test_count_delta: null } }))).toEqual([]);
  });

  it("leaves out resolved findings, ordinary findings and a zero or missing delta", () => {
    const spots = hotspots(
      [f({ id: "a", disposition: "accepted" }), f({ id: "b", category: "tests", finding: "a test fails" })],
      report({ test_count_delta: 0 }),
    );
    expect(spots).toEqual([]);
    expect(hotspots([], null)).toEqual([]);
  });

  it("classifies findings and marks the change sets that carry one", () => {
    expect(findingHotspotKind(f({ category: "acceptance", finding: "verify_hollow: nothing asserted" }))).toBe("tamper");
    expect(findingHotspotKind(f({ category: "acceptance", finding: "criterion failed" }))).toBeNull();
    const flagged = flaggedChangeSets([f({ target_type: "change_set", target_id: "c1" }), f({ target_type: "change_set", target_id: "c2", disposition: "accepted" })]);
    expect([...flagged]).toEqual(["c1"]);
  });
});

describe("spend, mode and merge text", () => {
  const report: AutopilotReport = {
    rounds: 4, replans: 0, resumes: 0, agent_minutes: 12, spend_usd: 1.2, agent_spend_measured: false, unmeasured_agent_minutes: 9,
    max_rounds_per_task: 3, max_rounds: 9, max_minutes: 60,
  };
  const ap = (over: Partial<AutopilotStatus> = {}): AutopilotStatus => ({
    enabled: true, state: "complete", why: "", driver_running: false, branch: "idea/x", start_branch: "main", merge: null, tasks: [], report, ...over,
  });

  it("summarises measured dollars, what is not measured, minutes and rounds against their caps", () => {
    const lines = spendSummary(report, 20);
    expect(lines).toEqual([
      { label: "Measured spend", value: "$1.20 of $20.00" },
      { label: "Not measured", value: "9 agent min not measured in dollars" },
      { label: "Agent time", value: "12 of 60 min" },
      { label: "Rounds", value: "4 of 9" },
    ]);
    expect(spendSummary(null)).toEqual([]);
  });

  it("offers approval only for a finished, unmerged run; merged is a record", () => {
    expect(releaseMode(ap())).toBe("approve");
    expect(releaseMode(ap({ merge: { merged: false, skipped_reason: "release_gate is on", merge_sha: "" } }))).toBe("approve");
    expect(releaseMode(ap({ state: "merged", merge: { merged: true, skipped_reason: "", merge_sha: "abcdef0123" } }))).toBe("merged");
    expect(releaseMode(ap({ state: "complete", merge: { merged: true, skipped_reason: "", merge_sha: "abc" } }))).toBe("merged");
    expect(releaseMode(ap({ state: "running" }))).toBe("pending");
    expect(releaseMode(ap({ state: "parked" }))).toBe("pending");
    expect(releaseMode(null)).toBe("pending");
  });

  it("names the branch on the one primary button", () => {
    expect(mergeButtonLabel("main")).toBe("Merge into main");
    expect(mergeButtonLabel("")).toBe("Merge into the start branch");
  });

  it("says what happened to the merge", () => {
    expect(mergeOutcomeText(ap({ state: "merged", merge: { merged: true, skipped_reason: "", merge_sha: "abcdef0123" } }))).toBe("Merged into main at abcdef0.");
    expect(mergeOutcomeText(ap({ merge: { merged: false, skipped_reason: "release_gate is on", merge_sha: "" } }))).toBe("Not merged: release_gate is on");
    expect(mergeOutcomeText(ap())).toBe("Not merged yet.");
    expect(mergeOutcomeText(ap({ state: "running" }))).toBe("");
  });
});
