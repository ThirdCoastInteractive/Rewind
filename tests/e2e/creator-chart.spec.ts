import {test,expect} from '@playwright/test';

test.skip(process.env.WEBSERVER_PORT !== '19115', 'Disposable preview fixture only.');

const creator=process.env.E2E_CREATOR_ID||'40000000-0000-4000-8000-000000000001';
test('multichannel Creator filter patches chart/results and totals without replacing workspace or form',async({page})=>{
 await page.goto('/login',{waitUntil:'domcontentloaded'});
 if(new URL(page.url()).pathname==='/login'){
  await page.fill('input[name="username"]','e2e_test');await page.fill('input[name="password"]','e2e_test_password');await page.click('button[type="submit"]');await page.waitForURL(url=>url.pathname!=='/login');
 }
 await page.goto(`/creators/${creator}?tab=search`,{waitUntil:'domcontentloaded'});
 const chips=page.locator('#creator-desk-results a.desk-chip');
 expect(await chips.count()).toBeGreaterThan(1);
 const name=await chips.first().textContent();
 await page.evaluate(()=>{(window as any).__creatorRefs={page:document.querySelector('#page-content'),desk:document.querySelector('.creator-desk'),form:document.querySelector('.creator-search'),heading:document.querySelector('h1')};});
 const response=page.waitForResponse(response=>response.request().headers()['x-rewind-creator-desk']==='true');
 await chips.first().click();
 const stream=await response;
 expect(stream.headers()['content-type']).toContain('text/event-stream');
 const body=await stream.text();
 expect(body).toContain('creator-desk-results');expect(body).toContain('creator-desk-totals');expect(body).not.toContain('id="page-content"');
 await expect(page).toHaveURL(/ch=/);
 const selected=new URL(page.url()).searchParams.get('ch');
 for(const label of ['Search','Duplicates','Ask','Decline'])expect(new URL(await page.locator('#creator-desk-tabs').getByRole('link',{name:label,exact:true}).getAttribute('href'),page.url()).searchParams.get('ch')).toBe(selected);
 const retained=()=>page.evaluate(()=>{const refs=(window as any).__creatorRefs;return refs.page===document.querySelector('#page-content')&&refs.desk===document.querySelector('.creator-desk')&&refs.form===document.querySelector('.creator-search')&&refs.heading===document.querySelector('h1');});
 expect(await retained()).toBe(true);
 await expect(chips.filter({hasText:name!}).first()).toBeFocused();
 await page.goBack();
 await expect(page).toHaveURL(new RegExp(`/creators/${creator}\\?tab=search$`));
 await expect(page.locator('[data-creator-desk-status]')).toHaveText('');
 expect(await retained()).toBe(true);
 const decline=page.waitForResponse(r=>r.request().headers()['x-rewind-creator-desk']==='true');await page.locator('#creator-desk-tabs').getByRole('link',{name:'Decline',exact:true}).click();expect(await (await decline).text()).toContain('creator-desk-panel');await expect(page).toHaveURL(/tab=decline/);
 const declineRoot=page.locator('[data-decline]');await expect(declineRoot).toHaveAttribute('data-decline-ready','1');
 if(await page.locator('[data-decline-format=short]').count()){await page.locator('[data-decline-format=short]').click();await expect(page.locator('[data-decline-format=short]')).toHaveAttribute('aria-pressed','true');}
 expect(await page.evaluate(()=>(window as any).__creatorRefs.page===document.querySelector('#page-content'))).toBe(true);
});


test('Creator search Back restores normalized layers and failed filter retains results',async({page})=>{
 await page.goto('/login');
 if(new URL(page.url()).pathname==='/login'){await page.fill('input[name="username"]','e2e_test');await page.fill('input[name="password"]','e2e_test_password');await page.click('button[type="submit"]');await page.waitForURL(url=>url.pathname!=='/login');}
 const params=new URLSearchParams({tab:'search',lq:'absentfixtureword',ls:'title',lx:'0',lg:'2',format:'video',avail:'public'});
 await page.goto(`/creators/${creator}?${params}`);
 const form=page.locator('.creator-search');
 await form.locator('[name=lq]').fill('otherabsentword');await form.locator('[name=ls]').selectOption('description');await form.locator('[name=lx]').selectOption('1');
 await form.getByRole('button',{name:'Search',exact:true}).click();await expect(page).toHaveURL(/otherabsentword/);
 await page.goBack();await expect(page.locator('[data-creator-desk-status]')).toHaveText('');
 await expect(form.locator('[name=lq]')).toHaveValue('absentfixtureword');await expect(form.locator('[name=ls]')).toHaveValue('title');await expect(form.locator('[name=lx]')).toHaveValue('0');await expect(form.locator('[name=lg]')).toHaveValue('2');
 await expect(form.locator('[name=format][value=video]')).toBeChecked();await expect(form.locator('[name=avail][value=public]')).toBeChecked();
 await form.getByRole('link',{name:'Reset',exact:true}).click();await expect(page.locator('[data-creator-desk-status]')).toHaveText('');
 await expect(form.locator('[name=format]:checked')).toHaveCount(0);await expect(form.locator('[name=avail]:checked')).toHaveCount(0);
 const before=await page.locator('#creator-desk-results').innerHTML();
 await page.route('**/creators/**',route=>route.request().headers()['x-rewind-creator-desk']?route.fulfill({status:503,body:'Unavailable'}):route.continue());
 await page.locator('#creator-desk-results a.desk-chip').first().click();await expect(page.locator('[data-creator-desk-status]')).toContainText('could not update');expect(await page.locator('#creator-desk-results').innerHTML()).toBe(before);
});


test('Creator latest filter wins when an older response is delayed',async({page})=>{
 await page.goto('/login');if(new URL(page.url()).pathname==='/login'){await page.fill('input[name="username"]','e2e_test');await page.fill('input[name="password"]','e2e_test_password');await page.click('button[type="submit"]');await page.waitForURL(url=>url.pathname!=='/login');}
 await page.goto(`/creators/${creator}?tab=search`);
 const cancelled=page.waitForEvent('requestfailed',request=>request.headers()['x-rewind-creator-desk']==='true'&&new URL(request.url()).searchParams.get('lq')==='olderfilter');
 let release;const delayed=new Promise<void>(resolve=>release=resolve);let firstSeen;const first=new Promise<void>(resolve=>firstSeen=resolve);
 await page.route('**/creators/**',async route=>{
  if(route.request().headers()['x-rewind-creator-desk']&&new URL(route.request().url()).searchParams.get('lq')==='olderfilter'){
   const response=await route.fetch();firstSeen();await delayed;try{await route.fulfill({response});}catch{}
  }else await route.continue();
 });
 const form=page.locator('.creator-search');await form.locator('[name=lq]').fill('olderfilter');await form.getByRole('button',{name:'Search',exact:true}).click();await first;
 await form.locator('[name=lq]').fill('latestfilter');await form.getByRole('button',{name:'Search',exact:true}).click();await expect(page).toHaveURL(/latestfilter/);await cancelled;release();await expect(form.locator('[name=lq]')).toHaveValue('latestfilter');await expect(page.locator('[data-creator-desk-status]')).toHaveText('');
});
