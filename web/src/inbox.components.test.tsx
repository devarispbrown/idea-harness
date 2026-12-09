// @vitest-environment jsdom
import { useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import InboxPage from "./InboxPage";
import NowNext from "./NowNext";
import { fakeDaemon, fail } from "./testing/fakeDaemon";
import { useAutopilotData } from "./useAutopilotData";
import type { InboxItem } from "./autopilotApi";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const inboxPath = "/api/v1/projects/p1/inbox";
const P = "/api/v1/projects/p1";

const items: InboxItem[] = [
  {
    id: "i1:decision:DEC-3",
    kind: "decision",
    initiative_id: "i1",
    title: "Which database?",
    detail: "Postgres or SQLite",
    reason: "",
    created_at: "2026-11-27T10:00:00Z",
    actions: [{ label: "Use the recommendation", method: "POST", path: `${P}/decisions/DEC-3/resolve`, body: { resolution: "SQLite" } }],
  },
  {
    id: "i1:parked:TASK-2",
    kind: "parked_task",
    initiative_id: "i1",
    title: "TASK-2 parked",
    detail: "Fix rounds ran out",
    reason: "fix_rounds_exhausted",
    created_at: "2026-11-27T09:00:00Z",
    actions: [{ label: "Re-run parked tasks", method: "POST", path: `${P}/initiatives/i1/autopilot/resume`, body: { task: "TASK-2" } }],
  },
  {
    id: "i2:manual:REQ-1#0",
    kind: "manual_criterion",
    initiative_id: "i2",
    title: "REQ-1: looks right in a browser",
    detail: "",
    reason: "needs_manual",
    created_at: "2026-11-27T08:00:00Z",
    actions: [],
  },
  {
    id: "i1:release",
    kind: "release",
    initiative_id: "i1",
    title: "Release awaiting approval",
    detail: "idea/export into main",
    reason: "",
    created_at: "2026-11-27T11:00:00Z",
    actions: [
      { label: "Merge into the start branch", method: "POST", path: `${P}/initiatives/i1/release/approve`, body: { pr: false } },
      { label: "Open a pull request", method: "POST", path: `${P}/initiatives/i1/release/approve`, body: { pr: true } },
    ],
  },
];

// Host wires the page the way the shell does: one useAutopilotData read.
function Host({ initiativeId }: { initiativeId?: string }) {
  const d = useAutopilotData("p1", "");
  return <InboxPage projectId="p1" initiativeId={initiativeId} inbox={d.inbox} onReload={d.reload} />;
}

describe("InboxPage", () => {
  it("lists every kind of item with title, detail, reason and its buttons, release first", async () => {
    fakeDaemon({ [`GET ${inboxPath}`]: { items } });
    render(<Host />);
    await waitFor(() => expect(screen.getByText("Which database?")).toBeTruthy());
    const rows = screen.getAllByRole("listitem");
    expect(rows.map((r) => r.getAttribute("data-kind"))).toEqual(["release", "parked_task", "decision", "manual_criterion"]);
    const parked = rows[1];
    expect(within(parked).getByText("TASK-2 parked")).toBeTruthy();
    expect(within(parked).getByText("Fix rounds ran out")).toBeTruthy();
    expect(within(parked).getByText("fix_rounds_exhausted")).toBeTruthy();
    expect(within(parked).getByRole("button", { name: "Re-run parked tasks" })).toBeTruthy();
    expect(within(rows[3]).queryAllByRole("button")).toHaveLength(0);
  });

  it("says 'Nothing needs you.' when empty, and treats null items as empty", async () => {
    fakeDaemon({ [`GET ${inboxPath}`]: { items: null } });
    render(<Host />);
    await waitFor(() => expect(screen.getByText("Nothing needs you.")).toBeTruthy());
  });

  it("shows only one initiative's items when scoped, and asks the shell's list, not the daemon", async () => {
    const { requests } = fakeDaemon({ [`GET ${inboxPath}`]: { items } });
    render(<Host initiativeId="i2" />);
    await screen.findByText("REQ-1: looks right in a browser");
    expect(screen.queryByText("TASK-2 parked")).toBeNull();
    expect(screen.getByText("Show every initiative")).toBeTruthy();
    expect(requests.filter((r) => r.path === inboxPath)).toHaveLength(1);
  });

  it("posts the action exactly as the server described it, then reloads", async () => {
    const { requests } = fakeDaemon({
      [`GET ${inboxPath}`]: { items },
      [`POST ${P}/initiatives/i1/autopilot/resume`]: { enabled: true, state: "running" },
    });
    render(<Host />);
    fireEvent.click(await screen.findByRole("button", { name: "Re-run parked tasks" }));
    await waitFor(() => expect(requests.some((r) => r.method === "POST")).toBe(true));
    const post = requests.find((r) => r.method === "POST")!;
    expect(post.path).toBe(`${P}/initiatives/i1/autopilot/resume`);
    expect(post.body).toEqual({ task: "TASK-2" });
    await waitFor(() => expect(requests.filter((r) => r.method === "GET").length).toBeGreaterThan(1));
  });

  it("shows a failed action on its own item", async () => {
    fakeDaemon({
      [`GET ${inboxPath}`]: { items },
      [`POST ${P}/initiatives/i1/autopilot/resume`]: fail(409, "initiative is running"),
    });
    render(<Host />);
    fireEvent.click(await screen.findByRole("button", { name: "Re-run parked tasks" }));
    await waitFor(() => expect(screen.getByRole("alert").textContent).toContain("initiative is running"));
  });

  it("the release item offers Merge and Open PR but no Discard, and shows a change_set item with its review actions", async () => {
    const cs: InboxItem = {
      id: "i1:review:CHG-2", kind: "change_set", initiative_id: "i1", title: "CHG-2 awaits review", detail: "", reason: "",
      created_at: "2026-11-27T07:00:00Z",
      actions: [
        { label: "Approve", method: "POST", path: `${P}/change-sets/c2/review`, body: { verdict: "approved" } },
        { label: "Reject", method: "POST", path: `${P}/change-sets/c2/review`, body: { verdict: "rejected" } },
      ],
    };
    fakeDaemon({ [`GET ${inboxPath}`]: { items: [...items, cs] } });
    render(<Host />);
    await screen.findByText("CHG-2 awaits review");
    const release = screen.getAllByRole("listitem").find((r) => r.getAttribute("data-kind") === "release")!;
    expect(within(release).getByRole("button", { name: "Merge into the start branch" })).toBeTruthy();
    expect(within(release).getByRole("button", { name: "Open a pull request" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: /Discard/ })).toBeNull();
    const row = screen.getAllByRole("listitem").find((r) => r.getAttribute("data-kind") === "change_set")!;
    expect(within(row).getByRole("button", { name: "Approve" })).toBeTruthy();
  });

  it("refuses a discard action even if a server sent one", async () => {
    const d: InboxItem = {
      id: "i1:release", kind: "release", initiative_id: "i1", title: "Release", detail: "", reason: "", created_at: "2026-11-27T07:00:00Z",
      actions: [{ label: "Discard the release", method: "POST", path: `${P}/initiatives/i1/release/discard`, body: null }],
    };
    const { requests } = fakeDaemon({ [`GET ${inboxPath}`]: { items: [d] } });
    render(<Host />);
    fireEvent.click(await screen.findByRole("button", { name: "Discard the release" }));
    await waitFor(() => expect(screen.getByRole("alert").textContent).toMatch(/Refused/));
    expect(requests.some((r) => r.method === "POST")).toBe(false);
  });

  it("does not send an action that is not POST, not for this project, or not on the allowlist", async () => {
    const bad = (over: Record<string, unknown>) => ({
      id: "x", kind: "decision", initiative_id: "i1", title: "Bad item", detail: "", reason: "", created_at: "2026-11-27T10:00:00Z",
      actions: [{ label: "Do it", method: "POST", path: `${P}/decisions/D/resolve`, body: null, ...over }],
    });
    for (const over of [
      { method: "DELETE" },
      { path: "/api/v1/projects/other/decisions/D/resolve" },
      { path: `${P}/initiatives/i1/delete` },
      { path: `${P}/decisions/../settings` },
    ]) {
      const { requests } = fakeDaemon({ [`GET ${inboxPath}`]: { items: [bad(over)] } });
      const { unmount } = render(<Host />);
      fireEvent.click(await screen.findByRole("button", { name: "Do it" }));
      await waitFor(() => expect(screen.getByRole("alert").textContent).toMatch(/Refused/));
      expect(requests.some((r) => r.method !== "GET")).toBe(false);
      unmount();
    }
  });

  it("asks for an answer when the action carries the <answer> placeholder, and sends what was typed", async () => {
    const q: InboxItem = {
      id: "question:q1", kind: "question", initiative_id: "i1", title: "What colour?", detail: "", reason: "", created_at: "2026-11-27T10:00:00Z",
      actions: [{ label: "Answer", method: "POST", path: `${P}/questions/q1/answer`, body: { answer: "<answer>" } }],
    };
    const { requests } = fakeDaemon({ [`GET ${inboxPath}`]: { items: [q] }, [`POST ${P}/questions/q1/answer`]: {} });
    render(<Host />);
    fireEvent.click(await screen.findByRole("button", { name: "Answer" }));
    await screen.findByText("Type an answer first.");
    expect(requests.some((r) => r.method === "POST")).toBe(false);
    fireEvent.change(screen.getByLabelText(/Your answer/), { target: { value: "teal" } });
    fireEvent.click(screen.getByRole("button", { name: "Answer" }));
    await waitFor(() => expect(requests.find((r) => r.method === "POST")?.body).toEqual({ answer: "teal" }));
  });

  it("does not resend while the list is being reread (no double submit)", async () => {
    const { requests } = fakeDaemon({
      [`GET ${inboxPath}`]: { items },
      [`POST ${P}/initiatives/i1/autopilot/resume`]: {},
    });
    render(<Host />);
    const button = await screen.findByRole("button", { name: "Re-run parked tasks" });
    fireEvent.click(button);
    fireEvent.click(button);
    await waitFor(() => expect(requests.filter((r) => r.method === "GET").length).toBeGreaterThan(1));
    expect(requests.filter((r) => r.method === "POST")).toHaveLength(1);
  });

  it("keeps the buttons busy until the reload finishes", async () => {
    let release: () => void = () => {};
    const gate = new Promise<void>((r) => (release = r));
    fakeDaemon({ [`POST ${P}/initiatives/i1/autopilot/resume`]: {} });
    render(<InboxPage projectId="p1" inbox={{ items, error: "", missing: false }} onReload={() => gate} />);
    fireEvent.click(screen.getByRole("button", { name: "Re-run parked tasks" }));
    await waitFor(() => expect(screen.getByRole("button", { name: /Re-run parked tasks…/ })).toBeTruthy());
    // The POST has completed, the reload has not: still disabled.
    await new Promise((r) => setTimeout(r, 20));
    expect((screen.getByRole("button", { name: /Re-run parked tasks…/ }) as HTMLButtonElement).disabled).toBe(true);
    await act(async () => release());
    await waitFor(() => expect((screen.getByRole("button", { name: "Re-run parked tasks" }) as HTMLButtonElement).disabled).toBe(false));
  });

  it("moves focus to the next item after an action removes one", async () => {
    fakeDaemon({ [`POST ${P}/initiatives/i1/autopilot/resume`]: {} });
    function Shrinking() {
      const [list, setList] = useState(items);
      return (
        <InboxPage
          projectId="p1"
          inbox={{ items: list, error: "", missing: false }}
          onReload={async () => setList((l) => l.filter((i) => i.id !== "i1:parked:TASK-2"))}
        />
      );
    }
    render(<Shrinking />);
    // Order: release, parked, decision, manual. Resolving the parked task (index 1) lands on the decision.
    fireEvent.click(screen.getByRole("button", { name: "Re-run parked tasks" }));
    await waitFor(() => expect(document.activeElement?.getAttribute("data-kind")).toBe("decision"));
  });

  it("shows an error, not 'Nothing needs you.', when the first load failed", async () => {
    fakeDaemon({ [`GET ${inboxPath}`]: fail(500, "database is locked") });
    render(<Host />);
    await waitFor(() => expect(screen.getByRole("alert").textContent).toContain("database is locked"));
    expect(screen.queryByText("Nothing needs you.")).toBeNull();
    expect(screen.getByRole("button", { name: "Retry" })).toBeTruthy();
  });

  it("explains an older daemon with no /inbox (404) instead of saying nothing needs you", async () => {
    fakeDaemon({});
    render(<Host />);
    await screen.findByText(/This daemon has no Inbox yet/);
    expect(screen.queryByText("Nothing needs you.")).toBeNull();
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
          enabled: true, driven: true, state: "parked", why: "TASK-2 ran out of fix rounds", driver_running: false,
          branch: "idea/x", start_branch: "main", merge: null, tasks: [{ code: "TASK-2", title: "t", wave: 0, status: "parked", round: 3, max_rounds: 3, last_failure: "", change_set: "", park_reason: "" }], report: null,
        }}
      />,
    );
    expect(screen.getByText("Parked (1)")).toBeTruthy();
    expect(screen.getByText("TASK-2 ran out of fix rounds")).toBeTruthy();
  });

  it("shows no autopilot status when the project has it on but this initiative is not driven", () => {
    render(
      <NowNext
        phaseSource={src}
        needsYou={0}
        autopilot={{ enabled: true, driven: false, state: "off", why: "", driver_running: false, branch: "", start_branch: "", merge: null, tasks: [], report: null }}
      />,
    );
    expect(screen.queryByText(/Autopilot running|Parked|Ready for review/)).toBeNull();
  });

  it("does not crash on a status with null lists", () => {
    render(
      <NowNext
        phaseSource={src}
        needsYou={0}
        autopilot={{ enabled: true, driven: true, state: "complete", why: "", driver_running: false, branch: "", start_branch: "", merge: null, tasks: null, report: null }}
      />,
    );
    expect(screen.getByText("Ready for review")).toBeTruthy();
  });
});
