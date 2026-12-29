// Run via TestModelWorkspaceBrowser for the actual generated templ shell.
import {readFileSync} from 'node:fs';
import {chromium,expect} from '@playwright/test';
const shell=readFileSync(0,'utf8');
if(!shell.includes('id="model-workspace"'))throw Error('Missing Models template');
const js=readFileSync('static/js/lib/models.js','utf8');
const css=readFileSync('static/dist/main.css','utf8');
const browser=await chromium.launch();
const baseURL='http://127.0.0.1:32174';
const page=await browser.newPage({baseURL});
page.setDefaultTimeout(4500);
const errors=[],requests=[];
const model={id:'gguf:example',name:'Example Assistant',variant:'Q4_K_M',runtime:'gguf',source:'https://example.org/model',license:'Example',roles:['assistant','writing'],compatibility:'fits',download_bytes:900,installed:false};
const data={
  admin:true,revision:5,hardware:{arch:'amd64',cpus:8,ram:16*1024**3,available:12*1024**3,disk_free:64*1024**3},
  preferences:{quality:'balanced',priority:'balanced',schedule:'always',tasks:['assistant'],context:16384,allow_alternate:true},
  catalog:[model,{id:'other',name:'Small',runtime:'ollama',installed:true,tested:true,roles:['assistant']}],
  recommendations:[{role:'assistant',model:model.id,reason:'Enough memory'},{role:'writing',model:model.id,reason:'Shared weights'}],
  assignments:{assistant:'other'},downloads:[],benchmarks:[],
};
const root=page.locator('#model-workspace');
const btn=name=>root.getByRole('button',{name,exact:true});
const ready=async(view='recommended')=>{
  await page.goto('/models?view='+view);
  await expect(root.locator('[data-mw-page]')).toHaveAttribute('aria-busy','false');
  await expect(root.locator('[data-mw-message]')).toBeEmpty();
};
page.on('pageerror',e=>errors.push(e.message));
await page.route('**/*',async route=>{
  const req=route.request();
  const {origin,pathname}=new URL(req.url());
  if(origin!==baseURL)return route.abort();
  if(pathname==='/models')return route.fulfill({contentType:'text/html',body:'<!doctype html><meta name="viewport" content="width=device-width"><style>'+css+'</style>'+shell+'<script type="module" src="/models.js"></script>'});
  if(pathname==='/models.js')return route.fulfill({contentType:'application/javascript',body:js});
  if(pathname==='/api/v1/models')return route.fulfill({json:data});
  if(!pathname.startsWith('/api/v1/models/')||req.method()!=='POST')return route.fulfill({status:404});
  const op=pathname.split('/').pop(),body=req.postDataJSON();
  requests.push({op,...body});
  switch(op){
    case 'scan_processing_hardware':data.hardware.observed='2026-12-12T18:00:00Z';break;
    case 'plan_model_download':return route.fulfill({json:{total_bytes:900,required_bytes:1100,free_bytes:16000,fits:true,license:'Example',revision:'abc'}});
    case 'install_model':data.downloads=[{id:'one',model:model.id,status:'running',completed:450,total:900}];break;
    case 'pause_model_download':data.downloads[0].status='paused';break;
    case 'resume_model_download':data.downloads[0].status='running';break;
    case 'test_model':data.catalog.find(m=>m.id===body.model).tested=true;break;
    case 'import_model':break;
    case 'assign_processing_model':
      if(body.expected_revision!==data.revision)return route.fulfill({status:409,json:{error:'Stale defaults'}});
      data.assignments[body.role]=body.model;
      return route.fulfill({json:{revision:++data.revision,role:body.role,model:body.model}});
    case 'update_processing_preferences':data.preferences=body.preferences;break;
    case 'consult_processing_model':return route.fulfill({json:{model:model.id,response:'Keep the callback.'}});
    case 'benchmark_model':data.benchmarks.push({model:body.model,id:'bench',level:body.level,status:'completed',metrics:{tokens_per_second:7.25,checks:[{name:'structure',passed:true}]}});break;
    default:errors.push('Unexpected command '+op);return route.fulfill({status:400,json:{error:op}});
  }
  return route.fulfill({json:{status:'accepted'}});
});
try{
  await ready();
  await btn('Scan hardware').click();
  await expect(root.getByText('Hardware scan saved.')).toBeVisible();
  await expect(root.locator('nav')).toBeHidden();
  await expect(root.getByText('Current · Small')).toBeVisible();
  await expect(root.locator('.mw-assignment')).toHaveCount(0);
  const choice=root.getByLabel('Editing assistant model');
  await expect(choice).toHaveValue(model.id);
  await expect(choice.locator('optgroup[label="Recommended"] option')).toHaveCount(1);
  await expect(root.getByText('Recommended for this computer')).toBeVisible();
  await choice.selectOption('other');
  await expect(root.getByText('In use',{exact:true})).toBeVisible();
  await choice.selectOption(model.id);
  await btn('Download · 900 B').click();
  await expect(root.getByRole('dialog')).toBeVisible();
  await expect(root.getByLabel('Start at local time')).toBeHidden();
  await btn('Start download').click();
  expect(requests.filter(r=>r.op==='install_model')).toHaveLength(0);
  await root.getByRole('checkbox',{name:/license terms/}).check();
  await btn('Start download').click();
  await expect(root.getByRole('dialog')).toHaveCount(0);
  await expect(root.getByText('Running · 50%')).toBeVisible();
  expect(requests.filter(r=>r.op==='install_model')).toEqual([expect.objectContaining({model:model.id,options:expect.objectContaining({accept_license:true,revision:'abc'})})]);
  await ready('downloads');
  await expect(root.getByRole('progressbar')).toHaveAttribute('max','100');
  expect(await root.getByRole('progressbar').evaluate(p=>p.value)).toBe(50);
  await btn('Pause').click();await btn('Resume').click();await expect(btn('Pause')).toBeVisible();
  data.downloads[0].status='completed';model.installed=true;
  await ready();
  await btn('Test').click();
  await btn('Use model').click();
  expect(data.assignments).toEqual({assistant:'other'});
  await btn('Apply change').click();
  await expect(root.getByText('Editing assistant changed.')).toBeVisible();
  expect(data.assignments).toEqual({assistant:model.id});
  await root.getByRole('link',{name:'Advanced'}).click();
  await expect(root.locator('nav')).toBeVisible();
  await ready('browse');
  await root.getByRole('searchbox').fill('small');
  await expect(root.getByText('1 of 2 models')).toBeVisible();
  await ready('performance');
  await root.getByLabel('Compare with').selectOption('other');
  await btn('Start test').click();
  await expect(root.getByText('7.3')).toHaveCount(2);
  await ready('advanced');
  await root.getByLabel('Processing goal').selectOption('quality');
  await btn('Save preferences').click();
  await expect(root.getByText(/Preferences saved/)).toBeVisible();
  expect(requests.at(-1)).toMatchObject({expected_revision:6,preferences:{quality:'quality',tasks:['assistant'],allow_alternate:true}});
  await root.getByLabel('Question').fill('How should I improve this clip?');
  await btn('Ask model').click();
  await expect(root.getByText('Keep the callback.')).toBeVisible();
  await root.getByRole('combobox',{name:'Source',exact:true}).selectOption('local');
  await root.getByLabel('Local name or Ollama tag').fill('example-import');
  await root.getByLabel(/File or folder/).fill('mine.gguf');
  await btn('Review model').click();
  await expect(root.getByRole('dialog')).toBeVisible();
  expect(requests.at(-1)).toMatchObject({op:'plan_model_download',options:{source:'mine.gguf'}});
  await root.getByRole('checkbox',{name:/license terms/}).check();
  await btn('Import model').click();
  await expect(root.getByRole('dialog')).toHaveCount(0);
  expect(requests.at(-1)).toMatchObject({op:'import_model',model:'gguf:example-import',options:{accept_license:true,source:'mine.gguf'}});
  const provider={id:'external:fixture',name:'External provider',runtime:'external',installed:true,roles:['assistant']};
  data.catalog.push(provider);
  await ready('installed');
  await root.getByRole('searchbox').fill('External provider');
  await btn('Test').click();
  await expect(root.getByText('The provider will receive a test prompt.')).toBeVisible();
  await btn('Send test').click();
  await expect(root.getByRole('dialog')).toHaveCount(0);
  expect(requests.at(-1)).toMatchObject({op:'test_model',model:provider.id,options:{allow_external:true}});
  const assistant=root.getByLabel('Editing assistant model');
  await assistant.selectOption(provider.id);
  await root.locator('.mw-assignment').filter({has:page.getByText('Editing assistant',{exact:true})}).getByRole('button',{name:'Apply'}).click();
  await expect(root.getByText(/private content/)).toBeVisible();
  await btn('Apply change').click();
  await expect(root.getByRole('dialog')).toHaveCount(0);
  expect(requests.at(-1)).toMatchObject({op:'assign_processing_model',role:'assistant',model:provider.id,options:{allow_external:true}});
  await ready('performance');
  await expect(root.locator('select').first().locator('option[value="external:fixture"]')).toHaveCount(0);
  expect(new Set(requests.map(r=>r.operation_key)).size).toBe(requests.length);
  await page.setViewportSize({width:360,height:740});
  data.catalog.push({id:'whisper',name:'Whisper large-v3-turbo',runtime:'whisper',roles:['transcription'],installed:true});
  data.recommendations.push({role:'transcription',model:'whisper'});
  await ready();
  await expect(root.getByLabel('Transcription model')).toHaveValue('whisper');
  await expect(root.getByRole('combobox')).toHaveCount(2);
  expect(await page.evaluate(()=>document.documentElement.scrollWidth)).toBeLessThanOrEqual(360);
  data.preferences.quality='manual';
  await ready();
  await expect(root.getByLabel('Transcription model')).toHaveValue('');
  await expect(choice).toHaveValue(provider.id);
  await expect(root.getByText('Recommended for this computer')).toHaveCount(0);
  data.admin=false;
  for(const view of ['installed','advanced','performance','browse','downloads','recommended']){
    await ready(view);
    await expect(root.getByRole('button')).toHaveCount(view==='recommended'?0:1);
    if(view!=='recommended')await expect(btn('Refresh')).toBeVisible();
    expect(await page.evaluate(()=>document.documentElement.scrollWidth),'mobile overflow on '+view).toBeLessThanOrEqual(360);
  }
  expect(errors).toEqual([]);
}finally{await browser.close();}
