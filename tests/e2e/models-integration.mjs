// Invoked by TestModelWorkspacePostgresBrowser with its own database and isolated ML fixture.
import {chromium,expect} from '@playwright/test';
const [baseURL]=process.argv.slice(2);
if(!/^http:\/\/127\.0\.0\.1:\d+$/.test(baseURL))throw Error('Requires isolated local test server.');
const browser=await chromium.launch();
const page=await browser.newPage({baseURL});
const root=page.locator('#model-workspace');
page.setDefaultTimeout(10000);
const errors=[];
page.on('pageerror',e=>errors.push(e.message));
page.on('response',r=>{if(r.url().includes('/api/v1/')&&r.status()>=400)errors.push(r.url()+' '+r.status());});
const ready=async(view='recommended')=>{
  await page.goto('/models?view='+view);
  await expect(root.locator('[data-mw-page]')).toHaveAttribute('aria-busy','false');
  await expect(root.locator('[data-mw-message]')).toBeEmpty();
};
const click=name=>root.getByRole('button',{name,exact:true}).click();
try{
  await ready();
  await click('Scan hardware');
  await expect(root.getByText('Hardware scan saved.')).toBeVisible();
  await ready('advanced');
  await root.getByLabel('Processing goal').selectOption('quality');
  await click('Save preferences');
  await expect(root.getByText(/Preferences saved/)).toBeVisible();
  await ready();
  const assistant=root.locator('.cw-panel').filter({has:page.getByRole('heading',{name:'Editing assistant'})});
  await assistant.getByRole('button',{name:'Test',exact:true}).click();
  const use=assistant.getByRole('button',{name:'Use model'});
  await expect(use).toBeVisible({timeout:15000});
  await use.click();
  await click('Apply change');
  await expect(root.getByText('Editing assistant changed.')).toBeVisible();
  await ready('installed');
  await expect(root.getByLabel('Editing assistant model')).toHaveValue('qwen3.5:9b');
  await ready('performance');
  await expect(root.getByText('Completed',{exact:true})).toBeVisible();
  expect(errors).toEqual([]);
}catch(e){
  console.error(errors,await root.innerText().catch(()=>''));throw e;
}finally{await browser.close();}
