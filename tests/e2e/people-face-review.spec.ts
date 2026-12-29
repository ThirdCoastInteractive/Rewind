import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { test, expect } from "@playwright/test";

const fixturePath = process.env.PEOPLE_FACE_REVIEW_FIXTURE;
const readonlyFace = "00000000-0000-0000-0000-000000000201";
const writableFace = "00000000-0000-0000-0000-000000000202";

function patch(selector: string, html: string) {
  return `event: datastar-patch-elements\ndata: selector ${selector}\ndata: elements ${html}\n\n`;
}

async function minimumPeopleTextContrast(page: import("@playwright/test").Page) {
  return page.evaluate(() => {
    const colorParts = (value: string) => (value.match(/[\d.]+/g) ?? []).map(Number);
    const luminance = (rgb: number[]) => {
      const channels = rgb.slice(0, 3).map(value => {
        const s = value / 255;
        return s <= 0.04045 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
      });
      return channels[0] * 0.2126 + channels[1] * 0.7152 + channels[2] * 0.0722;
    };
    const contrast = (a: number[], b: number[]) => {
      const l1 = luminance(a), l2 = luminance(b);
      return (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
    };
    const samples = [...document.querySelectorAll<HTMLElement>(".people-muted,.people-small")].filter(el => el.getClientRects().length > 0);
    return Math.min(...samples.map(el => {
      const foreground = colorParts(getComputedStyle(el).color);
      let background: number[] = [0, 0, 0];
      for (let node: HTMLElement | null = el; node; node = node.parentElement) {
        const candidate = colorParts(getComputedStyle(node).backgroundColor);
        if (candidate.length >= 3 && (candidate.length < 4 || candidate[3] >= 0.99)) {
          background = candidate;
          break;
        }
      }
      const alpha = foreground.length >= 4 ? foreground[3] : 1;
      const composite = foreground.slice(0, 3).map((channel, index) => channel * alpha + background[index] * (1 - alpha));
      return contrast(composite, background);
    }));
  });
}

function failedPreview(faceID: string) {
  return `<div id="face-preview-${faceID}"><p role="alert" class="people-small">Could not load this frame. You can try again.</p><form id="face-preview-load-${faceID}" method="POST" action="/api/faces/${faceID}/preview" data-indicator:face-previewing data-attr:aria-busy="$facePreviewing" data-on:submit__prevent="@post(el.action, {contentType:'form',filterSignals:{include:/^$/},retry:'never'})"><button type="submit" class="ui-button ui-button-ghost ui-button-sm" data-indicator:face-previewing><span data-show="$facePreviewing" style="display:none">Loading preview…</span><span data-show="!$facePreviewing">Load face preview</span></button></form><p class="people-small">Loads one frame only when requested. The saved detection box is checked against the current video before it is shown.</p></div>`;
}

test("people face review uses the rendered page, labels assignments, and loads previews only on request", async ({ page }, testInfo) => {
  test.skip(!fixturePath, "Render the PeopleHubPage fixture to PEOPLE_FACE_REVIEW_FIXTURE first.");
  const html = readFileSync(fixturePath!, "utf8");
  const css = readFileSync(resolve("static/dist/main.css"), "utf8");
  const fontAwesome = readFileSync(resolve("static/dist/fontawesome/all.min.css"), "utf8");
  const datastar = readFileSync(resolve("static/dist/datastar.js"), "utf8");
  const mainJS = readFileSync(resolve("static/dist/main.js"), "utf8");
  let previewRequests = 0;
  let optionQueries = 0;
  let assignments = 0;
  const browserErrors: string[] = [];
  page.on("pageerror", error => browserErrors.push(error.message));
  page.on("console", message => {
    if (message.type() === "error") browserErrors.push(message.text());
  });
  await page.route("http://rewind.test/", route => route.fulfill({ contentType: "text/html", body: html }));
  await page.route("http://rewind.test/static/dist/main.css", route => route.fulfill({ contentType: "text/css", body: css }));
  await page.route("http://rewind.test/static/dist/fontawesome/all.min.css", route => route.fulfill({ contentType: "text/css", body: fontAwesome }));
  await page.route("http://rewind.test/static/dist/datastar.js", route => route.fulfill({ contentType: "text/javascript", body: datastar }));
  await page.route("http://rewind.test/static/dist/main.js", route => route.fulfill({ contentType: "text/javascript", body: mainJS }));
  await page.route("http://rewind.test/api/faces/*/preview", route => route.fulfill({ contentType: "image/svg+xml", body: '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 96 96"><rect width="96" height="96" fill="#243449"/><circle cx="48" cy="38" r="23" fill="#d8a58b"/><path d="M13 96c4-24 18-35 35-35s31 11 35 35" fill="#64748b"/></svg>' }));
  await page.route("http://rewind.test/crop.jpg", route => route.fulfill({ contentType: "image/svg+xml", body: '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 96 96"><rect width="96" height="96" fill="#243449"/><circle cx="48" cy="38" r="23" fill="#d8a58b"/><path d="M13 96c4-24 18-35 35-35s31 11 35 35" fill="#64748b"/></svg>' }));
  await page.route("http://rewind.test/static/dist/webfonts/**", async route => {
    const filename = new URL(route.request().url()).pathname.split("/").pop()!;
    await route.fulfill({ contentType: "font/woff2", body: readFileSync(resolve("static/dist/webfonts", filename)) });
  });
  await page.route(`http://rewind.test/api/faces/${writableFace}/preview`, async route => {
    previewRequests++;
    if (previewRequests === 1) {
      await new Promise(resolveRequest => setTimeout(resolveRequest, 500));
      await route.fulfill({ status: 200, contentType: "text/event-stream", body: patch(`#face-preview-${writableFace}`, failedPreview(writableFace)) });
      return;
    }
    await route.fulfill({ status: 200, contentType: "text/event-stream", body: patch(`#face-preview-${writableFace}`, `<div id="face-preview-${writableFace}"><img src="/crop.jpg" alt="Detected face crop near 0:38"><p role="status">Preview loaded from the current video.</p></div>`) });
  });
  await page.route("http://rewind.test/people/face-options?**", async route => {
    optionQueries++;
    const faceID = new URL(route.request().url()).searchParams.get("face_id");
    const picker = `<div id="face-person-options-${faceID}"><label for="face-person-${faceID}">Assign to</label><select id="face-person-${faceID}" name="person_id"><option value="">Choose a named person</option><option value="other-person">Other named person</option></select></div>`;
    await route.fulfill({ status: 200, contentType: "text/event-stream", body: patch(`#face-person-options-${faceID}`, picker) });
  });
  await page.route(`http://rewind.test/api/faces/${writableFace}`, async route => {
    assignments++;
    await route.fulfill({ status: 200, contentType: "text/event-stream", body: patch(`#face-card-${writableFace}`, `<article id="face-card-${writableFace}" class="people-face-card" role="status">Face assigned to Other named person and removed from the unassigned list.</article>`) });
  });

  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto("http://rewind.test/");
  await expect(page.getByRole("heading", { name: "Unassigned face detections" })).toBeVisible();
  await expect(page.getByRole("heading", { name: "Known people", exact: true })).toBeVisible();
  await expect(page.getByRole("link", { name: "Known directory person", exact: true })).toBeVisible();
  await expect(page.getByRole("link", { name: "Review linked faces", exact: true })).toHaveAttribute("href", "/people?face_person=00000000-0000-0000-0000-000000000101&faces_page=1#face-review-title");
  await expect(page.locator(`#face-card-${readonlyFace}`)).toContainText("View only");
  await expect(page.locator(`#face-assign-${readonlyFace}`)).toHaveCount(0);
  await expect(page.locator(`#face-preview-${writableFace} img`)).toHaveCount(0);
  expect(previewRequests).toBe(0);
  await page.emulateMedia({ colorScheme: "light" });
  const lightContrast = await minimumPeopleTextContrast(page);
  expect(lightContrast, `light theme help text contrast ${lightContrast}`).toBeGreaterThanOrEqual(4.5);
  await page.screenshot({ path: testInfo.outputPath("people-face-review-light.png"), fullPage: true });
  await page.emulateMedia({ colorScheme: "dark" });
  const darkContrast = await minimumPeopleTextContrast(page);
  expect(darkContrast, `dark theme help text contrast ${darkContrast}`).toBeGreaterThanOrEqual(4.5);
  await page.screenshot({ path: testInfo.outputPath("people-face-review-dark.png"), fullPage: true });

  const previewButton = page.locator(`#face-preview-load-${writableFace} button`);
  await previewButton.click();
  await expect(page.getByRole("button", { name: "Loading preview…" })).toBeVisible();
  await expect(page.getByRole("alert")).toContainText("Could not load this frame");
  await page.locator(`#face-preview-load-${writableFace} button`).click();
  await expect(page.locator(`#face-preview-${writableFace} img`)).toBeVisible();
  await expect(page.locator(`#face-preview-${writableFace}`)).toContainText("Preview loaded from the current video.");
  expect(previewRequests).toBe(2);

  await page.locator(`#face-person-search-${writableFace}`).fill("Other");
  await expect.poll(() => optionQueries).toBe(1);
  await expect(page.locator(`#face-person-${writableFace} option[value="other-person"]`)).toHaveText("Other named person");
  await page.locator(`#face-person-${writableFace}`).selectOption("other-person");
  await page.locator(`#face-assign-${writableFace} button[type="submit"]`).click();
  await expect(page.locator(`#face-card-${writableFace}`)).toContainText("Face assigned to Other named person");
  expect(assignments).toBe(1);

  await page.setViewportSize({ width: 375, height: 812 });
  await expect(page.getByRole("navigation", { name: "People sections" }).getByRole("link", { name: "Known people" })).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThan(4);
  await page.screenshot({ path: testInfo.outputPath("people-face-review-mobile.png"), fullPage: true });
  expect(browserErrors, browserErrors.join("\n")).toEqual([]);
});
