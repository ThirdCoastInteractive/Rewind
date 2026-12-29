export function sceneQueryURL(href,query,channel,creator) {
 const url=new URL(href);
 for(const [key,value] of [['q',query],['channel_id',channel],['creator_id',creator]]) {
  if(value)url.searchParams.set(key,value);else url.searchParams.delete(key);
 }
 url.searchParams.delete('reference_id');url.searchParams.delete('err');url.searchParams.delete('msg');
 url.searchParams.set('section','search');
 return url.pathname+url.search;
}
if(typeof window!=='undefined') {
 window.RewindScenes={query(query,channel,creator){
  const path=sceneQueryURL(location.href,query,channel,creator);
  if(path!==location.pathname+location.search)history.pushState({...history.state},'',path);
  const root=document.querySelector('[data-section-workspace="scenes"]');
  if(root){const url=new URL(location.href);url.searchParams.delete('section');root.dataset.sectionBase=url.pathname+url.search;}
 }};
 document.addEventListener('datastar-fetch',event=>{
  if(['error','retrying','retries-failed'].includes(event.detail?.type)&&event.detail?.el?.closest?.('.scenes-workspace')) window.__dsAPI?.mergePatch({visualBusy:false,visualError:'Scene search could not finish. Try again.'});
 });
}
