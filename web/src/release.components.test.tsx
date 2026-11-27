// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import ReleasePage from "./ReleasePage";
import type { AutopilotStatus } from "./autopilotApi";
import { fakeDaemon, fail } from "./testing/fakeDaemon";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const base = "/api/v1/projects/p1/initiatives/i1";

const status = (over: Partial<AutopilotStatus> = {}): AutopilotStatus => ({
  enabled: true,
  driven: true,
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
    hotspots: { suppression: [], tamper: [], protected_paths: [], test_count_delta: -3 },
  },
  ...over,
});

const routes = () => ({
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

const page = (ap: AutopilotStatus | null, extra: Record<string, unknown> = {}) => (
  <ReleasePage projectId="p1" initiativeId="i1" autopilot={ap} {...extra} />
);

describe("ReleasePage", () => {
  it("shows hotspots first, spend, the diff grouped by requirement, and one primary merge button", async () => {
    fakeDaemon(routes());
    render(page(status()));
    await screen.findByRole("button", { name: "Merge into main" });
    const headings = screen.getAllByRole("heading", { level: 2 }).map((h) => h.textContent);
    expect(headings.slice(0, 3)).toEqual(["Hotspots", "Spend", "Changes by requirement"]);
    // Suppression, then the test-count delta from report.hotspots, then the open manual criterion.
    const spots = Array.from(document.querySelectorAll(".rel-hotspot")).map((e) => e.getAttribute("data-kind"));
    expect(spots).toEqual(["suppression", "test_delta", "manual"]);
    expect(screen.getByText("3 fewer tests than before")).toBeTruthy();
    expect(screen.getByText("$1.20 of $20.00")).toBeTruthy();
    expect(screen.getByText("9 agent min not measured in dollars")).toBeTruthy();
    expect(screen.getByText("4 of 9")).toBeTruthy();
    const req1 = document.querySelector('[data-requirement="REQ-1"]') as HTMLElement;
    expect(within(req1).getByText("Has a hotspot")).toBeTruthy();
    expect(document.querySelector('[data-requirement="REQ-2"]')).toBeTruthy();
    expect(screen.getByText("Not merged: release_gate is on")).toBeTruthy();
    expect(document.querySelectorAll("button.cs-green")).toHaveLength(1);
    expect(screen.getByRole("button", { name: "Open PR" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Discard" })).toBeTruthy();
  });

  it("does not poll or fetch the autopilot status itself", async () => {
    const { requests } = fakeDaemon(routes());
    render(page(status()));
    await screen.findByRole("button", { name: "Merge into main" });
    expect(requests.some((r) => r.path === `${base}/autopilot`)).toBe(false);
  });

  it("merges with pr:false and shows the outcome, then tells the shell", async () => {
    const onChanged = vi.fn(async () => {});
    const { requests } = fakeDaemon({
      ...routes(),
      [`POST ${base}/release/approve`]: { merged: true, skipped_reason: "", merge_sha: "abcdef0123", pr_url: "" },
    });
    render(page(status(), { onChanged }));
    fireEvent.click(await screen.findByRole("button", { name: "Merge into main" }));
    await screen.findByText(/Merged at abcdef0/);
    const post = requests.find((r) => r.method === "POST")!;
    expect(post.path).toBe(`${base}/release/approve`);
    expect(post.body).toEqual({ pr: false });
    expect(onChanged).toHaveBeenCalled();
  });

  it("opens a PR with pr:true and links it", async () => {
    const { requests } = fakeDaemon({
      ...routes(),
      [`POST ${base}/release/approve`]: { merged: false, skipped_reason: "", merge_sha: "", pr_url: "https://example.com/pr/7" },
    });
    render(page(status()));
    fireEvent.click(await screen.findByRole("button", { name: "Open PR" }));
    const link = await screen.findByRole("link", { name: /View pull request/ });
    expect(link.getAttribute("href")).toBe("https://example.com/pr/7");
    expect(requests.find((r) => r.method === "POST")!.body).toEqual({ pr: true });
  });

  it("asks before discarding, with focus in the dialog, then discards", async () => {
    const { requests } = fakeDaemon({ ...routes(), [`POST ${base}/release/discard`]: {} });
    render(page(status()));
    fireEvent.click(await screen.findByRole("button", { name: "Discard" }));
    const dialog = await screen.findByRole("alertdialog");
    await waitFor(() => expect(dialog.contains(document.activeElement)).toBe(true));
    expect(requests.some((r) => r.method === "POST")).toBe(false);
    fireEvent.click(within(dialog).getByRole("button", { name: "Discard release" }));
    await waitFor(() => expect(requests.some((r) => r.path === `${base}/release/discard`)).toBe(true));
  });

  it("disables Merge, Open PR and Discard while the status says a driver is running", async () => {
    fakeDaemon(routes());
    render(page(status({ driver_running: true })));
    await screen.findByText(/A driver is still running/);
    for (const name of ["Merge into main", "Open PR", "Discard"]) {
      expect((screen.getByRole("button", { name }) as HTMLButtonElement).disabled, name).toBe(true);
    }
  });

  it("shows the server's message for a pr:true refusal (branch already merged or empty)", async () => {
    fakeDaemon({ ...routes(), [`POST ${base}/release/approve`]: fail(409, "the release branch is already merged") });
    render(page(status()));
    fireEvent.click(await screen.findByRole("button", { name: "Open PR" }));
    await waitFor(() => expect(screen.getByRole("alert").textContent).toContain("the release branch is already merged"));
  });

  it("shows the server's message when discard is refused with 409", async () => {
    fakeDaemon({ ...routes(), [`POST ${base}/release/discard`]: fail(409, "a driver is running") });
    render(page(status()));
    fireEvent.click(await screen.findByRole("button", { name: "Discard" }));
    fireEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Discard release" }));
    await waitFor(() => expect(screen.getAllByRole("alert").map((a) => a.textContent).join(" ")).toContain("a driver is running"));
  });

  it("shows a refused merge inline", async () => {
    fakeDaemon({ ...routes(), [`POST ${base}/release/approve`]: fail(409, "start branch moved") });
    render(page(status()));
    fireEvent.click(await screen.findByRole("button", { name: "Merge into main" }));
    await waitFor(() => expect(screen.getByRole("alert").textContent).toContain("start branch moved"));
  });

  it("disables Merge and Open PR, with a warning, when findings could not be loaded", async () => {
    fakeDaemon({ ...routes(), [`GET ${base}/findings`]: fail(500, "findings store is locked") });
    render(page(status()));
    await waitFor(() => expect(screen.getByRole("alert").textContent).toContain("findings store is locked"));
    expect((screen.getByRole("button", { name: "Merge into main" }) as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByRole("button", { name: "Open PR" }) as HTMLButtonElement).disabled).toBe(true);
    // The Hotspots section must not read as "clean" while findings are unknown.
    expect(screen.getByRole("alert").textContent).toMatch(/disabled until they load/);
  });

  it("disables Merge when tasks could not be loaded", async () => {
    fakeDaemon({ ...routes(), [`GET ${base}/tasks`]: fail(500, "tasks unavailable") });
    render(page(status()));
    await waitFor(() => expect(screen.getByRole("alert").textContent).toContain("tasks unavailable"));
    expect((screen.getByRole("button", { name: "Merge into main" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("does not block Merge on the budget alone failing (it only feeds the dollar cap)", async () => {
    fakeDaemon({ ...routes(), [`GET ${base}/budget`]: fail(500, "no budget") });
    render(page(status()));
    await waitFor(() => expect((screen.getByRole("button", { name: "Merge into main" }) as HTMLButtonElement).disabled).toBe(false));
  });

  it("is a read-only record once merged: no buttons", async () => {
    fakeDaemon(routes());
    render(page(status({ state: "merged", merge: { merged: true, skipped_reason: "", merge_sha: "abcdef0123" } })));
    await screen.findByText("Merged into main at abcdef0.");
    expect(screen.queryByRole("button", { name: /Merge into/ })).toBeNull();
    expect(screen.queryByRole("button", { name: "Open PR" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Discard" })).toBeNull();
  });

  it("has no merge button while autopilot is still working", async () => {
    fakeDaemon(routes());
    render(page(status({ state: "running", why: "Fixing TASK-2", merge: null })));
    await screen.findByText(/Merge becomes available once the run is complete/);
    expect(screen.queryByRole("button", { name: /Merge into/ })).toBeNull();
  });

  it("explains itself when autopilot does not drive this initiative", async () => {
    fakeDaemon(routes());
    render(page(status({ driven: false, state: "off" })));
    await screen.findByText(/Autopilot is not running this initiative/);
  });

  it("says the status is unavailable, not 'not running', when it cannot be read and nothing is known", async () => {
    fakeDaemon(routes());
    render(page(null, { autopilotUnavailable: true }));
    await screen.findByText(/Autopilot status unavailable, retrying/);
    expect(screen.queryByText(/Autopilot is not running this initiative/)).toBeNull();
  });

  it("keeps the merge button through a failed status read when the last status was driven", async () => {
    fakeDaemon(routes());
    render(page(status(), { autopilotUnavailable: true }));
    await screen.findByRole("button", { name: "Merge into main" });
    expect(screen.getByText(/Autopilot status unavailable, retrying/)).toBeTruthy();
  });
});
