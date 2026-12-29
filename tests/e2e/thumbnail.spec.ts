import { test, expect, request, type Request } from "@playwright/test";
import { createHmac } from "node:crypto";
import { readFileSync } from "node:fs";

const project = process.env.THUMBNAIL_E2E_PROJECT || "";
const username = process.env.THUMBNAIL_E2E_USERNAME || "thumbnail_e2e";
const password = process.env.THUMBNAIL_E2E_PASSWORD || "thumbnail_e2e_password";

function signedRenderURL(thumbnailID: string, assetURL: string) {
  const fixturePath = process.env.THUMBNAIL_E2E_FIXTURE_JSON;
  if (!fixturePath) throw new Error("THUMBNAIL_E2E_FIXTURE_JSON is required for signed media checks");
  const fixture = JSON.parse(readFileSync(fixturePath, "utf8"));
  const assetID = assetURL.match(/\/renders\/([0-9a-f-]{36})\.jpg/)?.[1];
  if (!assetID) throw new Error(`unexpected immutable render URL ${assetURL}`);
  const path = `/stitch/thumbnails/${thumbnailID}/renders/${assetID}.jpg`;
  const exp = Math.floor(Date.now() / 1000) + 3600;
  const sig = createHmac("sha256", fixture.env.SESSION_SECRET).update(`GET\n${path}\n${exp}`).digest("hex");
  return new URL(`${path}?exp=${exp}&sig=${sig}`, process.env.PLAYWRIGHT_BASE_URL || `http://localhost:${process.env.WEBSERVER_PORT || "9115"}`).toString();
}

async function openEditor(page) {
  if (!project) test.skip(true, "Set THUMBNAIL_E2E_PROJECT to the disposable thumbnail fixture project.");
  const response = await page.goto(`/stitch/projects/${project}/thumbnail`);
  if (response?.status() === 401 || new URL(page.url()).pathname === "/login") {
    await page.goto("/login");
    await page.locator('input[name="username"]').fill(username);
    await page.locator('input[name="password"]').fill(password);
    await page.locator('button[type="submit"]').click();
    await page.goto(`/stitch/projects/${project}/thumbnail`);
  }
  await expect(page.locator("#thumb-editor")).toBeVisible();
}

