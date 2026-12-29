// Creator filters keep the form and the surrounding workspace mounted.
if (typeof document !== 'undefined') {
 let pending = null;
 const root = () => document.querySelector('[data-creator-desk-path]');
 function request(href, mode = 'push') {
  const desk = root();
  if (!desk) return false;
  const url = new URL(href, location.href);
  if (url.origin !== location.origin || url.pathname !== desk.dataset.creatorDeskPath) return false;
  const tab=url.searchParams.get('tab') || (['q','lq','from','to','format','avail'].some(key=>url.searchParams.has(key))?'search':'decline');
  if(!['search','decline','ask','duplicates'].includes(tab))return false;
  url.searchParams.set('tab',tab);
  url.searchParams.sort();
  pending = {href:url.pathname+url.search, mode, focus:document.activeElement, label:document.activeElement?.textContent};
  const bridge = desk.querySelector('[data-creator-desk-request]');
  bridge.dataset.url = pending.href;
  desk.querySelector('[data-creator-desk-status]').textContent = 'Updating chart and results…';
  bridge.dispatchEvent(new Event('creator-desk-request'));
  return true;
 }
 window.RewindCreatorDesk = {
  failed(message) {
   root()?.querySelector('[data-creator-desk-status]')?.replaceChildren(document.createTextNode(message));
   pending=null;
  },
  restore(href) { return request(href, 'pop'); },
  applied(href) {
   const clean = value => (value || '').replace(/\?$/, '');
   if (!pending || clean(pending.href) !== clean(href)) return;
   const desk=root();
   if (!desk) return;
   href = clean(href);
   if (pending.mode !== 'pop' && href !== clean(location.pathname+location.search)) history.pushState({...history.state}, '', href);
   desk.dataset.creatorDeskTab=new URL(href,location.href).searchParams.get('tab');
   desk.querySelector('[data-creator-desk-status]').textContent='';
   desk.querySelector('[data-decline]')?.dispatchEvent(new Event('creator-desk-updated'));
   if (pending.focus?.isConnected) pending.focus.focus({preventScroll:true});
   else [...desk.querySelectorAll('#creator-desk-results a')].find(link=>link.textContent===pending.label)?.focus({preventScroll:true});
   pending=null;
  },
 };
 document.addEventListener('click', event=>{
  const link=event.target.closest?.('#creator-desk-tabs a[href], #creator-desk-results a.desk-chip, #creator-desk-results a.desk-col, .creator-search a[href]');
  if (!link || event.button || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
  const url=new URL(link.href);
  if(link.closest('.creator-search'))url.searchParams.set('tab',root().dataset.creatorDeskTab);
  if (request(url.href)) {event.preventDefault();event.stopPropagation();}
 }, true);
 document.addEventListener('submit', event=>{
  const form=event.target.closest?.('.creator-search, [data-creator-desk-form]');
  if (!form) return;
  const url=new URL(form.action,location.href);url.search=new URLSearchParams(new FormData(form)).toString();
  if (request(url.href)) {event.preventDefault();event.stopPropagation();}
 }, true);
 document.addEventListener('datastar-fetch', event=>{
  if (event.detail?.el?.matches?.('[data-creator-desk-request]') && ['error','retrying','retries-failed'].includes(event.detail.type)) root()?.querySelector('[data-creator-desk-status]')?.replaceChildren(document.createTextNode('Chart and results could not update. Try the filter again.'));
 });
}
