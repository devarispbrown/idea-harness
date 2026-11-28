import { expect, test, type Page, type Route } from "@playwright/test";
import { expectAccessible } from "./a11y";

// M10 S5 (AC-14, AC-15, AC-25): the Inbox, the read-only Build and Verify, and
// the Release page, against the same hermetic demo daemon, with the autopilot
// endpoints answered by page.route (the daemon here has no autopilot run). It
// runs after the journey (files run in name order) so there is an initiative
// with real change sets and requirements to lay the mocked status over.
// Every mock is a route on this page alone; nothing is written to the daemon.
test.describe.configure({ mode: "serial" });

let page: Page;
let pid = "";
let iid = "";
const posts: { path: string; body: unknown }[] = [];
let statusFails = false;

async function api<T>(path: string): Promise<T> {
  return page.evaluate(async (p) => {
    const token = document.querySelector('meta[name="idea-token"]')?.getAttribute("content") ?? "";
    const res = await fetch(`/api/v1${p}`, { headers: token ? { "X-Idea-Token": token } : {} });
    if (!res.ok) throw new Error(`GET ${p}: ${res.status}`);
    return res.json();
  }, path) as Promise<T>;
}

const json = (route: Route, body: unknown, status = 200) =>
  route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });

function autopilotStatus(over: Record<string, unknown> = {}) {
  return {
    enabled: true,
    driven: true,
    state: "complete",
    why: "All tasks applied.",
    driver_running: false,
    branch: "idea/recipes",
    start_branch: "main",
    merge: { merged: false, skipped_reason: "release_gate is on", merge_sha: "" },
    tasks: [
      { code: "TASK-1", title: "Add the recipe store", wave: 1, status: "applied", round: 1, max_rounds: 3, last_failure: "", change_set: "CHG-1", park_reason: "" },
      { code: "TASK-2", title: "Add the search page", wave: 2, status: "applied", round: 2, max_rounds: 3, last_failure: "go vet: unused variable x", change_set: "CHG-2", park_reason: "" },
    ],
    report: {
      rounds: 3, replans: 0, resumes: 0, agent_minutes: 12, spend_usd: 1.2, agent_spend_measured: false, unmeasured_agent_minutes: 9,
      max_rounds_per_task: 3, max_rounds: 6, max_minutes: 60,
      commits: [{ task: "TASK-1", change_set: "CHG-1", sha: "0123456789abcdef" }],
      manual_criteria: [{ requirement: "REQ-1", key: "REQ-1#0", text: "looks right in a browser", manual_reason: "needs a browser" }],
    },
    ...over,
  };
}

function inboxItems() {
  return [
    {
      id: "parked:TASK-3", kind: "parked_task", initiative_id: iid, title: "TASK-3 is parked",
      detail: "Fix rounds ran out after 3 tries.", reason: "fix_rounds_exhausted", created_at: "2026-11-27T10:00:00Z",
      actions: [{ label: "Re-run parked tasks", method: "POST", path: `/api/v1/projects/${pid}/initiatives/${iid}/autopilot/resume`, body: null }],
    },
    {
      id: "release:" + iid, kind: "release", initiative_id: iid, title: "Release awaiting approval",
      detail: "idea/recipes into main", reason: "", created_at: "2026-11-27T11:00:00Z",
      actions: [{ label: "Merge into main", method: "POST", path: `/api/v1/projects/${pid}/initiatives/${iid}/release/approve`, body: { pr: false } }],
    },
    {
      id: "manual:REQ-1#0", kind: "manual_criterion", initiative_id: iid, title: "REQ-1: looks right in a browser",
      detail: "needs a browser", reason: "needs_manual", created_at: "2026-11-27T09:00:00Z", actions: [],
    },
  ];
}

test.beforeAll(async ({ browser }, testInfo) => {
  const context = await browser.newContext({ baseURL: testInfo.project.use.baseURL });
  page = await context.newPage();
  await page.goto("/");
  const projects = await api<{ project_id: string }[]>("/projects");
  for (const p of projects) {
    const list = await api<{ id: string; title: string; description: string }[]>(`/projects/${p.project_id}/initiatives`);
    const hit = list.find((i) => /recipe/i.test(`${i.title} ${i.description}`));
    if (hit) {
      pid = p.project_id;
      iid = hit.id;
      break;
    }
  }
  expect(iid, "the journey's initiative").not.toBe("");

  let inbox: unknown[] = inboxItems();
  await page.route(`**/api/v1/projects/${pid}/inbox*`, (route) => json(route, { items: inbox }));
  // The two endpoints that pick the inbox state for this suite.
  await page.exposeFunction("__setInbox", (items: unknown[]) => {
    inbox = items;
  });
  await page.route(`**/api/v1/projects/${pid}/initiatives/${iid}/autopilot`, (route) =>
    statusFails ? json(route, { error: "boom" }, 500) : json(route, autopilotStatus()),
  );
  await page.route(`**/api/v1/projects/${pid}/initiatives/${iid}/next`, (route) => json(route, { action: "parked" }));
  await page.route(`**/api/v1/projects/${pid}/initiatives/${iid}/autopilot/resume`, async (route) => {
    posts.push({ path: new URL(route.request().url()).pathname, body: route.request().postDataJSON() });
    await json(route, autopilotStatus({ state: "running" }));
  });
  await page.route(`**/api/v1/projects/${pid}/initiatives/${iid}/release/approve`, async (route) => {
    posts.push({ path: new URL(route.request().url()).pathname, body: route.request().postDataJSON() });
    await json(route, { merged: true, skipped_reason: "", merge_sha: "abcdef0123456", pr_url: "" });
  });
});
test.afterAll(async () => {
  await page.context().close();
});

