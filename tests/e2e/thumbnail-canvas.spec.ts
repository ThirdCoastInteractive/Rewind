import { test, expect } from '@playwright/test';
import path from 'node:path';

const editor = (rev = 1, x = 0) => `
  <div id="thumb-editor" data-thumb-editor data-rev="${rev}" data-thumb-size="yt" data-readonly="false">
    <div id="thumb-canvas" data-thumb-canvas data-rev="${rev}" data-output-width="1280" data-output-height="720" style="position:relative;width:640px;height:360px;overflow:hidden">
      <div data-thumb-layer data-thumb-index="0" data-thumb-type="frame" data-thumb-box="${x},0,640,720" data-thumb-crop="200,100,1200,900" data-thumb-patch-url="/layer/0" style="position:absolute;left:${x / 1280 * 100}%;top:0;width:50%;height:100%">
        <button data-thumb-crop-handle style="position:absolute;left:50%;top:50%;width:28px;height:28px"></button><i data-thumb-handle="se"></i>
      </div>
    </div>
    <div data-thumb-guides><i></i><i></i><span data-snap-label></span></div>
  </div>`;
const textEditor = () => `
  <div id="thumb-editor" data-thumb-editor data-rev="1" data-thumb-size="yt" data-readonly="false">
    <div id="thumb-canvas" data-thumb-canvas data-rev="1" data-output-width="1280" data-output-height="720" style="position:relative;width:640px;height:360px;overflow:hidden">
      <div data-thumb-layer data-thumb-index="0" data-thumb-type="text" data-thumb-box="300,200,300,100" data-thumb-crop="0,0,1920,1080" tabindex="0" style="position:absolute;left:23.4375%;top:27.7778%;width:23.4375%;height:13.8889%">
        <span data-thumb-text data-thumb-words="original" data-font-size="100" style="font-size:5cqw">original</span><i data-thumb-handle="se" style="position:absolute;right:0;bottom:0;width:16px;height:16px"></i>
      </div>
    </div><div data-thumb-guides><i></i><i></i><span data-snap-label></span></div>
  </div>`;

async function loadEditor(page, rev = 1, x = 0) {
  await page.setContent(editor(rev, x));
  await page.evaluate(() => {
    (window as any).__thumbPatches = [];
    document.querySelector('[data-thumb-editor]')!.addEventListener('thumb-patch', (event: Event) => {
      (window as any).__thumbPatches.push((event as CustomEvent).detail);
    });
  });
  await page.addScriptTag({ path: path.resolve('static/js/thumb-canvas.js') });
}

test('canvas drag patches output-pixel boxes and works after a Datastar canvas morph', async ({ page }) => {
  await loadEditor(page);
  let layer = page.locator('[data-thumb-layer]');
  let rect = await layer.boundingBox();
  await page.mouse.move(rect!.x + 50, rect!.y + 50);
  await page.mouse.down(); await page.mouse.move(rect!.x + 100, rect!.y + 50); await page.mouse.up();
  await expect.poll(() => page.evaluate(() => (window as any).__thumbPatches.length)).toBe(1);
  let first = await page.evaluate(() => (window as any).__thumbPatches[0]);
  expect(first.box).toEqual([100, 0, 640, 720]);
  expect(first.rev).toBe(1);

  await page.locator('#thumb-canvas').evaluate((node) => {
    node.outerHTML = `<div id="thumb-canvas" data-thumb-canvas data-rev="2" data-output-width="1280" data-output-height="720" style="position:relative;width:640px;height:360px;overflow:hidden">
      <div data-thumb-layer data-thumb-index="0" data-thumb-type="frame" data-thumb-box="100,0,640,720" data-thumb-crop="200,100,1200,900" data-thumb-patch-url="/layer/0" style="position:absolute;left:7.8125%;top:0;width:50%;height:100%"><button data-thumb-crop-handle style="position:absolute;left:50%;top:50%;width:28px;height:28px"></button><i data-thumb-handle="se"></i></div></div>`;
  });
  layer = page.locator('[data-thumb-layer]'); rect = await layer.boundingBox();
  await page.mouse.move(rect!.x + 80, rect!.y + 50);
  await page.mouse.down(); await page.mouse.move(rect!.x + 105, rect!.y + 50); await page.mouse.up();
  await expect.poll(() => page.evaluate(() => (window as any).__thumbPatches.length)).toBe(2);
  const second = await page.evaluate(() => (window as any).__thumbPatches[1]);
  expect(second.box).toEqual([150, 0, 640, 720]);
  expect(second.rev).toBe(2);
});

