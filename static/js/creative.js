import {openFeedback} from './lib/creative-feedback.js';
import visual from './lib/creative-visual.js';
import story from './lib/creative-story.js';
import audio from './lib/creative-audio.js';
import branding from './lib/creative-branding.js';
import {mountBranding} from './lib/branding-library.js';
import research from './lib/creative-research.js';

const base='/api/creative/';
const tabs={home:'Overview',media:'Library',visual:'Cast & visuals',story:'Storyboard',audio:'Music & mix',branding:'Branding',research:'Writing & lore',history:'History'};
const id=()=>crypto.randomUUID?.() || 'asset-'+Array.from(crypto.getRandomValues(new Uint8Array(16)),b=>b.toString(16).padStart(2,'0')).join('');
const esc=v=>String(v??'').replaceAll('&','&amp;').replaceAll('<','&lt;').replaceAll('>','&gt;').replaceAll('"','&quot;').replaceAll("'",'&#39;');
const actor=value=>String(value||"").replace(/^user (.+) [0-9a-f-]{36}$/,"$1");
const states=['draft','proposed','approved','locked','rejected','superseded'];
const opts=(items,selected)=>items.map(i=>`<option value="${esc(i.id)}" ${selected===i.id?'selected':''}>${esc(i.name)}</option>`).join('');
const status=i=>`<span class="cr-status ui-status ui-status-${({approved:'positive',locked:'active',proposed:'warning',rejected:'negative'})[i.status]||'neutral'}" data-state="${esc(i.status)}">${esc(i.status)}</span>`;
const preview=(i,media)=>{
  const url=esc(media(i.id)),m=String(i.data.mime||'');
  if(m.startsWith('audio/'))return `<audio controls preload="none" src="${url}"></audio>`;
  if(m.startsWith('image/')||i.data.library_version_id)return `<img class="cr-thumb" src="${url}" loading="lazy" alt="${esc(i.name)}">`;
  if(m.startsWith('video/')||i.data.video_id)return `<video controls preload="metadata" src="${url}"></video>`;
  return '';
};
async function request(path,body){
  const res=await fetch(base+path,body instanceof File?{method:'POST',body,headers:{'X-Creative-Upload':'1'}}:body===undefined?{}:{method:'POST',body:JSON.stringify(body),headers:{'Content-Type':'application/json'}});
  const result=await res.json().catch(()=>null);
  if(!res.ok||result==null)throw new Error(result?.error||result?.message||'Request failed ('+res.status+')');
  return result;
}

