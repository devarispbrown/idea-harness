import { expect, test } from "@playwright/test";
import { expectAccessible } from "./a11y";

// Updates delayed (freshness.ts): the daemon is answering, but with errors,
// so the daemon-lost banner stays down and the page looks current while it is
// not. With the project stream blocked and the initiatives list failing with
// a 500, two minutes on the page's clock put up the notice; one successful
// refresh clears it. Read-only: every failure is a route on this page alone.
test("updates delayed: shown after two minutes of failed refreshes, cleared by one that succeeds", async ({ browser }, testInfo) => {
  const context = await browser.newContext({ baseURL: testInfo.project.use.baseURL });
  const page = await context.newPage();
  try {
    await page.clock.install();
    await page.route("**/api/v1/projects/*/events*", (route) => route.abort());
    await page.goto("/");
    await expect(page.getByRole("heading", { name: "Initiatives" })).toBeVisible();
    const notice = page.locator(".updates-delayed-banner");
    await expect(notice).toHaveCount(0);

    await page.route("**/api/v1/projects/*/initiatives", (route) =>
      route.fulfill({ status: 500, contentType: "application/json", body: '{"error":"boom"}' }),
    );
    await page.clock.fastForward("02:30");
    await expect(notice).toBeVisible();
    await expect(notice).toContainText(/Updates delayed — showing data from \d\d:\d\d\./);
    // A 500 is the daemon answering: never the daemon-lost banner as well.
    await expect(page.locator(".daemon-down-banner")).toHaveCount(0);
    await expectAccessible(page, "updates delayed");

    await page.unroute("**/api/v1/projects/*/initiatives");
    await notice.getByRole("button", { name: "Refresh" }).click();
    await expect(notice).toHaveCount(0);
  } finally {
    await context.close();
  }
});
