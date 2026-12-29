const fs = require('node:fs');
const path = require('node:path');
const os = require('node:os');
const { spawnSync } = require('node:child_process');
const assert = require('node:assert/strict');
const { chromium } = require('@playwright/test');
(async () => {
 const output=process.env.PROCESSING_REVIEW_DIR || fs.mkdtempSync(path.join(os.tmpdir(),'rewind-processing-review-'));
 fs.mkdirSync(output,{recursive:true});
 const fixturePath=path.join(output,'processing-fixture.json');
 const generated=spawnSync('make',['test','TEST_PACKAGES=./cmd/web/templates -run TestProcessingBrowserFixture -count=1'],{env:{...process.env,PROCESSING_BROWSER_FIXTURE:fixturePath},stdio:'inherit',timeout:90000});
 assert.equal(generated.status,0,'production template fixture generation failed');
 const fixture=JSON.parse(fs.readFileSync(path.join(output,'processing-fixture.json'),'utf8'));
 const assetRoot=path.resolve(process.env.PROCESSING_ASSET_ROOT || 'static/dist');
 const css=fs.readFileSync(path.join(assetRoot,'main.css'),'utf8');
 const datastar=fs.readFileSync(path.join(assetRoot,'datastar.js'),'utf8');
 const browser=await chromium.launch({headless:true});
 const reports=[];
 try {
  for (const [size,width] of [['desktop',1440],['narrow',390]]) {
   const page=await browser.newPage({viewport:{width,height:1000},deviceScaleFactor:1});
   const errors=[];
   const mutations=[];
   page.on('pageerror',error=>errors.push(error.message));
   let state='missing';
   await page.route('**/*',async route=>{
    const url=new URL(route.request().url());
    if(url.pathname==='/fontawesome/all.min.css') return route.fulfill({contentType:'text/css',body:fs.readFileSync(path.join(assetRoot,'fontawesome','all.min.css'),'utf8')});
    if(url.pathname.startsWith('/webfonts/')) return route.fulfill({contentType:'font/woff2',body:fs.readFileSync(path.join(assetRoot,'webfonts',path.basename(url.pathname)))});
    if(url.pathname==='/main.css') return route.fulfill({contentType:'text/css',body:css});
    if(url.pathname==='/datastar.js') return route.fulfill({contentType:'application/javascript',body:datastar});
    if(url.pathname==='/fixture') return route.fulfill({contentType:'text/html; charset=utf-8',body:`<!doctype html><html data-theme="mono" data-color-mode="dark"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><link rel="stylesheet" href="/fontawesome/all.min.css"><link rel="stylesheet" href="/main.css"><style>body{margin:0}main{max-width:1100px;margin:auto;padding:24px;container-type:inline-size;container-name:page}table{margin-bottom:16px}</style></head><body class="font-sans"><main><div class="recording-tools">${fixture[state].processing}<details class="video-processing-disclosure"><summary>Media assets</summary>${fixture[state].assets}</details></div></main><script type="module" src="/datastar.js"></script></body></html>`});
    if(url.pathname.endsWith('/transcript-quality')) return route.fulfill({status:204});
    mutations.push({method:route.request().method(),kind:url.searchParams.get('kind')});
    if(url.pathname.endsWith('/workflows')) return route.fulfill({status:200,contentType:'text/event-stream',body:`event: datastar-patch-elements\ndata: selector #video-processing\ndata: elements ${fixture.queued.processing.replace(/\s+/g,' ')}\n\n`});
    return route.fulfill({status:200,contentType:'text/event-stream',body:''});
   });
   for(state of ['unavailable','missing','queued','running','failed','ready']) {
    await page.goto('http://rewind.processing/fixture');
    const rows = page.locator('[data-workflow]');
    assert.equal(await rows.count(), 10);
    assert.equal(await page.locator('[data-workflow-status]').count(), 10);
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1), `${size}/${state} horizontal overflow`);
    assert.equal(await page.locator('details[open]').count(), 0, 'repair controls and history should be closed');
    const visible = await page.getByRole('region',{name:'Analysis status'}).locator('button:visible').allTextContents();
    const statusBounds = await page.getByRole('region',{name:'Analysis status'}).boundingBox();
    const repairs = page.getByRole('region',{name:'Repairs'});
    const repairsBounds = await repairs.boundingBox();
    assert.ok(statusBounds && repairsBounds);
    if(size==='desktop') assert.ok(repairsBounds.x > statusBounds.x + statusBounds.width);
    else assert.ok(repairsBounds.y > statusBounds.y);
    assert.equal(await page.getByRole('button',{name:/^Run( again)?$/}).count(),0);
    if(state==='unavailable') {
     assert.match(await rows.first().innerText(), /Needs source video/);
     assert.equal(await repairs.getByRole('button').count(),0);
    } else {
     assert.equal(await repairs.getByRole('button',{name:'Skip this section'}).isVisible(),true);
    }
    if (state === 'failed') {
     assert.equal(visible.length, 1, 'only the failed step should offer a direct retry');
     assert.equal(await page.getByRole('heading', {name:'Needs attention'}).count(), 1);
     assert.match(await page.locator('[data-workflow="events"]').innerText(), /source audio could not be decoded/);
     assert.match(await page.locator('[data-workflow="events"]').innerText(), /Sound events saved/);
    } else {
     assert.deepEqual(visible, [], `${state} shows routine action buttons`);
    }
    if (state === 'queued' || state === 'failed') {
     assert.match(await page.locator('[data-workflow="context"]').innerText(), /Waiting for sound events/);
    }
    if (state === 'ready') {
     assert.equal(await page.getByRole('heading', {name:'Available'}).count(), 1);
    }
    assert.equal(await page.locator('[data-asset]').count(), 5, 'media asset row count');
    const screenshot=path.join(output,`processing-${size}-${state}.png`);
    await page.screenshot({path:screenshot,fullPage:true});
    reports.push({size,state,screenshot,stages:await rows.count(),visibleActions:visible.length});
    if(state==='failed') {
     await page.locator('main').evaluate(el=>{ window.beforeRetry=el; });
     await page.getByRole('button',{name:'Retry sound events',exact:true}).click();
     await page.locator('[data-workflow="events"] [data-workflow-status="queued"]').waitFor();
     assert.equal(await page.locator('main').evaluate(el=>el===window.beforeRetry),true);
     assert.equal(await page.getByRole('button',{name:'Retry sound events',exact:true}).count(),0);
    }
    if(state==='missing' || state==='ready') {
     await page.getByText('Run or rerun analysis', {exact:true}).click();
     const label=state==='missing' ? 'Run missing analysis' : 'Rerun sound events';
     await page.getByRole('button',{name:label,exact:true}).click();
     await page.locator('[data-workflow="events"] [data-workflow-status="queued"]').waitFor();
    }
   }
   assert.deepEqual(errors,[],`${size} JavaScript errors`);
   assert.deepEqual(mutations,['missing','events','events'].map(kind=>({method:'POST',kind})),`${size} fixture made unexpected requests`);
   await page.close();
  }
  const actions = await browser.newPage();
  const requests = [];
  const patch = html => `event: datastar-patch-elements\n${html.split('\n').map(line=>`data: elements ${line}`).join('\n')}\n\n`;
  await actions.route('**/*', async route => {
   const {pathname,searchParams}=new URL(route.request().url());
   if(pathname==='/datastar.js') return route.fulfill({contentType:'application/javascript',body:datastar});
   if(pathname==='/fixture') return route.fulfill({contentType:'text/html; charset=utf-8',body:`<!doctype html><html><body><input id="workspace-draft">${fixture.actions.assetBefore}${fixture.actions.holdBefore}<script type="module" src="/datastar.js"></script></body></html>`});
   requests.push({path:pathname,method:route.request().method(),render:searchParams.get('render'),clear:searchParams.get('clear'),body:route.request().postData()});
   const html=pathname.endsWith('/retry') ? fixture.actions.assetAfter : fixture.actions.holdAfter;
   return route.fulfill({status:200,contentType:'text/event-stream',body:patch(html)});
  });
  await actions.goto('http://rewind.processing/fixture');
  await actions.locator('#workspace-draft').fill('Keep my draft');
  await actions.getByRole('button',{name:'RETRY',exact:true}).click();
  await actions.getByText('Cleared asset errors for this video.').waitFor();
  await actions.getByLabel('Assets',{exact:true}).check();
  await actions.getByPlaceholder('Reason',{exact:true}).fill('fixture note');
  await actions.getByRole('button',{name:'Pause automation',exact:true}).click();
  await actions.getByText('Automation paused for assets · fixture note').waitFor();
  assert.equal(await actions.locator('#workspace-draft').inputValue(),'Keep my draft');
  assert.equal(await actions.getByPlaceholder('Reason',{exact:true}).inputValue(),'fixture note');
  assert.equal(await actions.getByLabel('Assets',{exact:true}).isChecked(),true);
  assert.equal(requests.length,2);
  assert.ok(requests.every(request=>request.method==='POST' && request.render==='1'));
  assert.equal(requests[1].clear,'false');
  assert.equal(new URLSearchParams(requests[1].body).get('kinds'),'assets');
  await actions.close();
  fs.writeFileSync(path.join(output,'processing-review.json'),JSON.stringify(reports,null,2));
  console.log(JSON.stringify({ok:true,reviewed:reports}));
 }finally {await browser.close();}
})().catch(error=>{console.error(error);process.exitCode=1});
