const visualKinds = ['character','skin','expression','style','location','prop','reference','lineup'];
const properties = {
  character: ['person_id','aliases','identity','mannerisms','style_id'],
  skin: ['character_id','clothing','makeup','accessories','style_id'],
  expression: ['character_id','mannerisms'],
  style: ['palette','lighting','linework','composition','negative_prompt','default'],
  location: ['lighting','palette','style_id'],
  prop: ['style_id'],
  reference: ['view','person_id','character_id','skin_id','expression_id','location_id','prop_id','style_id'],
  lineup: [],
};
const states = ['draft','proposed','approved','locked','rejected','superseded'];
const views = ['front','profile','three-quarter','full-body','expression','costume','pose','location','prop','style','other'];
const approved = i => ['approved','locked'].includes(i.status);
const unique = ids => [...new Set(ids.filter(Boolean))];
const isImage = i => i.data.mime?.startsWith?.('image/') || i.data.library_version_id;
const isVideo = i => !isImage(i) && (i.data.video_id || i.data.mime?.startsWith?.('video/'));
const local = i => ['background','clipart'].includes(i.data.provider);
const split = v => v.split(',').map(s => s.trim()).filter(Boolean);

let state;
export default function mountVisual(root,api) {
  const {project,items,esc:html,media} = api;
  const query = new URLSearchParams(location.search);
  const key = [project.id,query.get('person'),query.get('source'),query.get('at_us'),query.get('character'),query.get('shot')].join('/');
  if (state?.key !== key) {
    state = {key, page:query.has('source')?'Capture':query.has('shot')?'Generation':'Gallery',person:query.get('person')||'',character:query.get('character')||'',shot:query.get('shot')||'',selected:[],heights:{},builds:{}};
  }
  const st = state;
  const get = id => project.items?.[id];
  const of = kind => items.filter(i => i.kind === kind);
  const images = items.filter(isImage);
  const assets = items.filter(i => visualKinds.includes(i.kind));
  const generations = of('generation');
  let shot = get(st.shot) || of('shot')[0];
  const selected = st.selected = st.selected.filter(id=>get(id));
  // Shared controls come from the same templ renderers as the rest of Rewind.
  const template = document.getElementById('creative-visual-template').content;
  const clone = key => template.querySelector(`[data-cv="${key}"]`).content.firstElementChild.cloneNode(true);
  let fieldIndex = 0;
  const card = body => {
    const panel = clone('panel');
    panel.querySelector('.ui-panel-body').innerHTML = body;
    return panel.outerHTML;
  };
  const disclosure = (title,body,open=false) => {
    const el = clone('disclosure');
    el.querySelector('summary').textContent=title;
    el.querySelector('.ui-disclosure-body').innerHTML=body;
    el.open = open;
    return el.outerHTML;
  };
  const title = k => k.replace(/_id$/,'').replaceAll('_',' ').replace(/^./,l=>l.toUpperCase());
  const btn = (label,action,id='',primary=false) => {
    const button=clone(primary?'primary':'button');
    button.dataset.v=action;
    button.dataset.id=id;
    button.textContent=label;
    return button.outerHTML;
  };
  function control(type,label,name,set){
    const el=clone(type);
    const field=el.querySelector('input,textarea,select');
    const caption=el.querySelector('label');
    field.id='cv-'+name+'-'+(++fieldIndex);
    field.name=name;
    caption.htmlFor=field.id;
    caption.textContent=label;
    set(field);
    return el.outerHTML;
  }
  const input = (label,k,v='',type='text',attrs={}) => control('field',label,k,el=>{
    el.type=type;
    el.defaultValue=v??'';
    Object.assign(el,attrs);
  });
  const num = (label,k,v=0,attrs={min:0})=>input(label,k,v,'number',attrs);
  const area = (label,k,v='')=>control('textarea',label,k,el=>{el.defaultValue=v||''});
  const check = (label,k,v,checked)=>control('check',label,k,el=>{el.value=v;el.defaultChecked=checked});
  function options(el,choices,current,placeholder){
    if(placeholder)el.append(new Option(placeholder,'',!current,!current));
    for(const i of choices){
      const id=i.id??i;
      el.append(new Option(i.name??i,id,id===current,id===current));
    }
  }
  const choose = (label,k,choices,current,empty=true)=>control('select',label,k,el=>options(el,choices,current,empty?'Choose…':''));
  const image = (id,large=false)=>`<img src="${html(media(id))}" loading="lazy" alt="${html(get(id)?.name||'')}" class="${large?'cv-preview':'cv-still'}">`;
  const form = (name,body,label)=>{
    const submit=clone('submit');
    submit.textContent=label;
    return `<form class="cr-stack" data-vform="${name}">${body}<div class="cr-row">${submit.outerHTML}</div></form>`;
  };
  const $ = selector => root.querySelector(selector);
  const preview = r=>`<img alt="Preview" class="cv-preview" src="data:image/jpeg;base64,${r.media}">`;
  const pics = i=>images.filter(pic=>pic.data[i.kind+'_id']===i.id || i.data.reference_ids?.includes?.(pic.id));
  function field(k,d) {
    const value = d[k]??(k==='person_id'?st.person:k==='character_id'?st.character:'');
    if(k==='default')return check('Use as project style once approved','default','1',value);
    if(k==='view') return choose('View',k,views,value,false);
    if(k==='person_id')return disclosure('Link a person',input('Name, alias or show','person_query')+btn('Search people','people')+'<div class="cr-stack" data-person-results></div>'+input('Person ID',k,value),!!value);
    if(k.endsWith('_id')) return choose(title(k),k,of(k.slice(0,-3)),value);
    return input(title(k),k,Array.isArray(value)?value.join(', '):value);
  }
  function editor(i,kind) {
    const d=i?.data||{};
    const body = `<div class="cr-row"><h3>${i?'Edit':'New'} ${kind}</h3>${btn('Close','close')}</div>
      <div class="cr-grid">${input('Name','name',i?.name||'','text',{required:true})}${choose('Approval','status',states,i?.status||'draft',false)}
      ${kind==='reference'&&!i?choose('Source image','source',images):''}
      ${properties[kind].map(k=>field(k,d)).join('')}${input('Tags','tags',d.tags||'')}</div>
      ${area('Description','description',d.description)}
      ${kind==='lineup'?btn('Edit proportions','lineup',i.id):''}
      ${images.length&&!['reference','lineup'].includes(kind)?disclosure('Attach existing images',`<div class="cr-grid">${images.map(pic=>check(pic.name+' · '+pic.status,'reference_ids',pic.id,d.reference_ids?.includes?.(pic.id))).join('')}</div>`):''}`;
    return form('asset',body,'Save '+kind);
  }
  function gallery(){
    const edit = get(st.edit);
    if(st.newKind||edit)return editor(edit,edit?.kind||st.newKind);
    const view=clone('gallery');
    view.querySelector('[name=filter]').defaultValue=st.filter||'';
    options(view.querySelector('[name=kind]'),visualKinds.map(id=>({id,name:title(id)})),st.kind,'All types');
    options(view.querySelector('[name=character]'),of('character'),st.character,'All characters');
    if(!st.person)view.querySelector('[data-v=all]').remove();
    view.querySelector('[data-gallery]').innerHTML=cards();
    return view.outerHTML;
  }
  function cards(){
    const results=assets.filter(i=>{
      const c=i.kind==='character'?i:get(i.data.character_id);
      if(st.person&&c?.data.person_id!==st.person&&i.data.person_id!==st.person)return false;
      if(st.character&&c?.id!==st.character)return false;
      if(st.kind&&st.kind!==i.kind)return false;
      return !st.filter||JSON.stringify([i,c,get(i.data.style_id)]).toLowerCase().includes(st.filter.toLowerCase());
    });
    if(!assets.length)return clone('empty').outerHTML;
    return results.map(i=>{
      const pic=isImage(i)?i:(pics(i).find(approved)||pics(i)[0]);
      const c=get(i.data.character_id);
      return card(`<small>${html(i.kind)} · ${html(i.status)}</small>
        ${pic?image(pic.id):''}<h3>${html(i.name)}</h3>
        ${c?`<small>${html(c.name)} · ${html(c.data.identity||'')}</small>`:''}
        <p>${html(i.data.description||i.data.identity||i.data.clothing||i.data.palette||'')}</p>
        ${i.data.video_id?`<a href="/videos/${encodeURIComponent(i.data.video_id)}?t=${Number(i.data.at_us)/1e6}">Source · ${Number(i.data.at_us)/1e6}s</a>`:''}
        <div class="cr-row">${btn('Edit','edit',i.id)}
        ${approved(i)?'':btn('Approve','approve',i.id)}
        ${i.kind==='character'?btn('Appearances','focus',i.id):''}
        ${pic?btn(selected.includes(pic.id)?'Remove from sheet':'Add to sheet','pick',pic.id):''}
        </div>${isImage(i)?disclosure('Reuse',btn('Save to thumbnail library','library',i.id)):''}`);
    }).join('')||'<p class="cr-muted">No matching assets. Add a character or capture a frame.</p>';
  }
  function capture(){
    const form=clone('capture');
    const {video,archive,seconds}=form.elements;
    options(video,items.filter(isVideo),'','Choose a video');
    archive.defaultValue=query.get('source')||'';
    seconds.defaultValue=Number(query.get('at_us')||0)/1e6;
    form.querySelector('[data-basic]').insertAdjacentHTML('beforeend',field('view',{})+field('character_id',{}));
    const more=properties.reference.filter(k=>!['view','character_id'].includes(k));
    form.querySelector('[data-links]').insertAdjacentHTML('beforeend',more.map(k=>field(k,{})).join(''));
    return form.outerHTML;
  }
  function captureData(f){
    const source_id=f.video||f.archive.trim();
    if(!source_id)throw new Error('Choose a video or enter its archive UUID.');
    const crop=[+f.x,+f.y,+f.width,+f.height];
    const data={source_id,at_us:Math.round(+f.seconds*1e6),name:f.name,tags:f.tags};
    if(crop.join()!=='0,0,1,1')data.crop=crop;
    if(candidate?.at_us===data.at_us && candidate.source_id===source_id)data.observation_id=candidate.observation_id;
    for(const k of properties.reference)if(f[k])data[k]=f[k];
    return data;
  }
  function sheet(){
    if(!images.length&&!shot)return '<p>Capture a reference or add an image to the library to begin a cast sheet.</p>';
    return `<div class="cr-row">${choose('Approved shot references','shot',of('shot'),shot?.id)}
      ${btn('Build shot sheet','autofill')}</div>
      <p>Choose images below, then drag to reorder. Adjust full-body reference heights and builds relative to 1.</p>
      <div class="cr-grid">${selected.map((id,n)=>`<div draggable="true" class="ui-panel cr-stack cv-drag" data-drag="${html(id)}">${image(id)}<h4>${html(get(id).name)}</h4>
      ${num('Height','height',st.heights[id]||1,{min:.5,max:1.5,step:.05})}
      ${num('Build','build',st.builds[id]||1,{min:.5,max:1.5,step:.05})}
      <div class="cr-row">${n?btn('Earlier','earlier',id):''}${btn('Remove','pick',id)}</div></div>`).join('')}</div>
      <div class="cr-row">${input('Lineup name','name',get(st.lineup)?.name||'Cast lineup')}
      ${btn('Contact sheet','sheet')}${btn('Preview lineup','lineup-preview')}${btn('Save lineup','save-lineup','',true)}</div>
      <div data-preview></div><div class="cr-grid">${images.filter(i=>!selected.includes(i.id)).map(i=>`<button class="ui-panel cv-drag" data-v="pick" data-id="${html(i.id)}">${image(i.id)}Add ${html(i.name)} · ${html(i.status)}</button>`).join('')}</div>`;
  }
  const budget=of('generation_budget')[0];
  function generate(){
    const b=budget?.data||{};
    const spent=generations.filter(i=>['submitted','uncertain','complete'].includes(i.data.state)).reduce((n,i)=>n+Number(i.data.cost||0),0);
    const credit=clone('budget');
    const {credits,limit,max_active,paused}=credit.querySelector('form').elements;
    credits.defaultValue=b.credits??0;
    limit.defaultValue=b.limit??0;
    max_active.defaultValue=b.max_active||1;
    paused.defaultChecked=!!b.paused;
    const available=Math.max(0,Math.min(b.limit||0,b.credits||0)-spent);
    credit.querySelector('summary').textContent=`Credit limits · ${available} available · ${spent} reserved or spent${b.paused?' · Paused':''}`;
    const compile=clone('compile');
    options(compile.elements.shot,of('shot'),shot?.id);
    compile.elements.show.defaultValue=shot?.data.show||'';
    return `${shot?compile.outerHTML:'<p>Create a shot in Storyboard first.</p>'}
    ${credit.outerHTML}
    <div data-compiled></div>
    ${generations.length?'<div class="cr-row"><h3>Queue</h3>'+btn('Approve pending drafts','batch')+'</div>':''}
    <div class="cr-grid">${generations.map(i=>{
      const d=i.data;
      const ready=i.status==='approved'&&d.state==='pending';
      const live=['uncertain','submitted'].includes(d.state);
      return card(`<h3>${html(i.name)}</h3><small>${html(d.provider)} · ${html(d.model)} · ${html(i.status)} · ${html(d.state)} · ${html(d.cost??0)} credits</small>
      ${d.provider_status?`<small>${html(d.provider_status)} · ${html(d.step)}/${html(d.steps)}</small>`:''}${isImage(i)?image(i.id):''}
      <details><summary>Prompt and settings</summary><pre class="cv-json">${html(JSON.stringify(d,null,2))}</pre>
      ${(Array.isArray(d.reference_ids)?d.reference_ids:[]).map(id=>`<a href="${html(media(id))}" download>${html(get(id)?.name||id)}</a>`).join(' · ')}</details>
      <div class="cr-row">${!approved(i)&&d.state==='pending'?btn('Approve','approve',i.id):''}
      ${ready?btn(local(i)?'Submit local job':'Reserve & prepare handoff','dispatch',i.id,true):''}
      ${live&&local(i)?btn('Update status','poll',i.id):''}
      ${live&&!local(i)?btn('Download request','manifest',i.id)+btn('Download with references','bundle',i.id)+btn('Mark submitted','submitted',i.id):''}
      ${live&&!local(i)?btn('Confirmed failure','fail',i.id):''}
      ${d.state==='failed'?btn('Retry as draft','retry',i.id):''}
      ${!local(i)&&live||d.state==='complete'?btn('Add take','take',i.id):''}</div>`);
    }).join('')}</div>`;
  }
  function compiled(d){
    return card(form('queue',`<h3>${html(get(d.shot_id)?.name)} · ${html(d.provider)}</h3>
      ${area('Prompt','prompt',d.prompt)}${area('Negative prompt','negative_prompt',d.negative_prompt)}
      <div class="cr-grid">${d.reference_ids.map(id=>image(id)).join('')}</div>
      <div class="cr-grid">${input('Job title','name',get(d.shot_id)?.name)}${num('Estimated credits','cost')}
      ${choose('Wait for','dependency',generations)}</div>`,'Save draft'));
  }
  function review(){
    const job=get(st.job);
    const takes=of('take').filter(i=>i.data.shot_id===shot?.id);
    if(!shot)return '<p>Create a shot in Storyboard first.</p>';
    const video=takes.some(i=>i.data.video_id||get(i.data.media_id)&&isVideo(get(i.data.media_id)));
    const attach=form('take',`<div class="cr-grid">
      ${choose('Shot','shot',of('shot'),shot?.id,false)}${choose('Generation','job',generations.filter(i=>i.data.shot_id===shot?.id),job?.id)}
      ${choose('Uploaded output','media',items.filter(i=>isVideo(i)||isImage(i)),isImage(job||{data:{}})?job.id:'')}
      ${input('Or archive video UUID','video_id')}${input('Provider job ID','job_id',job?.data.job_id)}${input('Take name','name',job?.name||'')}</div>`,'Attach output');
    const tools=video?disclosure('Video inspection settings',`<div class="cr-grid">
      ${choose('Compare against','reference_id',images)}${num('Target aspect ratio','aspect',1.7778,{min:0.01,step:'any'})}
      ${check('Check text with Tesseract','ocr','1',false)}</div>`):'';
    return `${disclosure('Attach a take',attach,!takes.length||!!job)}
      ${video?'<div class="cr-row">'+btn('Play together','play')+btn('Pause all','pause')+'</div>':''}
      ${tools}
      <div class="cr-grid">${takes.map(i=>{
        const d=i.data, id=d.media_id||d.video_id;
        return card(`<h3>${html(i.name)} · ${html(i.status)}</h3>
          ${d.video_id||get(id)&&isVideo(get(id))?`<video controls preload="metadata" class="cv-video" src="${html(media(id))}"></video><audio controls preload="none" class="cv-audio" src="${html(media(id))}"></audio>${btn('Inspect video','inspect',i.id)+btn('Separate sound','sound',i.id)}`:image(id)}
          <div class="cr-row">${[1,2,3,4,5].map(n=>`<button type="button" class="ui-button ui-button-ghost ui-button-icon" data-v="rate${n}" data-id="${html(i.id)}" aria-label="Rate ${n} out of 5">${n<=d.rating?'★':'☆'}</button>`).join('')}</div>
          <div class="cr-row">${approved(i)?btn('Promote to shot','promote',i.id,true):btn('Approve','approve',i.id)}</div>`);
      }).join('')}</div><div data-preview></div>`;
  }
  function render(){
    const pages={Gallery:gallery,Capture:capture,'Cast sheet':sheet,Generation:generate,Takes:review};
    const shell=template.firstElementChild.cloneNode(true);
    const panel=shell.querySelector('[role=tabpanel]');
    for(const tab of shell.querySelectorAll('[role=tab]')){
      const selected=tab.dataset.id===st.page;
      tab.setAttribute('aria-selected',String(selected));
      tab.tabIndex=selected?0:-1;
      if(selected)panel.setAttribute('aria-labelledby',tab.id);
    }
    panel.innerHTML=pages[st.page]();
    root.replaceChildren(shell);
    const drag = root.querySelectorAll('[data-drag]');
    for(const el of drag){
      el.ondragstart=e=>e.dataTransfer.setData('text/plain',el.dataset.drag);
      el.ondragover=e=>e.preventDefault();
      el.ondrop=e=>{
        e.preventDefault();
        const from=selected.indexOf(e.dataTransfer.getData('text/plain')),to=selected.indexOf(el.dataset.drag);
        if(from<0||to<0)return;
        selected.splice(to,0,...selected.splice(from,1));render();
      };
    }
  }
  async function run(fn){
    if(root.dataset.visualBusy)return;
    root.dataset.visualBusy='1';
    const msg=$('[data-msg]');
    if(msg)msg.textContent='Working…';
    try { await fn(); if(msg)msg.textContent=''; }
    catch(error){if(msg)msg.textContent=error.message;api.notify(error.message);}
    finally{delete root.dataset.visualBusy;}
  }
  const fieldValue=k=>$('[name="'+k+'"]')?.value;
  const update=(i,patch)=>api.save({...i,data:{...i.data,...patch}});
  let pending,candidate,candidates=[];

  async function submit(name,f,formData){
    if(name==='asset'){
      const i=get(st.edit),kind=i?.kind||st.newKind;
      const d={...i?.data,description:f.description,tags:split(f.tags)};
      for(const k of properties[kind])d[k]=k==='default'?!!f[k]:k==='aliases'?split(f[k]):f[k];
      if(kind==='reference'&&!i){
        if(!get(f.source))throw new Error('Select a source image or use Capture.');
        const src=get(f.source).data;
        Object.assign(d,{blob:src.blob,library_version_id:src.library_version_id,mime:src.mime,source_id:f.source});
      }
      if(!['reference','lineup'].includes(kind))d.reference_ids=formData.getAll('reference_ids');
      const refs=unique([d.source_id,...properties[kind].filter(k=>k.endsWith('_id')&&k!=='person_id').map(k=>d[k]),...(d.reference_ids||[])]);
      st.newKind=st.edit='';
      return api.save({id:i?.id||api.id(),name:f.name,kind,status:f.status,data:d,refs});
    }
    if(name==='capture'){
      const result=await api.call('visual_capture',captureData(f));
      st.page='Gallery';st.person=st.character=st.kind=st.filter='';
      return api.save(result.value);
    }
    if(name==='budget'){
      return api.save({kind:'generation_budget',name:'Generation budget',id:budget?.id||api.id(),status:'draft',data:{credits:+f.credits,limit:+f.limit,max_active:+f.max_active,paused:!!f.paused}});
    }
    if(name==='compile'){
      pending=(await api.call('visual_compile',{shot_id:f.shot,provider:f.provider,show:f.show,model:f.model,seed:+f.seed,width:+f.width,height:+f.height})).value;
      $('[data-compiled]').innerHTML=compiled(pending);
      return;
    }
    if(name==='queue'){
      const data={...pending,prompt:f.prompt,negative_prompt:f.negative_prompt,cost:+f.cost,dependencies:[f.dependency].filter(Boolean)};
      return api.save({id:api.id(),kind:'generation',name:f.name,status:'draft',refs:unique([...data.source_ids,...data.reference_ids,...data.dependencies]),data});
    }
    if(name==='take'){
      const job=get(f.job);
      if(!f.shot||(!f.video_id&&!f.media))throw new Error('Choose a shot and an output.');
      const media_id=f.video_id?'':f.media;
      const data={shot_id:f.shot,generation_id:f.job,media_id,video_id:f.video_id};
      const take={id:api.id(),kind:'take',name:f.name||'Take',status:'draft',data,refs:unique([f.shot,media_id,f.job])};
      const put=[take];
      st.job='';
      if(job&&job.data.state!=='complete'){
        if(!['submitted','uncertain'].includes(job.data.state))throw new Error('Reserve the request before linking the result.');
        if(local(job))throw new Error('Check local generation status before linking the result.');
        if(!(f.job_id||job.data.job_id))throw new Error('Record the provider job ID to reconcile this handoff.');
        await api.call('visual_reconcile',{id:job.id,expected_revision:project.revision,state:'complete',job_id:f.job_id,media_id,video_id:f.video_id,name:f.name});
        return api.reload();
      }
      return api.save(put);
    }
  }
  async function action(key,id){
    const i=get(id);
    switch(key){
    case 'page':st.page=id;render();$('[role=tab][aria-selected=true]').focus();return;
    case 'new':st.newKind=id;st.edit='';break;
    case 'edit':st.newKind='';st.edit=id;break;
    case 'close':st.newKind=st.edit='';break;
    case 'focus':st.character=id;st.kind='';break;
    case 'all':st.character=st.person='';break;
    case 'people':{
      const r=await api.call('visual_people',{q:fieldValue('person_query')});
      $('[data-person-results]').innerHTML=r.value.map(person=>btn(person.name,'person',person.id)).join('')||'<small>No matches</small>';
      return;
    }
    case 'person':
      $('[name="person_id"]').value=id;
      $('[data-person-results]').closest('details').open=false;
      return;
    case 'approve':return api.save({...i,status:'approved'});
    case 'pick':
      if(selected.includes(id))selected.splice(selected.indexOf(id),1);
      else if(selected.length<16)selected.push(id);
      else throw new Error('A sheet holds up to 16 references.');
      break;
    case 'earlier':
      selected.splice(selected.indexOf(id)-1,0,...selected.splice(selected.indexOf(id),1));break;
    case 'lineup':
      st.lineup=id;st.page='Cast sheet';st.heights={...i.data.heights};st.builds={...i.data.builds};
      selected.splice(0,selected.length,...(i.data.reference_ids||[]));break;
    case 'library':{
      const r=await api.call('visual_library',{id});
      return update(i,{thumbnail_version_id:r.value.library_version_id});
    }
    case 'candidates':{
      const f=Object.fromEntries(new FormData($('[data-vform="capture"]')));
      const args=captureData(f);
      const video_id=get(args.source_id)?.data.video_id||args.source_id;
      const r=await api.call('visual_candidates',{video_id,start_us:args.at_us,person_id:f.person_id||get(f.character_id)?.data.person_id||''});
      candidates=r.value;
      $('[data-candidates]').innerHTML=preview(r)+'<div class="cr-row">'+candidates.map((c,n)=>btn('Select '+(n+1),'candidate',String(n))).join('')+'</div>';
      return;
    }
    case 'candidate':{
      candidate=candidates[Number(id)];
      $('[name="archive"]').value=candidate.source_id;
      $('[name="video"]').value='';
      $('[name="seconds"]').value=candidate.at_us/1e6;
      if(candidate.person_id)$('[name="person_id"]').value=candidate.person_id;
      ['x','y','width','height'].forEach((k,n)=>{$('[name="'+k+'"]').value=Math.floor(candidate.crop[n]*1000)/1000});
      return action('preview','');
    }
    case 'draw-crop':{
      const args=captureData(Object.fromEntries(new FormData($('[data-vform="capture"]'))));
      delete args.crop;
      const frame=await api.call('visual_frame',args);
      $('[data-preview]').innerHTML=`<p>Drag a rectangle on the frame, then preview the crop.</p><div data-crop>${preview(frame)}
        <div hidden></div></div>`;
      const wrap=$('[data-crop]'), box=wrap.querySelector('div'), img=wrap.querySelector('img');
      img.draggable=false;img.style.display='block';
      let start;
      const point=ev=>{
        const b=img.getBoundingClientRect(), clamp=t=>Math.min(1,Math.max(0,t));
        return [clamp((ev.clientX-b.left)/b.width),clamp((ev.clientY-b.top)/b.height)];
      };
      wrap.onpointerdown=ev=>{wrap.setPointerCapture(ev.pointerId);start=point(ev)};
      wrap.onpointermove=ev=>{
        if(!start)return;
        const [x,y]=point(ev), [ox,oy]=start;
        const crop=[Math.min(ox,x),Math.min(oy,y),Math.abs(x-ox),Math.abs(y-oy)].map(n=>Math.floor(n*1000)/1000);
        box.hidden=false;
        ['left','top','width','height'].forEach((key,n)=>{box.style[key]=crop[n]*100+'%'});
        ['x','y','width','height'].forEach((key,n)=>{$('[name="'+key+'"]').value=crop[n]});
      };
      wrap.onlostpointercapture=()=>{start=null};
      return;
    }
    case 'preview':{
      const args=captureData(Object.fromEntries(new FormData($('[data-vform="capture"]'))));
      $('[data-preview]').innerHTML=preview(await api.call('visual_frame',args));
      return;
    }
    case 'sheet':case 'lineup-preview':case 'save-lineup':case 'autofill':{
      const args=key==='autofill'?{shot_id:fieldValue('shot')}:{reference_ids:selected,heights:st.heights,builds:st.builds,lineup:key!=='sheet',name:fieldValue('name')};
      if(key==='save-lineup'){
        const r=await api.call('visual_lineup',args);
        if(st.lineup)r.value.id=st.lineup;
        st.lineup='';st.page='Gallery';st.edit='';st.person=st.character=st.kind='';
        return api.save(r.value);
      }
      const r=await api.call('visual_sheet',args);
      if(key==='autofill'){
        selected.splice(0,selected.length,...r.value.reference_ids);
        st.lineup='';render();
      }
      $('[data-preview]').innerHTML=preview(r);
      return;
    }
    case 'batch':{
      const drafts=generations.filter(i=>['draft','proposed'].includes(i.status)&&i.data.state==='pending');
      if(!drafts.length)throw new Error('No drafts to approve.');
      if(confirm('Approve '+drafts.length+' requests for individual dispatch?'))return api.save(drafts.map(i=>({...i,status:'approved'})));
      return;
    }
    case 'dispatch':
      try{
        await api.call('visual_dispatch',{id,expected_revision:project.revision});
      }finally{await api.reload();}
      return;
    case 'poll':
      await api.call('visual_poll',{id,expected_revision:project.revision});
      return api.reload();
    case 'bundle':{
      const r=await api.call('visual_package',{id,expected_revision:project.revision});
      const a=document.createElement('a');
      a.href=URL.createObjectURL(new Blob([Uint8Array.from(atob(r.media),c=>c.charCodeAt(0))],{type:r.mime}));
      a.download='request-'+id+'.zip';a.click();
      setTimeout(()=>URL.revokeObjectURL(a.href),1000);
      return;
    }
    case 'manifest':{
      const a=document.createElement('a');
      a.href=URL.createObjectURL(new Blob([JSON.stringify(i,null,2)],{type:'application/json'}));
      a.download='request-'+id+'.json';a.click();
      setTimeout(()=>URL.revokeObjectURL(a.href),1000);
      return;
    }
    case 'submitted':{
      const job_id=prompt('Enter the provider job ID after submission.');
      if(job_id?.trim()){
        await api.call('visual_reconcile',{id,expected_revision:project.revision,state:'submitted',job_id:job_id.trim()});
        return api.reload();
      }
      return;
    }
    case 'fail':{
      const reason=prompt('How did you verify the provider did not complete this request? This releases reserved credits.');
      if(reason?.trim()){
        await api.call('visual_reconcile',{id,expected_revision:project.revision,state:'failed',reason});
        return api.reload();
      }
      return;
    }
    case 'retry':{
      const seed=Number(i.data.seed||0)+1;
      return api.save({...i,id:api.id(),status:'draft',name:i.name+' · retry',refs:unique([...(i.refs||[]),id]),data:{...i.data,state:'pending',retry_of:id,seed,job_id:'',provider_status:'',attempt:0}});
    }
    case 'take':st.page='Takes';st.job=id;st.shot=i.data.shot_id;shot=get(st.shot);break;
    case 'promote':{
      const original=get(i.data.shot_id),asset=get(i.data.media_id);
      const patch=asset&&isImage(asset)?{start_frame_id:asset.id,video_id:''}:{video_id:i.data.video_id||asset?.data.video_id||asset?.id,source_in_us:0};
      if(original.status==='locked')throw new Error('Unlock the shot or promote into a draft branch.');
      if(!confirm('Replace this shot’s picture and return the shot to draft for review? Existing Stitch edits remain intact.'))return;
      return api.save({...original,status:'draft',refs:unique([...(original.refs||[]),id]),data:{...original.data,...patch,take_id:id}});
    }
    case 'play':case 'pause':{
      const players=[...root.querySelectorAll('video')];
      if(key==='pause'){players.forEach(p=>p.pause());return;}
      await Promise.all(players.map((p,n)=>{p.currentTime=0;p.muted=n!==0;return p.play();}));
      return;
    }
    case 'sound':{
      const {value}=await api.call('visual_sound',{take_id:id});
      const regions=value.rhythmic_sections.map(r=>(r.start_us/1e6).toFixed(2)+'s at '+r.bpm+' BPM');
      if(confirm('Save a separate audio session in Music & mix? '+value.method+' '+regions.join(', ')))await api.save(value.mix);
      return;
    }
    case 'inspect':{
      const reference_id=fieldValue('reference_id');
      const r=await api.call('visual_inspect',{source_id:i.data.video_id||i.data.media_id,shot_id:i.data.shot_id,aspect:+fieldValue('aspect'),reference_id,ocr:$('[name="ocr"]').checked});
      const report=r.value;
      $('[data-preview]').innerHTML=card(`<h3>${html(i.name)} · ${report.width} × ${report.height}</h3>
      <div class="cr-grid">${preview(r)}${reference_id?image(reference_id,true):''}</div>
      <small>${html(report.method)} OCR · ${html(report.ocr)}. Audio · ${report.has_audio?'present':'absent'}.</small>
      ${report.issues.map(issue=>`<p>${(issue.at_us/1e6).toFixed(2)}s · ${html(issue.kind)} · ${html(issue.suggestion)}</p>`).join('')||'<p>No automatic flags.</p>'}`);
      return;
    }
    default:if(/^rate[1-5]$/.test(key))return update(i,{rating:Number(key.slice(-1))});
    }
    render();
  }
  render();
  root.onkeydown=e=>{
    if(!e.target.matches('[role=tab]'))return;
    const tabs=[...root.querySelectorAll('[role=tab]')], at=tabs.indexOf(e.target);
    const pos={ArrowLeft:at-1,ArrowRight:at+1,Home:0,End:tabs.length-1}[e.key];
    if(pos===undefined)return;
    e.preventDefault();
    tabs[(pos+tabs.length)%tabs.length].click();
  };
  root.onclick=e=>{
    const button=e.target.closest('[data-v]');
    if(!button)return;
    e.preventDefault();
    run(()=>action(button.dataset.v,button.dataset.id));
  };
  root.onsubmit=e=>{
    const name=e.target.dataset.vform;
    if(!name)return;
    e.preventDefault();
    const data=new FormData(e.target);
    run(()=>submit(name,Object.fromEntries(data),data));
  };
  root.oninput=e=>{
    if(e.target.name==='filter'){st.filter=e.target.value;$('[data-gallery]').innerHTML=cards();}
    const id=e.target.closest('[data-drag]')?.dataset.drag;
    if(id)(e.target.name==='height'?st.heights:st.builds)[id]=Number(e.target.value);
  };
  root.onchange=e=>{
    const {name,value}=e.target;
    if(['kind','character'].includes(name)){st[name]=value;$('[data-gallery]').innerHTML=cards();}
    if(name==='shot'){st.shot=value;st.job='';if(st.page==='Takes')mountVisual(root,api);}
  };
}
