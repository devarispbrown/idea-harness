import { describe, expect, it } from "vitest";
import type { InboxItem } from "./autopilotApi";
import { inboxActionError, inboxActionPath, needsAnswer, withAnswer } from "./autopilotApi";
import { INBOX_EMPTY, inboxCountText, itemActions, itemHint, kindLabel, sortInbox } from "./inbox";

const item = (over: Partial<InboxItem> = {}): InboxItem => ({
  id: "decision:DEC-1",
  kind: "decision",
  initiative_id: "i1",
  title: "Which database?",
  detail: "",
  reason: "",
  created_at: "2026-11-27T10:00:00Z",
  actions: [],
  ...over,
});

describe("inbox", () => {
  it("has the empty-state copy the plan asks for", () => {
    expect(INBOX_EMPTY).toBe("Nothing needs you.");
  });

  it("labels every kind, and a future kind still renders", () => {
    expect(kindLabel("parked_task")).toBe("Parked task");
    expect(kindLabel("manual_criterion")).toBe("Manual criterion");
    expect(kindLabel("release")).toBe("Release");
    expect(kindLabel("approval")).toBe("Approval");
    expect(kindLabel("failed")).toBe("Failed run");
    expect(kindLabel("budget")).toBe("Spending cap");
    expect(kindLabel("verification")).toBe("Failed requirement");
    expect(kindLabel("brand_new_kind")).toBe("Brand new kind");
    expect(kindLabel("")).toBe("Item");
  });

  it("puts a gate's approval first: it holds the whole run", () => {
    const sorted = sortInbox([item({ id: "r", kind: "release" }), item({ id: "a", kind: "approval" }), item({ id: "d", kind: "decision" })]);
    expect(sorted.map((i) => i.id)).toEqual(["a", "r", "d"]);
  });

  it("puts a release first, then parked tasks, then the rest, oldest first within a kind", () => {
    const sorted = sortInbox([
      item({ id: "q", kind: "question", created_at: "2026-11-27T09:00:00Z" }),
      item({ id: "d2", kind: "decision", created_at: "2026-11-27T11:00:00Z" }),
      item({ id: "d1", kind: "decision", created_at: "2026-11-27T08:00:00Z" }),
      item({ id: "r", kind: "release" }),
      item({ id: "p", kind: "parked_task" }),
      item({ id: "x", kind: "weird" as InboxItem["kind"] }),
    ]);
    expect(sorted.map((i) => i.id)).toEqual(["r", "p", "d1", "d2", "q", "x"]);
  });

  it("never drops or mutates", () => {
    const input = [item({ id: "a" }), item({ id: "b", kind: "release" })];
    const copy = [...input];
    expect(sortInbox(input)).toHaveLength(2);
    expect(input).toEqual(copy);
  });

  it("reads missing actions as none", () => {
    expect(itemActions(item({ actions: null }))).toEqual([]);
    expect(itemActions(item({ actions: undefined }))).toEqual([]);
  });

  it("counts in words", () => {
    expect(inboxCountText(1)).toBe("1 item needs you");
    expect(inboxCountText(3)).toBe("3 items need you");
  });

  it("allows exactly the calls the inbox builder emits, for this project, as POST", () => {
    const P = "/api/v1/projects/p1";
    const act = (path: string, method = "POST") => ({ label: "x", method, path, body: null });
    for (const ok of [
      "/decisions/DEC-3/resolve",
      "/questions/q1/answer",
      "/findings/f1/disposition",
      "/initiatives/i1/autopilot/resume",
      "/initiatives/i1/verify",
      "/initiatives/i1/release/approve",
      "/initiatives/i1/approve",
      "/initiatives/i1/approve-plan",
      "/initiatives/i1/retry",
      "/change-sets/c1/review",
    ]) {
      expect(inboxActionError(act(P + ok), "p1"), ok).toBe("");
    }
    for (const bad of ["/initiatives/i1/release/discard", "/initiatives/i1/revise-plan", "/initiatives/i1/approve/x", "/initiatives/i1", "/initiatives/i1/release", "/decisions/D/reopen", "/settings", "/decisions/../x/resolve"]) {
      expect(inboxActionError(act(P + bad), "p1"), bad).toMatch(/Refused/);
    }
    expect(inboxActionError(act(P + "/decisions/D/resolve", "PUT"), "p1")).toMatch(/only POST/);
    expect(inboxActionError(act("/api/v1/projects/p2/decisions/D/resolve"), "p1")).toMatch(/not for this project/);
    expect(inboxActionError(act("https://evil.example/api/v1/projects/p1/decisions/D/resolve"), "p1")).toMatch(/Refused/);
  });

  it("never sends a resume that only restarts the driver, but allows the explicit unpark form", () => {
    const resume = (body: Record<string, unknown> | null) => ({
      label: "r", method: "POST", path: "/api/v1/projects/p1/initiatives/i1/autopilot/resume", body,
    });
    expect(inboxActionError(resume({ task: "TASK-2" }), "p1")).toBe("");
    expect(inboxActionError(resume({ start_driver_only: true }), "p1")).toMatch(/must unpark/);
    expect(inboxActionError(resume({ task: "TASK-2", start_driver_only: true }), "p1")).toMatch(/must unpark/);
  });

  it("labels the change_set kind and sorts it after parked tasks", () => {
    expect(kindLabel("change_set")).toBe("Change set");
    const sorted = sortInbox([item({ id: "d", kind: "decision" }), item({ id: "c", kind: "change_set" }), item({ id: "p", kind: "parked_task" })]);
    expect(sorted.map((i) => i.id)).toEqual(["p", "c", "d"]);
  });

  it("fills an answer placeholder without touching other fields", () => {
    const a = { label: "a", method: "POST", path: "/x", body: { answer: "<answer>", keep: 1 } };
    expect(needsAnswer(a)).toBe(true);
    expect(withAnswer(a, "teal").body).toEqual({ answer: "teal", keep: 1 });
  });

  it("accepts an action path with or without the /api/v1 prefix", () => {
    expect(inboxActionPath("/api/v1/projects/p/initiatives/i/autopilot/resume")).toBe("/projects/p/initiatives/i/autopilot/resume");
    expect(inboxActionPath("/projects/p/initiatives/i/autopilot/resume")).toBe("/projects/p/initiatives/i/autopilot/resume");
  });
});

describe("itemHint", () => {
  const stuck = (over: Partial<InboxItem> = {}) =>
    item({ kind: "parked_task", reason: "hard_stop", title: "T1 is parked: hard_stop", detail: "T1: host_exec on CHG-1: build — FAIL (no sandbox image)", ...over });

  it("explains a hard stop for a check that could not run", () => {
    expect(itemHint(stuck())).toContain("check.image");
  });

  it("stays silent for anything else, and when the daemon already says how to fix it", () => {
    expect(itemHint(stuck({ detail: "T1: secret_sweep on CHG-1: key in src/a.go" }))).toBe("");
    expect(itemHint(stuck({ reason: "fix_rounds_exhausted" }))).toBe("");
    expect(itemHint(stuck({ detail: "T1: host_exec on CHG-1: no image. Fix: set check.image" }))).toBe("");
    expect(itemHint(stuck({ detail: "T1 mentioned host_exec in passing, check.image too" }))).toBe("");
    expect(itemHint(item())).toBe("");
  });
});
