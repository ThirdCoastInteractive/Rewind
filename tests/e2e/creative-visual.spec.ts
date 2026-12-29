import {test, expect} from '@playwright/test';
import {readFile} from 'node:fs/promises';
import {creativeTemplates} from './creative-templates';

let templates:string;
test.beforeAll(()=>{
  test.setTimeout(180000);
  templates=creativeTemplates();
});

test('visual workspace links characters, skin references and a generation with one shot', async ({page})=>{
  const errors:string[]=[];
  page.on('pageerror',error=>errors.push(String(error)));
  const source=await readFile('static/js/lib/creative-visual.js','utf8');
  const datastar=await readFile('static/dist/datastar.js','utf8');
  const css=(await Promise.all(['dist/main.css','css/creative.css','css/creative-visual.css']
    .map(file=>readFile('static/'+file,'utf8')))).join('\n').replace(/@import[^;]*;/g,'');
  const script=`
    import visual from '/visual.js';
    const root=document.getElementById('editor');
    const project={id:'abc',revision:1,items:{
      shot:{kind:'shot',id:'shot',name:'Approach',data:{duration_us:3000000},status:'draft'},
      pic:{kind:'media',id:'pic',name:'Headshot',data:{mime:'image/jpeg'},status:'approved'},
    }};
    function show(){
      visual(root,{
        project,items:Object.values(project.items),id:()=>crypto.randomUUID(),
        esc:v=>String(v??'').replaceAll('<','&lt;').replaceAll('"','&quot;'),
        notify:message=>document.querySelector('output').textContent=message,
        save:async put=>{
          for(const item of [].concat(put)){
            for(const ref of item.refs||[])if(!project.items[ref])throw new Error('invalid ref: '+ref);
            project.items[item.id]=item;
          }
          project.revision++;show();
        },
        call:async (action,params)=>{
          if(action==='visual_compile')return {value:{shot_id:params.shot_id,prompt:'Sunset',provider:params.provider,reference_ids:['pic'],source_ids:[params.shot_id],state:'pending'}};
          if(action==='visual_reconcile'){
            if(params.expected_revision!==project.revision||params.job_id!=='receipt'||params.media_id!=='pic')throw new Error('invalid reconciliation');
            project.items[params.id].data.state='complete';
            project.items.take={id:'take',name:'First',kind:'take',data:{media_id:'pic',shot_id:'shot'},status:'draft'};
            project.revision++;
            return {};
          }
          if(action==='visual_dispatch'){
            if(params.expected_revision!==project.revision)throw new Error('stale revision');
            project.items[params.id].data.state='uncertain';
            project.revision++;
            return {};
          }
          if(action==='visual_capture')return {value:{id:'collected',kind:'reference',name:'Snapshot',data:{video_id:params.source_id,at_us:params.at_us,mime:'image/jpeg'},status:'draft'}};
          throw new Error(action);
        },
        reload:show, media:()=>'/test.png'
      });
    }
    show();
  `;
  await page.route('https://creative.test/**',route=>{
    if(route.request().url().endsWith('/datastar.js'))return route.fulfill({contentType:'text/javascript',body:datastar});
    if(route.request().url().endsWith('/visual.js'))return route.fulfill({contentType:'text/javascript',body:source});
    if(route.request().url().endsWith('.png'))return route.fulfill({contentType:'image/png',body:''});
    return route.fulfill({contentType:'text/html',body:templates+'<style>'+css+'</style><div id="creative" class="cr-shell"><div class="cr-stack cr-main" id="editor"></div></div><output></output><script type="module" src="/datastar.js"></script><script type="module">'+script+'</script>'});
  });
  await page.goto('https://creative.test/?person=38eb1c91-835a-43d7-9960-904f526a95e2');
  const click=(name:string)=>page.getByRole('button',{name,exact:true}).click();
  const name=page.locator('input[name=name]');
  const tab=(name:string)=>page.getByRole('tab',{name,exact:true}).click();
  await click('Character');
  await expect(page.locator('input[name=person_id]')).toHaveValue('38eb1c91-835a-43d7-9960-904f526a95e2');
  await name.fill('Lead');
  await click('Save character');
  await click('Appearances');
  await page.getByText('Add asset',{exact:true}).click();
  await click('Skin');
  await name.fill('Winter');
  await expect(page.locator('select[name=character_id] option:checked')).toHaveText('Lead');
  await click('Save skin');
  await expect(page.getByRole('heading',{name:'Winter'})).toBeVisible();
  await tab('Capture');
  await page.locator('[name=archive]').fill('1679266e-8919-478b-a3e0-c675fd22790c');
  await page.locator('[name=seconds]').fill('1.25');
  await click('Save reference');
  await expect(page.getByText('Source · 1.25s')).toBeVisible();
  await tab('Generation');
  await page.locator('[name=provider]').selectOption('background');
  await expect(page.getByText(/Local SDXL uses text/)).toBeVisible();
  await page.locator('[name=provider]').selectOption('image');
  await expect(page.getByText(/Local SDXL uses text/)).toBeHidden();
  await click('Compile prompt');
  await page.locator('[name=prompt]').fill('Dusk');
  await click('Save draft');
  await click('Approve');
  await click('Reserve & prepare handoff');
  await expect(page.locator("small").filter({hasText:"uncertain"})).toBeVisible();
  await expect(page.getByRole('button',{name:'Reserve & prepare handoff'})).toHaveCount(0);
  await click('Add take');
  await page.locator('[name=media]').selectOption('pic');
  await page.locator('[name=job_id]').fill('receipt');
  await click('Attach output');
  await click('Approve');
  await expect(page.getByRole('button',{name:'Promote to shot'})).toBeVisible();
  await page.setViewportSize({width:390,height:844});
  for(const name of ['Gallery','Capture','Cast sheet','Generation','Takes']){
    await tab(name);
    await expect(page.getByRole('tab',{name,exact:true})).toHaveAttribute('aria-selected','true');
    expect(await page.locator('#editor').evaluate(el=>el.scrollWidth-el.clientWidth),name).toBeLessThanOrEqual(1);
  }
  await page.keyboard.press('Home');
  await expect(page.getByRole('tab',{name:'Gallery'})).toBeFocused();
  await expect(page.locator('output')).toBeEmpty();
  expect(errors).toEqual([]);
});