test('crop drag edits source-pixel crop bounds and does not move its layer box', async ({ page }) => {
  await loadEditor(page);
  const layer = page.locator('[data-thumb-layer]'), rect = await layer.boundingBox();
  const crop = page.locator('[data-thumb-crop-handle]'); const cropRect = await crop.boundingBox();
  await page.mouse.move(cropRect!.x + 8, cropRect!.y + 8); await page.mouse.down();
  await page.mouse.move(cropRect!.x + 40, cropRect!.y + 8); await page.mouse.up();
  await expect.poll(() => page.evaluate(() => (window as any).__thumbPatches.length)).toBe(1);
  const patch = await page.evaluate(() => (window as any).__thumbPatches[0]);
  expect(patch.crop[0]).toBeLessThan(200);
  expect(patch.crop[2]).toBeLessThan(1200);
  expect(patch.crop[2] - patch.crop[0]).toBe(1000);
  expect(patch.box).toBeUndefined();
  expect(rect).not.toBeNull();
});

test('script re-execution after replacing the editor does not duplicate delegated listeners', async ({ page }) => {
  await loadEditor(page);
  await page.evaluate(() => {
    (window as any).__thumbPatches = [];
    document.addEventListener('thumb-patch', (event: Event) => {
      (window as any).__thumbPatches.push((event as CustomEvent).detail);
    });
  });
  // Replaying a script after an SSE patch should initialize the replacement root once.
  await page.evaluate((html) => { (window as any).__thumbEditorHTML = html; }, editor(2));
  await page.locator('#thumb-editor').evaluate((node) => {
    node.outerHTML = (window as any).__thumbEditorHTML;
  });
  await page.addScriptTag({ path: path.resolve('static/js/thumb-canvas.js') });
  const layer = page.locator('[data-thumb-layer]'), rect = await layer.boundingBox();
  await page.mouse.move(rect!.x + 40, rect!.y + 40); await page.mouse.down();
  await page.mouse.move(rect!.x + 80, rect!.y + 40); await page.mouse.up();
  await expect.poll(() => page.evaluate(() => (window as any).__thumbPatches.length)).toBe(1);
});

test('readonly canvas ignores pointer edits', async ({ page }) => {
  await page.setContent(editor());
  await page.locator('#thumb-editor').evaluate((node) => { node.setAttribute('data-readonly', 'true'); });
  await page.evaluate(() => {
    (window as any).__thumbPatches = [];
    document.querySelector('[data-thumb-editor]')!.addEventListener('thumb-patch', (event: Event) => {
      (window as any).__thumbPatches.push((event as CustomEvent).detail);
    });
  });
  await page.addScriptTag({ path: path.resolve('static/js/thumb-canvas.js') });
  const layer = page.locator('[data-thumb-layer]'), rect = await layer.boundingBox();
  await page.mouse.move(rect!.x + 40, rect!.y + 40); await page.mouse.down();
  await page.mouse.move(rect!.x + 90, rect!.y + 40); await page.mouse.up();
  await page.waitForTimeout(350);
  expect(await page.evaluate(() => (window as any).__thumbPatches)).toEqual([]);
});

test('text Escape cancels edits while Enter commits through the patch event', async ({ page }) => {
  await page.setContent(textEditor());
  await page.evaluate(() => {
    (window as any).__thumbPatches = [];
    document.addEventListener('thumb-patch', (event: Event) => (window as any).__thumbPatches.push((event as CustomEvent).detail));
  });
  await page.addScriptTag({ path: path.resolve('static/js/thumb-canvas.js') });
  const text = page.locator('[data-thumb-text]');
  await text.dispatchEvent('dblclick'); await expect(text).toHaveClass(/is-editing/); await page.keyboard.type(' changed');
  await text.evaluate((node) => node.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })));
  await page.waitForTimeout(350);
  expect(await page.evaluate(() => (window as any).__thumbPatches)).toEqual([]);
  await text.dispatchEvent('dblclick'); await expect(text).toHaveClass(/is-editing/); await page.keyboard.press('Control+A'); await page.keyboard.type('approved text');
  await text.evaluate((node) => node.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })));
  await expect.poll(() => page.evaluate(() => (window as any).__thumbPatches.length)).toBe(1);
  expect((await page.evaluate(() => (window as any).__thumbPatches[0])).words).toEqual([['approved text', null]]);
});

