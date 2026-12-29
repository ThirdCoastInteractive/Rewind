import { test, expect } from "@playwright/test";

test.use({ colorScheme: "dark" });

const username = process.env.REWIND_E2E_USERNAME || "e2e_test";
const password = process.env.REWIND_E2E_PASSWORD || "e2e_test_password";

async function openExports(page) {
  await page.goto("/exports");
  if (new URL(page.url()).pathname === "/login") {
    await page.locator('input[name="username"]').fill(username);
    await page.locator('input[name="password"]').fill(password);
    await page.locator('button[type="submit"]').click();
    await page.goto("/exports");
  }
  await expect(page.locator("#exports-worker")).toBeVisible();
}

function seededIDs(name) {
  try { return JSON.parse(process.env[name] || "[]"); } catch { throw new Error(`${name} must be JSON`); }
}

test("exports queue renders and stays within desktop and mobile viewports", async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openExports(page);
  for (const id of ["exports-lane", "exports-tabs", "exports-filters", "exports-processing", "exports-queued"]) {
    await expect(page.locator(`#${id}`)).toBeVisible();
  }
  const processing = process.env.EXPORTS_E2E_PROCESSING_ID;
  await expect(page.locator("#exports-slots")).toHaveCount(0);
  if (processing) await expect(page.locator(`[data-job-id="${processing}"]`)).toHaveCount(1);
  await page.screenshot({ path: "test-results/exports-queue-desktop.png" });

  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.locator("#exports-tabs")).toBeVisible();
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  await page.screenshot({ path: "test-results/exports-queue-mobile.png" });
  await page.getByRole("navigation", { name: "Export view" }).getByRole("link", { name: /History/ }).click();
  await expect(page.locator("#exports-done")).toBeVisible();
  await expect(page.locator("#exports-failed")).toBeVisible();
});

test("queue search filters in place through DataStar", async ({ page }) => {
  test.skip(!process.env.EXPORTS_E2E_PROCESSING_ID, "Run against the isolated seeded exports fixture.");
  await openExports(page);
  await page.evaluate(() => { document.body.dataset.exportsShell = "same"; });
  const search = page.locator('#exports-filters input[type="search"]');
  await search.fill("Lemon landscape queue 01");
  const response = page.waitForResponse(response => new URL(response.url()).pathname === "/exports/view");
  await page.locator('#exports-filters button[type="submit"]').click();
  const update = await response;
  expect(update.headers()["content-type"]).toContain("text/event-stream");
  expect(new URL(update.url()).searchParams.get("lane")).toBe("exports");
  await expect(page.locator("#exports-queued [data-exports-job]")).toHaveCount(1);
  await expect(page.locator("#exports-queued")).toContainText("Lemon landscape queue 01");
  await expect(page.locator("body")).toHaveAttribute("data-exports-shell", "same");
});

