import { readFileSync, mkdirSync } from "node:fs";
import { resolve } from "node:path";
import { test, expect } from "@playwright/test";

const fixturePath = process.env.REWIND_UI_COMPONENT_FIXTURE;
const screenshotDir = process.env.REWIND_UI_COMPONENT_OUTPUT || ".codex-tmp/ui-components";

test("shared UI fixture fits at narrow and desktop widths", async ({ page }) => {
  test.skip(!fixturePath, "Set REWIND_UI_COMPONENT_FIXTURE to a rendered Go component fixture.");

  const html = readFileSync(fixturePath!, "utf8");
  const css = readFileSync(resolve("static/dist/main.css"), "utf8");
  const fontAwesome = readFileSync(resolve("static/dist/fontawesome/all.min.css"), "utf8");
  const datastar = readFileSync(resolve("static/dist/datastar.js"), "utf8");
  let buttonRequests = 0;
  let formRequests = 0;
  await page.route("http://rewind.test/", route => route.fulfill({ contentType: "text/html", body: html }));
  await page.route("http://rewind.test/static/dist/main.css", route => route.fulfill({ contentType: "text/css", body: css }));
  await page.route("http://rewind.test/static/dist/fontawesome/all.min.css", route => route.fulfill({ contentType: "text/css", body: fontAwesome }));
  await page.route("http://rewind.test/static/dist/webfonts/**", async route => {
    const filename = new URL(route.request().url()).pathname.split("/").pop()!;
    const font = readFileSync(resolve("static/dist/webfonts", filename));
    await route.fulfill({ contentType: "font/woff2", body: font });
  });
  await page.route("http://rewind.test/static/dist/datastar.js", route => route.fulfill({ contentType: "text/javascript", body: datastar }));
  await page.route("http://rewind.test/save", async route => {
    buttonRequests++;
    await new Promise(resolveRequest => setTimeout(resolveRequest, 800));
    if (buttonRequests === 1) {
      await route.fulfill({ status: 500, contentType: "text/plain", body: "save failed" });
      return;
    }
    await route.fulfill({ contentType: "text/event-stream", body: ": keep-alive\n\n" });
  });
  await page.route("http://rewind.test/form-save", async route => {
    formRequests++;
    await new Promise(resolveRequest => setTimeout(resolveRequest, 800));
    if (formRequests === 1) {
      await route.fulfill({ status: 500, contentType: "text/plain", body: "submit failed" });
      return;
    }
    await route.fulfill({ contentType: "text/event-stream", body: ": keep-alive\n\n" });
  });
  await page.setViewportSize({ width: 360, height: 820 });
  await page.goto("http://rewind.test/");

  await expect(page.getByTestId("queue-state")).toHaveText("Queued");
  await expect(page.getByTestId("availability-state")).toHaveText("File deleted after confirmed upload");
  await expect(page.getByTestId("disabled-action")).toBeDisabled();
  const measureContrast = () => page.evaluate(() => {
    const parse = (value: string) => {
      const numbers = value.match(/[\d.]+/g)?.map(Number) ?? [0, 0, 0];
      return [numbers[0], numbers[1], numbers[2]];
    };
    const mix = (front: number[], back: number[], opacity: number) => front.map((value, index) => value * opacity + back[index] * (1 - opacity));
    const luminance = (color: number[]) => {
      const linear = color.map(value => {
        const channel = value / 255;
        return channel <= 0.04045 ? channel / 12.92 : ((channel + 0.055) / 1.055) ** 2.4;
      });
      return linear[0] * 0.2126 + linear[1] * 0.7152 + linear[2] * 0.0722;
    };
    const contrast = (foreground: number[], background: number[]) => {
      const first = luminance(foreground);
      const second = luminance(background);
      return (Math.max(first, second) + 0.05) / (Math.min(first, second) + 0.05);
    };
    const bodyBackground = parse(getComputedStyle(document.body).backgroundColor);
    const ratioFor = (selector: string) => {
      const element = document.querySelector<HTMLElement>(selector)!;
      const style = getComputedStyle(element);
      let background = parse(style.backgroundColor);
      const backgroundAlpha = style.backgroundColor.startsWith("rgba") ? Number(style.backgroundColor.match(/,\s*([\d.]+)\)$/)?.[1] ?? 0) : 1;
      background = mix(background, bodyBackground, backgroundAlpha);
      const opacity = Number(style.opacity || 1);
      const foreground = mix(parse(style.color), background, opacity);
      return { ratio: contrast(foreground, background), color: style.color, backgroundColor: style.backgroundColor, opacity: style.opacity };
    };
    return {
      background: getComputedStyle(document.body).backgroundColor,
      ink: getComputedStyle(document.documentElement).getPropertyValue("--rw-ink"),
      ghost: ratioFor("[data-testid='pending-action']"),
      disabled: ratioFor("[data-testid='disabled-action']"),
      primary: ratioFor("[data-testid='pending-submit']"),
      iconWidth: getComputedStyle(document.querySelector<HTMLElement>("[data-testid='icon-action']")!).width,
    };
  });
  const darkContrast = await measureContrast();
  expect(darkContrast.ghost.ratio).toBeGreaterThanOrEqual(4.5);
  expect(darkContrast.disabled.ratio).toBeGreaterThanOrEqual(4.5);
  expect(darkContrast.primary.ratio).toBeGreaterThanOrEqual(4.5);
  expect(Number.parseFloat(darkContrast.iconWidth)).toBeLessThanOrEqual(36);
  await expect(page.getByTestId("disabled-link")).toHaveAttribute("aria-disabled", "true");
  await expect(page.getByTestId("disabled-link")).not.toHaveAttribute("href");
  await expect(page.getByTestId("fixture-tabs").getByRole("tab", { name: "Overview" })).toHaveAttribute("aria-selected", "true");
  await page.evaluate(() => { document.documentElement.dataset.colorMode = "light"; });
  await expect.poll(async () => (await measureContrast()).ghost.ratio).toBeGreaterThanOrEqual(4.5);
  const lightContrast = await measureContrast();
  expect(lightContrast.background).not.toBe(darkContrast.background);
  expect(lightContrast.ghost.ratio, JSON.stringify(lightContrast)).toBeGreaterThanOrEqual(4.5);
  expect(lightContrast.disabled.ratio, JSON.stringify(lightContrast.disabled)).toBeGreaterThanOrEqual(4.5);
  expect(lightContrast.primary.ratio, JSON.stringify(lightContrast.primary)).toBeGreaterThanOrEqual(4.5);
  await page.evaluate(() => { document.documentElement.dataset.colorMode = "dark"; });
  await expect(page.getByTestId("queue-progress").getByRole("progressbar")).toHaveAttribute("aria-valuenow", "42");
  await expect(page.getByLabel("Search queue")).toHaveAttribute("aria-describedby", "queue-filter-help");
  await expect(page.getByLabel("Operator note")).toHaveAttribute("aria-invalid", "true");
  await expect(page.getByLabel("Operator note")).toHaveValue("Saved note from the previous draft.");
  await expect(page.getByLabel("Sort queue")).toHaveAttribute("aria-describedby", "queue-sort-help");
  await expect(page.getByLabel("Caption font")).toHaveValue("Removed Family");
  await expect(page.getByLabel("Notify me")).toHaveAttribute("aria-describedby", "queue-notify-help");
  await expect(page.getByTestId("icon-action")).toHaveCSS("min-width", "36px");
  await expect(page.getByTestId("icon-action").locator("i")).toBeVisible();
  await expect(page.locator("[data-testid='tree-child']")).toHaveAttribute("aria-level", "2");
  await page.getByTestId("dialog-open").click();
  await expect(page.getByTestId("job-dialog")).toBeVisible();
  await page.getByTestId("dialog-close").click();

  const pendingAction = page.getByTestId("pending-action");
  const actionPendingLabel = pendingAction.locator('[data-show="$saving"]');
  const actionIdleLabel = pendingAction.locator('[data-show="!$saving"]');
  const searchQueue = page.getByLabel("Search queue");
  await searchQueue.fill("portrait renders");
  await pendingAction.click();
  await expect(actionPendingLabel).toBeVisible();
  await expect(actionIdleLabel).toBeHidden();
  await expect(pendingAction).toBeDisabled();
  await expect(actionPendingLabel).toBeHidden({ timeout: 5_000 });
  await expect(actionIdleLabel).toBeVisible();
  await expect(pendingAction).toBeEnabled();
  expect(buttonRequests).toBe(1);
  await expect(searchQueue).toHaveValue("portrait renders");

  await pendingAction.click();
  await expect(actionPendingLabel).toBeVisible();
  await expect(actionIdleLabel).toBeHidden();
  await expect(pendingAction).toBeDisabled();
  await expect(actionPendingLabel).toBeHidden({ timeout: 5_000 });
  await expect(actionIdleLabel).toBeVisible();
  await expect(pendingAction).toBeEnabled();
  expect(buttonRequests).toBe(2);

  const pendingSubmit = page.getByTestId("pending-submit");
  const submitPendingLabel = pendingSubmit.locator('[data-show="$formSaving"]');
  const submitIdleLabel = pendingSubmit.locator('[data-show="!$formSaving"]');
  const operatorNote = page.getByLabel("Operator note");
  await operatorNote.fill("Keep this note after the request fails.");
  await pendingSubmit.click();
  await expect(submitPendingLabel).toBeVisible();
  await expect(submitIdleLabel).toBeHidden();
  await expect(pendingSubmit).toBeDisabled();
  await expect(submitPendingLabel).toBeHidden({ timeout: 5_000 });
  await expect(submitIdleLabel).toBeVisible();
  await expect(pendingSubmit).toBeEnabled();
  expect(formRequests).toBe(1);
  await expect(operatorNote).toHaveValue("Keep this note after the request fails.");

  await pendingSubmit.click();
  await expect(submitPendingLabel).toBeVisible();
  await expect(submitIdleLabel).toBeHidden();
  await expect(pendingSubmit).toBeDisabled();
  await expect(submitPendingLabel).toBeHidden({ timeout: 5_000 });
  await expect(submitIdleLabel).toBeVisible();
  await expect(pendingSubmit).toBeEnabled();
  expect(formRequests).toBe(2);

  const widths = await page.evaluate(() => ({
    viewport: document.documentElement.clientWidth,
    content: document.documentElement.scrollWidth,
  }));
  expect(widths.content).toBeLessThanOrEqual(widths.viewport);
  mkdirSync(screenshotDir, { recursive: true });
  await page.screenshot({ path: resolve(screenshotDir, "ui-components-mobile.png"), fullPage: true });

  await page.setViewportSize({ width: 1440, height: 900 });
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(1440);
  await page.screenshot({ path: resolve(screenshotDir, "ui-components-desktop.png"), fullPage: true });
});

