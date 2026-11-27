import { describe, expect, it } from "vitest";
import type { AutopilotReport, AutopilotStatus, AutopilotTask } from "./autopilotApi";
import {
  autopilotNext,
  autopilotOn,
  changeSetActionable,
  describeNextToken,
  dollarsMeter,
  minutesMeter,
  parkedTasks,
  roundLabel,
  statusLabel,
  unmeasuredNote,
} from "./autopilot";

const task = (over: Partial<AutopilotTask> = {}): AutopilotTask => ({
  code: "TASK-1",
  title: "Add export",
  wave: 1,
  status: "applied",
  round: 1,
  max_rounds: 3,
  last_failure: "",
  change_set: "CHG-1",
  park_reason: "",
  ...over,
});

const report = (over: Partial<AutopilotReport> = {}): AutopilotReport => ({
  rounds: 2,
  replans: 0,
  resumes: 0,
  agent_minutes: 12,
  spend_usd: 1.2,
  agent_spend_measured: true,
  unmeasured_agent_minutes: 0,
  max_rounds_per_task: 3,
  max_rounds: 9,
  max_minutes: 60,
  ...over,
});

const status = (over: Partial<AutopilotStatus> = {}): AutopilotStatus => ({
  enabled: true,
  state: "running",
  why: "",
  driver_running: true,
  branch: "idea/export",
  start_branch: "main",
  merge: null,
  tasks: [task()],
  report: report(),
  ...over,
});

describe("autopilotOn", () => {
  it("is false for a missing status, a failed load and enabled:false", () => {
    expect(autopilotOn(null)).toBe(false);
    expect(autopilotOn(undefined)).toBe(false);
    expect(autopilotOn(status({ enabled: false, state: "off" }))).toBe(false);
    expect(autopilotOn(status())).toBe(true);
  });
});

describe("statusLabel", () => {
  it("names the four states the sidebar shows", () => {
    expect(statusLabel(status({ state: "running" }))?.text).toBe("Autopilot running");
    expect(statusLabel(status({ state: "waiting" }))?.text).toBe("Autopilot running");
    expect(statusLabel(status({ state: "complete" }))?.text).toBe("Ready for review");
    expect(statusLabel(status({ state: "merged", merge: { merged: true, skipped_reason: "", merge_sha: "abc" } }))?.text).toBe("Merged");
  });

  it("counts parked tasks, and says at least one when the state is parked", () => {
    const two = status({ state: "parked", tasks: [task({ code: "T1", status: "parked" }), task({ code: "T2", status: "parked" }), task({ code: "T3" })] });
    expect(statusLabel(two)?.text).toBe("Parked (2)");
    expect(statusLabel(status({ state: "parked", tasks: [], report: report({ parked: [{ task: "T9", reason: "cap_hit", why: "" }] }) }))?.text).toBe("Parked (1)");
    expect(statusLabel(status({ state: "parked", tasks: [], report: null }))?.text).toBe("Parked (1)");
  });

  it("calls a merged release merged even when the state still says complete", () => {
    expect(statusLabel(status({ state: "complete", merge: { merged: true, skipped_reason: "", merge_sha: "x" } }))?.text).toBe("Merged");
  });

  it("is null with autopilot off and says so for paused and failed", () => {
    expect(statusLabel(status({ enabled: false, state: "off" }))).toBeNull();
    expect(statusLabel(null)).toBeNull();
    expect(statusLabel(status({ state: "paused" }))?.text).toBe("Autopilot paused");
    expect(statusLabel(status({ state: "failed" }))?.tone).toBe("bad");
  });
});

