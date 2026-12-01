// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import PlanPage from "./PlanPage";
import type { AutopilotStatus } from "./autopilotApi";
import { fakeDaemon } from "./testing/fakeDaemon";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const base = "/api/v1/projects/p1/initiatives/i1";
const routes = {
  [`GET ${base}/tasks`]: [],
  [`GET ${base}/artifacts`]: [],
  [`GET ${base}/findings`]: [],
  [`GET ${base}/requirements`]: [],
  [`GET ${base}/change-sets`]: [],
};

const driven: AutopilotStatus = {
  enabled: true,
  driven: true,
  state: "running",
  why: "",
  driver_running: true,
  branch: "idea/export",
  start_branch: "main",
  merge: null,
};

describe("PlanPage header under autopilot", () => {
  it("says autopilot approves the plan, not that a person must", () => {
    fakeDaemon(routes);
    render(<PlanPage projectId="p1" initiativeId="i1" status="plan_approved" autopilot={driven} />);
    expect(screen.getByText(/Autopilot approves it once its review passes, unless plan_gate/)).toBeTruthy();
    expect(screen.queryByText(/Approve it before anything runs/)).toBeNull();
  });

  it("keeps the manual header when autopilot is not driving", () => {
    fakeDaemon(routes);
    render(<PlanPage projectId="p1" initiativeId="i1" status="plan_approved" autopilot={{ ...driven, driven: false }} />);
    expect(screen.getByText("The work, ordered. Approve it before anything runs.")).toBeTruthy();
    cleanup();
    render(<PlanPage projectId="p1" initiativeId="i1" status="plan_approved" />);
    expect(screen.getByText("The work, ordered. Approve it before anything runs.")).toBeTruthy();
  });
});

describe("PlanPage at a plan_gate stop", () => {
  it("says the plan passed its review and leads with Approve", async () => {
    fakeDaemon(routes);
    render(<PlanPage projectId="p1" initiativeId="i1" status="needs_human_judgment" judgmentReason="plan_gate" autopilot={driven} />);
    expect(await screen.findByText(/The plan passed its review. autopilot.plan_gate keeps its approval for you/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Approve plan →" })).toBeTruthy();
    expect(screen.queryByText(/each pausing for review/)).toBeNull();
  });

  it("does not promise a pause per task under autopilot when the review blocked", async () => {
    fakeDaemon(routes);
    render(<PlanPage projectId="p1" initiativeId="i1" status="needs_human_judgment" judgmentReason="plan_review" autopilot={driven} />);
    expect(await screen.findByText("Approving accepts the plan as it stands; autopilot then builds it.")).toBeTruthy();
  });
});
