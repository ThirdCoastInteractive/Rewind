const sec=us=>+(us/1e6).toFixed(3);
const micros=sec=>Math.round(Number(sec)*1e6);
const accepted=i=>['approved','locked'].includes(i.status);
const boxDefaults={heading:[.05,.07,.9,.2],video:[.06,.36,.51,.51],subscribe:[.69,.42,.2,.35]};
export default function branding(root,api){
 const {items,project,call,save,guard,esc,id,opts,status,notify,media}=api;
 const list=items.filter(i=>['bumper','sample'].includes(i.kind));
 const sources=items.filter(i=>i.data.video_id||i.data.bed_id||/^(audio|video)/.test(i.data.mime));
 const images=items.filter(i=>String(i.data.mime).startsWith('image/')||i.data.library_version_id);
 const packages=items.filter(i=>i.kind==='brand'),cards=items.filter(i=>i.kind==='end_card');
 root.append(document.querySelector('#creative-branding').content.cloneNode(true));
 const pick=(group,name,values,none=true)=>{
  const field=root.querySelector('[data-'+group+']').elements.namedItem(name);
  field.innerHTML=(none?'<option value="">None</option>':'')+opts(values);
 };
 pick('rotate','shot_id',items.filter(i=>i.kind==='shot'&&!i.data.music_id&&i.status!=='locked'),false);
 pick('rotate','end_card_id',cards.filter(i=>accepted(i)&&!i.data.music_id));
 pick('rotate','brand_id',packages.filter(accepted));
 pick('extract','source',sources,false);
 pick('package','edit',packages);
 pick('package','links',[...images,...list,...cards],false);
 pick('card','edit',cards);
 pick('card','brand_id',packages.filter(accepted));
 pick('card','image_id',images);
 pick('card','music_id',list);
 pick('card','render_id',sources.filter(i=>i.kind!=='end_card'&&!String(i.data.mime).startsWith('audio/')&&(i.data.video_id||String(i.data.mime).startsWith('video/'))));
 for(const input of root.querySelectorAll('[name=show]'))input.defaultValue=packages.find(accepted)?.data.show||'';
 const cardForm=root.querySelector('[data-card]');
 for(const [k,box] of Object.entries(boxDefaults))box.forEach((v,j)=>{
   const input=cardForm.elements.namedItem(k+j);
   input.defaultValue=String(v);input.required=true;
 });
 const filters=root.querySelector('[data-filters]'),bank=root.querySelector('[data-bank]'),form=root.querySelector('[data-extract]');
 const read=f=>Object.fromEntries(new FormData(f));
 root.querySelector('[data-rotate]').onsubmit=guard(async e=>{
   const f=read(filters);
   const args={...f,...read(e.target),expected_revision:project.revision,operation_key:id(),exclude:list.filter(i=>+i.data.energy<+f.energy).map(i=>i.id)};
   const {value}=await call('brand_attach',{...args,dry_run:true});
   const shot=value.items[args.shot_id],sound=value.items[shot.data.music_id];
   if(!confirm('Use '+sound.name+' on '+shot.name+' and record its rotation?'))return;
   await call('brand_attach',args);await api.reload();
 });
 const audition=async(source,start_us,duration_us)=>{
  const r=await call('preview',{source,start_us,duration_us:Math.min(duration_us,30e6)});
  const a=new Audio('data:'+r.mime+';base64,'+r.media);a.controls=true;
  root.querySelector('[data-audition]').replaceChildren(a);await a.play();
 };
 function showBank(){
  const f=read(filters);
  bank.innerHTML=list.filter(i=>['family','show','mood','vocals'].every(k=>!f[k]||f[k]===i.data[k])&&(!f.length||Math.abs(sec(i.data.duration_us)-(+f.length))<=.5)&&(+i.data.energy||0)>=+f.energy&&[i.name,i.data.speaker,i.data.role].join(' ').toLowerCase().includes(f.search.toLowerCase())).map(i=>`<article draggable="true" data-sound="${esc(i.id)}" class="ui-panel cr-card cr-stack">
   <div class="cr-row"><strong>${esc(i.name)}</strong>${status(i)}</div>
   <small>${esc(i.data.family)} · ${sec(i.data.duration_us)}s · ${esc(i.data.role)} ${esc(i.data.speaker)}</small>
   ${api.preview(i)}<div class="cr-row"><button class="ui-button ui-button-secondary ui-button-sm" data-use>Make variant</button><button class="ui-button ui-button-secondary ui-button-sm" data-star>${i.data.favorite?'★ Favorite':'☆ Favorite'}</button><button class="ui-button ui-button-secondary ui-button-sm" data-block>${i.data.exclude?'Allow':'Exclude'}</button></div></article>`).join('')||'<p class="cr-muted">No matching sounds. Choose Extract a sound to make a cut.</p>';
  bank.querySelectorAll('article').forEach(el=>{
   const i=project.items[el.dataset.sound];
   el.ondragstart=e=>e.dataTransfer.setData('text/plain',i.id);
   el.querySelector('[data-use]').onclick=()=>{
    for(const [k,v] of Object.entries({...i.data,source:i.id,name:i.name,kind:i.kind,start:0,length:sec(i.data.duration_us),family:i.data.family||i.name}))if(form.elements.namedItem(k))form.elements.namedItem(k).value=v;
    window.__dsAPI.mergePatch({creativeBrand:'extract'});
    requestAnimationFrame(()=>form.elements.fit.focus());
   };
   for(const [k,prop] of [['star','favorite'],['block','exclude']])el.querySelector('[data-'+k+']').onclick=guard(()=>save({...i,data:{...i.data,[prop]:!i.data[prop]}}));
  });
 }
 filters.oninput=showBank;showBank();
 filters.onsubmit=guard(async()=>{
  const f=read(filters),{value}=await call('brand_select',{...f,length_us:micros(f.length),exclude:list.filter(i=>+i.data.energy<+f.energy).map(i=>i.id)});
  const out=root.querySelector('[data-pick]');
  out.innerHTML=`<strong>${esc(value.selected.name)}</strong>${api.preview(value.selected)}<button class="ui-button ui-button-secondary ui-button-sm">Record use</button>`;
  out.querySelector('button').onclick=guard(()=>save(value.record));
 });
 form.querySelector('[data-analyze]').onclick=guard(async()=>{
  const f=read(form);notify('Analyzing audio…');
  const {value}=await call('bumper_suggest',{source:f.source,start_us:micros(f.start),duration_us:micros(f.scan),length_us:micros(f.length)});
  const out=form.querySelector('[data-cuts]');
  out.innerHTML=value.map((v,j)=>`<button class="ui-button ui-button-secondary ui-button-sm" type="button" data-n="${j}">▶ ${sec(v.start_us)}s · ${sec(v.duration_us)}s long</button>`).join('')||'No usable passage in range.';
  out.querySelectorAll('button').forEach(b=>b.onclick=guard(()=>{
   const c=value[b.dataset.n];form.elements.start.value=sec(c.start_us);form.elements.namedItem('length').value=sec(c.duration_us);
   return audition(f.source,c.start_us,c.duration_us);
  }));
 });
 form.querySelector('[data-listen]').onclick=guard(()=>{const f=read(form);return audition(f.source,micros(f.start),micros(f.length))});
 form.onsubmit=guard(async()=>{
  const f=read(form);
  const {value}=await call('bumper_extract',{...f,start_us:micros(f.start),duration_us:micros(f.length),fit_us:micros(f.fit),energy:+f.energy,cooldown:+f.cooldown,weight:+f.weight});
  await save(value);
 });
 for(const key of ['package','card']){
  const f=root.querySelector('[data-'+key+']'),card=key==='card',screen=f.querySelector('.cr-screen');
  function fields(){
   const {edit,name,links,...d}=read(f);
   if(card){
    d.audio_included=f.elements.audio_included.checked;
    d.duration_us=micros(d.seconds);delete d.seconds;
    d.font=project.items[d.brand_id]?.data.font||'';
    for(const k of Object.keys(boxDefaults)){d[k]=[0,1,2,3].map(j=>+d[k+j]);for(let j=0;j<4;j++)delete d[k+j]}
   }
   return d;
  }
  function draw(){
   if(!card)return;
   const d=fields();
   screen.style.backgroundImage=d.image_id?'url("'+media(d.image_id)+'")':'';
   screen.innerHTML=Object.keys(boxDefaults).map(k=>{
    const [x,y,w,h]=d[k];
    return `<div class="cr-${k}" style="left:${x*100}%;top:${y*100}%;width:${w*100}%;height:${h*100}%;color:${esc(d.color)}">${esc(k==='heading'?d.title:k==='video'?'Recommended video':'Subscribe')}</div>`;
   }).join('');
  }
  f.oninput=draw;draw();
  if(card)f.querySelector('[data-motion-preview]').onclick=()=>{
   const motion=f.elements.motion.value,heading=screen.querySelector('.cr-heading');
   heading.getAnimations().forEach(a=>a.cancel());
   if(motion==='none')return;
   if(motion==='fade')heading.animate([{opacity:0},{opacity:1}],{duration:360});
   else heading.animate([0,1,-.5,.25,-.25,0,0].map(x=>({transform:'translateX('+x*.012*screen.clientWidth+'px)'})),{duration:360,easing:'steps(6,end)'});
  };
  f.elements.edit.onchange=e=>{
   const item=project.items[e.target.value];if(!item){f.reset();draw();return}
   f.reset();
   if(card)f.elements.motion.value='none';
   f.elements.edit.value=item.id;
   f.elements.namedItem('name').value=item.name;
   for(const [k,v] of Object.entries(item.data)){
    if(card&&k==='duration_us'){f.elements.seconds.value=sec(v);continue}
    if(card&&k==='audio_included'){f.elements.audio_included.checked=!!v;continue}
    if(Array.isArray(v)&&Object.hasOwn(boxDefaults,k))v.forEach((x,j)=>f.elements.namedItem(k+j).value=x);
    else if(k==='animate'&&card&&!item.data.motion)f.elements.motion.value=v?'fade':'none';
    else if(f.elements.namedItem(k))f.elements.namedItem(k).value=v;
   }
   if(!card)for(const o of f.elements.links.options)o.selected=item.refs?.includes(o.value);
   draw();
  };
  if(card)f.elements.brand_id.onchange=e=>{const b=project.items[e.target.value];if(b)f.elements.color.value=b.data.color;draw()};
  f.onsubmit=guard(async()=>{
   const {edit,name}=read(f),data={...project.items[edit]?.data,...fields()};
   if(card)await call('end_card_check',{data});
   const refs=card?[data.image_id,data.music_id,data.brand_id,data.render_id].filter(Boolean):new FormData(f).getAll('links');
   await save({id:edit||id(),kind:card?'end_card':'brand',name,refs,status:'proposed',data});
  });
  const selected=new URLSearchParams(location.search).get('item');
  if(selected&&project.items[selected]?.kind===(card?'end_card':'brand')){
   window.__dsAPI?.mergePatch({creativeBrand:key});
   f.elements.edit.value=selected;
   f.elements.edit.dispatchEvent(new Event('change'));
  }
 }
}
