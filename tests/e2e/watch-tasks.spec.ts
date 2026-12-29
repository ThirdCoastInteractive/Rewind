import {test,expect} from '@playwright/test';
import {login} from './helpers';

// GET-only checks on a deliberately supplied disposable video fixture.
test.describe('Watch and Cut task organization',()=>{
 test.skip(!process.env.E2E_TASK_VIDEO_ID,'Set E2E_TASK_VIDEO_ID to a disposable video fixture');
 test('Watch keeps evidence workspace mounted while selecting lower tasks',async({page})=>{
  await login(page);
  await page.goto(`/videos/${process.env.E2E_TASK_VIDEO_ID}`);
  const tabs=page.getByRole('tablist',{name:'Recording tasks'});
  await expect(page.locator('#watch-panel-details')).toBeVisible();
  await expect(page.locator('#watch-panel-processing')).toBeHidden();
  await tabs.getByRole('tab',{name:'Processing',exact:true}).click();
  await expect(page.locator('#watch-panel-processing')).toBeVisible();
  await expect(page.locator('#watch-panel-details')).toBeHidden();
  await expect(page.getByRole('link',{name:'Open in Cut',exact:true})).toBeVisible();
  await page.goBack();
  await expect(page.locator('#watch-panel-details')).toBeVisible();
 });
 test('Cut task switches and history retain mounted controls and input state',async({page})=>{
  await login(page);
  await page.goto(`/videos/${process.env.E2E_TASK_VIDEO_ID}/cut`);
  const tabs=page.getByRole('tablist',{name:'Cut tasks'});
  await expect(page.locator('#cut-panel-clips')).toBeVisible();
  await expect(page.locator('#cut-panel-export')).toBeHidden();
  await page.evaluate(()=>{
   const control=document.querySelector<HTMLInputElement>('[data-cut-context-title]');
   if(!control)throw new Error('Context title control missing');
   control.value='DOM-only retained draft';
   (window as any).__retainedCutControl=control;
  });
  await tabs.getByRole('tab',{name:'Edit',exact:true}).click();
  await tabs.getByRole('tab',{name:'Edit',exact:true}).press('ArrowRight');
  await expect(tabs.getByRole('tab',{name:'Look',exact:true})).toBeFocused();
  await expect(page.locator('#cut-panel-look')).toBeVisible();
  await page.goBack();
  await expect(page.locator('#cut-panel-edit')).toBeVisible();
  expect(await page.evaluate(()=>document.querySelector('[data-cut-context-title]')===(window as any).__retainedCutControl)).toBe(true);
  await expect(page.locator('[data-cut-context-title]').first()).toHaveValue('DOM-only retained draft');
 });
});
