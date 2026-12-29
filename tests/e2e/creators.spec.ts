/**
 * Creator management browser coverage. The seeded rows are disposable and the
 * suite deliberately refuses to run against the normal local web port.
 */
import { test, expect, type Page } from "@playwright/test";
import { login } from "./helpers";

const IDS = {
  youtube: "10000000-0000-4000-8000-000000000001",
  twitter: "10000000-0000-4000-8000-000000000002",
  rumble: "10000000-0000-4000-8000-000000000003",
  kick: "10000000-0000-4000-8000-000000000004",
  pagingYouTube: "20000000-0000-4000-8000-000000000001",
  pagingRumble: "20000000-0000-4000-8000-000000000002",
};

const FIXTURE_GUARD =
  process.env.E2E_CREATORS_FIXTURE === "1" &&
  process.env.WEBSERVER_PORT === "19115";

test.skip(
  !FIXTURE_GUARD,
  "Creator management E2E requires E2E_CREATORS_FIXTURE=1 and WEBSERVER_PORT=19115.",
);

test.describe.configure({ mode: "serial" });

async function openCreators(page: Page, query = "") {
  await page.goto(query ? `/creators?q=${encodeURIComponent(query)}` : "/creators");
  await expect(page.locator("#creator-management")).toBeVisible();
  await page.getByRole("button", { name: "Manage groups", exact: true }).click();
}

async function search(page: Page, value: string) {
  const input = page.getByRole("searchbox", { name: "Search channels and creators" });
  const settled = page.waitForEvent("requestfinished", (request) =>
    creatorQueryFromIndexURL(request.url()) === value,
  );
  await input.fill(value);
  await settled;
  await expect(input).toHaveValue(value);
  await expect(page.locator("#creator-management-list")).toContainText(value);
}

function creatorQueryFromIndexURL(rawURL: string): string | undefined {
  const url = new URL(rawURL);
  if (url.pathname !== "/api/creators/index") return undefined;
  const signals = url.searchParams.get("datastar");
  if (!signals) return undefined;
  try {
    return JSON.parse(signals).creatorQuery as string | undefined;
  } catch {
    return undefined;
  }
}

function channelCheckbox(page: Page, id: string) {
  return page.locator(`input[data-creator-selection][aria-label^="Select channel "][data-selection-members*="${id}"]`);
}

async function selectChannel(page: Page, id: string) {
  const checkbox = channelCheckbox(page, id);
  await expect(checkbox).toBeVisible();
  if (!(await checkbox.isChecked())) await checkbox.check();
}

async function previewAndSave(page: Page) {
  await ensureCombineOpen(page);
  await page.getByRole("button", { name: "Preview grouping" }).click();
  await expect(page.locator("#creator-management-preview")).toContainText("Review grouping:");
  await page.getByRole("button", { name: "Save grouping" }).click();
  await expect(page.locator("#creator-management-feedback")).toContainText("Grouping saved.");
}

async function ensureCombineOpen(page: Page) {
  if (!(await page.locator("#creator-management-groups").isVisible())) {
    await page.getByRole("button", { name: "Combine selected" }).click();
  }
}

async function groupIDByName(page: Page, name: string): Promise<string> {
  const entry = page.locator('[data-creator-entry]').filter({ has: page.getByRole('link', { name, exact: true }) });
  const href = await entry.getByRole('link', { name, exact: true }).getAttribute('href') || '';
  if (!href) throw new Error(`No creator desk link for ${name}`);
  const match = href.match(/^\/creators\/([0-9a-f-]{36})$/i);
  if (!match) throw new Error(`Unexpected creator desk URL: ${href}`);
  return match[1];
}