test("thumbnail editor renders canonical previews and edits through Datastar revisions", async ({ page, context }) => {
  test.skip(!project, "This mutating UI run requires the disposable thumbnail fixture.");
  await page.setViewportSize({ width: 1440, height: 950 });
  await openEditor(page);
  await expect(page.locator("#thumb-presets")).toBeVisible();
  await expect(page.locator("#thumb-style")).toBeVisible();
  await expect(page.locator("#thumb-layers")).toBeVisible();
  await page.screenshot({ path: "test-results/thumbnail-empty-desktop.png", fullPage: true });

  await page.locator("#thumb-presets > summary").click();
  const createResponse = page.waitForResponse(r => r.request().method() === "POST" && r.url().includes(`/stitch/projects/${project}/thumbnails`));
  await page.locator("#thumb-presets button").filter({ hasText: "YouTube" }).click();
  expect((await createResponse).status()).toBe(200);
  await expect.poll(() => page.locator("#thumb-editor").getAttribute("data-thumbnail-id")).toMatch(/[0-9a-f-]{36}/);
  const thumbnailID = await page.locator("#thumb-editor").getAttribute("data-thumbnail-id");
  expect(thumbnailID).toBeTruthy();
  await expect(page.locator("#thumb-preview-row .thumb-preview")).toHaveCount(3);
  await page.locator("#thumb-server-previews > summary").click();
  await expect(page.locator("#thumb-preview-row img[src]")).toHaveCount(0);

  for (const size of ["yt", "long", "short"]) {
    const tile = page.locator(`#thumb-preview-row [data-preview-size="${size}"]`);
    const previewResponse = page.waitForResponse(r => r.url().includes(`/preview.jpg?size=${size}&`));
    await tile.getByRole("button", { name: /Render .* preview/ }).click();
    const response = await previewResponse;
    expect(response.status(), `${size} preview`).toBe(200);
    expect(response.headers()["content-type"]).toContain("image/jpeg");
    const bytes = await response.body();
    expect(bytes.subarray(0, 2)).toEqual(Buffer.from([0xff, 0xd8]));
  }

  const beforeLayers = await page.locator("#thumb-canvas [data-thumb-layer]").count();
  const addText = page.waitForResponse(r => r.request().method() === "POST" && r.url().includes(`/stitch/thumbnails/${thumbnailID}/layers`));
  await page.getByRole("button", { name: "＋ Text" }).click();
  expect((await addText).status()).toBe(200);
  await expect(page.locator("#thumb-canvas [data-thumb-layer]")).toHaveCount(beforeLayers + 1);
  await expect(page.locator("#thumb-preview-row img[src]")).toHaveCount(0);

  const selectionRequests: string[] = [];
  const recordSelectionRequest = (r: Request) => {
    if (new URL(r.url()).pathname === `/stitch/projects/${project}/thumbnail`) selectionRequests.push(r.url());
  };
  page.on("request", recordSelectionRequest);
  const addedLayer = page.locator(`[data-thumb-index="${beforeLayers}"]`);
  await expect(addedLayer).not.toHaveClass(/is-selected/);
  await page.locator(`[data-thumb-select-layer="${beforeLayers}"] .thumb-layer-select`).click();
  await expect(addedLayer).toHaveClass(/is-selected/);
  expect(selectionRequests).toEqual([]);
  page.off("request", recordSelectionRequest);

  const retryRequestsBefore = await page.locator("#thumb-editor").getAttribute("data-rev");
  const retryRequests = await context.newPage();
  await openEditor(retryRequests);
  await expect(retryRequests.locator("#thumb-editor")).toHaveAttribute("data-rev", retryRequestsBefore!);
  const concurrentAdd = retryRequests.waitForResponse(r => r.request().method() === "POST" && r.url().includes(`/stitch/thumbnails/${thumbnailID}/layers`));
  await retryRequests.getByRole("button", { name: "＋ Text" }).click();
  expect((await concurrentAdd).status()).toBe(200);
  await expect.poll(() => retryRequests.locator("#thumb-editor").getAttribute("data-rev")).not.toBe(retryRequestsBefore);

  const layer = page.locator("#thumb-canvas [data-thumb-layer]").last();
  const bounds = await layer.boundingBox();
  expect(bounds).toBeTruthy();
  const staleEdit = page.waitForResponse(r => r.request().method() === "PATCH" && r.url().includes(`/stitch/thumbnails/${thumbnailID}/layers/`));
  await page.mouse.move(bounds!.x + bounds!.width / 2, bounds!.y + bounds!.height / 2);
  await page.mouse.down();
  await page.mouse.move(bounds!.x + bounds!.width / 2 + 24, bounds!.y + bounds!.height / 2 + 12, { steps: 3 });
  await page.mouse.up();
  const conflict = await staleEdit;
  expect(conflict.status()).toBe(409);
  await expect(page.locator("#thumb-errors")).toContainText(/thumbnail.*revision/i, { timeout: 10_000 });
  await expect(page.locator("#thumb-editor")).toHaveAttribute("data-rev", await retryRequests.locator("#thumb-editor").getAttribute("data-rev") || "");
  await retryRequests.close();

  const suggestionResponse = page.waitForResponse(r => r.url().includes("/thumbnail/suggest"));
  await page.getByRole("button", { name: "Suggest frames" }).click();
  const suggested = await suggestionResponse;
  expect([200, 422]).toContain(suggested.status());
  if (suggested.status() === 200) await expect(page.locator("#thumb-suggested .thumb-suggestion").first()).toBeVisible();

  const renderResponse = page.waitForResponse(r => r.request().method() === "POST" && r.url().includes(`/stitch/thumbnails/${thumbnailID}/render`));
  await page.getByRole("button", { name: "Render JPEG" }).click();
  expect((await renderResponse).status()).toBe(200);
  await page.locator("#thumb-assets > summary").click();
  const assetLink = page.locator("#thumb-assets .thumb-asset a[download]").first();
  await expect(assetLink).toBeVisible({ timeout: 10_000 });
  const assetURL = await assetLink.getAttribute("href");
  const download = await page.request.get(new URL(assetURL!, page.url()).toString());
  expect(download.status()).toBe(200);
  expect(download.headers()["content-type"]).toContain("image/jpeg");
  const signedClient = await request.newContext();
  try {
    const signedDownload = await signedClient.get(signedRenderURL(thumbnailID!, assetURL!));
    expect(signedDownload.status()).toBe(200);
    expect(signedDownload.headers()["content-type"]).toContain("image/jpeg");
  } finally {
    await signedClient.dispose();
  }
  await page.screenshot({ path: "test-results/thumbnail-desktop.png", fullPage: true });

  if (await page.locator("#thumb-presets").getAttribute("open") === null) {
    await page.locator("#thumb-presets > summary").click();
  }
  const shortCreate = page.waitForResponse(r => r.request().method() === "POST" && r.url().includes(`/stitch/projects/${project}/thumbnails`));
  await page.locator("#thumb-presets button").filter({ hasText: "Shorts" }).click();
  expect((await shortCreate).status()).toBe(200);
  await expect(page.locator("#thumb-canvas .thumb-safe-zone")).toBeVisible();
  const shortID = await page.locator("#thumb-editor").getAttribute("data-thumbnail-id");
  const addShortText = page.waitForResponse(r => r.request().method() === "POST" && r.url().includes(`/stitch/thumbnails/${shortID}/layers`));
  await page.getByRole("button", { name: "＋ Text" }).click();
  expect((await addShortText).status()).toBe(200);
  const shortText = page.locator('#thumb-canvas [data-thumb-type="text"]').last();
  const shortTextIndex = await shortText.getAttribute("data-thumb-index");
  await page.locator(`[data-thumb-select-layer="${shortTextIndex}"] .thumb-layer-select`).click();
  await page.locator(".thumb-precise > summary").click();
  const shortTextY = page.locator(`[data-precise-index="${shortTextIndex}"]`).getByLabel("y", { exact: true });
  const moveOutsideSafeZone = page.waitForResponse(r => r.request().method() === "PATCH" && r.url().endsWith(`/stitch/thumbnails/${shortID}/layers/${shortTextIndex}`));
  await shortTextY.fill("80");
  await shortTextY.press("Tab");
  expect((await moveOutsideSafeZone).status()).toBe(200);
  await expect(shortText).toHaveAttribute("data-thumb-xy", /,80\.00$/);
  const invalidRender = page.waitForResponse(r => r.request().method() === "POST" && r.url().includes(`/stitch/thumbnails/${shortID}/render`));
  await page.getByRole("button", { name: "Render JPEG" }).click();
  expect((await invalidRender).status()).toBe(422);
  await expect(page.locator("#thumb-errors")).toContainText(/safe.?zone/i, { timeout: 10_000 });
  const repair = page.waitForResponse(r => r.request().method() === "POST" && r.url().includes(`/stitch/thumbnails/${shortID}/safe-zone/repair`));
  await page.getByRole("button", { name: /Repair safe zone/ }).click();
  expect((await repair).status()).toBe(200);
  const validRender = page.waitForResponse(r => r.request().method() === "POST" && r.url().includes(`/stitch/thumbnails/${shortID}/render`));
  await page.getByRole("button", { name: "Render JPEG" }).click();
  expect((await validRender).status()).toBe(200);
  await page.setViewportSize({ width: 390, height: 844 });
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  await page.screenshot({ path: "test-results/thumbnail-mobile.png", fullPage: true });
});