describe("cap meters", () => {
  it("shows minutes against the cap and turns warn then over", () => {
    expect(minutesMeter(report({ agent_minutes: 12, max_minutes: 60 }))).toMatchObject({ text: "12 of 60 min", tone: "ok", fraction: 0.2 });
    expect(minutesMeter(report({ agent_minutes: 50, max_minutes: 60 }))?.tone).toBe("warn");
    expect(minutesMeter(report({ agent_minutes: 61, max_minutes: 60 }))).toMatchObject({ tone: "over", fraction: 1 });
  });

  it("shows minutes with no cap as a bare number, and nothing without a report", () => {
    expect(minutesMeter(report({ max_minutes: 0 }))).toMatchObject({ text: "12 min", fraction: 0 });
    expect(minutesMeter(null)).toBeNull();
  });

  it("shows measured dollars against the dollar cap", () => {
    expect(dollarsMeter(report({ spend_usd: 1.2 }), 20)).toMatchObject({ text: "$1.20 of $20.00", tone: "ok" });
    expect(dollarsMeter(report({ spend_usd: 21 }), 20)?.tone).toBe("over");
    expect(dollarsMeter(report({ spend_usd: 0.004 }), null)?.text).toBe("$0.0040");
  });

  it("says what the dollar figure leaves out", () => {
    expect(unmeasuredNote(report({ unmeasured_agent_minutes: 7.5 }))).toBe("7.5 agent min not measured in dollars");
    expect(unmeasuredNote(report())).toBe("");
  });
});

describe("read-only rule", () => {
  const ap = status({ tasks: [task({ code: "T1", change_set: "CHG-1", status: "applied" }), task({ code: "T2", change_set: "CHG-2", status: "parked" })] });

  it("shows every button when autopilot is off or unknown", () => {
    expect(changeSetActionable(null, "CHG-1")).toBe(true);
    expect(changeSetActionable(status({ enabled: false, state: "off" }), "CHG-1")).toBe(true);
  });

  it("hides them for a change set whose task is not parked, and shows them for one that is", () => {
    expect(changeSetActionable(ap, "CHG-1")).toBe(false);
    expect(changeSetActionable(ap, "CHG-2")).toBe(true);
    // A change set no task claims has no parked owner.
    expect(changeSetActionable(ap, "CHG-9")).toBe(false);
  });

  it("lists parked tasks", () => {
    expect(parkedTasks(ap)).toEqual(["T2"]);
  });
});

describe("/next tokens", () => {
  it("renders `gate CHG-n` as autopilot's own step, with no command to run", () => {
    const v = describeNextToken("gate CHG-3");
    expect(v?.action).toContain("CHG-3");
    expect(v?.command).toBeUndefined();
  });

  it("renders `parked` as not a command, pointing at the Inbox", () => {
    const v = describeNextToken("parked");
    expect(v?.action).toContain("Inbox");
    expect(v?.command).toBeUndefined();
  });

  it("leaves every other token to the caller, and never throws on junk", () => {
    expect(describeNextToken("review CHG-1")).toBeNull();
    expect(describeNextToken("")).toBeNull();
    expect(describeNextToken(undefined)).toBeNull();
    expect(describeNextToken("gate")).not.toBeNull();
  });
});

describe("autopilotNext and roundLabel", () => {
  it("has nothing to say when autopilot is off", () => {
    expect(autopilotNext(null)).toBeNull();
    expect(autopilotNext(status({ enabled: false, state: "off" }))).toBeNull();
  });
  it("points a finished run at the release and a parked one at the Inbox", () => {
    expect(autopilotNext(status({ state: "complete" }))?.action).toMatch(/release/i);
    expect(autopilotNext(status({ state: "parked", why: "TASK-2 ran out of rounds" }))?.action).toBe("TASK-2 ran out of rounds");
    expect(autopilotNext(status({ state: "merged", merge: { merged: true, skipped_reason: "", merge_sha: "a" } }))?.action).toMatch(/merged/i);
  });
  it("labels rounds", () => {
    expect(roundLabel({ round: 2, max_rounds: 3 })).toBe("round 2 of 3");
    expect(roundLabel({ round: 0, max_rounds: 3 })).toBe("not started");
    expect(roundLabel({ round: 2, max_rounds: 0 })).toBe("round 2");
  });
});