window.mountCreative=async root=>{
  if(!root||root.dataset.bound)return;
  root.dataset.bound='1';
  if(root.hasAttribute('data-branding-library'))return mountBranding(root);
  if(!root.dataset.project)return;
  let project,nonce=0,timer;
  const params=new URLSearchParams(location.search);
  let tab=Object.hasOwn(tabs,params.get('tab'))?params.get('tab'):'home';
  const setURL=()=>history.replaceState(history.state,'','/creative?'+params);
  const notify=message=>{
    const el=root.querySelector('[role=status]');
    if(el){el.textContent=message;clearTimeout(timer);timer=setTimeout(()=>el.textContent='',8500)}
  };
  const guard=fn=>async e=>{e?.preventDefault();try{await fn(e)}catch(err){notify(err.message)}};
  const go=next=>{
    if(!Object.hasOwn(tabs,next))return;
    notify('');tab=next;params.set('tab',tab);setURL();
    if(project)render();
  };
  const nav=root.querySelector('[data-tools]');
  root.addEventListener('creative-tab',e=>go(e.detail));
  nav.addEventListener('keydown',e=>{
    const buttons=[...nav.querySelectorAll('[data-tab]')],i=buttons.indexOf(e.target);
    const next={ArrowLeft:i-1,ArrowRight:i+1,Home:0,End:buttons.length-1}[e.key];
    if(i<0||typeof next!=='number')return;
    e.preventDefault();
    const b=buttons[(next+buttons.length)%buttons.length];
    go(b.dataset.tab);b.focus();
  });
  const reloadButton=root.querySelector('[data-reload]');
  reloadButton.onclick=()=>reload();
  async function reload(){
    const n=++nonce;
    try{
      const data=await request('projects/'+encodeURIComponent(root.dataset.project));
      if(n!==nonce||!root.isConnected)return;
      project=data;render();
    }catch(err){
      if(!project)root.querySelector('#creative-panel').textContent='Could not open this production. Use Refresh to retry.';
      notify(err.message);
    }
  }
  function render(){
    const target=project, pid=target?.id, route='projects/'+pid;
    const items=Object.values(target?.items||{});
    const media=key=>base+'media/'+encodeURIComponent(key)+'?project='+pid;
    const call=(action,params={})=>request(route+'/run/'+encodeURIComponent(action),params);
    const save=async (rows,remove=[],extra={})=>{
      const put=Array.isArray(rows)?rows:[rows];
      const summary=put.map(i=>i.name).join(', ').slice(0,100)||'Remove items';
      if(!body.isConnected||project!==target)throw new Error('The production has changed. Reload to continue.');
      const p=await request(route,{expected_revision:target.revision,operation_key:id(),summary,put,delete:remove,...extra});
      if(project===target){project=p;render();notify('Saved revision '+p.revision)}
      return p;
    };
    root.querySelectorAll('audio,video').forEach(el=>el.pause());
    root.querySelector('[data-title]').textContent=target.name;
    root.querySelector('[data-revision]').textContent='Rev '+target.revision;
    root.querySelector('[data-switch] option:checked').textContent=target.name;
    reloadButton.textContent='Refresh';
    reloadButton.classList.remove('ui-button-primary');
    reloadButton.classList.add('ui-button-ghost');
    nav.querySelectorAll('[data-tab]').forEach(b=>{
      const selected=b.dataset.tab===tab;
      b.tabIndex=selected?0:-1;b.setAttribute('aria-selected',String(selected));
    });
    const panel=root.querySelector('#creative-panel');
    panel.setAttribute('aria-labelledby','creative-tab-'+tab);
    const body=document.createElement('div');
    body.className='cr-stack cr-main';
    panel.replaceChildren(body);
    const api={project:target,items,esc,id,notify,go,call,save,media,reload,guard,opts,status,preview:i=>preview(i,media),request};
    Promise.resolve().then(()=>({visual,story,audio,branding,research,home:dashboard,media:library,history:revisions})[tab](body,api)).catch(e=>notify(e.message));
  }
  await reload();
  const poll=setInterval(async()=>{
    if(!root.isConnected){clearInterval(poll);return}
    if(document.hidden||!project)return;
    try{
      const current=(await request('projects')).find(p=>p.id===project?.id);
      if(current&&current.revision>project.revision){
        const button=root.querySelector('[data-reload]');
        if(button){button.textContent='Load revision '+current.revision;button.classList.replace('ui-button-ghost','ui-button-primary')}
      }
    }catch{/* Keep unsaved work during a network interruption. */}
  },20000);
};

