// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import InboxPage from "./InboxPage";
import NowNext from "./NowNext";
import { fakeDaemon, fail } from "./testing/fakeDaemon";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const inboxPath = "/api/v1/projects/p1/inbox";

const items = [
  {
    id: "decision:DEC-3",
    kind: "decision",
    initiative_id: "i1",
    title: "Which database?",
    detail: "Postgres or SQLite",
    reason: "",
    created_at: "2026-11-27T10:00:00Z",
    actions: [{ label: "Use the recommendation", method: "POST", path: "/api/v1/projects/p1/initiatives/i1/decisions/DEC-3/resolve", body: { choice: "recommended" } }],
  },
  {
    id: "parked:TASK-2",
    kind: "parked_task",
    initiative_id: "i1",
    title: "TASK-2 parked",
    detail: "Fix rounds ran out",
    reason: "fix_rounds_exhausted",
    created_at: "2026-11-27T09:00:00Z",
    actions: [{ label: "Re-run parked tasks", method: "POST", path: "/api/v1/projects/p1/initiatives/i1/autopilot/resume", body: null }],
  },
  {
    id: "manual:REQ-1#0",
    kind: "manual_criterion",
    initiative_id: "i1",
    title: "REQ-1: looks right in a browser",
    detail: "",
    reason: "needs_manual",
    created_at: "2026-11-27T08:00:00Z",
    actions: [],
  },
  {
    id: "release:i1",
    kind: "release",
    initiative_id: "i1",
    title: "Release awaiting approval",
    detail: "idea/export into main",
    reason: "",
    created_at: "2026-11-27T11:00:00Z",
    actions: [{ label: "Merge into main", method: "POST", path: "/api/v1/projects/p1/initiatives/i1/release/approve", body: { pr: false } }],
  },
];

describe("InboxPage", () => {
  it("lists every kind of item with title, detail, reason and its buttons, release first", async () => {
    fakeDaemon({ [`GET ${inboxPath}`]: { items } });
    render(<InboxPage projectId="p1" />);
    await waitFor(() => expect(screen.getByText("Which database?")).toBeTruthy());
    const rows = screen.getAllByRole("listitem");
    expect(rows.map((r) => r.getAttribute("data-kind"))).toEqual(["release", "parked_task", "decision", "manual_criterion"]);
    const parked = rows[1];
    expect(within(parked).getByText("TASK-2 parked")).toBeTruthy();
    expect(within(parked).getByText("Fix rounds ran out")).toBeTruthy();
    expect(within(parked).getByText("fix_rounds_exhausted")).toBeTruthy();
    expect(within(parked).getByRole("button", { name: "Re-run parked tasks" })).toBeTruthy();
    expect(within(rows[0]).getByRole("button", { name: "Merge into main" })).toBeTruthy();
    // A manual criterion with no server action has no button, only the way to the page.
    expect(within(rows[3]).queryAllByRole("button")).toHaveLength(0);
  });

  it("says 'Nothing needs you.' when empty", async () => {
    fakeDaemon({ [`GET ${inboxPath}`]: { items: [] } });
    render(<InboxPage projectId="p1" />);
    await waitFor(() => expect(screen.getByText(/Nothing needs you\./)).toBeTruthy());
    expect(screen.queryByRole("list")).toBeNull();
  });

  it("treats a null items list as empty", async () => {
    fakeDaemon({ [`GET ${inboxPath}`]: { items: null } });
    render(<InboxPage projectId="p1" />);
    await waitFor(() => expect(screen.getByText(/Nothing needs you\./)).toBeTruthy());
  });

  it("asks only for one initiative when scoped", async () => {
    const { requests } = fakeDaemon({ [`GET ${inboxPath}`]: { items: [] } });
    render(<InboxPage projectId="p1" initiativeId="i1" />);
    await waitFor(() => expect(requests.length).toBeGreaterThan(0));
    expect(requests[0].path).toBe(inboxPath);
    expect(screen.getByText("Show every initiative")).toBeTruthy();
  });

  it("posts the action exactly as the server described it, then reloads", async () => {
    const { requests } = fakeDaemon({
      [`GET ${inboxPath}`]: { items },
      "POST /api/v1/projects/p1/initiatives/i1/autopilot/resume": { enabled: true, state: "running" },
    });
    render(<InboxPage projectId="p1" />);
    const button = await screen.findByRole("button", { name: "Re-run parked tasks" });
    fireEvent.click(button);
    await waitFor(() => expect(requests.some((r) => r.method === "POST")).toBe(true));
    const post = requests.find((r) => r.method === "POST")!;
    expect(post.path).toBe("/api/v1/projects/p1/initiatives/i1/autopilot/resume");
    // Reloaded after the action.
    await waitFor(() => expect(requests.filter((r) => r.method === "GET").length).toBeGreaterThan(1));
  });

  it("shows a failed action on its own item", async () => {
    fakeDaemon({
      [`GET ${inboxPath}`]: { items },
      "POST /api/v1/projects/p1/initiatives/i1/autopilot/resume": fail(409, "initiative is running"),
    });
    render(<InboxPage projectId="p1" />);
    fireEvent.click(await screen.findByRole("button", { name: "Re-run parked tasks" }));
    await waitFor(() => expect(screen.getByRole("alert").textContent).toContain("initiative is running"));
  });
});

describe("NowNext Needs you", () => {
  const src = { status: "needs_human_judgment", artifacts: [], tasks: [], changeSets: [], verifiedRequirements: 0 };

  it("links the count to the Inbox", () => {
    render(<NowNext phaseSource={src} needsYou={3} needsYouHref="#/i/i1/inbox" />);
    const link = screen.getByRole("link", { name: /Needs you/ });
    expect(link.getAttribute("href")).toBe("#/i/i1/inbox");
    expect(link.textContent).toContain("3");
  });

  it("shows autopilot's status and what it is doing instead of the manual next step", () => {
    render(
      <NowNext
        phaseSource={{ ...src, status: "running" }}
        needsYou={0}
        autopilot={{
          enabled: true, state: "parked", why: "TASK-2 ran out of fix rounds", driver_running: false,
          branch: "idea/x", start_branch: "main", merge: null, tasks: [{ code: "TASK-2", title: "t", wave: 1, status: "parked", round: 3, max_rounds: 3, last_failure: "", change_set: "", park_reason: "" }], report: null,
        }}
      />,
    );
    expect(screen.getByText("Parked (1)")).toBeTruthy();
    expect(screen.getByText("TASK-2 ran out of fix rounds")).toBeTruthy();
  });

  it("does not crash on a status with null lists", () => {
    render(
      <NowNext
        phaseSource={src}
        needsYou={0}
        autopilot={{ enabled: true, state: "complete", why: "", driver_running: false, branch: "", start_branch: "", merge: null, tasks: null, report: null }}
      />,
    );
    expect(screen.getByText("Ready for review")).toBeTruthy();
  });
});
