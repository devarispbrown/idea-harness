// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import DefinePage from "./DefinePage";
import { fakeDaemon } from "./testing/fakeDaemon";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const base = "/api/v1/projects/p1/initiatives/i1";
const routes = {
  [`GET ${base}/decisions`]: [],
  [`GET ${base}/findings`]: [],
  [`GET ${base}/questions`]: [],
  [`GET ${base}/artifacts`]: [],
  [`GET ${base}/suggested-answers`]: [],
  [`GET ${base}/triage`]: { items: [] },
};

describe("DefinePage at a prd_gate stop", () => {
  // autopilot.prd_gate used to park on prd_review, and the page offered only
  // "Revise PRD" for a PRD that had passed its review.
  it("leads with Approve PRD and keeps Revise as the secondary action", async () => {
    fakeDaemon(routes);
    render(<DefinePage projectId="p1" initiativeId="i1" status="needs_human_judgment" judgmentReason="prd_gate" />);
    expect(await screen.findByText(/The PRD passed its review. autopilot.prd_gate keeps its approval for you/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Approve PRD →" })).toBeTruthy();
    expect(screen.getByRole("button", { name: /Revise PRD to v/ })).toBeTruthy();
  });
});