function dashboard(root,api){
  const {project,items,save,go,guard}=api;
  const blocked=i=>i.kind==='task'&&i.refs?.some(r=>!['approved','locked'].includes(project.items[r]?.status));
  root.append(document.querySelector('#creative-overview').content.cloneNode(true));
  root.querySelector('[name=refs]').innerHTML=opts(items);
  const kinds=[...new Set([...items.map(i=>i.kind),'task','generation','export'])].sort();
  root.querySelector('[data-kinds]').insertAdjacentHTML('beforeend',opts(kinds.map(id=>({id,name:id.replaceAll('_',' ')}))));
  for(const stat of root.querySelectorAll('[data-filter]')){
    const k=stat.dataset.filter;
    stat.querySelector('strong').textContent=items.filter(i=>k==='proposed'?i.status===k:i.kind===k).length;
  }
  root.querySelector('[data-work]').onsubmit=guard(async e=>{
    const f=new FormData(e.target),{name,kind,owner,priority,start,end,region,quote}=Object.fromEntries(f);
    const data={owner,priority:+priority,quote};
    if(start)data.start_us=Math.round(start*1e6);
    if(end)data.end_us=Math.round(end*1e6);
    if(region)data.region=region.split(',').map(Number);
    await save({id:id(),kind,name,data,refs:f.getAll('refs')});
  });
  const activity=root.querySelector('[data-activity]');
  async function refresh(offset=0){
    const {value:v}=await api.call('dashboard',{media_offset:offset});
    if(!activity.isConnected)return;
    if(v.overview.revision!==project.revision){
      activity.innerHTML='<div class="cr-row">A collaborator saved a newer revision. <button class="ui-button ui-button-secondary ui-button-sm" data-refresh>Load changes</button></div>';
      activity.querySelector('button').onclick=api.reload;
      return;
    }
    const links=v.timelines.map(t=>`<a href="/stitch/${encodeURIComponent(t.stitch_id)}">${api.esc(t.title)}</a> · Rev ${t.revision} · ${api.esc(t.status||'No export yet')} ${t.progress? t.progress+'%':''}`);
    const missing=v.missing_ids.map(k=>api.esc(project.items[k].name));
    root.querySelector('[data-filter="export"] strong').textContent=v.timelines.filter(t=>t.export_id).length+items.filter(i=>i.kind==='export').length;
    activity.innerHTML=`<div class="cr-row"><strong>Latest activity</strong> ${api.esc(v.recent[0]?.Summary)} <span class="cr-muted">${api.esc(actor(v.recent[0]?.Actor))}</span>
      ${missing.length?'<strong>Unavailable media · '+missing.join(', ')+'</strong>':''}
      ${v.media_total>100?'<button class="ui-button ui-button-secondary ui-button-sm" data-next>Check next group of sources</button>':''}</div>
      ${links.length?'<div class="ui-panel cr-card cr-stack" data-timelines><h3>Stitch timelines & exports</h3>'+links.map(l=>'<div>'+l+'</div>').join('')+'</div>':''}`;
    const next=activity.querySelector('[data-next]');
    if(next)next.onclick=guard(()=>refresh(offset+100<v.media_total?offset+100:0));
  }
  refresh().catch(e=>api.notify(e.message));
  root.querySelector('[data-filter="export"]').addEventListener('click',()=>activity.querySelector('[data-timelines]')?.scrollIntoView());
  const search=root.querySelector('input[type=search]'),filter=root.querySelector('[data-kinds]'),list=root.querySelector('[data-list]');
  function show(){
    const rows=items.filter(i=>(!filter.value||filter.value===i.kind||filter.value===i.status)&&[i.name,i.kind,i.data.owner].join(' ').toLowerCase().includes(search.value.toLowerCase())).sort((a,b)=>Number(!!blocked(a))-Number(!!blocked(b))||(b.data.priority||0)-(a.data.priority||0));
    list.innerHTML=rows.map(i=>`<article class="cr-row cr-item" data-key="${esc(i.id)}"><span class="cr-muted">${esc(i.kind)}</span><strong>${esc(i.name)}</strong>${status(i)}${blocked(i)?'<span>Waiting on dependencies</span>':''}
       ${i.data.owner?`<span>${esc(i.data.owner)}</span>`:''}${i.kind==='task'?'<button class="ui-button ui-button-secondary ui-button-sm" data-claim>Assign</button>':''}
       <select class="ui-control" aria-label="Approval for ${esc(i.name)}">${opts(states.map(s=>({id:s,name:s})),i.status)}</select>
       <details><summary>Inspect & revise</summary><small>${esc(i.id)} · ${esc((i.refs||[]).map(k=>project.items[k]?.name).join(', '))}</small>
       <form class="cr-stack"><label class="ui-field-label">Name<input class="ui-control" name="name" required value="${esc(i.name)}"></label><label class="ui-field-label">Properties<textarea class="ui-control" name="data" rows="7">${esc(JSON.stringify(i.data,null,2))}</textarea></label>
       <label class="ui-field-label">Linked items<select class="ui-control" multiple name="refs">${items.filter(x=>x.id!==i.id).map(x=>`<option ${i.refs?.includes(x.id)?'selected':''} value="${esc(x.id)}">${esc(x.name)}</option>`).join('')}</select></label>
       <div class="cr-row"><button class="ui-button ui-button-secondary ui-button-sm">Save changes</button><button class="ui-button ui-button-secondary ui-button-sm" type="button" data-remove>Remove</button></div></form></details></article>`).join('')||'<p class="cr-muted">No matching items.</p>';
    list.querySelectorAll('article').forEach(row=>{
      const i=project.items[row.dataset.key];
      row.querySelector('select').onchange=guard(e=>save({...i,status:e.target.value}));
      row.querySelector('form').onsubmit=guard(e=>{
        const f=new FormData(e.target);
        return save({...i,name:f.get('name'),data:JSON.parse(f.get('data')),refs:f.getAll('refs')});
      });
      row.querySelector('[data-remove]').onclick=guard(()=>save([],[i.id]));
      const claim=row.querySelector('[data-claim]');
      if(claim)claim.onclick=guard(()=>{const owner=prompt('Assign to',i.data.owner||'');if(owner!==null)return save({...i,data:{...i.data,owner}})});
    });
  }
  root.querySelectorAll('[data-filter]').forEach(b=>b.onclick=()=>{filter.value=b.dataset.filter;show()});
  search.oninput=filter.onchange=show;show();
  const item=new URLSearchParams(location.search).get('item');
  const row=item&&[...list.querySelectorAll('[data-key]')].find(el=>el.dataset.key===item);
  if(row){row.querySelector('details').open=true;row.scrollIntoView({block:'center'})}
}