test("exports worker pending state preserves the toggle action payload", async ({ page }) => {
  const exportsFixture = process.env.REWIND_EXPORTS_QUEUE_FIXTURE;
  test.skip(!exportsFixture, "Set REWIND_EXPORTS_QUEUE_FIXTURE to the rendered exports queue page.");

  const html = readFileSync(exportsFixture!, "utf8");
  const css = readFileSync(resolve("static/dist/main.css"), "utf8");
  const main = readFileSync(resolve("static/dist/main.js"), "utf8");
  const datastar = readFileSync(resolve("static/dist/datastar.js"), "utf8");
  const screenshotDir = process.env.REWIND_EXPORTS_QUEUE_OUTPUT || ".codex-tmp/exports-queue";
  const requests: Array<Record<string, unknown>> = [];
  await page.route("http://rewind.test/**", async route => {
    const url = new URL(route.request().url());
    if (url.pathname === "/") return route.fulfill({ contentType: "text/html", body: html });
    if (url.pathname.endsWith("/main.css")) return route.fulfill({ contentType: "text/css", body: css });
    if (url.pathname.endsWith("/main.js")) return route.fulfill({ contentType: "text/javascript", body: main });
    if (url.pathname.endsWith("/datastar.js")) return route.fulfill({ contentType: "text/javascript", body: datastar });
    if (url.pathname === "/exports/worker") {
      const body = route.request().postData() ?? "";
      let parsed: Record<string, unknown> = {};
      try { parsed = JSON.parse(body); } catch { parsed = { raw: body }; }
      requests.push(parsed);
      if (requests.length === 1 || requests.length === 3) {
        await new Promise(resolveRequest => setTimeout(resolveRequest, 300));
        return route.fulfill({ status: 500, contentType: "text/plain", body: "worker update failed" });
      }
      const button = `<button id="exports-worker-toggle" type="button" class="ui-button ui-button-ghost ui-button-sm" data-paused="true" data-indicator:_exports-worker-pending data-attr:disabled="$_exportsWorkerPending" data-on:click="$exportsWorkerAction = 'toggle'; $paused = el.dataset.paused !== 'true'; @post('/exports/worker')">Resume worker</button>`;
      const live = `<div id="exports-worker-status" aria-live="polite" class="text-xs">Worker paused</div>`;
      return route.fulfill({
        contentType: "text/event-stream",
        body: `event: datastar-patch-elements\ndata: selector #exports-worker-toggle\ndata: elements ${button}\n\nevent: datastar-patch-elements\ndata: selector #exports-worker-status\ndata: elements ${live}\n\n`,
      });
    }
    return route.fulfill({ status: 204 });
  });
  await page.setViewportSize({ width: 360, height: 980 });
  await page.goto("http://rewind.test/");
  const toggle = page.locator("#exports-worker-toggle");
  await expect(toggle).toBeVisible();
  await expect(page.locator("#exports-worker-status")).toContainText("Worker running");
  await expect(page.locator("#job-fixture-deleted-upload")).toContainText("Uploaded");
  await expect(page.locator("#job-fixture-deleted-upload")).toContainText("File deleted after upload");
  await expect(page.locator("#job-fixture-ready-two h3")).toHaveText("Completed export with an especially long title that should wrap across a few lines");
  await expect(page.locator("#job-fixture-uploading-missing")).toContainText("Upload in progress");
  await expect(page.locator("#job-fixture-uploading-missing")).toContainText("File unavailable");
  await expect(page.locator("#job-fixture-available-failed-upload")).toContainText("Upload failed");
  await expect(page.locator("#job-fixture-available-failed-upload")).toContainText("File available");
  const mobileWidth = await page.evaluate(() => ({ viewport: document.documentElement.clientWidth, content: document.documentElement.scrollWidth }));
  expect(mobileWidth.content, JSON.stringify(mobileWidth)).toBeLessThanOrEqual(mobileWidth.viewport);
  mkdirSync(screenshotDir, { recursive: true });
  await page.screenshot({ path: resolve(screenshotDir, "exports-queue-mobile.png"), fullPage: true });

  await page.setViewportSize({ width: 1440, height: 1000 });
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(1440);
  await page.screenshot({ path: resolve(screenshotDir, "exports-queue-desktop.png"), fullPage: true });

  await page.evaluate(() => {
    document.documentElement.removeAttribute("data-attr:data-color-mode");
    document.documentElement.setAttribute("data-color-mode", "dark");
  });
  await expect.poll(() => page.evaluate(() => getComputedStyle(document.documentElement).getPropertyValue("--rw-canvas-rgb").trim())).not.toBe("255 255 255");
  await page.screenshot({ path: resolve(screenshotDir, "exports-queue-desktop-dark.png"), fullPage: true });
  await page.setViewportSize({ width: 360, height: 980 });
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(360);
  await page.screenshot({ path: resolve(screenshotDir, "exports-queue-mobile-dark.png"), fullPage: true });

  await toggle.click();
  await expect(toggle).toBeDisabled();
  await expect(toggle).toContainText("Updating…");
  await expect(toggle).toBeEnabled({ timeout: 5_000 });
  await expect(toggle).toHaveAttribute("data-paused", "false");
  await expect(toggle).toContainText("Pause worker");
  await expect(page.locator("#exports-worker-status")).toContainText("Worker running");
  expect(requests[0].exportsWorkerAction).toBe("toggle");
  expect(requests[0].paused).toBe(true);
  expect(requests[0].exportsPaused).toBe(false);

  await toggle.click();
  await expect.poll(() => requests.length).toBe(2);
  await expect(toggle).toHaveAttribute("data-paused", "true");
  await expect(toggle).toContainText("Resume worker");
  await expect(page.locator("#exports-worker-status")).toContainText("Worker paused");
  expect(requests[1].paused).toBe(true);

  await toggle.click();
  await expect(toggle).toBeDisabled();
  await expect(toggle).toBeEnabled({ timeout: 5_000 });
  await expect(toggle).toHaveAttribute("data-paused", "true");
  await expect(toggle).toContainText("Resume worker");
  await expect(page.locator("#exports-worker-status")).toContainText("Worker paused");
  expect(requests[2].exportsWorkerAction).toBe("toggle");
  expect(requests[2].paused).toBe(false);
});
