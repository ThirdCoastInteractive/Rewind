// Called only by TestBrandingPlacement, which supplies an isolated DB and media.
import {chromium,expect} from '@playwright/test';
import assert from 'node:assert/strict';
import {mkdir} from 'node:fs/promises';
import path from 'node:path';

const [, ,source,id]=process.argv;
const browser=await chromium.launch();
try{
  if(source==='art'){
    // Original static test slate for the disposable rendered-video fixture.
    const page=await browser.newPage({viewport:{width:640,height:360}});
    await page.setContent(`<style>
      body{margin:0;background:radial-gradient(ellipse at 84% 74%,#8a406a,transparent 57%),linear-gradient(140deg,#100f31,#302a67);color:#fff8dd;font-family:Arial}
      b{position:absolute;left:99px;top:25px;font:bold italic 43px Arial;letter-spacing:-2px}
      i{position:absolute;left:38px;top:32px;width:41px;height:41px;border-radius:50%;background:#ffcc79}
      i:after{content:'';position:absolute;left:12px;top:-6px;width:36px;height:36px;border-radius:50%;background:#17153b}
      small{position:absolute;right:36px;top:49px;letter-spacing:3px;color:#ffe0aa;font:bold 12px monospace}
      svg{position:absolute;bottom:0;width:100%}
    </style><i></i><b>UP TOO LATE</b><small>★ &nbsp; ON AIR</small>
    <svg viewBox="0 0 640 260" xmlns="http://www.w3.org/2000/svg"><g fill="#ffd997">${Array.from({length:95},(_,i)=>'<circle cx="'+(i*167%640)+'" cy="'+(i*i*23%260)+'" r="'+(.4+i%4*.3)+'"/>').join('')}</g>
    <path fill="#161437" d="M0 260V211H45V236H80V222H102V249H162V218H200V239H252V217H286V230H321V246H362V215H394V228H452V246H491V226H543V211H561V232H591V185H627V205H640V260Z"/>
    <path fill="#0c0a22" d="M0 260V235H24V241H68V230H119V250H199V236H245V249H307V220H337V237H408V213H440V236H505V245H555V223H590V240H625V225H640V260Z"/>
    <path stroke="#ffd491" stroke-width="3" stroke-dasharray="4 11" d="M4 244H56M85 239H115M310 232H335M415 222H438M559 233H590"/></svg>`);
    await page.screenshot({path:id});
  }else{
    assert.equal(new URL(source).hostname,'127.0.0.1');
    const out=process.env.BRANDING_SCREENSHOTS;
    await mkdir(out,{recursive:true});
    const page=await browser.newPage({viewport:{width:1440,height:960},colorScheme:'dark'});
    page.setDefaultTimeout(10000);
    page.on('pageerror',e=>console.error(e.message));
    page.on('response',r=>{if(r.status()>=400&&r.url().includes('branding')) console.error(r.url(),r.status())});
    const detail=page.locator('[data-br-detail]');
    const capture=async name=>{
      const player=detail.locator('[data-br-media]');
      await player.evaluate(async v=>{await v.play();v.pause()});
      await expect.poll(()=>player.evaluate(v=>v.readyState)).toBeGreaterThan(1);
      await expect.poll(()=>detail.locator('video').evaluate(v=>v.videoWidth)).toBe(640);
      await expect(page.locator('.br-body')).toHaveCSS('display','grid');
      await expect(page.locator('.br-guides')).toHaveCSS('position','absolute');
      assert(await page.locator('[data-br-filter]').evaluate(el=>el.clientHeight<80));
      await page.mouse.move(8,8);
      await page.waitForTimeout(450);
      await page.evaluate(()=>Promise.all([document.fonts.ready,...[...document.querySelectorAll('.br-library img')].map(i=>i.decode())]));
      await page.screenshot({path:path.join(out,name+'.png'),animations:'disabled'});
    };
    try{
      await page.goto(source+'/branding');
      await expect(detail).toContainText('Sound included');
      await page.getByLabel('Placement guides').check();
      await expect(detail.locator('.br-guides')).toBeVisible();
      await capture('library');
      const search=page.getByLabel('Search branding');
      await search.fill('utl-02');
      await expect(page.locator('[data-asset]')).toHaveCount(2);
      await page.getByLabel('Source show').selectOption('Hate Watch');
      await expect(page.locator('[data-asset]')).toHaveCount(1);
      await page.getByLabel('Source show').selectOption('');
      await search.fill('UTL-04');
      await page.locator('.br-play').click();
      await expect.poll(()=>page.locator('audio[data-br-media]').evaluate(a=>a.paused)).toBe(false);
      const old=await page.locator('audio[data-br-media]').elementHandle();
      await search.fill('cold open');
      assert(await old.evaluate(a=>a.paused));
      await expect(detail).toContainText('5.000s');
      await page.goto(source+'/stitch/'+id);
      const clock=page.locator('[data-timecode]').first();
      const position=await clock.textContent();
      const choose=page.locator('[data-choose-card]:visible').first();
      await choose.click();
      const picker=page.locator('[data-brand-picker]');
      const replace=picker.getByRole('button',{name:'Replace end card',exact:true});
      await expect(replace).toBeEnabled();
      await expect(picker.locator('[data-br-diff]')).toContainText('21.000s → New 20.000s');
      await page.getByLabel('Placement guides').check();
      await expect(page.locator('[data-error]').first()).toBeEmpty();
      await capture('picker');
      const proxy=page.waitForResponse('**/proxy?*',{timeout:35000});
      await picker.getByText('Preview transition').click();
      const response=await proxy;
      if(!response.ok()) throw new Error(await response.text());
      const q=new URL(response.url()).searchParams;
      assert.equal(Number(q.get('frame_time_us'))+Number(q.get('duration_us'))/2,950333333);
      await expect.poll(()=>picker.locator('[data-br-media]').evaluate(v=>v.currentTime),{timeout:10000}).toBeGreaterThan(.25);
      await page.keyboard.press('Escape');
      await expect(picker).not.toBeVisible();
      await expect(clock).toHaveText(position);
      assert.equal(new URL(page.url()).pathname,'/stitch/'+id);
      await choose.click();
      await replace.click();
      await expect(picker).not.toBeVisible();
    }catch(e){
      console.error(await detail.textContent().catch(()=>''),await page.locator('[data-br-error]').textContent().catch(()=>''));
      await page.screenshot({path:path.join(out,'error.png')});throw e;
    }
  }
}finally{await browser.close()}
