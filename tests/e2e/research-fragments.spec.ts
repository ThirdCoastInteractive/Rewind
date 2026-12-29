import {test,expect} from '@playwright/test';

test.skip(process.env.WEBSERVER_PORT !== '19115', 'Disposable preview fixture only.');
async function login(page){await page.goto('/login');if(new URL(page.url()).pathname==='/login'){await page.fill('input[name="username"]','e2e_test');await page.fill('input[name="password"]','e2e_test_password');await page.click('button[type="submit"]');await page.waitForURL(url=>url.pathname!=='/login');}}
test('Scenes candidate search patches picker while preserving range, section and focus',async({page})=>{
 await login(page);await page.goto('/visual?section=indexing');
 const video=page.locator('#visual-video-picker [name=video_id]');const chosen=await video.locator('option').nth(1).getAttribute('value');expect(chosen).toBeTruthy();await video.selectOption(chosen!);
 await page.locator('[name=start]').fill('12');await page.locator('[name=end]').fill('24');
 await page.evaluate(()=>{(window as any).__refs=[document.querySelector('#page-content'),document.querySelector('.scenes-index-form'),document.querySelector('[name=start]')];});
 const field=page.locator('[name=video_q]');await field.fill('zzzz-no-video-match');
 const response=page.waitForResponse(r=>r.request().headers()['x-rewind-fragment']==='scene-picker');await field.press('Enter');
 const body=await (await response).text();expect(body).toContain('visual-video-picker');expect(body).not.toContain('id="page-content"');await expect(page).toHaveURL(/video_q=zzzz/);
 await expect(page.locator('[name=start]')).toHaveValue('12');await expect(page.locator('[name=end]')).toHaveValue('24');await expect(field).toBeFocused();
 expect(await page.evaluate(()=>{const r=(window as any).__refs;return r[0]===document.querySelector('#page-content')&&r[1]===document.querySelector('.scenes-index-form')&&r[2]===document.querySelector('[name=start]');})).toBe(true);
 await expect(video).toHaveValue(chosen!);await page.goBack();await expect(page.locator('[data-fragment-status="scene-picker"]')).toHaveText('');await expect(page.locator('[name=start]')).toHaveValue('12');await expect(field).toHaveValue('');await expect(video).toHaveValue(chosen!);
});
test('Analyzer index and title search patch local results, return real hits and restore Back',async({page})=>{
 await login(page);await page.goto('/channels/analyze');
 await page.evaluate(()=>{(window as any).__indexPage=document.querySelector('#page-content');});
 const find=page.getByRole('searchbox',{name:'Find a channel'});await find.fill('zzzz-no-channel');await find.press('Enter');await expect(page.locator('#analyzer-index-results')).toContainText('No channels match');expect(await page.evaluate(()=>(window as any).__indexPage===document.querySelector('#page-content'))).toBe(true);await page.goBack();await expect(page.locator('#analyzer-index-results a')).not.toHaveCount(0);await expect(find).toHaveValue('');await expect(page.locator('[data-fragment-status=analyzer-index]')).toHaveText('');
 const fixtureName='Stan Miller';
 await page.goto('/videos/5cd1063e-c78a-5bf6-8a9b-af6352daa169');
 const fixtureTitle=(await page.locator('h1').textContent())!.trim();
 const query=fixtureTitle.match(/[A-Za-z]{3,}/)![0];
 await page.goto('/channels/analyze?name='+encodeURIComponent(fixtureName));await expect(page.locator('.analyzer-search')).toBeVisible();
 await page.evaluate(()=>{(window as any).__analyzerRefs=[document.querySelector('#page-content'),document.querySelector('h1'),document.querySelector('#analyzer-search-form')];});
 const form=page.locator('#analyzer-search-form');await form.locator('[name=scope]').selectOption('title');await form.locator('[name=q]').fill(query);
 const response=page.waitForResponse(r=>r.request().headers()['x-rewind-fragment']==='analyzer-search');await form.getByRole('button',{name:'Search',exact:true}).click();expect(await (await response).text()).not.toContain('id="page-content"');await expect(page).toHaveURL(/scope=title/);
 await expect(page.locator('#analyzer-search-content .entity-card-title').filter({hasText:fixtureTitle}).first()).toBeVisible();
 expect(await page.evaluate(()=>{const r=(window as any).__analyzerRefs;return r[0]===document.querySelector('#page-content')&&r[1]===document.querySelector('h1')&&r[2]===document.querySelector('#analyzer-search-form');})).toBe(true);

 await expect(page.locator('#analyzer-subject-form [name=q]')).toHaveValue(query);await expect(page.locator('#analyzer-ask-form [name=q]')).toHaveValue(query);

 const cancelled=page.waitForEvent('requestfailed',request=>request.headers()['x-rewind-fragment']==='analyzer-search'&&new URL(request.url()).searchParams.get('q')==='old-delayed-filter');
 let release;const delayed=new Promise<void>(resolve=>release=resolve);let seen;const oldSeen=new Promise<void>(resolve=>seen=resolve);
 await page.route('**/channels/analyze?**',async route=>{if(route.request().headers()['x-rewind-fragment']==='analyzer-search'&&new URL(route.request().url()).searchParams.get('q')==='old-delayed-filter'){const response=await route.fetch();seen();await delayed;try{await route.fulfill({response});}catch{}}else await route.continue();});
 await form.locator('[name=q]').fill('old-delayed-filter');await form.getByRole('button',{name:'Search',exact:true}).click();await oldSeen;
 const widening=page.waitForResponse(r=>r.request().headers()['x-rewind-fragment']==='analyzer-subject');await page.locator('#analyzer-subject-form [name=widen]').check();const widened=await widening;expect(new URL(widened.request().url()).searchParams.get('q')).toBe(query);expect(await widened.text()).toContain('analyzer-search-content');await expect(form.locator('[name=q]')).toHaveValue(query);await expect(page).toHaveURL(/widen=1/);await cancelled;release();await expect(page.locator('[data-fragment-status=analyzer-search]')).toHaveText('');await expect(form.locator('[name=q]')).toHaveValue(query);await expect(page.locator('#analyzer-ask-form [name=q]')).toHaveValue(query);
 await form.locator('[name=q]').fill('My');await form.getByRole('button',{name:'Search',exact:true}).click();await expect(page).toHaveURL(/q=My/);await expect(page.locator('#analyzer-search-content .entity-card-title').filter({hasText:'My Dream Power Hammer Restoration! Part 12'})).toBeVisible();
 await page.goBack();await expect(form.locator('[name=q]')).toHaveValue(query);
 await page.goBack();await expect(page.locator('#analyzer-subject-form [name=widen]')).not.toBeChecked();await expect(form.locator('[name=q]')).toHaveValue(query);
 await page.goBack();await expect(form.locator('[name=q]')).toHaveValue('');await expect(form.locator('[name=scope]')).toHaveValue('spoken');
});


test('Scenes indexing validation patches status without replacing selected video or range',async({page})=>{
 await login(page);await page.goto('/visual?section=indexing');
 const form=page.locator('#scenes-index-form');const video=form.locator('[name=video_id]');const chosen=await video.locator('option').nth(1).getAttribute('value');await video.selectOption(chosen!);
 await form.locator('[name=start]').fill('-1');await form.locator('[name=end]').fill('24');await form.evaluate((el:HTMLFormElement)=>{el.noValidate=true;(window as any).__indexForm=el;});
 const response=page.waitForResponse(r=>r.request().headers()['x-rewind-fragment']==='scene-index');await form.getByRole('button',{name:'Queue indexing'}).click();const stream=await response;expect(stream.headers()['content-type']).toContain('text/event-stream');expect(await stream.text()).not.toContain('id="page-content"');await expect(page.locator('#visual-index-status')).not.toHaveText('');
 await expect(form.locator('[name=start]')).toHaveValue('-1');await expect(form.locator('[name=end]')).toHaveValue('24');await expect(video).toHaveValue(chosen!);expect(await form.evaluate(el=>(window as any).__indexForm===el)).toBe(true);
});
