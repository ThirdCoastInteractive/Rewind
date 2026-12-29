import { test, expect } from '@playwright/test';
import { login } from './helpers';
test.skip(process.env.WEBSERVER_PORT !== '19115', 'Disposable preview fixture only.');
test('Clip scopes and pagination preserve toolbar, rows on failure and Back', async ({ page }) => {
  await login(page);
  await page.goto('/clips');
  const toolbar = page.locator('[aria-label="Clip library scope"]');
  await toolbar.evaluate(el => (window as any).__studioToolbar = el);
  const prior = await page.locator('.studio-project-title').allTextContents();
  let fail = true;
  await page.route('**/clips?**', async route => {
    if (new URL(route.request().url()).searchParams.get('results') === '1' && fail) await route.fulfill({status:500,body:'fixture failure'});
    else await route.continue();
  });
  await toolbar.getByRole('link', {name:'Shared library'}).click();
  await expect(page.getByRole('alert')).toBeVisible();
  expect(await page.locator('.studio-project-title').allTextContents()).toEqual(prior);
  fail = false;
  await page.getByRole('button', {name:'Retry',exact:true}).click();
  await expect(page).toHaveURL(/scope=all/);
  expect(await toolbar.evaluate(el => el === (window as any).__studioToolbar)).toBe(true);
  await expect(toolbar.getByRole('link', {name:'Shared library'})).toHaveAttribute('aria-current','page');
  await page.goBack();
  await expect(toolbar.getByRole('link', {name:'Mine',exact:true})).toHaveAttribute('aria-current','page');
  expect(await toolbar.evaluate(el => el === (window as any).__studioToolbar)).toBe(true);
});
test('Exports page changes patch results without replacing the workspace', async ({ page }) => {
  await login(page); await page.goto('/exports?page=2');
  const root = page.locator('#studio-library-load');
  await root.evaluate(el => (window as any).__studioRoot = el);
  await page.getByRole('link', {name:'Previous',exact:true}).click();
  await expect(page).toHaveURL(/page=1/);
  expect(await root.evaluate(el => el === (window as any).__studioRoot)).toBe(true);
  await page.goBack(); await expect(page).toHaveURL(/page=2/);
  expect(await root.evaluate(el => el === (window as any).__studioRoot)).toBe(true);
});

test('Stitch folder changes use scoped POST and retain the library shell', async ({page}) => {
  await login(page); await page.goto('/stitch');
  await expect(page.locator('#stitch-library-results .studio-project-title').first()).toBeVisible();
  const project='54000000-0000-4000-8000-000000000001';
  const select=page.locator('#stitch-folder-'+project+' select');
  await expect(select).toBeVisible();
  const prior=await select.inputValue();
  const root=page.locator('#stitch-library-load');
  await root.evaluate(el=>(window as any).__folderLibrary=el);
  let fail = true;
  await page.route('**/api/stitch/projects/'+project+'/folder', async route => {
    if (fail) await route.fulfill({status:500,body:'fixture folder failure'}); else await route.continue();
  });
  await select.selectOption(prior);
  await expect(page.locator('#stitch-folder-'+project+' [data-studio-action-error]')).toContainText('Could not complete action');
  expect(await root.evaluate(el=>el===(window as any).__folderLibrary)).toBe(true);
  fail = false;
  const response=page.waitForResponse(r=>r.url().endsWith('/api/stitch/projects/'+project+'/folder') && r.request().method()==='POST');
  await select.selectOption(prior);
  expect((await response).headers()['content-type']).toContain('text/event-stream');
  await expect(select).toHaveValue(prior);
  await expect(page.locator('#stitch-folder-'+project+' [data-studio-action-error]')).toBeHidden();
  expect(await root.evaluate(el=>el===(window as any).__folderLibrary)).toBe(true);
});

test('Folder create/delete refreshes only the library', async ({page}) => {
 await login(page);await page.goto('/stitch');
 await expect(page.locator('[data-stitch-library]')).toBeVisible();
 const root=page.locator('#stitch-library-load');await root.evaluate(el=>(window as any).__folderShell=el);
 const name='Scoped folder '+Date.now();
 const drawer=page.locator('.stitch-folder-drawer');
 if(!await drawer.evaluate((el:HTMLDetailsElement)=>el.open)) await drawer.locator(':scope > summary').click();
 await page.locator('.stitch-create-folder > summary').click();
 await page.getByLabel('Folder name',{exact:true}).fill(name);
 await page.getByRole('button',{name:'Create folder',exact:true}).click();
 const remove=page.getByRole('button',{name:'Delete folder '+name,exact:true});await expect(remove).toBeVisible();
 expect(await root.evaluate(el=>el===(window as any).__folderShell)).toBe(true);
 page.on('dialog',dialog=>dialog.accept());await remove.click();await expect(remove).toHaveCount(0);
 expect(await root.evaluate(el=>el===(window as any).__folderShell)).toBe(true);
});
test('New project and shared copies navigate in app after SSE POST', async ({page}) => {
 await login(page);await page.goto('/stitch');
 await expect(page.locator('[data-stitch-library]')).toBeVisible();
 await page.evaluate(()=>(window as any).__actionDocument='retained');
 await page.getByRole('button',{name:'New project',exact:true}).click();
 await expect(page.locator('[data-stitch-workspace]')).toBeVisible();
 expect(await page.evaluate(()=>(window as any).__actionDocument)).toBe('retained');
 for(const action of [
  {path:'/clips?scope=all',url:'/api/clips/58000000-0000-4000-8000-000000000001/copy',destination:'[data-cut-page]'},
  {path:'/stitch?user=all',url:'/api/stitch/projects/58000000-0000-4000-8000-000000000002/copy',destination:'[data-stitch-workspace]'},
  {path:'/stitch/58000000-0000-4000-8000-000000000002',url:'/api/stitch/projects/58000000-0000-4000-8000-000000000002/copy',destination:'[data-stitch-workspace]'}
 ]){
  await page.goto(action.path);
  const form=page.locator('form[action="'+action.url+'"]').first();await expect(form).toBeVisible();
  await page.evaluate(()=>(window as any).__actionDocument='retained');
  const response=page.waitForResponse(r=>r.url().endsWith(action.url)&&r.request().method()==='POST');
  await form.getByRole('button').click();expect((await response).headers()['content-type']).toContain('text/event-stream');
  await expect(page.locator(action.destination)).toBeVisible();
  expect(await page.evaluate(()=>(window as any).__actionDocument)).toBe('retained');
  expect(page.url()).not.toContain('58000000-0000-4000-8000-000000000002');
 }
});
