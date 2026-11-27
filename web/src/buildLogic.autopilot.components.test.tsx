// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import BuildPage from "./BuildPage";
import VerifyPage from "./VerifyPage";
import { fakeDaemon } from "./testing/fakeDaemon";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const base = "/api/v1/projects/p1/initiatives/i1";

const autopilot = (over: Record<string, unknown> = {}) => ({
  enabled: true,
  state: "running",
  why: "Fixing TASK-2 (round 2 of 3)",
  driver_running: true,
  branch: "idea/export",
  start_branch: "main",
  merge: null,
  tasks: [
    { code: "TASK-1", title: "Add the exporter", wave: 1, status: "applied", round: 1, max_rounds: 3, last_failure: "", change_set: "CHG-1", park_reason: "" },
    { code: "TASK-2", title: "Wire the CLI", wave: 2, status: "running", round: 2, max_rounds: 3, last_failure: "go vet: unused variable x", change_set: "", park_reason: "" },
    { code: "TASK-3", title: "Document it", wave: 2, status: "parked", round: 3, max_rounds: 3, last_failure: "docs-check failed", change_set: "CHG-3", park_reason: "fix_rounds_exhausted" },
  ],
  report: {
    rounds: 6, replans: 0, resumes: 0, agent_minutes: 12, spend_usd: 1.5, agent_spend_measured: true, unmeasured_agent_minutes: 0,
    max_rounds_per_task: 3, max_rounds: 9, max_minutes: 60,
    commits: [{ task: "TASK-1", change_set: "CHG-1", sha: "0123456789abcdef" }],
    manual_criteria: [],
  },
  ...over,
});

const tasks = [
  { id: "t1", code: "TASK-1", title: "Add the exporter", status: "done" },
  { id: "t3", code: "TASK-3", title: "Document it", status: "ready" },
];
const changeSets = [
  { id: "c1", human_id: "CHG-1", task_id: "t1", status: "review_required", patch_digest: "abc", review_completed_at: "2026-11-27T10:00:00Z" },
  { id: "c3", human_id: "CHG-3", task_id: "t3", status: "review_required", patch_digest: "def", review_completed_at: "2026-11-27T10:00:00Z" },
];

describe("Build under autopilot", () => {
  it("shows tasks by wave with round N of M and the last failure, plus the commit list", async () => {
    fakeDaemon({
      [`GET ${base}/autopilot`]: autopilot(),
      [`GET ${base}/next`]: { action: "gate CHG-1" },
      [`GET ${base}/tasks`]: tasks,
      [`GET ${base}/change-sets`]: changeSets,
    });
    render(<BuildPage projectId="p1" initiativeId="i1" />);
    await screen.findByText("Wave 1");
    expect(screen.getByText("Wave 2")).toBeTruthy();
    const t2 = document.querySelector('[data-task="TASK-2"]') as HTMLElement;
    expect(within(t2).getByText("round 2 of 3")).toBeTruthy();
    expect(within(t2).getByText(/go vet: unused variable x/)).toBeTruthy();
    expect(screen.getByText("0123456")).toBeTruthy();
    // `gate CHG-n` from /next is explained, not shown as a command.
    await waitFor(() => expect(screen.getByText(/Autopilot is reviewing CHG-1/)).toBeTruthy());
  });

  it("hides Run, Approve and Apply unless the task is parked", async () => {
    fakeDaemon({
      [`GET ${base}/autopilot`]: autopilot(),
      [`GET ${base}/next`]: { action: "parked" },
      [`GET ${base}/tasks`]: tasks,
      [`GET ${base}/change-sets`]: changeSets,
      [`GET ${base}/guidance`]: { next_task: { id: "t2", human_id: "TASK-2", title: "Wire the CLI" } },
    });
    render(<BuildPage projectId="p1" initiativeId="i1" />);
    await screen.findByText("Wave 1");
    const cards = Array.from(document.querySelectorAll("section.cs-card")) as HTMLElement[];
    expect(cards).toHaveLength(2);
    const chg1 = cards.find((c) => c.textContent?.includes("CHG-1"))!;
    const chg3 = cards.find((c) => c.textContent?.includes("CHG-3"))!;
    expect(within(chg1).queryByRole("button", { name: /^Approve/ })).toBeNull();
    expect(within(chg3).getByRole("button", { name: /^Approve/ })).toBeTruthy();
    expect(screen.queryByRole("button", { name: /Run next task|Run TASK|Continue/ })).toBeNull();
    // `parked` is explained as not a command, pointing at the Inbox.
    await waitFor(() => expect(screen.getByText(/parked work it could not finish/)).toBeTruthy());
  });

  it("is unchanged with autopilot off: every change set keeps its Approve button and no progress view shows", async () => {
    fakeDaemon({
      [`GET ${base}/autopilot`]: autopilot({ enabled: false, state: "off", tasks: [] }),
      [`GET ${base}/tasks`]: tasks,
      [`GET ${base}/change-sets`]: changeSets,
    });
    render(<BuildPage projectId="p1" initiativeId="i1" />);
    await waitFor(() => expect(document.querySelectorAll("section.cs-card")).toHaveLength(2));
    expect(screen.getAllByRole("button", { name: /^Approve/ }).length).toBeGreaterThanOrEqual(2);
    expect(screen.queryByText("Wave 1")).toBeNull();
  });

  it("is unchanged against a daemon with no autopilot endpoint (404)", async () => {
    fakeDaemon({ [`GET ${base}/tasks`]: tasks, [`GET ${base}/change-sets`]: changeSets });
    render(<BuildPage projectId="p1" initiativeId="i1" />);
    await waitFor(() => expect(document.querySelectorAll("section.cs-card")).toHaveLength(2));
    expect(screen.getAllByRole("button", { name: /^Approve/ }).length).toBeGreaterThanOrEqual(2);
  });
});