test('text resize sends fitted size and width; Shift+arrow sends a ten-pixel nudge', async ({ page }) => {
  await page.setContent(textEditor());
  await page.evaluate(() => {
    (window as any).__thumbPatches = [];
    document.addEventListener('thumb-patch', (event: Event) => (window as any).__thumbPatches.push((event as CustomEvent).detail));
  });
  await page.addScriptTag({ path: path.resolve('static/js/thumb-canvas.js') });
  const handle = page.locator('[data-thumb-handle="se"]'), rect = await handle.boundingBox();
  await page.mouse.move(rect!.x + 2, rect!.y + 2); await page.mouse.down();
  await page.mouse.move(rect!.x + 22, rect!.y + 22); await page.mouse.up();
  await expect.poll(() => page.evaluate(() => (window as any).__thumbPatches.length)).toBe(1);
  let patch = await page.evaluate(() => (window as any).__thumbPatches[0]);
  expect(patch.size).toBeGreaterThan(100); expect(patch.maxw).toBeGreaterThan(300);
  await page.locator('[data-thumb-layer]').focus(); await page.keyboard.press('Shift+ArrowRight');
  await expect.poll(() => page.evaluate(() => (window as any).__thumbPatches.length)).toBe(2);
  patch = await page.evaluate(() => (window as any).__thumbPatches[1]);
  expect(patch.box[0]).toBe(310);
});

test('canvas snapping reports its actual guide, while Alt disables snapping', async ({ page }) => {
  await loadEditor(page);
  let layer = page.locator('[data-thumb-layer]'), rect = await layer.boundingBox();
  await page.mouse.move(rect!.x + 40, rect!.y + 40); await page.mouse.down();
  await page.mouse.move(rect!.x + 42, rect!.y + 40);
  await expect(page.locator('[data-snap-label]')).toContainText('canvas edge');
  await page.mouse.up();
  await expect.poll(() => page.evaluate(() => (window as any).__thumbPatches.length)).toBe(1);
  layer = page.locator('[data-thumb-layer]'); rect = await layer.boundingBox();
  await page.keyboard.down('Alt'); await page.mouse.move(rect!.x + 40, rect!.y + 40); await page.mouse.down();
  await page.mouse.move(rect!.x + 50, rect!.y + 40); await page.mouse.up(); await page.keyboard.up('Alt');
  await expect.poll(() => page.evaluate(() => (window as any).__thumbPatches.length)).toBe(2);
  await expect(page.locator('[data-snap-label]')).toBeEmpty();
  const patch = await page.evaluate(() => (window as any).__thumbPatches.at(-1));
  expect(patch.box[0]).toBeGreaterThan(0);
});

test('pointer cancellation restores the transient geometry without committing', async ({ page }) => {
  await loadEditor(page);
  const layer = page.locator('[data-thumb-layer]'), rect = await layer.boundingBox();
  const before = await layer.getAttribute('data-thumb-box');
  await page.mouse.move(rect!.x + 40, rect!.y + 40); await page.mouse.down();
  await page.mouse.move(rect!.x + 95, rect!.y + 40);
  await page.locator('[data-thumb-layer]').dispatchEvent('pointercancel', { pointerId: 1 });
  await page.waitForTimeout(350);
  expect(await layer.getAttribute('data-thumb-box')).toBe(before);
  expect(await page.evaluate(() => (window as any).__thumbPatches)).toEqual([]);
});

test('crop pinch zoom commits source coordinates once on pointer release', async ({ page }) => {
  await loadEditor(page);
  const layer = page.locator('[data-thumb-layer]');
  await page.locator('[data-thumb-crop-handle]').evaluate((node) => {
    const layer = node.closest('[data-thumb-layer]') as HTMLElement;
    layer.setPointerCapture = () => {};
    const init = (pointerId: number, clientX: number, pointerType: string) =>
      node.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, pointerId, clientX, clientY: 80, pointerType }));
    init(10, 100, 'touch');
    init(11, 200, 'touch');
    node.dispatchEvent(new PointerEvent('pointermove', { bubbles: true, pointerId: 11, clientX: 300, clientY: 80, pointerType: 'touch' }));
    node.dispatchEvent(new PointerEvent('pointerup', { bubbles: true, pointerId: 10, clientX: 100, clientY: 80, pointerType: 'touch' }));
  });
  await expect.poll(() => page.evaluate(() => (window as any).__thumbPatches.length)).toBe(1);
  const patch = await page.evaluate(() => (window as any).__thumbPatches[0]);
  expect(patch.crop[2] - patch.crop[0]).toBeLessThan(1000);
});

test('a delayed gesture is discarded if an SSE morph advances the revision', async ({ page }) => {
  await loadEditor(page);
  const layer = page.locator('[data-thumb-layer]'), rect = await layer.boundingBox();
  await page.mouse.move(rect!.x + 40, rect!.y + 40); await page.mouse.down();
  await page.mouse.move(rect!.x + 70, rect!.y + 40); await page.mouse.up();
  await page.locator('#thumb-canvas').evaluate((node) => { (node as HTMLElement).dataset.rev = '2'; });
  await page.waitForTimeout(350);
  expect(await page.evaluate(() => (window as any).__thumbPatches)).toEqual([]);
});
