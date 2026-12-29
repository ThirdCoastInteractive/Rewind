// Runs against the private server in TestProductionWorkspace, using its disposable DB.
import {chromium, expect} from '@playwright/test';
import assert from 'node:assert/strict';
import {execFileSync} from 'node:child_process';
const url=new URL(process.argv[2]);
assert.equal(url.hostname,'127.0.0.1');
const browser=await chromium.launch();
const page=await browser.newPage();
const errors=[];
page.on('pageerror',e=>errors.push(e.message));
page.on('response',res=>{if(res.status()>=400&&res.url().includes('/creative/'))errors.push(res.url()+' '+res.status())});
const root=page.locator('#creative');
const tab=name=>root.locator('[data-tab="'+name+'"]').click();
const button=name=>root.getByRole('button',{name,exact:true}).click();
try{
 page.setDefaultTimeout(5000);
 await page.goto(url.href+'creative');
 const query=root.locator('#creative-search');
 await query.fill('no matching production');await expect(root.locator('[data-open]:visible')).toHaveCount(0);
 await query.fill('');await expect(root.locator('[data-open]:visible').first()).toBeVisible();
 await root.locator('[data-new] input[name=name]').fill('Browser test');
 await root.locator('[data-new] button').click();
 await expect(root.locator('h1')).toHaveText('Browser test');
 await root.locator('[data-work] [name="name"]').fill('Check sound');
 await button('Add');
 await expect(root.locator('[data-list]')).toContainText('Check sound');
 await root.locator('[data-list] select').first().selectOption('approved');
 await expect(root.locator('.cr-status')).toHaveText('approved');
 await tab('research');
 await button('Reference board');await expect(root.locator('[data-board]')).toBeVisible();
 await button('Search archive');await expect(root.locator('[data-board]')).toBeHidden();
 await root.locator('[data-write] [name=title]').fill('Opening');
 await root.locator('[name=body]').fill('A quiet room');
 await button('Save draft');
 await expect(root.locator('[data-comments]')).toContainText('Comment');
 await root.locator('[name=note]').fill('Use the city backdrop');
 await button('Comment');
 await expect(root.locator('[data-comments]')).toContainText('Use the city backdrop');
 await tab('branding');
 await expect(root.locator('[data-card] [name=motion]')).toHaveValue('glitch');
 await root.locator('[data-motion-preview]').click();
 await button('Soundboard');await expect(root.locator('[data-rotate]')).toBeVisible();
 await button('End cards');
 await root.locator('[data-card] [name=name]').fill('Finish');
 await button('Check placement and save');
 await expect(root.locator('[data-card] [name=edit]')).toContainText('Finish');
 await tab('audio');await expect(root.locator('#au-songTitle')).toBeVisible();
 await tab('visual');await expect(root.locator('[data-gallery]')).toBeVisible();
 await tab('story');await root.locator('[data-story=start]').click();
 await root.locator('.sb [name=name]').fill('First board');
 await root.locator('.sb button[type=submit]').click();
 await root.locator('[data-story=shot]').click();
 await root.locator('.sb [name=name]').fill('First shot');
 await root.locator('.sb button[type=submit]').click();
 await expect(root.locator('.sb-cards')).toContainText('First shot');
 await tab('history');await root.locator('[data-compare="1"]').click();
 await expect(root.locator('[data-diff]')).toContainText('First shot');
 await tab('media');await expect(root.locator('[data-upload]')).toBeVisible();
 const png=await page.evaluate(()=>{
  const canvas=document.createElement('canvas');canvas.width=320;canvas.height=180;
  const ctx=canvas.getContext('2d');ctx.fillStyle='orange';ctx.fillRect(0,0,320,180);
  return canvas.toDataURL().split(',')[1];
 });
 await root.locator('[data-upload] input').setInputFiles({name:'Test image.png',mimeType:'image/png',buffer:Buffer.from(png,'base64')});
 await root.locator('[data-upload] button').click();
 await button('Review & comment');
 const proof=root.locator('.cr-proof img');
 await expect(proof).toBeVisible();
 const box=await proof.boundingBox();
 await page.mouse.move(box.x+20,box.y+30);
 await page.mouse.down();await page.mouse.move(box.x+70,box.y+80);await page.mouse.up();
 await root.locator('dialog textarea').fill('Composition');
 await button('Add comment');await expect(root.locator('dialog')).toHaveCount(0);
 await button('Review & comment');await button('Region');await expect(root.locator('.cr-proof span')).toBeVisible();
 await button('Resolve');await expect(root.locator('dialog')).toHaveCount(0);
 const video=execFileSync('ffmpeg',['-nostdin','-v','error','-f','lavfi','-i','testsrc2=size=320x180:rate=8:duration=2','-c:v','libvpx','-f','webm','pipe:1']);
 await root.locator('[data-upload] input').setInputFiles({name:'Sample.webm',mimeType:'video/webm',buffer:video});
 await root.locator('[data-upload] button').click();
 await root.locator('[data-library] article').filter({hasText:'Sample.webm'}).locator('[data-feedback]').click();
 const timestamp=await root.locator('dialog video').evaluate(async el=>{
   el.muted=true;
   const frame=new Promise((resolve,reject)=>{
     const timeout=setTimeout(()=>reject(Error('No frame presented')),4000);
     const check=(_,meta)=>{
       if(meta.mediaTime<.2){el.requestVideoFrameCallback(check);return}
       el.pause();clearTimeout(timeout);resolve(meta.mediaTime);
     };
     el.requestVideoFrameCallback(check);
   });
   await el.play();
   return frame;
 });
 await button('Mark in');
 await expect(root.locator('dialog [name=start]')).toHaveValue(timestamp.toFixed(6));
 await root.locator('dialog textarea').fill('Frame note');
 await button('Add comment');await expect(root.locator('dialog')).toHaveCount(0);
 if(process.env.REWIND_CREATIVE_SCREENSHOTS){
  for(const t of ['home','branding','story','audio','research','visual','media']){
   await tab(t);await expect(root.locator('.cr-main')).not.toBeEmpty();
   await page.screenshot({path:process.env.REWIND_CREATIVE_SCREENSHOTS+'/creative-'+t+'.png'});
  }
 }
 await page.emulateMedia({colorScheme:'dark'});
 await page.reload();await tab('home');await expect(root.locator('[data-list]')).toContainText('First shot');
 await root.locator('[data-tab=home]').press('ArrowRight');
 await expect(root.locator('[data-tab=media]')).toHaveAttribute('aria-selected','true');
 await tab('branding');
 await expect(root.locator('[data-card]')).toBeVisible();
 if(process.env.REWIND_CREATIVE_SCREENSHOTS)await page.screenshot({path:process.env.REWIND_CREATIVE_SCREENSHOTS+'/creative-dark.png'});
 await page.setViewportSize({width:390,height:844});
 for(const t of ['home','media','visual','story','audio','branding','research','history']){
  await tab(t);
  await expect(root.locator('.cr-main')).not.toBeEmpty();
  if(t==='branding'){
   for(const tool of ['Show packages','Soundboard','Extract a sound','End cards']){
    await button(tool);
    await expect(root.getByRole('button',{name:tool,exact:true})).toHaveAttribute('aria-pressed','true');
    assert(await root.evaluate(el=>el.scrollWidth-el.clientWidth)<4,tool+' overflows');
   }
  }
  const overflow=await root.evaluate(el=>el.scrollWidth-el.clientWidth);
  assert(overflow<4,t+' overflows '+overflow);
 }
 assert.deepEqual(errors,[]);
} catch(e){
 console.error(String(e).slice(0,850),errors, (await root.innerText().catch(()=>'' )).slice(0,900)); process.exitCode=1;
}finally{await browser.close()}
