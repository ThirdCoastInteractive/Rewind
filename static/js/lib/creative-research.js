let workspace;
export default function research(root,api){
 const {items,project,save,call,guard,esc,id,opts,status,preview,notify,media}=api;
 if(workspace?.project!==project.id)workspace={project:project.id};
 const w=workspace;
 const writings=items.filter(i=>['writing','preference','lore'].includes(i.kind));
 const boards=items.filter(i=>i.kind==='board');
 const view=document.getElementById('creative-research-template').content.cloneNode(true);
 view.querySelector('[data-write] [name=item]').insertAdjacentHTML('beforeend',opts(writings,w.active));
 view.querySelector('[data-board] [name=board]').insertAdjacentHTML('beforeend',opts(boards,w.board));
 view.querySelector('[data-source]').innerHTML=opts(items.filter(i=>i.kind!=='board'));
 if(w.boardVisible)view.querySelector('[data-signals]').setAttribute('data-signals','{_writingBoard:true}');
 root.replaceChildren(view);
 root.querySelectorAll('[aria-controls]').forEach(button=>button.addEventListener('click',()=>{
   w.boardVisible=button.getAttribute('aria-controls')==='creative-board';
 }));
 const editor=root.querySelector('[data-write]'),search=root.querySelector('[data-find]'),f=editor.elements;
 function open(){
   w.active=f.namedItem('item').value;
   const i=project.items[w.active],d=i?.data||{};
   f.kind.value=i?.kind||'writing';f.kind.disabled=!!i;
   f.title.value=i?.name||'';f.show.value=d.show||'';f.person_id.value=d.person_id||'';f.body.value=d.text||'';
   const comments=editor.querySelector('[data-comments]');
   const related=items.filter(c=>c.kind==='comment'&&c.refs?.includes(i?.id));
   editor.querySelector('[data-branch]').disabled=!i;
   comments.hidden=!i;
   comments.style.display=i?'':'none';
   if(!i)return;
   comments.querySelector('[data-document-status]').innerHTML=status(i);
   f.note.value='';
   comments.querySelector('[data-thread]').innerHTML=related.map(c=>`<div class="cr-row"><q>${esc(c.data.quote)}</q> ${esc(c.name)} ${c.status==='approved'?'Resolved · revision '+esc(c.data.resolved_revision):`<button class="ui-button ui-button-secondary ui-button-sm" type="button" data-resolve="${esc(c.id)}">Resolve</button>`}</div>`).join('');
   comments.querySelector('[data-comment]').onclick=guard(()=>{
    const quote=f.body.value.slice(f.body.selectionStart,f.body.selectionEnd);
    const start=[...f.body.value.slice(0,f.body.selectionStart)].length,end=start+[...quote].length;
    if(f.body.value!==d.text)throw Error('Save the draft before attaching a selection.');
    return save({id:id(),kind:'comment',name:f.note.value,refs:[i.id],data:{start,end,quote,revision:project.revision}});
   });
   comments.querySelectorAll('[data-resolve]').forEach(b=>b.onclick=guard(()=>{
     const c=project.items[b.dataset.resolve];
     return save({...c,status:'approved',data:{...c.data,resolved_revision:project.revision}});
   }));
 }
 f.namedItem('item').onchange=open;open();
 function write(branch){
  const i=project.items[w.active],k=branch||!i?id():i.id;
  const data={...i?.data,text:f.body.value,show:f.show.value,person_id:f.person_id.value};
  if(branch&&i){data.parent_id=i.id;data.parent_revision=project.revision}
  w.active=k;
  return save({id:k,name:f.title.value+(branch?' · alternate':''),kind:f.kind.value,refs:i?.refs||[],status:'draft',data});
 }
 editor.onsubmit=guard(()=>write(false));
 editor.querySelector('[data-branch]').onclick=guard(()=>write(true));
 editor.querySelector('[data-search]').onclick=()=>{w.boardVisible=false;search.elements.q.value=f.body.value.slice(f.body.selectionStart,f.body.selectionEnd);search.requestSubmit()};
 const board=root.querySelector('[data-board]'),canvas=root.querySelector('.cr-board');
 let pins=[];
 function paint(){
  canvas.innerHTML=pins.map((pin,j)=>{
   const i=project.items[pin.id];if(!i)return '';
   return `<article class="ui-panel cr-card" style="left:${+pin.x||0}px;top:${+pin.y||0}px"><div class="cr-row" data-handle="${j}"><strong>${esc(i.name)}</strong><button class="ui-button ui-button-secondary ui-button-sm" aria-label="Remove pin" data-del="${j}">×</button></div>${preview(i)||`<p>${esc(String(i.data.text||i.data.description||i.data.palette||i.kind).slice(0,140))}</p>`}</article>`;
  }).join('');
  canvas.querySelectorAll('[data-del]').forEach(b=>b.onclick=()=>{pins.splice(+b.dataset.del,1);paint()});
  canvas.querySelectorAll('[data-handle]').forEach(el=>el.onpointerdown=e=>{
   if(e.target.closest('button'))return;
   const pin=pins[+el.dataset.handle],x=e.clientX-pin.x,y=e.clientY-pin.y;
   el.setPointerCapture(e.pointerId);
   el.onpointermove=evt=>{
    pin.x=Math.max(0,evt.clientX-x);pin.y=Math.max(0,evt.clientY-y);
    el.parentElement.style.left=pin.x+'px';el.parentElement.style.top=pin.y+'px';
   };
   el.onlostpointercapture=()=>el.onpointermove=null;
  });
 }
 function openBoard(){
  w.board=board.elements.board.value;const i=project.items[w.board];
  board.elements.title.value=i?.name||'';pins=structuredClone(i?.data.pins||[]);paint();
 }
 board.elements.board.onchange=openBoard;openBoard();
 const position=j=>({x:j%2*226+8,y:Math.floor(j/2)*220+8});
 root.querySelector('[data-pin]').onclick=()=>{const k=root.querySelector('[data-source]').value;if(k&&!pins.some(p=>p.id===k)){pins.push({id:k,...position(pins.length)});paint()}};
 root.querySelector('[data-tidy]').onclick=()=>{pins.forEach((p,j)=>Object.assign(p,position(j)));paint()};
 board.onsubmit=guard(()=>{
  w.board=w.board||id();
  return save({id:w.board,name:board.elements.title.value,kind:'board',refs:pins.map(p=>p.id),data:{pins}});
 });
 const cite=(i,added)=>{
  const d=i.data,time=d.start_us/1e6,end=d.end_us/1e6;
  return `<article class="ui-panel cr-card cr-stack"><small>${esc(d.date)} ${esc(d.episode)} · ${esc(d.speaker||d.show)} ${d.speakers>1?' · multiple speakers':''}</small>
   ${d.audio_rank==='measured'?`<small>Clarity ${esc(d.clarity)} · intensity ${esc(d.intensity)} · music ${esc(d.music_score??'unknown')}</small>`:d.audio_rank==='unavailable'?'<small>Audio unavailable</small>':''}
   ${d.before?`<small>${esc(d.before)}</small>`:''}<strong>${esc(d.text||i.name)}</strong>${d.after?`<small>${esc(d.after)}</small>`:''}
   ${d.video_id?`<video controls preload="none" src="${media(d.video_id)}#t=${time},${end}"></video>
   <div class="cr-row"><a href="/videos/${encodeURIComponent(d.video_id)}?t=${time}">Open at ${time.toFixed(2)}s</a>
   ${String(d.wiki_url).startsWith('/wiki/')?`<a href="${esc(d.wiki_url)}">Wiki</a>`:''}
   ${added?status(i):`<button class="ui-button ui-button-secondary ui-button-sm" data-lore="${esc(i.id)}">Save lore</button>`}<button class="ui-button ui-button-secondary ui-button-sm" data-sample="${esc(i.id)}">Save sample</button></div>`:status(i)}</article>`;
 };
 function bind(scope,rows){
  scope.querySelectorAll('[data-lore]').forEach(b=>b.onclick=guard(()=>save(rows.find(i=>i.id===b.dataset.lore))));
  scope.querySelectorAll('[data-sample]').forEach(b=>b.onclick=guard(async()=>{
   const i=rows.find(x=>x.id===b.dataset.sample),d=i.data;
   const {value}=await call('bumper_extract',{kind:'sample',source:d.video_id,start_us:d.start_us,duration_us:d.end_us-d.start_us,name:i.name,speaker:d.speaker,role:'dialogue',vocals:'Yes'});
   value.refs=[i.id];await save(project.items[i.id]?[value]:[i,value]);
  }));
 }
 const notes=root.querySelector('[data-notes]');notes.innerHTML=writings.filter(i=>i.kind!=='writing').map(i=>cite(i,true)).join('');bind(notes,writings);
 if(!notes.childElementCount)root.querySelector('[data-notes-section]').remove();
 async function find(offset){
  const args={...Object.fromEntries(new FormData(search)),offset,audio_rank:search.elements.audio_rank.checked};
  if(!args.q.trim()&&args.creator_id)return discover(0);
  w.search=args;notify('Searching dialogue…');
  const {value}=await call('callbacks',args);
  const out=root.querySelector('[data-results]');
  out.innerHTML=`<div class="cr-row">${Object.entries(value.recurring).map(([k,n])=>`<button class="ui-button ui-button-secondary ui-button-sm" data-phrase="${esc(k)}">${esc(k)} · ${n} episodes</button>`).join('')}</div>
  <div class="cr-grid">${value.matches.map(i=>cite(i,!!project.items[i.id])).join('')||'No matching performances.'}</div>${value.has_more?'<button class="ui-button ui-button-secondary ui-button-sm" data-more>Next episodes</button>':''}`;
  bind(out,value.matches);
  out.querySelectorAll('[data-phrase]').forEach(b=>b.onclick=()=>{search.elements.q.value=b.dataset.phrase;search.requestSubmit()});
  if(value.has_more)out.querySelector('[data-more]').onclick=guard(()=>find(offset+24));
  notify(value.matches.length+' matches');
 }
 const discovery=root.querySelector('[data-discover]');
 let ranked=[];
 async function discover(offset,phrase=''){
  const args={creator_id:search.elements.creator_id.value.trim(),audio_rank:search.elements.audio_rank.checked,offset,phrase};
  if(!args.creator_id)throw Error('Enter a creator UUID to compare episodes.');
  w.search={...args,q:''};
  discovery.disabled=true;
  notify('Comparing episode transcripts…');
  try{
   const {value}=await call('catchphrases',args);
   if(!phrase)ranked=value.phrases;
   const out=root.querySelector('[data-results]');
   out.innerHTML=`<section class="ui-panel cr-card cr-stack">
    <div class="cr-row"><h3>${value.episode_count} episodes compared</h3>
    ${offset?'<button class="ui-button ui-button-secondary ui-button-sm" data-earlier>Previous episodes</button>':''}
    ${value.has_more?'<button class="ui-button ui-button-secondary ui-button-sm" data-next>Next episodes</button>':''}</div>
    ${value.truncated_episodes?`<small>Reviewed the first 24,000 words of ${value.truncated_episodes} long episodes.</small>`:''}
    <div class="cr-row">${ranked.map(line=>`<button class="ui-button ui-button-secondary ui-button-sm" data-found="${esc(line.phrase)}" aria-pressed="${line.phrase===value.selected}">${esc(line.phrase)} · ${line.episodes} episodes</button>`).join('')||'No repeated phrases in this group.'}</div>
    </section><div class="cr-grid">${value.matches.map(i=>cite(i,!!project.items[i.id])).join('')}</div>`;
   bind(out,value.matches);
   out.querySelectorAll('[data-found]').forEach(b=>b.onclick=guard(()=>discover(offset,b.dataset.found)));
   if(offset)out.querySelector('[data-earlier]').onclick=guard(()=>discover(Math.max(0,offset-12)));
   if(value.has_more)out.querySelector('[data-next]').onclick=guard(()=>discover(value.next_offset));
   notify(value.matches.length+' performances');
  }finally{discovery.disabled=false}
 }
 discovery.onclick=guard(()=>discover(0));
 search.onsubmit=guard(()=>find(0));
 if(w.search){search.elements.q.value=w.search.q;search.elements.creator_id.value=w.search.creator_id;search.elements.audio_rank.checked=!!w.search.audio_rank}
}