test("the Now strip's Needs you count opens the Inbox, which lists every kind of item", async () => {
  await page.goto(`/#/p/${pid}/i/${iid}/explore`);
  const needs = page.locator(".nn-needs");
  await expect(needs).toContainText("3");
  await needs.click();
  await expect(page.getByRole("heading", { level: 1, name: "Inbox" })).toBeVisible();
  const items = page.locator(".inbox-item");
  await expect(items).toHaveCount(3);
  // The release leads; each item shows title, detail, reason and its buttons.
  await expect(items.nth(0)).toContainText("Release awaiting approval");
  await expect(items.nth(0).getByRole("button", { name: "Merge into main" })).toBeVisible();
  await expect(items.nth(1)).toContainText("TASK-3 is parked");
  await expect(items.nth(1)).toContainText("fix_rounds_exhausted");
  await expect(items.nth(2).getByRole("button")).toHaveCount(0);
  await expectAccessible(page, "inbox");
});

test("an Inbox button posts the server's action", async () => {
  posts.length = 0;
  await page.goto(`/#/p/${pid}/inbox`);
  await page.getByRole("button", { name: "Re-run parked tasks" }).click();
  await expect.poll(() => posts.length).toBe(1);
  expect(posts[0].path).toBe(`/api/v1/projects/${pid}/initiatives/${iid}/autopilot/resume`);
});

test("the old queue address redirects to the Inbox, and an empty Inbox says so", async () => {
  await page.evaluate(() => (window as unknown as { __setInbox: (i: unknown[]) => void }).__setInbox([]));
  await page.goto(`/#/p/${pid}/queue`);
  await expect(page.getByRole("heading", { level: 1, name: "Inbox" })).toBeVisible();
  await expect(page).toHaveURL(/#\/p\/[^/]+\/inbox$/);
  await expect(page.getByText("Nothing needs you.")).toBeVisible();
  await expectAccessible(page, "inbox (empty)");
});

test("Build is a read-only progress view under autopilot", async () => {
  await page.goto(`/#/p/${pid}/i/${iid}/build`);
  await expect(page.getByRole("heading", { name: "Wave 1" })).toBeVisible();
  await expect(page.getByRole("heading", { name: "Wave 2" })).toBeVisible();
  await expect(page.locator('[data-task="TASK-2"]')).toContainText("round 2 of 3");
  await expect(page.locator('[data-task="TASK-2"]')).toContainText("go vet: unused variable x");
  await expect(page.locator(".ap-commits")).toContainText("0123456");
  // No Run, Approve or Apply anywhere on the page.
  await expect(page.getByRole("button", { name: /^(Run next task|Run TASK|Continue|Approve|Apply)/ })).toHaveCount(0);
  // The sidebar says where the run is, with the cap meters.
  await expect(page.locator(".ap-status")).toContainText("Ready for review");
  await expect(page.locator(".ap-status")).toContainText("12 of 60 min");
  await expectAccessible(page, "build (autopilot)");
});

test("a failing status endpoint never turns Build back into a manual page", async () => {
  statusFails = true;
  try {
    await page.goto(`/#/p/${pid}/i/${iid}/build`);
    // A hash change keeps the app (and its last good status) alive; reload so
    // the first read the page makes is the failing one.
    await page.reload();
    await expect(page.getByText(/Autopilot status unavailable, retrying/)).toBeVisible();
    await expect(page.getByRole("button", { name: /^(Run next task|Run TASK|Continue|Approve|Apply)/ })).toHaveCount(0);
  } finally {
    statusFails = false;
  }
});

test("Verify shows pass or fail with evidence and no Pass button without a manual criterion", async () => {
  await page.goto(`/#/p/${pid}/i/${iid}/verify`);
  await expect(page.locator(".ap-criterion").first()).toBeVisible();
  await expect(page.getByRole("button", { name: "Pass" })).toHaveCount(0);
  await expect(page.getByRole("button", { name: /Confirm all/ })).toHaveCount(0);
  await expect(page.locator(".ap-commits")).toContainText("0123456");
  await expectAccessible(page, "verify (autopilot)");
});

test("the Release page leads with hotspots, shows spend, and merges with one button", async () => {
  posts.length = 0;
  await page.goto(`/#/p/${pid}/i/${iid}/release`);
  await expect(page.getByRole("heading", { level: 1, name: "Release" })).toBeVisible();
  const h2 = page.locator(".release-page h2");
  await expect(h2.nth(0)).toHaveText("Hotspots");
  await expect(h2.nth(1)).toHaveText("Spend");
  await expect(page.locator(".rel-hotspot").first()).toContainText("looks right in a browser");
  await expect(page.locator(".rel-spend")).toContainText("9 agent min not measured in dollars");
  await expect(page.locator("button.cs-green")).toHaveCount(1);
  await expect(page.getByRole("button", { name: "Open PR" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Discard" })).toBeVisible();
  await expectAccessible(page, "release");

  await page.getByRole("button", { name: "Merge into main" }).click();
  await expect(page.getByText("Merged at abcdef0.")).toBeVisible();
  await expect.poll(() => posts.length).toBe(1);
  expect(posts[0].body).toEqual({ pr: false });
});