describe("Verify under autopilot", () => {
  const reqs = [
    {
      id: "r1", code: "REQ-1", statement: "Export works", status: "approved",
      acceptance_criteria: [
        { metric: "exporter", target: "exits 0", condition: "always", verify: "go test ./export", verify_kind: "command",
          evidence: { command: "go test ./export", exit_code: 1, passed: false, tail: "FAIL TestExport" } },
      ],
    },
    {
      id: "r2", code: "REQ-2", statement: "Looks right", status: "approved",
      acceptance_criteria: [
        { metric: "look", target: "matches mock", condition: "visual", verify_kind: "manual", manual_reason: "needs a browser" },
      ],
    },
    {
      id: "r3", code: "REQ-3", statement: "Done already", status: "verified",
      acceptance_criteria: [{ metric: "m", target: "t", condition: "c", verify: "true", verify_kind: "command" }],
    },
  ];
  const applied = [{ status: "applied" }];

  it("shows pass or fail with the command, exit code and output tail, or the manual reason", async () => {
    fakeDaemon({
      [`GET ${base}/autopilot`]: autopilot(),
      [`GET ${base}/requirements`]: reqs,
      [`GET ${base}/change-sets`]: applied,
    });
    render(<VerifyPage projectId="p1" initiativeId="i1" />);
    await screen.findByText("Failed");
    expect(screen.getByText("go test ./export (exit 1)")).toBeTruthy();
    expect(screen.getByText("FAIL TestExport")).toBeTruthy();
    expect(screen.getByText("needs a browser")).toBeTruthy();
    expect(screen.getByText("Passed")).toBeTruthy();
    expect(screen.getByText("0123456")).toBeTruthy(); // commit list
  });

  it("keeps Pass only on the requirement with an open manual criterion", async () => {
    fakeDaemon({
      [`GET ${base}/autopilot`]: autopilot(),
      [`GET ${base}/requirements`]: reqs,
      [`GET ${base}/change-sets`]: applied,
    });
    render(<VerifyPage projectId="p1" initiativeId="i1" />);
    await screen.findByText("Failed");
    const cards = Array.from(document.querySelectorAll("section.verify-card")) as HTMLElement[];
    const req1 = cards.find((c) => c.textContent?.includes("REQ-1"))!;
    const req2 = cards.find((c) => c.textContent?.includes("REQ-2"))!;
    expect(within(req1).queryByRole("button", { name: "Pass" })).toBeNull();
    expect(within(req1).queryByRole("button", { name: "Waive" })).toBeNull();
    expect(within(req2).getByRole("button", { name: "Pass" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: /Confirm all/ })).toBeNull();
  });

  it("is unchanged with autopilot off", async () => {
    fakeDaemon({
      [`GET ${base}/autopilot`]: autopilot({ enabled: false, state: "off", tasks: [] }),
      [`GET ${base}/requirements`]: reqs,
      [`GET ${base}/change-sets`]: applied,
    });
    render(<VerifyPage projectId="p1" initiativeId="i1" />);
    await waitFor(() => expect(screen.getAllByRole("button", { name: "Pass" }).length).toBe(2));
    expect(screen.queryByText("Commits")).toBeNull();
  });
});
