import {test,expect} from '@playwright/test';
// Read-only fixture checks: only login and GET routes; visual search is intercepted.
async function signIn(page:any){await page.goto('/login');if(new URL(page.url()).pathname==='/login'){await page.locator('[name=username]').fill('e2e_test');await page.locator('[name=password]').fill('e2e_test_password');await page.locator('button[type=submit]').click();await page.waitForURL(url=>url.pathname!=='/login');}}
test('Scenes query history restores rendered search and preserves section history',async({page})=>{
 await signIn(page);
 await page.route('**/api/visual/search?**',async route=>{
  const q=new URL(route.request().url()).searchParams.get('q');
  await route.fulfill({status:200,contentType:'text/event-stream',body:`event: datastar-patch-elements\ndata: elements <div id="visual-results">Result ${q}</div>\n\nevent: datastar-patch-signals\ndata: signals {"visualBusy":false}\n\n`});
 });
 await page.goto('/visual');
 const input=page.getByRole('textbox',{name:'Describe a scene'});
 for(const q of ['first fixture','second fixture']){await input.fill(q);await page.getByRole('button',{name:'Search scenes',exact:true}).click();await expect(page.locator('#visual-results')).toHaveText(`Result ${q}`);}
 await page.goBack();await expect(input).toHaveValue('first fixture');await expect(page.locator('#visual-results')).toHaveText('Result first fixture');
 await page.getByRole('tab',{name:'Reference image',exact:true}).click();await expect(page.locator('#scenes-panel-reference')).toBeVisible();await page.goBack();await expect(page.locator('#scenes-panel-search')).toBeVisible();await expect(page.locator('#visual-results')).toHaveText('Result first fixture');
});
test('Scenes exposes search transport failure and recovers for the next query',async({page})=>{
 await signIn(page);await page.goto('/visual');
 await page.route('**/api/visual/search?**',route=>route.abort('failed'));
 await page.getByRole('textbox',{name:'Describe a scene'}).fill('failure fixture');await page.getByRole('button',{name:'Search scenes',exact:true}).click();
 await expect(page.getByRole('alert')).toHaveText('Scene search could not finish. Try again.');await expect(page.getByRole('button',{name:'Search scenes',exact:true})).toBeEnabled();
});
