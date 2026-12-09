import { describe, expect, it } from "vitest";
import { criterionView, evidenceLine, requirementActionable } from "./verify";

const crit = (over: Record<string, unknown> = {}) => ({
  metric: "export",
  target: "works",
  condition: "always",
  verify: "go test ./export",
  verify_kind: "command",
  ...over,
});

describe("criterionView", () => {
  // Autopilot verifies a requirement whose manual criteria still wait on a
  // person; those must read "Needs you", not "Passed" (UX pass 2026-12).
  it("shows a criterion awaiting a person as Needs you, even on a verified requirement", () => {
    const v = criterionView(crit({ verify_kind: "manual", awaiting_person: true }), "verified");
    expect(v).toMatchObject({ state: "manual", label: "Needs you", openManual: true });
    expect(criterionView(crit({ verify_kind: "manual", awaiting_person: true }), "waived").openManual).toBe(false);
  });

  it("passes every criterion of a verified requirement", () => {
    expect(criterionView(crit(), "verified")).toMatchObject({ state: "pass", label: "Passed" });
  });

  it("judges a command criterion by its recorded evidence: exit code and output tail", () => {
    const failed = criterionView(crit({ evidence: { command: "go test ./export", exit_code: 1, passed: false, tail: "FAIL TestExport" } }), "approved");
    expect(failed).toMatchObject({ state: "fail", exitCode: 1, tail: "FAIL TestExport" });
    expect(evidenceLine(failed)).toBe("go test ./export (exit 1)");
    const passed = criterionView(crit({ evidence: { command: "go test ./export", exit_code: 0, passed: true, tail: "ok" } }), "approved");
    expect(passed).toMatchObject({ state: "pass", exitCode: 0 });
  });

  it("falls back to the criterion's own command when nothing has run yet", () => {
    const v = criterionView(crit(), "approved");
    expect(v).toMatchObject({ state: "pending", command: "go test ./export", exitCode: null });
    expect(evidenceLine(v)).toBe("go test ./export");
  });

  it("keeps a manual criterion open, with its reason, until the requirement is verified or waived", () => {
    const c = crit({ verify: "", verify_kind: "manual", manual_reason: "needs a browser" });
    expect(criterionView(c, "approved")).toMatchObject({ state: "manual", openManual: true, manualReason: "needs a browser" });
    expect(criterionView(c, "waived").openManual).toBe(false);
    expect(criterionView(c, "verified").state).toBe("pass");
  });

  it("treats a failed requirement with no evidence as failed", () => {
    expect(criterionView(crit(), "failed").state).toBe("fail");
  });
});

describe("requirementActionable", () => {
  const manual = criterionView(crit({ verify_kind: "manual", verify: "" }), "approved");
  const command = criterionView(crit(), "approved");

  it("is unchanged with autopilot off", () => {
    expect(requirementActionable(false, [command])).toBe(true);
    expect(requirementActionable(false, [])).toBe(true);
  });

  it("with autopilot on, only a requirement with an open manual criterion has buttons", () => {
    expect(requirementActionable(true, [command])).toBe(false);
    expect(requirementActionable(true, [command, manual])).toBe(true);
    expect(requirementActionable(true, [])).toBe(false);
  });
});
