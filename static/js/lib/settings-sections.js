import {setupAgentConnection} from './agent-connection.js';

// Tabs keep the existing form DOM and worker streams alive while changing panels.
export function sectionURL(href, section) {
 const url=new URL(href);
 url.searchParams.set('section',section);
 url.searchParams.delete('msg'); url.searchParams.delete('err');
 url.hash='';
 return url.pathname+url.search;
}

export function applySection(root, section) {
 const tabs=[...root.querySelectorAll('[data-section-tab]')];
 if(!tabs.some(tab=>tab.dataset.sectionTab===section)) return false;
 root.dataset.sectionSelected=section;
 const picker=root.querySelector?.('[data-settings-picker]');
 if(picker) picker.value=section;
 for(const tab of tabs) {
  const selected=tab.dataset.sectionTab===section;
  tab.setAttribute('aria-selected',String(selected)); tab.tabIndex=selected?0:-1;
 }
 for(const panel of root.querySelectorAll('[data-section-panel]')) {
  panel.hidden=!panel.dataset.sectionPanel.split(' ').includes(section);
  if(!panel.hidden) for(const lazy of panel.querySelectorAll?.('[data-section-lazy]')||[]) lazy.dispatchEvent(new Event('rewind-section-reveal'));
 }
 return true;
}

export function matchesSetting(query, ...parts) {
 const text=parts.join(' ').toLowerCase().replace(/[_.-]/g,' ');
 return query.trim().toLowerCase().split(/[\s_.-]+/).every(word=>text.includes(word));
}

// Only public labels and aliases belong in search, never field values.
export function personalSettingMatches(field, query, section) {
 return matchesSetting(query, section, field.dataset.settingsLabel, field.dataset.settingsKeywords || '');
}

export function updateWebhookReceiver(select) {
 const label=select.form?.querySelector('[data-webhook-key]');
 if(!label)return;
 label.hidden=select.value!=='grok_bot';
 label.querySelector('input').disabled=label.hidden;
}

// Index labels and keys only. Values may contain account data or secrets.
function showSettingResults(input) {
 const root=input.closest('[data-section-workspace]');
 const results=root.querySelector('[data-settings-results]');
 const status=root.querySelector('[data-settings-status]');
 results.replaceChildren();
 results.hidden=!input.value.trim();
 status.textContent='';
 if(results.hidden)return;
 function add(section,label,field) {
  const button=document.createElement('button');
  button.type='button';
  button.textContent=label;
  button.addEventListener('click',()=>{
   if(!window.RewindSections.select(root,section,'push'))return;
   input.value='';
   showSettingResults(input);
   const target=field||root.querySelector('[data-section-tab][aria-selected="true"]');
   const visible=target.getClientRects().length ? target : root.querySelector('[data-settings-picker]');
   visible?.focus({preventScroll:true});
   visible?.scrollIntoView({block:'center'});
  });
  results.append(button);
 }
 for(const tab of root.querySelectorAll('[data-section-tab]')) {
  const section=tab.dataset.sectionTab;
  const title=tab.textContent.trim();
  if(matchesSetting(input.value,title))add(section,title);
  const panel=root.querySelector('[data-section-panel="'+section+'"]');
  for(const field of panel?.querySelectorAll('[data-settings-label]')||[]) {
   if(personalSettingMatches(field,input.value,title))add(section,title+' · '+field.dataset.settingsLabel,field);
  }
  for(const field of panel?.querySelectorAll('[id^="setting-"]')||[]) {
   const label=field.closest('label')?.querySelector('span')?.textContent.trim();
   if(label&&matchesSetting(input.value,title,label,field.id.slice(8)))add(section,title+' · '+label,field);
  }
 }
 const count=results.childElementCount;
 if(!count) {
  const note=document.createElement('p');
  note.textContent=root.querySelector('#live-settings[data-init]')?'Loading settings…':'No settings found. Try another name or key.';
  results.append(note);
  status.textContent=note.textContent;
 } else status.textContent=count===1?'1 setting found':count+' settings found';
}