function library(root,api){
 const {items,project,save,call,guard,request,preview,notify}=api;
 root.append(document.querySelector('#creative-library').content.cloneNode(true));
 root.querySelector('[data-library]').innerHTML=items.filter(i=>i.data.blob||i.data.video_id||i.data.library_version_id||i.data.bed_id).map(i=>`<article class="ui-panel cr-card cr-stack" draggable="true" data-id="${esc(i.id)}">${preview(i)}<strong>${esc(i.name)}</strong><div class="cr-row">${status(i)}<small>${esc(i.kind)}</small></div>
 <small>${esc(i.id)}</small><button class="ui-button ui-button-secondary ui-button-sm" data-feedback>Review & comment</button>${!i.data.video_id&&(i.data.blob||i.data.bed_id)&&!String(i.data.mime).startsWith('image/')?`<button class="ui-button ui-button-secondary ui-button-sm" data-ingest>${i.data.archive_job?'Check archive job':'Add to shared archive for Stitch'}</button>`:''}</article>`).join('');
 root.querySelector('[data-upload]').onsubmit=guard(async e=>{
   const put=[];
   for(const f of e.target.querySelector('input').files){
     notify('Uploading '+f.name);
     const data=await request('upload',f);
     put.push({id:id(),kind:'media',name:f.name,data});
   }
   await save(put);
 });
 root.querySelector('[data-link]').onsubmit=guard(async e=>{
   const {name,video_id}=Object.fromEntries(new FormData(e.target));
   await save({id:id(),name,kind:'media',data:{video_id:video_id.trim(),mime:'video/mp4'}});
 });
 const show=rows=>{
   const output=root.querySelector('[data-results]');
   output.innerHTML=rows.map(i=>`<button class="ui-button ui-button-secondary ui-button-sm" data-add="${esc(i.id)}" ${project.items[i.id]?'disabled':''}>+ ${esc(i.name)}</button>`).join('')||'No matching assets';
   const byID=new Map(rows.map(i=>[i.id,i]));
   output.querySelectorAll('button').forEach(b=>b.onclick=guard(()=>{
     const put=new Map();
     function include(key){if(put.has(key)||project.items[key])return;const i=byID.get(key);if(!i)return;put.set(key,i);i.refs?.forEach(include)}
     include(b.dataset.add);return save([...put.values()]);
   }));
 };
 const selector=root.querySelector('[name=project]');
 request('projects').then(rows=>selector.insertAdjacentHTML('beforeend',opts(rows.filter(i=>i.id!==project.id)))).catch(e=>notify(e.message));
 selector.onchange=guard(async()=>{if(selector.value)show(Object.values((await request('projects/'+selector.value)).items))});
 root.querySelector('[data-find]').onsubmit=guard(async e=>show((await call('library',{q:new FormData(e.target).get('q')})).value));
 root.querySelectorAll('[data-id]').forEach(el=>{
   el.ondragstart=e=>e.dataTransfer.setData('text/plain',el.dataset.id);
   el.querySelector('[data-feedback]').onclick=()=>openFeedback(project.items[el.dataset.id],api);
   const b=el.querySelector('[data-ingest]');
   if(b)b.onclick=guard(async()=>{
     b.disabled=true;notify('Checking archive…');
     try{
       const {value}=await call('archive_media',{id:el.dataset.id,expected_revision:project.revision});
       if(value.status)notify('Ingest '+value.status);else await api.reload();
     }finally{b.disabled=false}
   });
 });
}