test("creator fixture navigation, preserved paging, mobile layout, and legacy routes", async ({ page }) => {
  await login(page);
  await openCreators(page);
  await expect(page.getByRole("heading", { name: "Creators", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Done managing", exact: true }).click();
  await expect(page.getByRole("button", { name: /^Suggestions/ })).toBeHidden();
  await expect(page.getByRole("checkbox", { name: /^Select channel/ }).first()).toBeHidden();
  await expect(page.getByRole("searchbox", { name: "Search channels and creators" })).toBeVisible();

  await search(page, "Paging Fixture");
  await expect(page.locator("#creator-management")).toContainText("54 entries");
  await page.getByRole("combobox", { name: "Filter channel grouping" }).selectOption("standalone");
  await expect(page.locator("#creator-management")).toContainText("Page 1 of 2");
  await page.getByRole("navigation", { name: "Creator pages" }).getByRole("button", { name: "Next" }).click();
  await expect(page.locator("#creator-management")).toContainText("Page 2 of 2");
  await expect(page.locator("#creator-management-list")).toContainText("Paging Fixture 054");
  await expect(page.getByRole("searchbox", { name: "Search channels and creators" })).toHaveValue("Paging Fixture");
  await expect(page.getByRole("combobox", { name: "Filter channel grouping" })).toHaveValue("standalone");

  await page.setViewportSize({ width: 375, height: 812 });
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);

  // Each filter change starts a fresh first page instead of leaving a sparse
  // or empty second page selected from the previous query.
  await search(page, "Other Fixture");
  await expect(page.locator("#creator-management")).toContainText("Page 1 of 1");
  await expect(page).toHaveURL(/page=1/);
  await page.getByRole("combobox", { name: "Sort creators" }).selectOption("storage");
  await expect(page).toHaveURL(/sort=storage/);
  await expect(page.locator("#creator-management")).toContainText("Page 1 of 1");

  const legacy = await page.request.post(`/creators/suggestions/${IDS.youtube}/accept`, { maxRedirects: 0 });
  expect(legacy.status()).toBe(302);
  expect(legacy.headers().location).toBe("/creators");

  await page.goto("/creators/new");
  await expect(page).toHaveURL(/\/creators(?:\?|$)/);
  await page.goto(`/creators/channels/${IDS.youtube}`);
  await expect(page.getByRole("heading", { name: "Fixture Creator", exact: true })).toBeVisible();
});

test("merge exact suggestions directly, combine manually, rename safely, and separate groups", async ({ page, browser }) => {
  await login(page);
  await openCreators(page);

  const candidateKey = `exact:${IDS.youtube},${IDS.twitter}`;
  const candidateMerge = page.locator(`#creator-management-suggestions button[data-candidate-key="${candidateKey}"][data-candidate-name="Fixture Creator"]`);
  await page.getByRole('button', { name: /^Suggestions/ }).click();
  await expect(candidateMerge).toBeVisible();
  await expect(candidateMerge).toContainText("Merge");

  // A stale posted channel snapshot is rejected beside the suggestion and
  // leaves the candidate and channels available for a fresh attempt.
  const candidateStatus = candidateMerge.locator("xpath=..").getByRole("status");
  const expectedSnapshots = await candidateMerge.getAttribute("data-candidate-snapshots");
  expect(expectedSnapshots).toBeTruthy();
  await candidateMerge.evaluate((button) => {
    const snapshots = JSON.parse(button.getAttribute("data-candidate-snapshots") || "[]");
    snapshots[0].UpdatedAt = "stale-version";
    button.setAttribute("data-candidate-snapshots", JSON.stringify(snapshots));
  });
  await candidateMerge.click();
  await expect(candidateStatus).toContainText("changed or is no longer valid");
  await expect(page.getByRole("checkbox", { name: "Select Fixture Creator" })).toHaveCount(0);
  await expect(candidateMerge).toHaveCount(1);

  // Exact suggestions merge directly without opening the manual editor or
  // changing the user's current selection.
  await page.setViewportSize({ width: 375, height: 812 });
  await candidateMerge.evaluate((button, snapshots) => button.setAttribute("data-candidate-snapshots", snapshots || "[]"), expectedSnapshots);
  await candidateMerge.click();
  await expect(page.locator("#creator-management-feedback")).toContainText("Merged into Fixture Creator.");
  await expect(page.locator("#creator-management-suggestion-feedback")).toContainText("Merged into Fixture Creator.");
  await expect(page.locator("#creator-management-toolbar")).toBeHidden();
  await expect(page.locator("#creator-combine-editor")).toBeHidden();
  await expect(page.locator("#creator-management-preview")).toBeEmpty();
  await expect(page.locator(`#creator-management-suggestions button[data-candidate-key="${candidateKey}"]`)).toHaveCount(0);
  await page.setViewportSize({ width: 1280, height: 900 });

  await page.getByRole('button', { name: 'Directory', exact: true }).click();
  const firstGroupID = await groupIDByName(page, "Fixture Creator");
  const firstGroupCheckbox = page.getByRole("checkbox", { name: "Select Fixture Creator" });
  await expect(firstGroupCheckbox).toBeVisible();
  await firstGroupCheckbox.check();
  await expect(firstGroupCheckbox).toBeChecked();
  await page.getByText("Channels (2)", { exact: true }).press('Enter');
  await expect(channelCheckbox(page, IDS.youtube)).toBeChecked();
  await expect(channelCheckbox(page, IDS.twitter)).toBeChecked();
  await firstGroupCheckbox.uncheck();
  await expect(page.locator("#creator-management-toolbar")).toBeHidden();

  // Add a standalone channel to an existing group.
  await firstGroupCheckbox.check();
  await ensureCombineOpen(page);
  await firstGroupCheckbox.uncheck();
  const searchInput = page.getByRole("searchbox", { name: "Search channels and creators" });
  const destinationSelect = page.locator("#creator-management-groups");
  let releaseIndexResponse!: () => void;
  let markIndexRequestHeld!: () => void;
  const indexRequestHeld = new Promise<void>((resolve) => { markIndexRequestHeld = resolve; });
  const indexResponseGate = new Promise<void>((resolve) => { releaseIndexResponse = resolve; });
  const holdOtherFixtureSearch = async (route: import("@playwright/test").Route) => {
    if (creatorQueryFromIndexURL(route.request().url()) === "Other Fixture") {
      markIndexRequestHeld();
      await indexResponseGate;
    }
    await route.continue();
  };
  await page.route("**/api/creators/index**", holdOtherFixtureSearch);
  const settledOtherFixtureSearch = page.waitForEvent("requestfinished", (request) =>
    creatorQueryFromIndexURL(request.url()) === "Other Fixture",
  );
  try {
    await searchInput.fill("Other Fixture");
    await indexRequestHeld;
    await destinationSelect.selectOption(firstGroupID);
    releaseIndexResponse();
    await settledOtherFixtureSearch;
  } finally {
    releaseIndexResponse();
    await page.unroute("**/api/creators/index**", holdOtherFixtureSearch);
  }
  await expect(destinationSelect).toHaveValue(firstGroupID);
  await expect(page.locator("#creator-management-list")).toContainText("Other Fixture");
  await selectChannel(page, IDS.rumble);
  await previewAndSave(page);

  // Build another group from two existing standalone rows.
  await search(page, "Fixture.Creator");
  await selectChannel(page, IDS.kick);
  await search(page, "Paging Fixture 003");
  await selectChannel(page, "20000000-0000-4000-8000-000000000003");
  await ensureCombineOpen(page);
  await page.locator("#creator-management-groups").selectOption("");
  await page.getByLabel("New creator name").fill("Other Identity");
  await previewAndSave(page);
  await search(page, "Other Identity");
  const secondGroupID = await groupIDByName(page, "Other Identity");
  const secondGroup = page.getByRole("checkbox", { name: "Select Other Identity" });
  await expect(secondGroup).toBeVisible();
  await page.getByText("Channels (2)", { exact: true }).click();
  await selectChannel(page, IDS.kick);

  // Move one assigned channel into the first existing creator group.
  await ensureCombineOpen(page);
  await page.locator("#creator-management-groups").selectOption(firstGroupID);
  await previewAndSave(page);
  await expect(page.locator("#creator-management-feedback")).toContainText("Grouping saved.");
  expect(secondGroupID).toMatch(/^[0-9a-f-]{36}$/i);

  // Capture a channel snapshot in one tab, separate it in another, then ensure
  // stale membership changes are rejected instead of overwriting current state.
  await search(page, "Fixture Creator");
  await page.getByText("Channels (4)", { exact: true }).click();
  await selectChannel(page, IDS.kick);
  await page.locator('[data-creator-entry]').filter({ has: page.getByRole('checkbox', { name: 'Select Fixture Creator', exact: true }) }).getByText('Manage', { exact: true }).press('Enter');
  const renameForm = page.locator(`form[data-creator-id="${firstGroupID}"]`);
  const originalUpdatedAt = await renameForm.getAttribute("data-updated-at");
  expect(originalUpdatedAt).toBeTruthy();
  const secondPage = await browser.newPage();
  try {
    await login(secondPage);
    await openCreators(secondPage, "Fixture Creator");
    await secondPage.getByText("Channels (4)", { exact: true }).click();
    await selectChannel(secondPage, IDS.kick);
    await secondPage.getByRole("button", { name: "Separate selected channels" }).click();
    await expect(secondPage.locator("#creator-management-feedback")).toContainText("Selected channels separated.");

    await page.getByRole("button", { name: "Separate selected channels" }).click();
    await expect(page.locator("#creator-management-feedback")).toContainText("out of date or invalid");

    await secondPage.locator('[data-creator-entry]').filter({ has: secondPage.getByRole('checkbox', { name: 'Select Fixture Creator', exact: true }) }).getByText('Manage', { exact: true }).click();
    const freshForm = secondPage.locator(`form[data-creator-id="${firstGroupID}"]`);
    await freshForm.getByRole("textbox", { name: "Rename Fixture Creator" }).fill("Fixture Creator Renamed");
    await freshForm.getByRole("button", { name: "Save name" }).click();
    await expect(secondPage.locator("#creator-management-feedback")).toContainText("Creator renamed.");

    await renameForm.getByRole("textbox", { name: "Rename Fixture Creator" }).fill("Stale Rename Must Fail");
    await renameForm.getByRole("button", { name: "Save name" }).click();
    await expect(page.locator(`#creator-row-status-${firstGroupID}`)).toContainText("out of date or invalid");
  } finally {
    await secondPage.close();
  }

  // Separating some channels keeps the creator and its remaining channel.
  await openCreators(page, "Fixture Creator");
  const renamedGroup = page.getByRole("checkbox", { name: "Select Fixture Creator Renamed" });
  await expect(renamedGroup).toBeVisible();
  await page.getByText("Channels (3)", { exact: true }).click();
  await selectChannel(page, IDS.youtube);
  await selectChannel(page, IDS.twitter);
  await page.getByRole("button", { name: "Separate selected channels" }).click();
  await expect(page.locator("#creator-management-feedback")).toContainText("Selected channels separated.");
  await expect(renamedGroup).toBeVisible();
  await expect(page.locator("[data-creator-entry]").filter({ has: renamedGroup }).getByText("Channels (1)", { exact: true })).toBeVisible();

  // Recombine two rows and exercise the explicit Separate all group control.
  await selectChannel(page, IDS.youtube);
  await selectChannel(page, IDS.twitter);
  await ensureCombineOpen(page);
  await page.locator("#creator-management-groups").selectOption("");
  await page.getByLabel("New creator name").fill("Separate All Fixture");
  await previewAndSave(page);
  const separateAllGroupID = await groupIDByName(page, "Separate All Fixture");
  await page.locator("#creator-management-groups").selectOption(separateAllGroupID);
  await expect(page.locator("#creator-management-groups")).toHaveValue(separateAllGroupID);
  await page.locator('[data-creator-entry]').filter({ has: page.getByRole('checkbox', { name: 'Select Separate All Fixture', exact: true }) }).getByText('Manage', { exact: true }).click();
  await expect(page.getByRole("button", { name: "Separate all", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Separate all", exact: true }).click();
  await expect(page.locator("#creator-management-feedback")).toContainText("Creator dissolved; channels are standalone.");
  await expect(page.getByRole("checkbox", { name: "Select Separate All Fixture" })).toHaveCount(0);
  await expect(page.locator("#creator-management-groups")).toHaveValue("");
  await expect(page.getByLabel("New creator name")).toBeEnabled();
});

test("exact suggestion dismissal survives a reload", async ({ page }) => {
  await login(page);
  await openCreators(page);
  const key = `exact:${IDS.pagingYouTube},${IDS.pagingRumble}`;
  const dismiss = page.locator(`#creator-management-suggestions button[data-candidate-key="${key}"]:not([data-candidate-name])`);
  await page.getByRole('button', { name: /^Suggestions/ }).click();
  await expect(page.locator('#creator-management-suggestions')).not.toContainText('Suggestions load when this tab is opened.');
  if (!(await dismiss.count())) {
    test.skip(true, "The paging fixture candidate was already dismissed in an earlier fixture run.");
  }
  const snapshots = await dismiss.getAttribute('data-candidate-snapshots');
  await dismiss.evaluate(button => {
    const posted = JSON.parse(button.getAttribute('data-candidate-snapshots') || '[]');
    posted[0].UpdatedAt = 'stale-version';
    button.setAttribute('data-candidate-snapshots', JSON.stringify(posted));
  });
  await dismiss.click();
  await expect(page.locator('#creator-management-feedback')).toBeVisible();
  await expect(page.locator('#creator-management-feedback')).toContainText('changed or is no longer valid');
  await dismiss.evaluate((button, value) => button.setAttribute('data-candidate-snapshots', value || '[]'), snapshots);
  await dismiss.click();
  await expect(page.locator('#creator-management-feedback')).toBeVisible();
  await expect(page.locator("#creator-management-feedback")).toContainText("Suggestion dismissed.");
  await page.reload();
  await expect(page.locator("#creator-management")).toBeVisible();
  await expect(page.locator(`[data-candidate-key="${key}"]`)).toHaveCount(0);
});


test('editorial directory columns, contextual selection, tabs, and browser history', async ({ page }) => {
  await login(page);
  await openCreators(page);
  await expect(page.locator('#creator-management-toolbar')).toBeHidden();
  const grid = page.locator('#creator-management-list');
  for (const [width, columns] of [[1440, 3], [960, 2], [375, 1]]) {
    await page.setViewportSize({ width, height: 900 });
    await expect.poll(() => grid.evaluate(el => getComputedStyle(el).gridTemplateColumns.split(' ').length)).toBe(columns);
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  }
  await page.setViewportSize({ width: 1440, height: 900 });
  await search(page, 'Paging Fixture');
  await expect(page).toHaveURL(/q=Paging\+Fixture/);
  await page.getByRole('button', { name: /^Suggestions/ }).click();
  await expect(page).toHaveURL(/tab=suggestions/);
  await expect(grid).toBeHidden();
  await page.reload();
  await expect(grid).toBeHidden();
  await page.getByRole('button', { name: 'Directory', exact: true }).click();
  await expect(grid).toBeVisible();
  await page.goBack();
  await expect(grid).toBeHidden();
  await page.goForward();
  await expect(grid).toBeVisible();
  await expect(page.getByRole('searchbox', { name: 'Search channels and creators' })).toHaveValue('Paging Fixture');
});

test('a delayed earlier search cannot replace newer directory results', async ({ page }) => {
  await login(page);
  await openCreators(page);
  let release!: () => void;
  let held!: () => void;
  const gate = new Promise<void>(resolve => { release = resolve; });
  const started = new Promise<void>(resolve => { held = resolve; });
  await page.route('**/api/creators/index**', async route => {
    if (creatorQueryFromIndexURL(route.request().url()) === 'Paging Fixture') {
      held();
      await gate;
    }
    await route.continue().catch(() => {});
  });
  try {
    await page.getByRole('searchbox', { name: 'Search channels and creators' }).fill('Paging Fixture');
    await started;
    await search(page, 'Other Fixture');
    release();
    await expect(page.locator('#creator-management-list')).toContainText('Other Fixture');
    await expect(page.locator('#creator-management-list')).not.toContainText('Paging Fixture');
    await expect(page).toHaveURL(/q=Other\+Fixture/);
  } finally { release(); }
});

test('search decoding failures stay visible and preserve the last successful directory', async ({ page }) => {
  await login(page);
  await openCreators(page, 'Paging Fixture');
  const before = await page.locator('#creator-management-list').innerText();
  await page.route('**/api/creators/index**', async route => {
    const url = new URL(route.request().url());
    url.searchParams.set('datastar', '{broken');
    await route.continue({ url: url.toString() });
  });
  await page.getByRole('searchbox', { name: 'Search channels and creators' }).fill('Other Fixture');
  const feedback = page.locator('#creator-management-feedback');
  await expect(feedback).toBeVisible();
  await expect(feedback).toContainText('Could not read the submitted creator selection');
  await expect.poll(() => page.locator('#creator-management-list').innerText()).toBe(before);
  await expect.poll(() => new URL(page.url()).searchParams.get('q')).toBe('Paging Fixture');
});

test('tabs and contextual selection work from the keyboard with usable checkbox targets', async ({ page }) => {
  await login(page);
  await openCreators(page, 'Paging Fixture 054');
  const suggestions = page.getByRole('button', { name: /^Suggestions/ });
  await suggestions.focus();
  await page.keyboard.press('Enter');
  await expect(suggestions).toHaveAttribute('aria-current', 'page');
  const directory = page.getByRole('button', { name: 'Directory', exact: true });
  await directory.focus();
  await page.keyboard.press('Enter');
  await expect(directory).toHaveAttribute('aria-current', 'page');
  const checkbox = page.getByRole('checkbox', { name: 'Select channel Paging Fixture 054', exact: true });
  const target = await checkbox.locator('..').boundingBox();
  expect(target?.width).toBeGreaterThanOrEqual(24);
  expect(target?.height).toBeGreaterThanOrEqual(24);
  await checkbox.focus();
  await page.keyboard.press('Space');
  await expect(checkbox).toBeChecked();
  await expect(page.locator('#creator-management-toolbar')).toBeVisible();
  await page.keyboard.press('Space');
  await expect(checkbox).not.toBeChecked();
  await expect(page.locator('#creator-management-toolbar')).toBeHidden();
});

test('a long unbroken identity wraps inside the editorial column on mobile', async ({ page }) => {
  await login(page);
  await openCreators(page, 'Paging Fixture 054');
  await page.setViewportSize({ width: 375, height: 812 });
  const name = page.locator('[data-creator-entry]').first().getByRole('link').first();
  // Presentation stress only: fixture records and snapshots remain unchanged.
  await name.evaluate(el => { el.textContent = 'VeryLongCreatorIdentity'.repeat(12); });
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  expect(await name.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
});

test('empty directory results hide pagination and retain search controls', async ({ page }) => {
  await login(page);
  await openCreators(page, 'NoSuchCreatorFixtureEmpty');
  await expect(page.locator('#creator-management-list')).toContainText('No matching channels or creators.');
  await expect(page.getByRole('navigation', { name: 'Creator pages' })).toBeHidden();
  await expect(page.getByRole('searchbox', { name: 'Search channels and creators' })).toBeVisible();
  await expect(page.locator('.creator-directory-total')).toHaveText('0 entries');
  await expect(page.locator('#creator-management-toolbar')).toBeHidden();
});
