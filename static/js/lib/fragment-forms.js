// Native forms retain progressive enhancement; DataStar owns request cancellation and patches.
if(typeof document!=='undefined'){
 const pending=new Map();
 const open=new WeakMap();
 const owner=kind=>document.querySelector(`[data-fragment-request="${["analyzer-search","analyzer-subject","analyzer-ask"].includes(kind)?"analyzer-search":kind}"]`);
 function fragmentPath(value){
  const url=new URL(value,location.href);
  url.searchParams.sort();
  const query=url.searchParams.toString();
  return url.pathname+(query?`?${query}`:'');
 }
 function request(kind,href,mode='push'){
  const bridge=owner(kind);if(!bridge)return false;
  const url=new URL(href,location.href);if(url.origin!==location.origin)return false;
  const target=fragmentPath(url.href);
  if(["analyzer-search","analyzer-subject","analyzer-ask"].includes(kind)){for(const previous of pending.keys())document.querySelector(`[data-fragment-status="${previous}"]`)?.replaceChildren();pending.clear();}
  pending.set(kind,{target,mode,focus:document.activeElement});bridge.dataset.url=target;bridge.dataset.fragmentTarget=kind;bridge.dataset.fragmentMode=kind==='analyzer-search'&&mode==='pop'?'analyzer-restore':kind;
  document.querySelector(`[data-fragment-status="${kind}"]`).textContent='Loading...';
  bridge.dispatchEvent(new Event('fragment-request'));return true;
 }
 function reconcileForms(kind){
  const selectors=kind.startsWith('analyzer-')?(kind==='analyzer-index'?'#analyzer-index-form':'#analyzer-search-form, #analyzer-subject-form, #analyzer-ask-form'):'#visual-picker-search';
  const restored=owner('analyzer-search')?.dataset.fragmentMode==='analyzer-restore';
  for(const form of document.querySelectorAll(selectors)){
   const all=restored||form.id===`${kind}-form`||(kind==='analyzer-subject'&&form.id==='analyzer-search-form')||kind==='scene-picker';
   // Morph retains dirty properties when an unchanged attribute arrives; committed controls follow the server.
   for(const input of form.querySelectorAll('input')){if(!all&&input.type!=='hidden')continue;if(['checkbox','radio'].includes(input.type))input.checked=input.hasAttribute('checked');else{const value=input.getAttribute('value')||'';if(input.value!==value)input.value=value;}}
   for(const select of form.querySelectorAll('select')){if(!all)continue;const chosen=[...select.options].find(option=>option.hasAttribute('selected'));if(chosen)select.value=chosen.value;}
  }
 }
 const clean=value=>(value||'').replace(/\?$/,'');
 window.RewindFragmentForms={
  clear(kind){document.querySelector(`[data-fragment-status="${kind}"]`)?.replaceChildren();},
  applied(kind,target){const task=pending.get(kind);if(!task||task.failed||clean(task.target)!==clean(target))return;
   const next=clean(target),here=clean(location.pathname+location.search),raw=location.pathname+location.search;
   if(task.mode!=='pop'&&next!==here)history.pushState({...history.state,rewindFragment:kind},'',next);
   else if(raw!==next&&here===next)history.replaceState({...history.state,rewindFragment:kind},'',next);
   reconcileForms(kind);document.querySelector(`[data-fragment-status="${kind}"]`).textContent='';task.focus?.isConnected&&task.focus.focus({preventScroll:true});pending.delete(kind);
  },
  request(kind,href,mode='replace'){return request(kind,href,mode);},
  restore(href){
   const url=new URL(href,location.href);
   if(url.pathname==='/channels/analyze'&&owner('analyzer-search')&&url.searchParams.get('name')===document.querySelector('[data-fragment-form="analyzer-search"] [name=name]')?.value)return request('analyzer-search',href,'pop');
   if(url.pathname==='/channels/analyze'&&!url.searchParams.has('name')&&owner('analyzer-index'))return request('analyzer-index',href,'pop');
   if(url.pathname==='/visual'&&url.searchParams.get('section')==='indexing'&&owner('scene-picker'))return request('scene-picker',href,'pop');return false;
  }
 };
 document.addEventListener('change',event=>{if(event.target.matches?.('#visual-video-picker [name=video_id]')){const input=document.querySelector('#visual-picker-search [name=video_id]');if(input)input.value=event.target.value;const url=new URL(location.href);url.searchParams.set('video_id',event.target.value);url.searchParams.set('section','indexing');history.replaceState({...history.state},'',url.pathname+url.search);}});
 document.addEventListener('submit',event=>{const form=event.target.closest?.('[data-fragment-form]');if(!form)return;const url=new URL(form.action,location.href);url.search=new URLSearchParams(new FormData(form)).toString();if(request(form.dataset.fragmentForm,url.href)){event.preventDefault();event.stopPropagation();}},true);
 document.addEventListener('click',event=>{const link=event.target.closest?.('[data-fragment-form] a[href]');if(!link||event.button||event.ctrlKey||event.metaKey||event.shiftKey||event.altKey)return;const form=link.closest('[data-fragment-form]');if(request(form.dataset.fragmentForm,link.href)){event.preventDefault();event.stopPropagation();}},true);
 document.addEventListener('datastar-fetch',event=>{
  const el=event.detail?.el,kind=el?.dataset?.fragmentTarget;if(!kind)return;
  const type=event.detail.type;
  if(type==='started'){open.set(el,(open.get(el)||0)+1);return;}
  if(type==='finished'){
   if(!open.has(el))return;
   const left=Math.max(0,open.get(el)-1);open.set(el,left);if(left)return;
   const task=pending.get(kind);if(!task||task.failed)return;
   task.failed=true;pending.delete(kind);
   const status=document.querySelector(`[data-fragment-status="${kind}"]`);if(status?.textContent==='Loading...')status.textContent='';
   return;
  }
  if(!['error','retrying','retries-failed'].includes(type))return;
  const task=pending.get(kind);if(task){task.failed=true;pending.delete(kind);}
  const status=document.querySelector('[data-fragment-status="' + kind + '"]');
  if(status){status.replaceChildren(document.createTextNode('Could not update. '));const retry=document.createElement('button');retry.type='button';retry.className='ghost-btn-sm';retry.textContent='Retry';retry.addEventListener('click',()=>request(kind,location.pathname+location.search,'replace'));status.append(retry);}
 });
}