if(typeof document!=='undefined') {
 document.addEventListener('input',event=>{
  if(event.target.matches?.('[data-settings-search]'))showSettingResults(event.target);
 });
 document.addEventListener('change',event=>{
  if(event.target.matches?.('[data-webhook-delivery]'))updateWebhookReceiver(event.target);
  if(event.target.matches?.('[data-settings-picker]'))window.RewindSections.select(event.target.closest('[data-section-workspace]'),event.target.value,'push');
 });
 document.addEventListener('keydown',event=>{
  const search=event.target.closest?.('.settings-search');
  if(!search)return;
  const input=search.querySelector('[data-settings-search]');
  if(event.key==='Escape'){
   event.preventDefault();input.value='';showSettingResults(input);input.focus();return;
  }
  const choices=[...search.querySelectorAll('[data-settings-results] button')];
  if(!choices.length)return;
  if(event.key==='Enter'&&event.target===input){ event.preventDefault(); choices[0].click(); }
  if(event.key==='ArrowDown'||event.key==='ArrowUp') {
   event.preventDefault();
   const i=choices.indexOf(event.target)+(event.key==='ArrowDown'?1:-1);
   (choices[i]||input).focus();
  }
 });
 document.addEventListener('datastar-fetch',event=>{
  const workbench=event.detail?.el?.closest?.('[data-section-lazy="fonts"]');
  if(workbench&&['error','retrying','retries-failed'].includes(event.detail?.type)) {
   delete workbench.dataset.fontsLoaded;
   window.__dsAPI?.mergePatch({_fontsLoadError:true});
  }
 });
 function sectionBase(href) { const url=new URL(href); for(const key of ['section','msg','err'])url.searchParams.delete(key);return url.pathname+url.search; }
 function bootSections() {
  document.querySelectorAll('[data-section-workspace]').forEach(root=>{
   root.dataset.sectionBase ||= sectionBase(location.href);
   const legacy=location.hash.startsWith('#settings-')?location.hash.slice('#settings-'.length):'';
   applySection(root,legacy||root.dataset.sectionSelected);
  });
 }
 window.RewindSections = {
  select(root, section, historyMode='replace') {
   if(!root||!applySection(root,section))return false;
   const url=sectionURL(location.href,section);
   if(url!==location.pathname+location.search)history[historyMode==='push'?'pushState':'replaceState']({...history.state},'',url);
   return true;
  },
  restore(href) {
   const url=new URL(href);
   const root=[...document.querySelectorAll('[data-section-workspace]')].find(root=>root.dataset.sectionBase===sectionBase(href));
   if(!root)return false;
   const first=root.querySelector('[data-section-tab]')?.dataset.sectionTab;
   return applySection(root,url.searchParams.get('section')||first);
  },
 };
 document.addEventListener('click',event=>{
  const tab=event.target.closest('[data-section-tab]');
  const root=tab?.closest('[data-section-workspace]');
  if(!root||!applySection(root,tab.dataset.sectionTab)) return;
  history.pushState({...history.state},'',sectionURL(location.href,tab.dataset.sectionTab));
 });
 document.addEventListener('keydown',event=>{
  const tab=event.target.closest('[data-section-tab]');
  const root=tab?.closest('[data-section-workspace]');
  if(!root)return;
  const vertical=tab.closest('[role="tablist"]')?.getAttribute('aria-orientation')==='vertical';
  const prev=vertical?'ArrowUp':'ArrowLeft', next=vertical?'ArrowDown':'ArrowRight';
  if(![prev,next,'Home','End'].includes(event.key))return;
  const tabs=[...root.querySelectorAll('[data-section-tab]')];
  let index=tabs.indexOf(tab);
  index=event.key==='Home'?0:event.key==='End'?tabs.length-1:(index+(event.key===next?1:-1)+tabs.length)%tabs.length;
  event.preventDefault(); tabs[index].click(); tabs[index].focus();
 });
 // Runtime settings can be patched independently of the containing page.
 let queued=false;
 const observer=new MutationObserver(records=>{
  if(records.every(record=>record.target.closest?.(".settings-search")))return;
  if(queued) return;
  queued=true; queueMicrotask(()=>{queued=false;bootSections();const input=document.querySelector("[data-settings-search]");if(input?.value)showSettingResults(input)});
 });
 function start(){
  bootSections(); observer.disconnect();
  setupAgentConnection(document.getElementById('connect-agent'));
  document.querySelectorAll('[data-webhook-delivery]').forEach(updateWebhookReceiver);
  const instance=document.querySelector('[data-section-workspace="instance"]');
  if(instance)observer.observe(instance,{childList:true,subtree:true});
 }
 if(document.readyState==='loading') document.addEventListener('DOMContentLoaded',start,{once:true});else start();
 window.addEventListener('rewind:page-ready',start);
}
