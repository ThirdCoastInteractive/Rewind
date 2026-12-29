import { test, expect } from "@playwright/test";
import path from "node:path";

const commonScript = path.resolve("extensions/extension-common/rewind_common.js");

test("YouTube marks use the native control bar only on playable watch routes", async ({ page }) => {
  await page.route("https://www.youtube.com/**", async (route) => {
    await route.fulfill({
      contentType: "text/html",
      body: `<!doctype html><html><head><title>fixture</title><style>body{margin:0;background:#fff}#movie_player{position:relative;width:640px;height:360px;background:#222}#movie_player video{width:100%;height:100%}.ytp-right-controls{position:absolute;right:0;bottom:0;height:48px;display:flex;align-items:center}.ytp-fullscreen-button{width:48px;height:48px;color:white;background:#333;border:0}</style></head><body>
        <ytd-watch-flexy>
          <div id="player"><div id="movie_player"><video id="main-video"></video><div class="ytp-right-controls"><button class="ytp-fullscreen-button" aria-label="Full screen">□</button></div></div></div>
          <div id="below"><ytd-watch-metadata>Video title and actions</ytd-watch-metadata></div>
        </ytd-watch-flexy>
      </body></html>`
    });
  });
  await page.goto("https://www.youtube.com/watch?v=first");
  const prepareVideo = async (selector: string, time: number) => page.locator(selector).evaluate((node, currentTime) => {
    const video = node as HTMLVideoElement;
    Object.defineProperty(video, "readyState", { configurable: true, value: 4 });
    Object.defineProperty(video, "currentSrc", { configurable: true, value: "blob:https://www.youtube.com/fixture" });
    Object.defineProperty(video, "duration", { configurable: true, value: 120 });
    Object.defineProperty(video, "currentTime", { configurable: true, value: currentTime });
  }, time);
  await prepareVideo("#main-video", 30);
  await page.addScriptTag({ path: commonScript });
  await page.evaluate(() => (window as any).RewindCommon.mountMarkBar());

  const markHost = page.locator("[data-rewind-marks]");
  await expect(markHost).toHaveCount(1);
  expect(await markHost.evaluate((host) => host.parentElement?.className)).toBe("ytp-right-controls");
  expect(await markHost.evaluate((host) => host.nextElementSibling?.className)).toBe("ytp-fullscreen-button");
  expect(await markHost.evaluate((host) => getComputedStyle(host).position)).toBe("relative");
  await expect(markHost.locator("summary")).toHaveAttribute("aria-label", "Rewind clips and archive");
  expect(await markHost.locator("details").evaluate((details) => (details as HTMLDetailsElement).open)).toBe(false);

  await page.locator("#movie_player").evaluate((player) => player.classList.add("ad-showing"));
  // Collapsed details intentionally hide descendants from the accessibility tree.
  await expect(markHost.locator("button").first()).toBeDisabled();
  await page.locator("#movie_player").evaluate((player) => player.classList.remove("ad-showing"));
  await expect(markHost.locator("button").first()).toBeEnabled();

  await markHost.locator("summary").click();
  await expect(markHost.getByRole("button", { name: "Mark start" })).toBeInViewport();
  await page.screenshot({ path: "test-results/rewind-marks-toolbar.png" });
  await markHost.getByRole("button", { name: "Mark start" }).click();
  await expect(markHost.locator(".note")).toHaveText("Start marked at 0:30");
  await expect(markHost.getByRole("button", { name: "Save clip" })).toBeFocused();
  await expect(markHost.getByRole("button")).toHaveCount(3);
  await markHost.getByRole("button", { name: "Clear mark" }).click();
  await expect(markHost.getByRole("button", { name: "Clip last 30s" })).toBeVisible();
  await page.evaluate(() => {
    const w = window as any;
    w.savedClips = [];
    w.browser = { storage: {}, runtime: { sendMessage: async ({type, body}: any) => {
      if (type === "marks:post") {
        w.savedClips.push([body.start_seconds, body.end_seconds]);
        return {ok: true, data: {status: "clip", ...body}};
      }
      return {ok: true};
    } } };
  });
  await prepareVideo("#main-video", 0);
  await markHost.getByRole("button", { name: "Mark start" }).click();
  await markHost.getByRole("button", { name: "Save clip" }).click();
  await expect(markHost.locator(".note")).toContainText("Move to a different time");
  await prepareVideo("#main-video", 42);
  await markHost.getByRole("button", { name: "Save clip" }).click();
  await expect(markHost.locator(".note")).toHaveText("Clip saved 0:00–0:42");
  await markHost.getByRole("button", { name: "Clip last 30s" }).click();
  await expect(markHost.locator(".note")).toHaveText("Clip saved 0:12–0:42");
  expect(await page.evaluate(() => (window as any).savedClips)).toEqual([[0, 42], [12, 42]]);

  await page.evaluate(() => {
    history.pushState({}, "", "/feed/subscriptions");
    document.dispatchEvent(new Event("yt-navigate-finish"));
  });
  await expect(markHost).toHaveCount(0);
  await page.locator("body").evaluate((body) => {
    const preview = document.createElement("video");
    preview.id = "feed-preview";
    body.appendChild(preview);
  });
  await expect(page.locator("[data-rewind-marks]")).toHaveCount(0);

  await page.evaluate(() => {
    const player = document.querySelector("#movie_player");
    player?.replaceChildren();
    const video = document.createElement("video");
    video.id = "main-video-next";
    player?.appendChild(video);
    const controls = document.createElement("div");
    controls.className = "ytp-right-controls";
    const fullscreen = document.createElement("button");
    fullscreen.className = "ytp-fullscreen-button";
    controls.appendChild(fullscreen);
    player?.appendChild(controls);
    history.pushState({}, "", "/watch?v=second");
    document.dispatchEvent(new Event("yt-navigate-finish"));
  });
  await prepareVideo("#main-video-next", 52);
  await page.evaluate(() => document.dispatchEvent(new Event("yt-navigate-finish")));
  await expect(page.locator("[data-rewind-marks]")).toHaveCount(1);
  await page.evaluate(() => (window as any).RewindCommon.mountMarkBar());
  await expect(page.locator("[data-rewind-marks]")).toHaveCount(1);
  const nextHost = page.locator("[data-rewind-marks]");
  expect(await nextHost.locator("details").evaluate((details) => (details as HTMLDetailsElement).open)).toBe(false);
  await nextHost.locator("summary").click();
  await nextHost.getByRole("button", { name: "Mark start" }).click();
  await expect(nextHost.locator(".note")).toHaveText("Start marked at 0:52");
  await page.evaluate(() => window.dispatchEvent(new Event("pagehide")));
  await expect(page.locator("[data-rewind-marks]")).toHaveCount(0);
  await page.evaluate(() => window.dispatchEvent(new Event("pageshow")));
  await expect(page.locator("[data-rewind-marks]")).toHaveCount(1);
  await page.evaluate(() => (window as any).__rewindMarkBarController?.destroy());
});

