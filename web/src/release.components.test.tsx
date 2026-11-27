// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import ReleasePage from "./ReleasePage";
import { fakeDaemon, fail } from "./testing/fakeDaemon";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const base = "/api/v1/projects/p1/initiatives/i1";

const status = (over: Record<string, unknown> = {}) => ({
  enabled: true,
  state: "complete",
  why: "",
  driver_running: false,
  branch: "idea/export",
  start_branch: "main",
  merge: { merged: false, skipped_reason: "release_gate is on", merge_sha: "" },
  tasks: [],
  report: {
    rounds: 4, replans: 0, resumes: 0, agent_minutes: 12, spend_usd: 1.2, agent_spend_measured: false, unmeasured_agent_minutes: 9,
    max_rounds_per_task: 3, max_rounds: 9, max_minutes: 60, commits: [{ task: "TASK-1", change_set: "CHG-1", sha: "0123456789" }],
    manual_criteria: [{ requirement: "REQ-2", key: "REQ-2#0", text: "looks right", manual_reason: "needs a browser" }],
  },
  ...over,
});

const routes = (ap: unknown) => ({
  [`GET ${base}/autopilot`]: ap,
  [`GET ${base}/tasks`]: [
    { id: "t1", code: "TASK-1", title: "Export", requirement_ids: ["r1"] },
    { id: "t2", code: "TASK-2", title: "CLI", requirement_ids: ["r2"] },
  ],
  [`GET ${base}/change-sets`]: [
    { id: "c1", human_id: "CHG-1", task_id: "t1", status: "applied" },
    { id: "c2", human_id: "CHG-2", task_id: "t2", status: "applied" },
  ],
  [`GET ${base}/requirements`]: [
    { id: "r1", code: "REQ-1", statement: "Export works", status: "verified" },
    { id: "r2", code: "REQ-2", statement: "CLI works", status: "approved" },
  ],
  [`GET ${base}/findings`]: [
    { id: "f1", category: "suppression", finding: "@ts-ignore added", evidence: "src/x.ts:4", target_type: "change_set", target_id: "c1" },
  ],
  [`GET ${base}/budget`]: { cap_usd: 20 },
});

describe("ReleasePage", () => {
  it("shows hotspots first, spend, the diff grouped by requirement, and one primary merge button", async () => {
    fakeDaemon(routes(status()));
    render(<ReleasePage projectId="p1" initiativeId="i1" />);
    await screen.findByRole("button", { name: "Merge into main" });
    const headings = screen.getAllByRole("heading", { level: 2 }).map((h) => h.textContent);
    expect(headings.slice(0, 3)).toEqual(["Hotspots", "Spend", "Changes by requirement"]);
    // Hotspots: the open suppression finding, then the open manual criterion.
    const spots = Array.from(document.querySelectorAll(".rel-hotspot")).map((e) => e.getAttribute("data-kind"));
    expect(spots).toEqual(["suppression", "manual"]);
    // Spend: measured dollars against the cap, and what is not measured.
    expect(screen.getByText("$1.20 of $20.00")).toBeTruthy();
    expect(screen.getByText("9 agent min not measured in dollars")).toBeTruthy();
    expect(screen.getByText("4 of 9")).toBeTruthy();
    // Grouped by requirement; the change set with the finding is flagged.
    const req1 = document.querySelector('[data-requirement="REQ-1"]') as HTMLElement;
    expect(within(req1).getByText("Has a hotspot")).toBeTruthy();
    expect(document.querySelector('[data-requirement="REQ-2"]')).toBeTruthy();
    expect(screen.getByText("Not merged: release_gate is on")).toBeTruthy();
    // Exactly one primary (green) button.
    expect(document.querySelectorAll("button.cs-green")).toHaveLength(1);
    expect(screen.getByRole("button", { name: "Open PR" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Discard" })).toBeTruthy();
  });

  it("merges with pr:false and shows the outcome", async () => {
    const { requests } = fakeDaemon({
      ...routes(status()),
      [`POST ${base}/release/approve`]: { merged: true, skipped_reason: "", merge_sha: "abcdef0123", pr_url: "" },
    });
    render(<ReleasePage projectId="p1" initiativeId="i1" />);
    fireEvent.click(await screen.findByRole("button", { name: "Merge into main" }));
    await screen.findByText(/Merged at abcdef0/);
    const post = requests.find((r) => r.method === "POST")!;
    expect(post.path).toBe(`${base}/release/approve`);
    expect(post.body).toEqual({ pr: false });
  });

  it("opens a PR with pr:true and links it", async () => {
    const { requests } = fakeDaemon({
      ...routes(status()),
      [`POST ${base}/release/approve`]: { merged: false, skipped_reason: "", merge_sha: "", pr_url: "https://example.com/pr/7" },
    });
    render(<ReleasePage projectId="p1" initiativeId="i1" />);
    fireEvent.click(await screen.findByRole("button", { name: "Open PR" }));
    const link = await screen.findByRole("link", { name: /View pull request/ });
    expect(link.getAttribute("href")).toBe("https://example.com/pr/7");
    expect(requests.find((r) => r.method === "POST")!.body).toEqual({ pr: true });
  });

  it("asks before discarding, then discards", async () => {
    const { requests } = fakeDaemon({ ...routes(status()), [`POST ${base}/release/discard`]: {} });
    render(<ReleasePage projectId="p1" initiativeId="i1" />);
    fireEvent.click(await screen.findByRole("button", { name: "Discard" }));
    expect(requests.some((r) => r.method === "POST")).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: "Discard release" }));
    await waitFor(() => expect(requests.some((r) => r.path === `${base}/release/discard`)).toBe(true));
  });

  it("shows a refused merge inline", async () => {
    fakeDaemon({ ...routes(status()), [`POST ${base}/release/approve`]: fail(409, "start branch moved") });
    render(<ReleasePage projectId="p1" initiativeId="i1" />);
    fireEvent.click(await screen.findByRole("button", { name: "Merge into main" }));
    await waitFor(() => expect(screen.getByRole("alert").textContent).toContain("start branch moved"));
  });

  it("is a read-only record once merged: no buttons", async () => {
    fakeDaemon(
      routes(status({ state: "merged", merge: { merged: true, skipped_reason: "", merge_sha: "abcdef0123" } })),
    );
    render(<ReleasePage projectId="p1" initiativeId="i1" />);
    await screen.findByText("Merged into main at abcdef0.");
    expect(screen.queryByRole("button", { name: /Merge into/ })).toBeNull();
    expect(screen.queryByRole("button", { name: "Open PR" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Discard" })).toBeNull();
  });

  it("has no merge button while autopilot is still working", async () => {
    fakeDaemon(routes(status({ state: "running", why: "Fixing TASK-2", merge: null })));
    render(<ReleasePage projectId="p1" initiativeId="i1" />);
    await screen.findByText(/Merge becomes available once the run is complete/);
    expect(screen.queryByRole("button", { name: /Merge into/ })).toBeNull();
  });

  it("explains itself when autopilot is off", async () => {
    fakeDaemon(routes(status({ enabled: false, state: "off" })));
    render(<ReleasePage projectId="p1" initiativeId="i1" />);
    await screen.findByText(/Autopilot is not running this initiative/);
  });
});