test("queue actions, keyboard navigation, drawer logs, and live status work on seeded jobs", async ({ page }) => {
  const queued = seededIDs("EXPORTS_E2E_QUEUED_IDS");
  const processing = process.env.EXPORTS_E2E_PROCESSING_ID;
  const done = process.env.EXPORTS_E2E_DONE_ID;
  const failed = process.env.EXPORTS_E2E_ERROR_ID;
  test.skip(queued.length < 10 || !processing || !done || !failed, "Run against the isolated seeded exports fixture.");
  await openExports(page);

  const views = page.getByRole("navigation", { name: "Export view" });
  const jsonExportsResponses: string[] = [];
  page.on("response", response => {
    if (response.url().includes("/exports") && response.headers()["content-type"]?.includes("application/json")) jsonExportsResponses.push(response.url());
  });
  await expect(page.locator(`#job-${processing}`)).toBeVisible();
  await expect(page.locator(`#job-${processing} [role=progressbar]`)).toHaveAttribute("aria-valuenow", /\d+/);
  const progress = Number(await page.locator(`#job-${processing} [role=progressbar]`).getAttribute("aria-valuenow"));
  const progressBaseline = progress >= 90 ? 36 : progress;
  await expect.poll(async () => Number(await page.locator(`#job-${processing} [role=progressbar]`).getAttribute("aria-valuenow")), { timeout: 3000 }).toBeGreaterThan(progressBaseline);
  await views.getByRole("link", { name: /History/ }).click();
  const doneCard = page.locator(`#job-${done}`);
  const download = doneCard.locator("a").filter({ hasText: "Download" });
  await expect(download).toBeVisible();
  const downloadResponse = await page.request.get(new URL(await download.getAttribute("href"), page.url()).toString());
  expect(downloadResponse.status()).toBe(200);
  expect(downloadResponse.headers()["content-disposition"]).toMatch(/attachment/i);
  await expect(doneCard.locator("[data-exports-preview], video")).toHaveCount(0);
  await expect(doneCard.locator("a", { hasText: "Open project" })).toBeVisible();
  await expect(doneCard.locator("a", { hasText: "Publish" })).toHaveAttribute("href", /#youtube$/);
  await expect.poll(() => doneCard.evaluate(card => card.getBoundingClientRect().height)).toBeLessThan(280);

  await expect(page.locator(`#job-${failed}`)).toBeVisible();
  await views.getByRole("link", { name: /Queue/ }).click();
  const first = queued[0];
  await page.locator(`#job-${first}`).focus();
  await page.keyboard.press("Enter");
  await expect(page.locator("#exports-drawer")).toContainText(first);
  await expect(page.locator("#exports-drawer")).toContainText("Timeline");
  await expect(page.locator(`#exports-drawer a[href="/exports/job/${first}/log"]`)).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.locator("#exports-drawer")).toBeHidden();

  const beforeSlots = await page.locator("#exports-concurrency-value").innerText();
  await page.locator('#exports-worker button[aria-label="Increase concurrency"]').click();
  await expect.poll(() => page.locator("#exports-concurrency-value").innerText()).not.toBe(beforeSlots);

  const checkbox = page.locator(`#job-${first} [data-exports-select]`);
	const initialPriority = (await page.locator(`#job-${first}`).innerText()).match(/P(\d+)/)?.[1];
	expect(initialPriority).toBeTruthy();
  await checkbox.check();
  await expect(page.locator("#exports-bulk")).toBeVisible();
  await page.keyboard.press("h");
  await expect(page.locator("#exports-toast")).toContainText("Priority updated");
  await page.locator("#exports-toast").getByRole("button", { name: "Undo" }).click();
  await expect(page.locator("#exports-toast")).toBeHidden();
  await expect(page.locator(`#job-${first}`)).toContainText(`P${initialPriority}`);

  const second = queued[1];
  await page.locator(`#job-${second} [data-exports-select]`).check();
  await page.keyboard.press("Alt+ArrowUp");
  await expect(page.locator(`#job-${second}`)).toBeVisible();
  await expect(page.locator("#exports-toast")).toContainText("Queue order updated");

  const third = queued[2];
  const fourth = queued[3];
  const thirdRow = page.locator(`#job-${third}`);
  const fourthRow = page.locator(`#job-${fourth}`);
  await fourthRow.locator("[data-exports-handle]").dragTo(thirdRow);
  await expect(page.locator("#exports-toast")).toContainText("Queue order updated");
  await expect.poll(() => page.locator("#exports-queued [data-exports-job]").evaluateAll((rows, ids) => rows.findIndex(row => row.id === `job-${ids[0]}`) < rows.findIndex(row => row.id === `job-${ids[1]}`), [fourth, third])).toBe(true);
  await page.reload();
  await expect.poll(() => page.locator("#exports-queued [data-exports-job]").evaluateAll((rows, ids) => rows.findIndex(row => row.id === `job-${ids[0]}`) < rows.findIndex(row => row.id === `job-${ids[1]}`), [fourth, third])).toBe(true);

  await thirdRow.focus();
  await page.keyboard.press("j");
  await expect(page.locator(":focus")).toHaveAttribute("data-exports-job", "");
  await page.keyboard.press("Shift+j");
  await page.keyboard.press("Shift+k");
  await page.keyboard.press("Control+a");
  await expect(page.locator("#exports-bulk")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.locator("#exports-bulk [data-text='$exportsSelected.length']")).toBeHidden();

  await page.keyboard.press("g");
  await page.keyboard.press("f");
  await expect(page.locator("#exports-frame-status")).toBeVisible();
  await page.goto("/exports");
  await expect(page.locator(`#job-${queued[4]}`)).toBeVisible();

  await views.getByRole("link", { name: /History/ }).click();
  await page.locator(`#job-${failed} button`).filter({ hasText: "View log" }).click();
  await expect(page.locator("#exports-drawer")).toContainText("Log tail");
  await expect(page.locator("#exports-drawer")).toContainText("Full log");
	await page.keyboard.press("Escape");
  await views.getByRole("link", { name: /Queue/ }).click();
	await page.locator(`#job-${processing}`).focus();
	await page.keyboard.press("Enter");
	const log = page.locator("#drawer-log");
	const initialLog = await log.innerText();
	await expect.poll(() => log.innerText(), { timeout: 4000 }).not.toBe(initialLog);
	await page.keyboard.press("Escape");
	expect(jsonExportsResponses).toEqual([]);

  await page.goto("/exports");
  const queuedTab = page.locator("#exports-count-section-queued");
  const countBefore = Number((await queuedTab.innerText()).match(/\d+/)?.[0]);
  const cancelID = queued[9];
  await page.locator(`#job-${cancelID} [data-exports-select]`).check();
  await page.keyboard.press("x");
  await expect(page.locator(`#job-${cancelID}`)).toHaveCount(0);
  await expect.poll(async () => Number((await queuedTab.innerText()).match(/\d+/)?.[0])).toBe(countBefore - 1);

	await page.evaluate(() => (window as any).RewindExports?.clearSelection());
	await page.locator(`#job-${queued[0]}`).focus();
	for (let i = 0; i < 3; i++) {
		await page.keyboard.press("Space");
		if (i < 2) await page.keyboard.press("j");
	}
	await expect(page.locator("#exports-bulk")).toContainText("3 selected");
	await page.keyboard.press("t");
	await expect.poll(() => page.locator("#exports-queued [data-exports-job]").evaluateAll(rows => rows.slice(0, 3).map(row => row.dataset.jobId))).toEqual(queued.slice(0, 3));
	await page.keyboard.press("x");
	for (const id of queued.slice(0, 3)) await expect(page.locator(`#job-${id}`)).toHaveCount(0);
});

test("worker concurrency uses step controls and precise priority lives in the drawer", async ({ page }) => {
  await openExports(page);
  await expect(page.locator('#exports-worker button[aria-label="Decrease concurrency"]')).toBeVisible();
  await expect(page.locator('#exports-worker button[aria-label="Increase concurrency"]')).toBeVisible();
  await expect(page.locator('#exports-page input[type="number"]')).toHaveCount(0);
  const job = page.locator("#exports-queued [data-exports-job]").first();
  if (await job.count()) {
    await job.focus();
    await page.keyboard.press("Enter");
    await expect(page.locator('#exports-drawer input[type="number"]')).toHaveCount(1);
    await page.locator("#exports-drawer details summary").click();
    await page.locator('#exports-drawer input[type="number"]').fill("420");
    await page.locator('#exports-drawer button').filter({ hasText: "Apply" }).click();
    await expect(page.locator("#exports-toast")).toContainText("Priority updated");
  }
});