test("late YouTube metadata and replacement player remain observed", async ({ page }) => {
  await page.route("https://www.youtube.com/**", async (route) => route.fulfill({
    contentType: "text/html",
    body: `<!doctype html><html><head><style>#movie_player{position:relative;width:640px;height:360px;background:#222}.ytp-right-controls{position:absolute;right:0;bottom:0;height:48px;display:flex;align-items:center}.ytp-fullscreen-button{width:48px;height:48px}</style></head><body><ytd-page-manager><ytd-watch-flexy>
      <div id="player"><div id="movie_player"><video id="first"></video></div></div>
    </ytd-watch-flexy></ytd-page-manager></body></html>`
  }));
  await page.goto("https://www.youtube.com/watch?v=late-anchor");
  await page.locator("#first").evaluate((node) => {
    const video = node as HTMLVideoElement;
    Object.defineProperty(video, "readyState", { configurable: true, value: 4 });
    Object.defineProperty(video, "currentSrc", { configurable: true, value: "blob:https://www.youtube.com/fixture" });
    Object.defineProperty(video, "duration", { configurable: true, value: 120 });
    Object.defineProperty(video, "currentTime", { configurable: true, value: 12 });
  });
  await page.addScriptTag({ path: commonScript });
  await page.evaluate(() => (window as any).RewindCommon.mountMarkBar());
  await expect(page.locator("[data-rewind-marks]")).toHaveCount(0);
  await page.locator("#movie_player").evaluate((player) => {
    const controls = document.createElement("div");
    controls.className = "ytp-right-controls";
    const fullscreen = document.createElement("button");
    fullscreen.className = "ytp-fullscreen-button";
    controls.appendChild(fullscreen);
    player.appendChild(controls);
  });
  await page.locator("ytd-watch-flexy").evaluate((shell) => {
    const below = document.createElement("div");
    below.id = "below";
    below.innerHTML = "<ytd-watch-metadata>late metadata</ytd-watch-metadata>";
    shell.appendChild(below);
  });
  await expect(page.locator("[data-rewind-marks]")).toHaveCount(1);
  expect(await page.locator("[data-rewind-marks]").evaluate((host) => host.parentElement?.className)).toBe("ytp-right-controls");

  await page.locator("ytd-page-manager").evaluate((manager) => {
    manager.querySelector("#player")?.remove();
    const player = document.createElement("div");
    player.id = "player";
    player.innerHTML = '<div id="movie_player"><video id="replacement"></video><div class="ytp-right-controls"><button class="ytp-fullscreen-button"></button></div></div>';
    manager.querySelector("ytd-watch-flexy")?.prepend(player);
  });
  await page.locator("#replacement").evaluate((node) => {
    const video = node as HTMLVideoElement;
    Object.defineProperty(video, "readyState", { configurable: true, value: 4 });
    Object.defineProperty(video, "currentSrc", { configurable: true, value: "blob:https://www.youtube.com/fixture" });
    Object.defineProperty(video, "duration", { configurable: true, value: 120 });
    Object.defineProperty(video, "currentTime", { configurable: true, value: 47 });
  });
  await page.evaluate(() => document.dispatchEvent(new Event("canplay", { bubbles: true })));
  await expect(page.locator("[data-rewind-marks]")).toHaveCount(1);
  const host = page.locator("[data-rewind-marks]");
  await host.locator("summary").click();
  await host.getByRole("button", { name: "Mark start" }).click();
  await expect(host.locator(".note")).toHaveText("Start marked at 0:47");
  await page.evaluate(() => (window as any).__rewindMarkBarController?.destroy());
});

