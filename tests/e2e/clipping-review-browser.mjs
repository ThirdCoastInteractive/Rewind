// Runs against TestEditorialHTTPPostgres/Browser's private database and
// authenticated test server. No publishing or scheduling handlers are installed.
import {chromium,expect} from '@playwright/test';
const [baseURL,job,manual,assisted]=process.argv.slice(2);
if(!/^http:\/\/127\.0\.0\.1:\d+$/.test(baseURL)||!job||!manual||!assisted)throw Error('Requires the disposable review database.');
const browser=await chromium.launch();
const page=await browser.newPage({baseURL});
page.setDefaultTimeout(9000);
const root=page.locator('#clipping-workspace');
const failures=[];
page.on('pageerror',e=>failures.push(e.message));
page.on('response',r=>{if(r.url().includes('/api/v1/')&&r.status()>=400)failures.push(r.url()+' '+r.status());});
const workspace=async view=>{
  await page.goto('/clipping?view='+view+'&job='+job);
  await expect(root.locator('[data-cw-page]')).toHaveAttribute('aria-busy','false');
  await expect(root.locator('[data-cw-message]')).toBeEmpty();
};
const click=name=>root.getByRole('button',{name,exact:true}).click();
async function decide(id,action,name){
  await page.goto('/review/queue?id='+id);
  const form=page.locator('#stitch-review-'+action+'-'+id);
  await expect(form.locator('input[name=review_version]')).toHaveValue(/^[a-f0-9]{64}$/);
  const result=page.waitForResponse(res=>res.request().method()==='POST'&&res.url().includes('/api/stitch/projects/'+id+'/'));
  if(action==='drop')page.once('dialog',async dialog=>{
    expect(dialog.type()).toBe('confirm');
    expect(dialog.message()).toMatch(/Drop and archive/);
    await dialog.accept();
  });
  await form.getByRole('button',{name}).click();
  const response=await result;
  expect([200,303]).toContain(response.status());
  await response.finished();
}
try {
  await workspace('projects');
  const landscape=root.locator('.cw-panel').filter({hasText:'The missing context'}).first();
  await landscape.getByRole('button',{name:'Listen at joins'}).click();
  await expect(landscape.getByText(/Listen at joins · (Complete|Failed)/)).toBeVisible({timeout:30000});
  const audio=landscape.locator('audio').first();
  if(await audio.isVisible()){
    const asset=await page.request.get(await audio.getAttribute('src'));
    expect(asset.ok()).toBeTruthy();
    expect((await asset.body()).length).toBeGreaterThan(1024);
  }else failures.push('Audio preview did not produce playable media.');
  await workspace('review');
  await click('Prepare review');
  await expect(root.getByRole('heading',{name:'Submit to human review'})).toBeVisible();
  await expect(root.getByRole('checkbox',{checked:true})).toHaveCount(2);
  await click('Submit selected');
  await expect(root.getByText('Review results')).toBeVisible();
  await workspace('review');
  await expect(root.getByText('Send back for changes')).toHaveCount(2);
  await landscape.getByText('Send back for changes').click();
  await landscape.getByRole('checkbox',{name:'Audio',exact:true}).check();
  const request='Please confirm the join has a playable audio sample.';
  await landscape.getByLabel('Review note').fill(request);
  await landscape.getByRole('button',{name:'Send back',exact:true}).click();
  await expect(root.getByText(request,{exact:true})).toBeVisible();
  await expect(root.getByText('Send back for changes')).toHaveCount(1);
  await root.getByLabel('Response',{exact:true}).fill('Verified the rendered join sample in Projects.');
  await click('Resubmit for review');
  await expect(root.getByText('Send back for changes')).toHaveCount(2);
  await expect(root.getByText('No pending revisions on this page.')).toBeVisible();
  await expect(landscape.getByText(request,{exact:true})).toBeVisible();
  await page.goto('/review?sort=title');
  await page.setViewportSize({width:390,height:780});
  const bar=page.locator('.ui-page-selection');
  const cards=page.locator('.review-select-card .ui-card-selection');
  const dialog=page.locator('#review-feedback');
  await expect(cards).toHaveCount(2);
  await page.locator('.review-send-back').first().click();
  await expect(dialog.getByText('1 cut selected')).toBeVisible();
  await dialog.getByText('Cancel').click();
  await page.locator('#review-select-mode').click();
  await bar.getByText('Select page').click();
  await expect(bar.getByText('2 selected')).toBeVisible();
  await expect(bar).toBeInViewport({ratio:1});
  await expect(cards.first()).toHaveClass(/is-selecting/);
  await expect(cards.first()).toHaveCSS('width',await cards.first().evaluate(el=>getComputedStyle(el.parentElement).width));
  await bar.getByText('Clear').click();
  await expect(bar.getByText('Send back')).toBeDisabled();
  for(const card of await cards.all()) {
    await card.click();
    await expect(card).toHaveAttribute('aria-pressed','true');
  }
  await bar.getByText('Drop').click();
  await expect(dialog.getByText('Drop and archive',{exact:true})).toBeVisible();
  await dialog.getByText('Cancel').click();
  await bar.getByText('Send back').click();
  await expect(dialog.getByText('2 cuts selected')).toBeVisible();
  expect(await dialog.evaluate(el=>el.scrollWidth<=el.clientWidth)).toBeTruthy();
  await page.setViewportSize({width:1280,height:800});
  const submit=dialog.getByRole('button',{name:'Send back with feedback'});
  await submit.click();
  await expect(dialog.getByRole('alert')).toContainText('Write a note');
  await dialog.getByLabel('Bad thumbnail').check();
  await dialog.getByLabel('Weak title').check();
  const shared='Use the close-up and keep the punchline out of the title.';
  await dialog.getByLabel('Note for the agent').fill(shared);
  // Force a stale last card. Neither note may be written on conflict.
  const input=dialog.locator('[name=selection]');
  const original=await input.inputValue();
  const stale=original.split(',').sort();
  stale[1]=stale[1].split(':')[0]+':'+'0'.repeat(64);
  await page.route('**/api/stitch/review/selection', async route=>{
    const body=new URLSearchParams(route.request().postData());
    expect(body.get('selection')).toBe(original);
    body.set('selection',stale.join(','));
    await route.continue({postData:body.toString()});
  },{times:1});
  await submit.click();
  await expect(dialog.getByRole('alert')).toContainText('A selected cut changed.');
  await expect(dialog.getByLabel('Note for the agent')).toHaveValue(shared);
  await submit.click();
  await expect(page.locator('#review-selection-result')).toContainText('Sent back 2');
  await expect(cards).toHaveCount(0);
  await workspace('review');
  await expect(root.getByLabel('Response',{exact:true})).toHaveCount(2);
  for(let remaining=2;remaining>0;remaining--){
    await root.getByLabel('Response',{exact:true}).first().fill('Verified cover and title in the fixture.');
    await root.getByText('Resubmit for review',{exact:true}).first().click();
    await expect(root.getByLabel('Response',{exact:true})).toHaveCount(remaining-1);
  }
  await decide(manual,'upload',/^Approve /);
  await decide(assisted,'drop',/^Drop /);
  await workspace('episode');
  await root.getByText('Change assignment status').click();
  await root.getByLabel('Reason or completion summary').fill('Reviewed both drafts and left the approved cut unpublished.');
  await click('Complete assignment');
  await expect(root.getByText('Complete',{exact:true}).first()).toBeVisible();
  expect(failures).toEqual([]);
} catch(error){
  console.error(failures,(await page.locator('body').innerText()).slice(-650));
  throw new Error(error.message.slice(0,450));
} finally {await browser.close();}
