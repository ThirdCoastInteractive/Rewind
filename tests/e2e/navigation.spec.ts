/**
 * Read-only browser smoke tests for the authenticated application shell.
 *
 * These checks deliberately stay on GET routes. They verify that the release
 * can render its primary navigation destinations without touching videos,
 * clips, jobs, or other archive state.
 */
import { test, expect } from "@playwright/test";
import { login } from "./helpers";

const NAVIGATION_ROUTES = [
  "/",
  "/videos",
  "/creators",
  "/follows",
  "/jobs",
  "/exports",
  "/clips",
  "/calendar",
  "/review",
  "/timeline",
  "/agents",
  "/wiki",
  "/investigate",
  "/stitch",
  "/show-notes",
  "/visual",
  "/upload",
  "/settings",
];

test.describe("Authenticated navigation smoke", () => {
  test("account section tabs preserve URL, keyboard access, and browser history", async ({ page }) => {
    await login(page);
    await page.setViewportSize({ width: 375, height: 800 });
    await page.goto("/settings?section=connections", { waitUntil: "domcontentloaded" });
    await expect(page.locator("#settings-connections")).toBeVisible();
    await expect(page.locator("#settings-account")).toBeHidden();
    const tabs = page.getByRole("tablist", { name: "Settings sections" });
    await tabs.getByRole("tab", { name: "Extension", exact: true }).click();
    await expect(page).toHaveURL(/section=extension/);
    await expect(page.locator("#settings-extension")).toBeVisible();
    await expect(page.locator("#settings-connections")).toBeHidden();
    await tabs.getByRole("tab", { name: "Extension", exact: true }).press("ArrowRight");
    await expect(tabs.getByRole("tab", { name: "Fonts", exact: true })).toBeFocused();
    await expect(page.locator("#settings-fonts")).toBeVisible();
    await page.reload();
    await expect(page.locator("#settings-fonts")).toBeVisible();
    await page.goBack();
    await expect(page.locator("#settings-extension")).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  });

  test("single header disclosures stay aligned through partial navigation and history", async ({ page }) => {
    await login(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto("/creators", { waitUntil: "domcontentloaded" });
    const shell = page.locator("#main-nav");
    const area = (name: string) => shell.locator(`summary[data-nav-area="${name}"]`);
    const choose = async (name: string, destination: string) => {
      const summary = area(name);
      await summary.click();
      const group = summary.locator("..");
      await expect(group).toHaveAttribute("open", "");
      await group.getByRole("link", { name: destination, exact: true }).click();
      await expect(group).not.toHaveAttribute("open", "");
    };
    await expect(shell).toHaveCount(1);
    await expect(page.locator("[data-area-navigation], .area-nav")).toHaveCount(0);
    await expect(area("library")).toHaveAttribute("aria-current", "true");
    await expect(shell.getByRole("link", { name: "Creators", exact: true, includeHidden: true })).toHaveAttribute("aria-current", "page");
    const summaryTops = await shell.locator("summary[data-nav-area]").evaluateAll(nodes => nodes.map(node => node.getBoundingClientRect().top));
    expect(Math.max(...summaryTops) - Math.min(...summaryTops), "desktop areas must share one header row").toBeLessThanOrEqual(2);
    await page.evaluate(() => { (window as any).__navigationShellMarker = "preserved"; });
    await choose("research", "Scenes");
    await expect(page).toHaveURL(/\/visual$/);
    await expect(area("research")).toHaveAttribute("aria-current", "true");
    await expect(shell.getByRole("link", { name: "Scenes", exact: true, includeHidden: true })).toHaveAttribute("aria-current", "page");
    await choose("studio", "Clips");
    await expect(page).toHaveURL(/\/clips$/);
    await choose("studio", "Projects");
    await expect(page).toHaveURL(/\/stitch$/);
    await expect(area("studio")).toHaveAttribute("aria-current", "true");
    await choose("activity", "Downloads");
    await expect(page).toHaveURL(/\/jobs$/);
    await expect(shell.getByRole("link", { name: "Downloads", exact: true, includeHidden: true })).toHaveAttribute("aria-current", "page");
    await page.goBack();
    await expect(page).toHaveURL(/\/stitch$/);
    await expect(area("studio")).toHaveAttribute("aria-current", "true");
    await expect(shell.getByRole("link", { name: "Projects", exact: true, includeHidden: true })).toHaveAttribute("aria-current", "page");
    await expect(page.locator("[data-area-navigation], .area-nav")).toHaveCount(0);
    expect(await page.evaluate(() => (window as any).__navigationShellMarker)).toBe("preserved");
  });
  test("primary destinations render without server or page errors", async ({
    page,
  }) => {
    await login(page);
    const pageErrors: Error[] = [];
    page.on("pageerror", (error) => pageErrors.push(error));

    for (const route of NAVIGATION_ROUTES) {
      const response = await page.goto(route, { waitUntil: "domcontentloaded" });
      expect(response, `${route} did not return a document`).not.toBeNull();
      expect(response?.status(), `${route} did not return a successful document`).toBe(200);
      expect(new URL(page.url()).pathname, `${route} redirected unexpectedly`).toBe(route);
      await expect(page.locator("#main-nav"), `${route} missing main navigation`).toBeVisible();
      await expect(page.locator("[data-area-navigation], .area-nav"), `${route} contains a second navigation bar`).toHaveCount(0);
      await expect(page.locator("#page-content"), `${route} missing page content`).toBeVisible();
      // Let deferred module initialization and DataStar boot handlers settle
      // before checking for uncaught browser errors.
      await page.waitForTimeout(250);
    }

    expect(pageErrors, "uncaught browser errors while navigating").toEqual([]);
  });

  test("responsive navigation opens and closes with keyboard controls", async ({ page }) => {
    await login(page);
    await page.setViewportSize({ width: 375, height: 800 });
    await page.goto("/videos", { waitUntil: "domcontentloaded" });

    const toggle = page.locator("[data-nav-toggle]");
    const menu = page.locator("#site-nav-menu");
    await expect(toggle).toBeVisible();
    await expect(menu).toBeHidden();
    await expect(page.getByRole("link", { name: "Upload", exact: true })).toBeVisible();
    const videos = page.getByRole("link", { name: "Library", exact: true });
    const review = page.getByRole("link", { name: "Review", exact: true });
    await expect(videos).toHaveAttribute("aria-current", "page");
    await expect(review).toBeVisible();

    await toggle.click();
    await expect(menu).toBeVisible();
    await expect(toggle).toHaveAttribute("aria-expanded", "true");

    await expect(menu.getByRole("link", { name: "Creators", exact: true })).toBeVisible();
    await expect(menu.locator("details:not([open])")).toHaveCount(0);
    const search = menu.getByRole("searchbox", { name: "Find a page" });
    await search.fill("stitch projects");
    await expect(menu.getByRole("link", { name: "Projects", exact: true })).toBeVisible();
    await search.fill("recordings");
    await expect(menu.getByRole("status")).toContainText("Library");
    await search.clear();
    await page.locator("#main-nav").press("Escape");
    await expect(menu).toBeHidden();
    await expect(toggle).toHaveAttribute("aria-expanded", "false");
    const nav = await page.locator("#main-nav").elementHandle();
    await review.click();
    await expect(page).toHaveURL(/\/review\/?$/);
    await expect(review).toHaveAttribute("aria-current", "page");
    await expect(videos).not.toHaveAttribute("aria-current", "page");
    expect(await page.locator("#main-nav").evaluate((el, before) => el === before, nav)).toBe(true);
  });

  test("desktop area disclosures support native keyboard and outside dismissal", async ({ page }) => {
    await login(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto("/videos", { waitUntil: "domcontentloaded" });
    const library = page.locator('summary[data-nav-area="library"]');
    const group = library.locator("..");
    await library.focus();
    await library.press("Enter");
    await expect(group).toHaveAttribute("open", "");
    await expect(group.getByRole("link", { name: "Creators", exact: true })).toBeVisible();
    await library.press("Escape");
    await expect(group).not.toHaveAttribute("open", "");
    await expect(library).toBeFocused();
    await library.click();
    await page.locator("#page-content").click({ position: { x: 5, y: 5 } });
    await expect(group).not.toHaveAttribute("open", "");
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  });
  test("legacy channels index redirects to creator management", async ({ page }) => {
    await login(page);
    const response = await page.goto("/channels", { waitUntil: "domcontentloaded" });
    expect(response?.status()).toBe(200);
    expect(new URL(page.url()).pathname).toBe("/creators");
    await expect(page.locator("#creator-management")).toBeVisible();
  });

  test("network reaches graph readiness on the disposable fixture", async ({ page }) => {
    test.skip(
      process.env.E2E_NETWORK_SMOKE !== "1",
      "set E2E_NETWORK_SMOKE=1 against the disposable fixture to run the network readiness smoke",
    );

    await login(page);
    const pageErrors: Error[] = [];
    page.on("pageerror", (error) => pageErrors.push(error));
    const response = await page.goto("/network", {
      waitUntil: "domcontentloaded",
      timeout: 15_000,
    });
    expect(response, "/network did not return a document").not.toBeNull();
    expect(response?.status(), "/network did not return a successful document").toBe(200);
    expect(new URL(page.url()).pathname).toBe("/network");
    await expect(page.locator("#network-graph-data")).toBeAttached({ timeout: 5_000 });
    await expect(page.locator("#network-count")).toContainText("creators / channels", {
      timeout: 5_000,
    });
    await expect(page.locator("#main-nav")).toBeVisible();
    await expect(page.locator("#page-content")).toBeVisible();
    expect(pageErrors, "uncaught browser errors on /network").toEqual([]);
  });
});
