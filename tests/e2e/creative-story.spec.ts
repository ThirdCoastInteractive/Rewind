import {creativeTemplates} from './creative-templates';
import {test,expect} from '@playwright/test';
import {readFile} from 'node:fs/promises';

test.beforeAll(()=>{
  test.setTimeout(180000);
  creativeTemplates();
});

test('storyboard adds, reorders and plays shots with animated text', async ({page})=>{
  const errors:string[]=[];
  page.on('pageerror',e=>errors.push(e.message));
  const module=await readFile('static/js/lib/creative-story.js','utf8');
  const css=await readFile('static/css/creative-story.css','utf8');
  await page.route('http://localhost/story.js',route=>route.fulfill({contentType:'text/javascript',body:module}));
  await page.route('http://localhost/story',route=>route.fulfill({contentType:'text/html',body:`
    <style>${css}</style>
    ${creativeTemplates()}
    <main></main>
    <script type="module">
      import renderStory from './story.js';
      const project={id:'demo',revision:1,items:{}},root=document.querySelector('main');
      const api={
        project,id:()=>crypto.randomUUID(),items:[],esc:x=>String(x??''),notify:m=>{throw Error(m)},
        save:async list=>{
          for(const i of list)project.items[i.id]=i;
          project.revision++;
          api.items=Object.values(project.items);
          await renderStory(root,api);
        },
        call:async k=>{
          if(k!=='story_plan')throw Error(k);
          const b=api.items.find(i=>i.kind==='storyboard');
          const shots=b.data.shot_ids.map((id,j)=>({
            id,segment_id:id,number:j+1,name:project.items[id].name,spec:project.items[id].data,start_us:j*3e6,end_us:j*3e6+3e6,duration_us:3e6
          }));
          return {value:{approved:false,shots,notes:[],lines:[],duration_us:shots.length*3e6}};
        }
      };
      await renderStory(root,api);
    </script>`}));
  await page.goto('http://localhost/story');
  const submit=()=>page.locator('button[type=submit]').click();
  const name=page.locator('[name=name]');
  await page.click('[data-story=start]');
  await name.fill('Demo show');
  await submit();
  for(const title of ['Welcome','End']){
    await page.click('[data-story=shot]');
    await name.fill(title);
    await submit();
  }
  await page.click('[data-mode=Timeline]');
  await page.click('[data-index="1"] [data-move="-1"]');
  await expect(page.locator('.sb-open b')).toHaveText(['01 · End','02 · Welcome']);
  await page.click('[data-index="0"] .sb-open');
  await page.getByText('Typography',{exact:true}).click();
  await page.fill('[name=kinetic_text]','Rewind');
  await page.click('[data-story=jitter]');
  await expect(page.locator('[name=text_keys]')).toHaveValue(/0.35 /);
  await page.click('[data-story=dropout]');
  await expect(page.locator('.sb-type-demo span')).toHaveText('Rewind');
  await page.click('[data-story=glitch]');
  await page.click('[data-story=previewtype]');
  await submit();
  await page.click('[data-story=settings]');
  await submit();
  await page.click('[data-story=play]');
  await expect(page.locator('.sb-time')).not.toHaveText('0:00.000');
  await page.click('[data-story=play]');
  await expect(page.locator('.sb-type')).toHaveText('Rewind');
  expect(errors).toEqual([]);
});