async function revisions(root,api){
 const {project,save,guard,request}=api;
 const route='projects/'+project.id;
 const rows=await request(route+'?history=1');
 root.innerHTML=`<h2>Revision history</h2><div class="cr-row"><label class="ui-field-label">Compare with<select class="ui-control">${opts(rows.map(i=>({id:i.Revision,name:'Rev '+i.Revision})),project.revision)}</select></label><span class="cr-muted">Restoring creates a new revision.</span></div><div data-diff></div>${rows.map(i=>`<div class="ui-panel cr-card cr-row"><strong>Rev ${i.Revision}</strong>${esc(i.Summary)} <span class="cr-muted">${esc(actor(i.Actor))} · ${new Date(i.CreatedAt).toLocaleString()}</span><button class="ui-button ui-button-secondary ui-button-sm" data-compare="${i.Revision}">Compare</button>${i.Revision!==project.revision?`<button class="ui-button ui-button-secondary ui-button-sm" data-restore="${i.Revision}">Restore</button>`:''}</div>`).join('')}`;
 root.querySelectorAll('[data-compare]').forEach(b=>b.onclick=guard(async()=>{
  const [a,c]=await Promise.all([b.dataset.compare,root.querySelector('select').value].map(v=>request(route+'?revision='+v)));
  const changes=[...new Set([...Object.keys(a.items),...Object.keys(c.items)])].filter(k=>JSON.stringify(a.items[k])!==JSON.stringify(c.items[k]));
  root.querySelector('[data-diff]').innerHTML=`<h3>${esc(a.name)} · Rev ${a.revision} → ${esc(c.name)} · Rev ${c.revision}</h3>${changes.map(k=>`<details><summary>${esc((a.items[k]||c.items[k]).name)}</summary><div class="cr-grid">${[a,c].map(p=>`<pre>${esc(JSON.stringify(p.items[k]||null,null,2))}</pre>`).join('')}</div></details>`).join('')||'No item changes'}`;
 }));
 root.querySelectorAll('[data-restore]').forEach(b=>b.onclick=guard(()=>save([],[],{restore:+b.dataset.restore,summary:'Restored revision '+b.dataset.restore})));
}