test("Kick channel SPA transitions tear down and remount without YouTube events", async ({ page }) => {
  await page.route("https://kick.com/**", async (route) => route.fulfill({
    contentType: "text/html",
    body: `<!doctype html><html><body><main id="app"><div class="video-player"><video id="kick-video"></video></div><div id="actions">Channel actions</div></main></body></html>`
  }));
  await page.goto("https://kick.com/example-channel");
  const prepareVideo = async (selector: string, time: number) => page.locator(selector).evaluate((node, currentTime) => {
    const video = node as HTMLVideoElement;
    Object.defineProperty(video, "readyState", { configurable: true, value: 4 });
    Object.defineProperty(video, "currentSrc", { configurable: true, value: "blob:https://kick.com/fixture" });
    Object.defineProperty(video, "duration", { configurable: true, value: 120 });
    Object.defineProperty(video, "currentTime", { configurable: true, value: currentTime });
  }, time);
  await prepareVideo("#kick-video", 10);
  await page.addScriptTag({ path: commonScript });
  await page.evaluate(() => (window as any).RewindCommon.mountMarkBar());
  await expect(page.locator("[data-rewind-marks]")).toHaveCount(1);

  await page.evaluate(() => {
    history.pushState({}, "", "/categories");
    document.querySelector("#app")!.innerHTML = "<div class='category-preview'><video></video></div>";
  });
  await expect(page.locator("[data-rewind-marks]")).toHaveCount(0);
  await page.evaluate(() => {
    history.pushState({}, "", "/second-channel");
    document.querySelector("#app")!.innerHTML = '<div class="video-player"><video id="kick-video-next"></video></div><div id="actions">Second channel actions</div>';
  });
  await prepareVideo("#kick-video-next", 29);
  await expect(page.locator("[data-rewind-marks]")).toHaveCount(1);
  expect(await page.locator("[data-rewind-marks]").evaluate((host) => host.parentElement?.id)).toBe("app");
  await page.evaluate(() => (window as any).__rewindMarkBarController?.destroy());
});
