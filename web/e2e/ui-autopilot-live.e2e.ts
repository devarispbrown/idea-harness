import { execFileSync } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { expect, test, type Page } from "@playwright/test";
import { expectAccessible } from "./a11y";
import { e2eDir, e2ePort, e2eWorkDir } from "./env";

// The autopilot UI against a REAL daemon, no mocks (ui-autopilot.e2e.ts mocks
// the endpoints; this is the check that its shapes are the daemon's). A second
// hermetic daemon runs scripts/smoke.sh's autopilot flow -- `idea new
// --autopilot` in a repository with a commit, the demo provider, the verify
// command in alpine:3 -- and the pages are loaded against what it left:
//
//   Inbox    exactly one item, the manual criterion
//   Build    read-only, the task applied
//   Verify   the machine pass with its command and exit code
//   Release  merged, a read-only record
//
// The verify command runs in the check sandbox, so this needs Docker and the
// alpine:3 image; without them the suite is skipped, by name.
test.describe.configure({ mode: "serial" });

const port = e2ePort() + 1;
const work = join(e2eWorkDir(), "autopilot-live");

function dockerReady(): boolean {
  try {
    execFileSync("docker", ["image", "inspect", "alpine:3"], { stdio: "ignore" });
    return true;
  } catch {
    return false;
  }
}

let page: Page;
let pid = "";
let iid = "";

test.beforeAll(async ({ browser }) => {
  test.skip(!dockerReady(), "needs Docker and the alpine:3 image (the verify command runs in the check sandbox)");
  test.setTimeout(4 * 60_000);
  execFileSync("bash", [resolve(e2eDir, "autopilot-daemon.sh"), work, String(port)], { stdio: "inherit", timeout: 3 * 60_000 });
  const context = await browser.newContext({ baseURL: `http://127.0.0.1:${port}` });
  page = await context.newPage();
  await page.goto("/");
  const api = <T,>(path: string) =>
    page.evaluate(async (p) => {
      const token = document.querySelector('meta[name="idea-token"]')?.getAttribute("content") ?? "";
      const res = await fetch(`/api/v1${p}`, { headers: token ? { "X-Idea-Token": token } : {} });
      if (!res.ok) throw new Error(`GET ${p}: ${res.status}`);
      return res.json();
    }, path) as Promise<T>;
  const projects = await api<{ project_id: string }[]>("/projects");
  pid = projects[0].project_id;
  const list = await api<{ id: string; title: string }[]>(`/projects/${pid}/initiatives`);
  iid = list.find((i) => /shopping/i.test(i.title))!.id;
  expect(iid, "the autopilot run's initiative").not.toBe("");
});

test.afterAll(async () => {
  await page?.context().close();
  const pidFile = join(work, "daemon.pid");
  if (existsSync(pidFile)) {
    try {
      process.kill(Number(readFileSync(pidFile, "utf8").trim()), "SIGTERM");
    } catch {
      // Already gone.
    }
  }
});

test("the Inbox holds exactly one item: the manual criterion", async () => {
  await page.goto(`/#/p/${pid}/inbox`);
  const items = page.locator(".inbox-item");
  await expect(items).toHaveCount(1);
  await expect(items.first()).toHaveAttribute("data-kind", "manual_criterion");
  await expect(items.first()).toContainText("REQ-1");
  await expect(items.first().getByRole("button", { name: /Mark all criteria of REQ-1 verified/ })).toBeVisible();
  await expectAccessible(page, "inbox (live)");
});

test("Build is read-only with the task applied", async () => {
  await page.goto(`/#/p/${pid}/i/${iid}/build`);
  const task = page.locator('[data-task="TASK-1"]');
  await expect(task).toBeVisible();
  await expect(task).toContainText("applied");
  await expect(page.getByRole("button", { name: /^(Run next task|Run TASK|Continue|Approve|Apply|Revert)/ })).toHaveCount(0);
  await expect(page.locator(".ap-commits")).toContainText("CHG-1");
  await expectAccessible(page, "build (live)");
});

test("Verify shows the machine pass with its command and exit code", async () => {
  await page.goto(`/#/p/${pid}/i/${iid}/verify`);
  await expect(page.locator(".ap-criterion-pass").first()).toBeVisible();
  await expect(page.getByText("test -f hello.txt (exit 0)")).toBeVisible();
  await expectAccessible(page, "verify (live)");
});

test("Release shows the merged state, as a record", async () => {
  await page.goto(`/#/p/${pid}/i/${iid}/release`);
  await expect(page.getByText(/Merged into main at [0-9a-f]{7}\./)).toBeVisible();
  await expect(page.getByRole("button", { name: /Merge into|Open PR|Discard/ })).toHaveCount(0);
  await expectAccessible(page, "release (live)");
});
