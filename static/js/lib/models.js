// Rewind computes compatibility, recommendations and readiness on the server.
// The browser collects explicit choices, including acceptance of weight licenses.
export const modelOperations=[
  'get_model_workspace','scan_processing_hardware','get_model_recommendations','browse_model_catalog','get_model_details',
  'estimate_model_resources','plan_model_download','install_model','get_model_downloads','pause_model_download',
  'resume_model_download','cancel_model_download','prioritize_model_download','repair_model_download','benchmark_model',
  'cancel_model_benchmark','compare_models','assign_processing_model','get_model_resource_usage','get_processing_schedule',
  'update_processing_preferences','rollback_model','import_model','remove_model','test_model','unload_model',
  'load_model','consult_processing_model',
];
export const roles = {
  assistant:'Editing assistant', context:'Episode context', discovery:'Candidate discovery',
  judgment:'Clip judgment', writing:'Titles and descriptions', thumbnail:'Thumbnail evaluation',
  review:'Content review', transcription:'Transcription', vision:'Visual indexing',
  audio:'Audio analysis', speakers:'Speaker identification',
};
const levels={compatibility:'Compatibility',performance:'Performance',editorial:'Editorial skills'};
const quality={balanced:'Balanced',quality:'Best quality',fast:'Fast processing',responsive:'Keep this computer responsive',minimal:'Minimize downloads',manual:'Manual editing only'};
const schedules={always:'Whenever resources allow',idle:'When idle',overnight:'Overnight',manual:'Only on request'};
const priorities={balanced:'Balanced',streaming:'Prioritize streaming',editing:'Prioritize editing',background:'Prioritize background work',custom:'Custom'};
const compatibility={fits:'Likely to fit',offload:'Needs offloading',unknown:'Compatibility unknown',unsupported:'Incompatible',busy:'Resources in use'};
const list=v=>Array.isArray(v)?v:[];
const title=v=>String(v??'Unknown').replaceAll('_',' ').replace(/^./, x=>x.toUpperCase());
const task=role=>roles[role]||title(role);
const textDate=v=>v && !isNaN(Date.parse(v))&&Date.parse(v)>0 ? new Date(v).toLocaleString():'No scan recorded';
const label=m=>[(m.name||m.id).replace(/^qwen([\d.]+):(\d+)b$/i,'Qwen $1 $2B'),m.variant].filter(Boolean).join(' · ');
const gguf=m=>['gguf','llama_cpp'].includes(m.runtime)||m.id.startsWith('gguf:');
const supported=(m,action)=>list(m.actions).some(a=>a.name===action&&!a.blocked_reason);
const route=(view,params={})=>'/models?'+new URLSearchParams({view,...params});
const modelAPI='/api/v1/models';
const running=status=>['queued','running','pending','verifying','downloading','installing','waiting','scheduled','resolving','processing','planning','retrying'].includes(status);
const status=v=>v==='completed'?'Completed':title(v);
const finite=n=>typeof n==='number'&&Number.isFinite(n)&&n>=0;
export function size(n) {
  if(!finite(n))return 'Unknown';
  const i=n>0?Math.min(4,Math.max(0,Math.floor(Math.log(n)/Math.log(1024)))):0;
  return new Intl.NumberFormat(undefined,{maximumFractionDigits:1}).format(n/(1024**i))+' '+['B','KiB','MiB','GiB','TiB'][i];
}
export function percent(used,total){
  return finite(used)&&finite(total)&&total>0?Math.max(0,Math.min(100,used/total*100)):null;
}
export function pickerChoices(data,role) {
  const current=data.assignments?.[role];
  const manual=data.preferences?.quality==='manual';
  const suggested=manual?null:list(data.recommendations).find(r=>r.role===role)?.model;
  const choices=list(data.catalog).filter(m=>list(m.roles).includes(role)&&m.compatibility!=='unsupported');
  const rank=m=>m.id===suggested?0:m.id===current?1:m.installed?2:3;
  choices.sort((a,b)=>rank(a)-rank(b));
  return {current,suggested,choices};
}
export function catalogFilter(models,query,role,runtime) {
  const needle=query.trim().toLowerCase();
  return list(models).filter(m=>(!role||list(m.roles).includes(role)) && (!runtime||m.runtime===runtime) &&
    [label(m),m.id,m.description,m.runtime,m.source,m.license].join(' ').toLowerCase().includes(needle));
}
export function safeSource(value) {
  try{
    const u=new URL(value);
    if(['https:','http:'].includes(u.protocol)&&!u.username&&!u.password)return u.href;
  } catch{}
  return null;
}
function el(tag,attrs={},...nodes) {
  const out=document.createElement(tag);
  for(const [k,v] of Object.entries(attrs)){
    if(k.startsWith('aria-')||k.startsWith('data-'))out.setAttribute(k,v);
    else out[k]=v;
  }
  out.append(...nodes.flat(Infinity).filter(n=>n!==undefined&&n!==null&&n!==false));
  return out;
}
const box=(className,...nodes)=>el('div',{className},nodes);
const row=(...nodes)=>box('cw-row',nodes);
const split=(...nodes)=>box('cw-row cw-split',nodes);
const stack=(...nodes)=>box('cw-stack',nodes);
const grid=(...nodes)=>box('cw-grid',nodes);
const panel=(...nodes)=>box('cw-panel cw-stack',nodes);
const section=(heading,...nodes)=>panel(el('h2',{},heading),nodes);
const strong=text=>el('strong',{},text);
const sub=text=>el('h3',{},text);
const note=text=>el('p',{className:'cw-muted'},text);
const badge=(text,kind='')=>el('span',{className:'cw-badge '+kind},text);
const more=(name,...nodes)=>el('details',{},el('summary',{},name),stack(nodes));
const link=(text,href,external=false)=>el('a',{className:'mw-link',href,...(external?{target:'_blank',rel:'noopener noreferrer'}:{})},text);
const field=(heading,control,help='')=>el('label',{},heading,control,help&&el('small',{},help));
const input=(value='',props={})=>el('input',{type:'text',...props,value:value??''});
const toggle=(checkbox,title)=>el('label',{className:'cw-toggle'},checkbox,title);
const checkbox=checked=>el('input',{type:'checkbox',checked:!!checked});
const metric=(name,val)=>box('mw-metric',el('small',{},name),strong(String(val??'Unknown')));
const metrics=(...nodes)=>box('mw-metrics',nodes);
const noData=text=>box('mw-empty',note(text));
function select(options,value) {
  const control=el('select',{},Object.entries(options).map(([key,label])=>el('option',{value:key},label)));
  if(value!=null&&Object.hasOwn(options,value))control.value=value;
  return control;
}
function spaceBar(name,free,total){
  const p=percent(free,total);
  return box('mw-meter',split(strong(name),note(size(free)+' free of '+size(total))),
    p!==null&&el('progress',{max:100,value:100-p,'aria-label':name+' used'}));
}
function hardwareSummary(h={}) {
  const devices=list(h.gpus);
  const workloads=['recording','encoding','processing','editing'].filter(k=>h.active?.[k]||h[k]);
  const memory=(name,free,total)=>spaceBar(name,free||free===0?free:undefined,total||undefined);
  return panel(split(sub('Your computer'),note('Last check · '+textDate(h.observed))),
    grid(
      box('mw-device',el('small',{},'Processing'),strong([h.arch,h.cpus&&h.cpus+' logical CPUs',h.physical_cores&&h.physical_cores+' cores'].filter(Boolean).join(' · ')||'Hardware unavailable'),memory('Memory',h.available,h.ram)),
      devices.length?devices.map((gpu,i)=>box('mw-device',el('small',{},['Graphics',list(h.compute)[i]].filter(Boolean).join(' · ')),strong(gpu.name),memory('Graphics memory',gpu.free,gpu.total))):
        box('mw-device',el('small',{},'Graphics'),strong('No GPU reported'),note('If you expected an accelerator, check Docker access and rescan.')),
      box('mw-device',el('small',{},'Model storage'),strong(h.read_bps?size(h.read_bps)+'/s read speed':'Speed unchecked'),memory('Disk',h.disk_free,h.disk_total))),
    h.remote_ollama&&note('Remote Ollama uses separate hardware. These numbers describe the local ML worker.'),
    workloads.length>0&&note('Active now · '+workloads.map(title).join(' · ')),
    more('Processing details',note('Resources shown are visible to the processing service. A GPU can be visible even if a particular model cannot run on it.'),
      list(h.features).length?note('CPU features · '+h.features.join(', ')):note('CPU features unavailable.'),
      metrics(Object.entries(h.backends||{}).map(([k,v])=>metric(k,v))),h.fingerprint&&note('Hardware fingerprint · '+h.fingerprint)));
}
const adminOnly='An administrator can install, test and assign models.';
const optionsFor=(arr,fn)=>Object.fromEntries(arr.map(m=>[m.id,fn(m)]));
const formatBytes=n=>n>0?size(n):'Unknown';
function resourceEstimate(m) {
  return metrics(metric('Download',m.installed?'Installed':formatBytes(m.download_bytes)),metric('Disk',formatBytes(m.disk_bytes)),
    metric('Memory',formatBytes(m.ram_bytes)),metric('GPU memory',m.vram_bytes===0?'CPU':formatBytes(m.vram_bytes)));
}
function fit(m) {
  const kind=m.compatibility==='unsupported'?'mw-warning':m.compatibility==='fits'?'mw-ok':'';
  return badge(compatibility[m.compatibility]||'Unchecked',kind);
}
function modelFacts(m) {
  const source=safeSource(m.source);
  return stack(note(m.description),resourceEstimate(m),note(m.reason||'Test the model on this computer before assigning it.'),
    row(badge(m.runtime),m.license&&badge(m.license),source?link('Model source',source,true):m.source&&note(m.source)),
    list(m.roles).length>0&&note(list(m.roles).map(task).join(' · ')),
    m.revision&&note('Revision · '+m.revision));
}
function checkedResult(v) {
  return list(v.metrics?.checks).map(check=>box('mw-check',badge(check.passed===true?'Passed':check.passed===false?'Failed':'Unchecked',check.passed===true?'mw-ok':'mw-warning'),
    box('',strong(title(check.name)),check.detail&&note(check.detail))));
}

export async function requestJSON(path,body,signal){
  const response=await fetch(path,{credentials:'same-origin',cache:'no-store',signal,...(body?{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(body)}:{})});
  const data=await response.json().catch(()=>null);
  if(!response.ok||response.redirected||!data)throw Error(data?.error?.message||data?.error||data?.message||
    (response.status===409?'This changed in another window. Refresh before retrying.':'Could not load models. Check your sign-in and connection.'));
  return data;
}
export function modelWorkspace(root) {
  const page=root.querySelector('[data-mw-page]');
  const message=root.querySelector('[data-mw-message]');
  const actions=root.querySelector('[data-mw-actions]');
  const params=new URLSearchParams(location.search);
  const view=params.get('view')||'recommended';
  const tabs=[...root.querySelectorAll('[data-view]')];
  const pending=new Map(),controller=new AbortController();
  const {signal}=controller;
  let data,admin=false,dialog,timer,serial=0,dirty=false,busy=false;
  const find=id=>list(data?.catalog).find(m=>m.id===id);
  const modelName=id=>find(id)?label(find(id)):id||'Unassigned';
  function report(text,error=false) {
    if(signal.aborted)return;
    const host=dialog?.querySelector('[data-mw-feedback]')||message;
    host.setAttribute('role',error?'alert':'status');
    host.textContent=text;
    if(error)host.scrollIntoView?.({block:'nearest'});
  }
  async function send(op,body={}) {
    if(!modelOperations.includes(op))throw Error('Unknown model action. Refresh the page and try again.');
    const digest=JSON.stringify([op,body]);
    const key=pending.get(digest)||crypto.randomUUID?.()||Array.from(crypto.getRandomValues(new Uint8Array(16)),b=>b.toString(16).padStart(2,'0')).join('');
    pending.set(digest,key);
    const result=await requestJSON(modelAPI+'/'+op,{...body,operation_key:key},signal);
    pending.delete(digest);
    return result;
  }
  function action(text,fn,primary=false) {
    const b=el('button',{type:'button',className:primary?'cw-primary':''},text);
    b.onclick=async()=>{
      if(busy||signal.aborted||b.disabled)return;
      busy=true;b.disabled=true;b.setAttribute('aria-busy','true');b.textContent='Working…';
      report('');
      try{await fn();}catch(error){report(error.message,true);}
      finally{busy=false;b.disabled=false;b.removeAttribute('aria-busy');b.textContent=text;}
    };
    return b;
  }
  function closeDialog(){
    dialog?.close();dialog?.remove();dialog=null;
  }
  function showDialog(heading,body,confirm,run) {
    closeDialog();
    const modal=el('dialog',{'aria-labelledby':'mw-heading',className:'mw-dialog'});
    const form=el('form',{className:'cw-stack'},el('h2',{id:'mw-heading'},heading),body,
      el('div',{'data-mw-feedback':'',role:'status','aria-live':'polite'}),
      row(action('Back',closeDialog),confirm&&action(confirm,async()=>{if(form.reportValidity())await run();},true)));
    form.onsubmit=e=>e.preventDefault();
    modal.oncancel=e=>{if(busy)e.preventDefault();};
    modal.onclose=()=>{if(dialog===modal)dialog=null;modal.remove();};
    modal.append(form);root.append(modal);dialog=modal;modal.showModal();
  }
  async function refreshAfter(text){
    closeDialog();dirty=false;report(text);await refresh();
  }
  const one=async(op,body,text)=>{await send(op,body);await refreshAfter(text);};
  async function batch(calls,summary) {
    let done=0;
    for(const [op,body] of calls){
      report('Sending '+(done+1)+' of '+calls.length+' · '+modelName(body.model));
      try{
        await send(op,body);
        done++;
      }
      catch(e){await refreshAfter('');throw Error(done+' of '+calls.length+' accepted. '+e.message);}
    }
    await refreshAfter(summary);
  }
  const downloading=m=>list(data.downloads).some(d=>d.model===m.id&&(running(d.status)||d.status==='paused'));
  const canAssign=m=>m.installed&&m.tested===true&&m.compatibility!=='unsupported';
  const assignment=(role,model)=>({role,model,expected_revision:data.revision,...(find(model)?.runtime==='external'?{options:{allow_external:true}}:{})});
  function changeDefault(role,model,summary){
    showDialog('Change '+task(role).toLowerCase()+'?',stack(note(summary),
      find(model)?.runtime==='external'&&note('This provider can receive private content. Confirm you trust its endpoint.')),
      'Apply change',()=>one('assign_processing_model',assignment(role,model),task(role)+' changed.'));
  }
  function assignmentList(){
    const assigned=data.assignments||{};
    return section('Which model does each job?',note('Use a tested model for each task. Changing a default affects new work.'),
      Object.entries(roles).map(([role,name])=>{
        const eligible=list(data.catalog).filter(m=>canAssign(m)&&list(m.roles).includes(role));
        const inherit=['writing','review','discovery','thumbnail','judgment'].includes(role);
        const off=['speakers','audio'].includes(role);
        const automatic=role==='judgment'?'Use episode context model':'Use assistant model';
        const available=select({'':'Choose a tested model',...(inherit?{'@inherit':automatic}:{}),...(off?{off:'Off'}:{}),...optionsFor(eligible,label)},assigned[role]||'');
        available.setAttribute('aria-label',name+' model');
        return box('mw-assignment',box('',strong(name),note(modelName(assigned[role]))),
          admin&&(eligible.length||off||inherit)?row(available,action('Apply',async()=>{
            if(!available.value)throw Error('Choose a tested model for '+name+'.');
            const model=available.value==='@inherit'?'':available.value;
            const summary=model==='off'?'Turn this feature off.':model?'New work will use '+modelName(model)+'.':automatic+' for new work.';
            changeDefault(role,model,summary);
          })):admin&&note('No tested model available.'));
      }));
  }

  async function install(m,options={},op='install_model'){
    const request={model:m.id,options:{...options}};
    let plan;
    if(gguf(m)){
      report('Checking files for '+label(m)+'…');
      const response=await send('plan_model_download',request);
      plan=response.plan||response;
      if(plan.revision&&op==='install_model')request.options.revision=plan.revision;
    }
    const bytes=plan?.total_bytes||m.download_bytes;
    const needed=plan?.required_bytes??(m.disk_bytes||bytes);
    const free=plan?.free_bytes??data.hardware?.disk_free;
    const blocked=plan?.fits===false||finite(free)&&needed>free;
    const repo=plan?.repo||options.repo;
    const source=safeSource(m.source)||repo&&safeSource('https://huggingface.co/'+repo);
    const accept=checkbox(false);
    accept.required=true;
    const speed=input(data.preferences?.bandwidth_mbps||0,{type:'number',min:0,max:10000,required:true});
    const when=input('',{type:'datetime-local'});
    const importing=op==='import_model';
    const schedulable=gguf(m)&&!importing;
    report('');
    showDialog((importing?'Import ':'Download ')+label(m)+'?',stack(
      strong(formatBytes(bytes)+(importing?' to import':' to download')),
      note('Space needed · '+formatBytes(needed)+'  /  Available · '+size(free)),
      row(badge(plan?.license||m.license||'License unknown'),
        source?link('Review source and terms',source,true):note(m.source||options.source||'Check the publisher’s terms before continuing.')),
      plan?.gated&&note('This repository requires access. Configure REWIND_HF_TOKEN_FILE privately on the processing service.'),
      list(plan?.files).length>0&&more('Included files',plan.files.map(f=>split(f.name,note(size(f.size))))),
      m.reason&&note(m.reason),
      blocked?box('cw-failed','Not enough disk space. Free some storage and try again.'):
        stack(schedulable&&more('Download options',grid(field('Bandwidth limit (Mbps)',speed,'Use 0 for no limit.'),field('Start at local time',when,'Leave blank to start when available.'))),
          toggle(accept,'I’ve reviewed and accept the model license terms.'))),
      blocked?null:importing?'Import model':'Start download',()=>{
        request.options.accept_license=accept.checked;
        if(schedulable)request.options.bandwidth_mbps=Number(speed.value);
        if(schedulable&&when.value)request.options.start_at=new Date(when.value).toISOString();
        return one(op,request,importing?'Import requested.':'Download requested. Your current model stays selected until you switch.');
      });
  }
  const active=m=>data.active?.[m.id]>0;
  function testAction(m){
    const test=()=>one('test_model',{model:m.id,level:'compatibility',...(m.runtime==='external'?{options:{allow_external:true}}:{})},'Test requested.');
    return action('Test',()=>m.runtime==='external'?
      showDialog('Test external connection?',note('The provider will receive a test prompt.'),'Send test',test):test(),!m.tested);
  }
  function modelActions(m){
    const isAssigned=Object.values(data.assignments||{}).includes(m.id);
    if(downloading(m))return link('Follow download',route('downloads'));
    if(!admin)return null;
    const repair=()=>action('Repair',()=>showDialog('Repair '+label(m)+'?',note('Rewind will verify local files and recover damaged parts from their source.'),'Repair model',
      ()=>one('repair_model_download',{model:m.id},'Repair requested.')));
    if(m.needs_repair)return row(note('Local files need repair.'),repair());
    if(!m.installed&&['vision','audio_events','diarize'].includes(m.runtime)&&!supported(m,'install'))return note('Installation is unavailable for this service.');
    if(!m.installed)return m.compatibility==='unsupported'?note('Unavailable on this system.'):
      action('Install',()=>install(m),true);
    const tests=list(data.benchmarks).some(b=>b.model===m.id&&running(b.status));
    const usesLLM=list(m.roles).some(r=>!['transcription','vision','audio','speakers'].includes(r));
    const canRemove=!isAssigned&&!active(m)&&(gguf(m)||supported(m,'remove'));
    const load=m.loaded?'unload':'load';
    return row(
      tests?link('Test in progress',route('performance')):(usesLLM||supported(m,'test'))&&testAction(m),
      usesLLM&&m.runtime!=='external'&&link('Benchmark',route('performance',{model:m.id})),
      supported(m,load)&&!active(m)&&action(m.loaded?'Unload':'Load',()=>one(load+'_model',{model:m.id},m.loaded?'Model unloaded.':'Model loaded.')),
      gguf(m)&&!active(m)&&repair(),
      list(m.actions).filter(a=>a.blocked_reason).map(a=>note(a.label+' · '+a.blocked_reason)),
      canRemove&&action('Remove',()=>showDialog('Remove '+label(m)+'?',note('This deletes local model files. Projects and recordings stay in place.'),'Remove files',
        ()=>one('remove_model',{model:m.id},'Removal requested.'))));
  }
  function card(m,reasons=[]){
    const assigned=Object.entries(data.assignments||{}).filter(([,id])=>id===m.id).map(([role])=>task(role));
    return panel(split(sub(label(m)),fit(m)),
      row(m.installed?badge(m.tested?'Tested':'Installed · untested',m.tested?'mw-ok':''):badge(formatBytes(m.download_bytes)+' download'),
        m.loaded&&badge('Loaded'),active(m)&&badge(data.active[m.id]+' active'),badge(m.runtime)),
      reasons.length?reasons.map(r=>box('',strong(task(r.role)),note(r.reason))):note(m.description),
      assigned.length>0&&note('Default for '+assigned.join(', ')),
      more('Resources and license',modelFacts(m)),modelActions(m));
  }
  // Keep a choice in view while the download or test finishes, even if the
  // live hardware recommendation changes. Only Apply changes the saved model.
  const selections=new Map();
  function picker(role){
    const {current,suggested,choices}=pickerChoices(data,role);
    const heading=split(el('h2',{},task(role)),note(current?'Current · '+modelName(current):'No model selected'));
    if(!choices.length)return panel(heading,note('No compatible models found. Check your hardware in Advanced.'));
    const chosen=el('select');
    for(const [group,models] of [
      ['Recommended',choices.filter(m=>m.id===suggested)],
      ['Installed',choices.filter(m=>m.id!==suggested&&m.installed)],
      ['Available to download',choices.filter(m=>m.id!==suggested&&!m.installed)],
    ]){
      if(models.length)chosen.append(el('optgroup',{label:group},models.map(m=>el('option',{value:m.id},label(m)))));
    }
    const initial=[selections.get(role),suggested,current].find(id=>choices.some(m=>m.id===id));
    if(!initial)chosen.prepend(el('option',{value:''},'Choose a model'));
    chosen.value=initial||'';
    chosen.setAttribute('aria-label',task(role)+' model');
    const next=box('mw-next'),hint=box('mw-hint');
    function update(){
      const m=find(chosen.value);
      next.replaceChildren();
      hint.replaceChildren();
      if(!m)return;
      const transfer=list(data.downloads).find(d=>d.model===m.id);
      const check=list(data.benchmarks).find(b=>b.model===m.id);
      const selected=m.id===current;
      const reason=m.compatibility==='offload'?'Uses some system memory and may run slower.':
        m.compatibility!=='fits'?m.reason:'';
      let control;
      if(transfer&&(running(transfer.status)||transfer.status==='paused')){
        const pct=percent(transfer.completed,transfer.total);
        control=link(status(transfer.status)+(pct===null?'':' · '+Math.floor(pct)+'%'),route('downloads'));
      }else if(check&&running(check.status)){
        control=link('Testing…',route('performance'));
      }else if(m.needs_repair){
        control=modelActions(m);
      }else if(!m.installed){
        if(admin)control=action(m.download_bytes?'Download · '+size(m.download_bytes):'Download',()=>install(m),true);
      }else if(!m.tested){
        if(admin)control=testAction(m);
      }else if(selected){
        control=badge('In use','mw-ok');
      }else if(admin){
        control=action('Use model',()=>changeDefault(role,m.id,'New work will use '+label(m)+'.'),true);
      }
      if(control)next.append(control);
      const guidance=[m.id===suggested&&'Recommended for this computer',reason].filter(Boolean).join(' · ');
      if(guidance)hint.append(note(guidance));
      if(check?.status==='failed'&&!m.tested)hint.append(link('Last test failed. See details',route('performance')));
      else if(transfer?.status==='failed'&&(!m.installed||transfer.action==='test'&&!m.tested))
        hint.append(link('Last '+(transfer.action==='test'?'test':'download')+' failed. See details',route('downloads')));
    }
    chosen.onchange=()=>{selections.set(role,chosen.value);update();};
    update();
    return panel(heading,box('mw-pick',chosen,next),hint);
  }
  function recommended(){
    const h=data.hardware||{};
    const devices=list(h.gpus).map(g=>g.name).filter(Boolean);
    const system=[...devices,h.ram&&size(h.ram)+' RAM',h.disk_free&&size(h.disk_free)+' free'].filter(Boolean);
    return stack(picker('assistant'),picker('transcription'),
      split(note(system.join(' · ')||'Hardware information unavailable'),link('Advanced',route('advanced'))));
  }
  function browse(installed=false){
    const catalog=list(data.catalog).filter(m=>!installed||m.installed);
    const query=input(params.get('q'),{type:'search',placeholder:'Search by name, provider or license'});
    const role=select({'':'All tasks',...roles},params.get('role'));
    const runtime=select({'':'All runtimes',...Object.fromEntries(catalog.map(m=>[m.runtime,m.runtime]))});
    const result=grid(),count=note('');
    function update(){
      const models=catalogFilter(catalog,query.value,role.value,runtime.value);
      count.textContent=models.length+' of '+catalog.length+' models';
      result.replaceChildren(...(models.length?models.map(m=>card(m)):[noData(installed&&!catalog.length?'Nothing installed yet. Choose a recommended model or browse the catalog.':'No matches. Clear the filters or try a different task.')]));
    }
    query.oninput=role.onchange=runtime.onchange=update;update();
    return stack(section(installed?'Installed models':'Model catalog',grid(field('Search',query),field('Task',role),field('Runtime',runtime)),
      split(count,link(installed?'Browse models':'Add a custom model',route(installed?'browse':'advanced')))),result,installed&&assignmentList());
  }

  function downloadCard(d){
    const bytes=d.completed??d.completed_bytes,total=d.total??d.total_bytes;
    const done=percent(bytes,total);
    const active=running(d.status),paused=d.status==='paused',failed=['failed','interrupted'].includes(d.status);
    const managed=d.model?.startsWith('gguf:')||d.runtime==='llama_cpp';
    const body={download_id:d.id,model:d.model};
    const control=(name,op)=>action(name,()=>one(op,body,name+' requested.'));
    const priority=input(d.priority||0,{type:'number',min:-100,max:100,required:true});
    const when=input('',{type:'datetime-local'});
    const limit=input(d.bandwidth_mbps??(d.bandwidth?Math.round(d.bandwidth/125000):data.preferences?.bandwidth_mbps||0),{type:'number',min:0,max:10000,required:true});
    const change=()=>showDialog('Change download order',stack(note(modelName(d.model)),
      field('Priority',priority,'Higher numbers go first.'),field('Bandwidth limit (Mbps)',limit,'Use 0 for no limit.'),field('Start at local time',when,'Leave blank to allow immediate processing.')),
      'Update queue',()=>one('prioritize_model_download',{...body,options:{priority:Number(priority.value),bandwidth_mbps:Number(limit.value),...(when.value?{start_at:new Date(when.value).toISOString()}:{})}},'Queue updated.'));
    return panel(split(sub(modelName(d.model)),badge(status(d.status),failed?'mw-warning':['completed','complete'].includes(d.status)?'mw-ok':'')),
      split(note([title(d.action||'download'),d.file,d.attempt&&'Attempt '+d.attempt].filter(Boolean).join(' · ')),
        total>0&&note(size(bytes)+' of '+size(total)+(done===null?'':' · '+Math.floor(done)+'%'))),
      (active||paused||total>0)&&el('progress',{'aria-label':'Progress for '+modelName(d.model),max:100,...(done===null?{}:{value:done})}),
      d.start_at&&Date.parse(d.start_at)>Date.now()&&note('Scheduled · '+textDate(d.start_at)),
      d.error&&box('cw-failed',d.error),
      admin&&row(active&&control('Pause','pause_model_download'),
        (paused||failed)&&control(paused?'Resume':'Retry','resume_model_download'),
        managed&&(paused||active)&&action('Change priority',change),
        (active||paused||d.status==='interrupted')&&action('Cancel',()=>showDialog('Cancel this operation?',note(modelName(d.model)),'Cancel operation',()=>one('cancel_model_download',body,'Cancellation requested.'))),
        !managed&&failed&&find(d.model)&&link('Check model',route('browse',{q:d.model}))));
  }
  function downloads(){
    const jobs=list(data.downloads);
    const ongoing=jobs.filter(d=>running(d.status)||d.status==='paused');
    const history=jobs.filter(d=>!ongoing.includes(d));
    return stack(section('Downloads and installations',note('Downloads continue after you leave this page. '+(data.preferences?.bandwidth_mbps?'Bandwidth limit · '+data.preferences.bandwidth_mbps+' Mbps.':'')),
      ongoing.length?ongoing.map(downloadCard):noData('The queue is empty.'),row(link('Browse models',route('browse')),link('Change download limits',route('advanced')))),
      history.length>0&&section('Recent operations',history.map(downloadCard)));
  }
  function benchmarkCard(b){
    const m=b.metrics||{};
    const timing=v=>finite(v)?v+' ms':'Unchecked';
    return panel(split(sub(modelName(b.model)),badge(status(b.status),b.status==='failed'?'mw-warning':'')),
      note([levels[b.level]||title(b.level),textDate(b.created_at)].join(' · ')),
      b.error&&box('cw-failed',b.error),
      metrics(metric('Load',timing(m.load_ms)),metric('First token',timing(m.first_token_ms)),metric('Tokens / second',m.tokens_per_second?.toFixed(1)??'Unchecked'),
        metric('Peak GPU memory',formatBytes(m.peak_vram)),metric('Peak memory',formatBytes(m.peak_ram)),metric('Total time',timing(m.elapsed_ms))),
      list(m.checks).length>0&&more('Checks',checkedResult(b)),
      admin&&running(b.status)&&action('Cancel test',()=>one('cancel_model_benchmark',{download_id:b.id},'Cancellation requested.')));
  }
  function performance(){
    const installed=list(data.catalog).filter(m=>m.installed&&m.runtime!=='external'&&list(m.roles).some(r=>!['transcription','vision','audio','speakers'].includes(r)));
    const all=list(data.benchmarks);
    const models=optionsFor(installed,label);
    const chosen=select(models,params.get('model'));
    const compare=select({'':'One model only',...models});
    const level=select(levels,'compatibility');
    const filtering=select({'':'All models',...Object.fromEntries(all.map(b=>[b.model,modelName(b.model)]))});
    const results=grid();
    const search=input('',{type:'search',placeholder:'Episode title'});
    const recording=select({'':'Built-in editorial example'});
    const recordings=grid(field('Search for a recording',search),action('Search episodes',async()=>{
      const {items}=await requestJSON('/api/v1/videos?'+new URLSearchParams({q:search.value,offset:0,limit:40}),null,signal);
      recording.replaceChildren(...select({'':'Built-in editorial example',...optionsFor(list(items),item=>[item.title||'Untitled recording',item.uploader,item.show].filter(Boolean).join(' · '))}).children);
      report(items?.length?'Select a recording for the editorial test.':'No matches. Try another episode title.');
    }),field('Test material',recording,'Optional. Uses private episode material.'));
    recordings.hidden=true;
    level.onchange=()=>{recordings.hidden=level.value!=='editorial';};
    function update(){
      const filtered=all.filter(b=>!filtering.value||filtering.value===b.model);
      results.replaceChildren(...(filtered.length?filtered.map(benchmarkCard):[noData('No results yet. Install a model to run your first test.')]));
    }
    filtering.onchange=update;update();
    function submit(){
      const ids=[chosen.value,compare.value].filter(Boolean);
      if(ids.length===2&&ids[0]===ids[1])throw Error('Pick two different models to compare.');
      const video=level.value==='editorial'&&recording.value;
      const calls=ids.map(model=>['benchmark_model',{model,level:level.value,...(video?{video_id:video}:{})}]);
      return batch(calls,'Tests queued. Results appear below.');
    }
    return stack(admin&&section('Run a test',note('Check that a model works, measure speed or try an editorial task. Results depend on the workload and available memory.'),
      installed.length?stack(grid(field('Model',chosen),field('Compare with',compare),field('Test',level)),recordings,row(action('Start test',submit,true))):
      row(note('Install an assistant model to benchmark it.'),link('Browse models',route('browse')))),
      section('Test history',field('Show results for',filtering),results),
      section('Hardware history',list(data.scans).length?list(data.scans).map(h=>more(textDate(h.observed),hardwareSummary(h))):note('Run a hardware scan to save a snapshot.')));
  }

  function preferences(){
    const p=data.preferences||{},controls={},chosen={};
    const num=(key,name,def,min,max,help)=>field(name,controls[key]=input(p[key]??def,{type:'number',min,max,required:true}),help);
    const choose=(key,name,values,help)=>field(name,controls[key]=select(values,p[key]),help);
    const alternate=checkbox(p.allow_alternate);
    const form=el('form',{className:'cw-stack'},
      grid(choose('quality','Processing goal',quality),choose('priority','Priority',priorities),
        choose('schedule','When should work run?',schedules)),
      el('fieldset',{},el('legend',{},strong('Which tasks do you want to use?')),
        box('mw-task-grid',Object.entries(roles).map(([role,name])=>toggle(chosen[role]=checkbox(list(p.tasks).includes(role)),name)))),
      toggle(alternate,'Allow another tested model when a preferred model is unavailable'),
      grid(num('reserve_mb','Memory reserve (MiB)',0,0,65536,'Leave room for other applications.'),
        num('bandwidth_mbps','Download limit (Mbps)',0,0,10000,'Use 0 for no limit.')),
      more('Overnight hours',grid(num('overnight_start','Start hour',22,0,23,'24-hour clock'),num('overnight_end','End hour',6,0,23),
        field('Time zone',controls.timezone=input(p.timezone||'UTC',{required:true}),'For example, America/Chicago'))),
      more('Inference settings',note('Larger context windows use more memory. Run a compatibility test after changing these settings.'),
        grid(num('context','Context window (tokens)',8192,4096,131072),num('num_gpu','GPU layers',-1,-1,256,'Use −1 for automatic or 0 for CPU.'),
          num('cpu_moe','Expert layers on CPU',0,0,256),choose('cache_type','Cache format',{f16:'16-bit',q8_0:'8-bit',q4_0:'4-bit'}),
          choose('flash_attn','Flash attention',{auto:'Automatic',on:'On',off:'Off'}))));
    if(!admin)form.querySelectorAll('select,input').forEach(c=>c.disabled=true);
    form.onsubmit=e=>e.preventDefault();
    const save=action('Save preferences',()=>{
      for(const c of form.querySelectorAll(':invalid'))c.closest('details')?.setAttribute('open','');
      if(!form.reportValidity())return;
      const preferences={...p,tasks:Object.keys(chosen).filter(k=>chosen[k].checked),allow_alternate:alternate.checked};
      for(const [key,control] of Object.entries(controls))preferences[key]=control.type==='number'?Number(control.value):control.value.trim();
      return one('update_processing_preferences',{expected_revision:data.revision,preferences},'Preferences saved. Check the model picker for suggestions.');
    },true);
    return section('Processing preferences',note('These settings apply to this Rewind installation. You can edit manually at any time.'),
      form,row(admin&&save,link('Check recommendations',route('recommended'))));
  }
  function custom(){
    const mode=select({hub:'Hugging Face GGUF',local:'Local GGUF',ollama:'Ollama tag'});
    const name=input('',{required:true,placeholder:'my-model'});
    const repo=input('',{placeholder:'publisher/repository'});
    const quant=input('',{placeholder:'Q4_K_M'});
    const revision=input('',{placeholder:'Optional commit hash'});
    const projector=input('',{placeholder:'Optional projector file'});
    const engram=checkbox(false);
    const source=input('',{placeholder:'my-model.gguf'});
    const remote=stack(grid(field('Repository',repo),field('Quantization',quant)),field('Revision',revision),
      note('For gated downloads, configure the token privately with REWIND_HF_TOKEN_FILE on the ML service.'));
    const local=stack(field('File or folder',source,'Use a relative path inside the GGUF import folder.'),
      note('Place the model under bin/models/gguf/import in your installation, mounted at /models/gguf/import on the processing service.'));
    const extras=stack(field('Vision projector',projector),toggle(engram,'Use Engram support'));
    const group=el('form',{className:'cw-stack'},grid(field('Source',mode),field('Local name or Ollama tag',name)),remote,local,extras);
    group.onsubmit=e=>e.preventDefault();
    mode.onchange=()=>{
      remote.hidden=mode.value!=='hub';local.hidden=mode.value!=='local';extras.hidden=mode.value==='ollama';
      repo.required=quant.required=!remote.hidden;source.required=!local.hidden;
      name.placeholder=extras.hidden?'name:tag':'my-model';
    };
    mode.onchange();
    const review=action('Review model',()=>{
      if(!group.reportValidity())return;
      const tag=name.value.trim();
      if(!tag)throw Error('Choose a model name.');
      if(mode.value==='ollama')return install({id:tag,name:tag,runtime:'ollama'});
      const id='gguf:'+tag.replace(/^gguf:/,'');
      const options={engram:engram.checked};
      if(projector.value.trim())options.projector=projector.value.trim();
      if(mode.value==='local')options.source=source.value.trim();
      else{
        options.repo=repo.value.trim();options.quant=quant.value.trim();
        if(revision.value.trim())options.revision=revision.value.trim();
      }
      return install({id,name:tag,runtime:'gguf'},options,mode.value==='local'?'import_model':'install_model');
    });
    return section('Add a custom model',note('Only import files from a source you trust. Never paste credentials here.'),group,row(review),
      more('External provider',note('To use an OpenAI-compatible endpoint, set REWIND_OPENAI_BASE_URL, REWIND_OPENAI_MODEL and REWIND_OPENAI_KEY_FILE privately on the ML service. Check the connection and assign it to a task under Installed. A provider can receive source material.')));
  }
  function revisions(){
    const entries=list(data.history);
    const restore=(id,rev)=>showDialog('Restore '+modelName(id)+'?',stack(note('This changes the installed weights. Test the model again before using it.'),note(rev||'Previous retained revision')),
      'Restore revision',()=>one('rollback_model',{model:id,options:{revision:rev}},'Restore requested.'));
    return section('Retained versions',entries.length?entries.map(v=>split(box('',strong(modelName(v.model)),note([v.revision,textDate(v.installed_at),size(v.size)].join(' · '))),
      admin&&find(v.model)?.revision!==v.revision&&action('Restore',()=>restore(v.model,v.digest||v.revision)))):
      noData('No previous model versions reported.'));
  }
  function consult(){
    const roles=['writing','discovery','judgment','review','thumbnail'];
    const role=select(Object.fromEntries(roles.map(key=>[key,task(key)])));
    const prompt=el('textarea',{rows:4,maxLength:64000,required:true,placeholder:'Describe a scene or paste a transcript excerpt.'});
    const file=input('',{type:'file',accept:'image/jpeg,image/png,image/webp'});
    const attachment=field('Thumbnail image',file,'JPEG, PNG or WebP up to 1.3 MB.');
    const answer=box('mw-answer'),current=note('');
    role.onchange=()=>{
      attachment.hidden=role.value!=='thumbnail';
      current.textContent='Assigned · '+modelName(data.assignments?.[role.value]);
      answer.replaceChildren();
    };
    role.onchange();
    const run=action('Ask model',async()=>{
      const options={prompt:prompt.value.trim()};
      if(!options.prompt||new TextEncoder().encode(options.prompt).length>64000)throw Error('Enter a question of up to 64,000 bytes.');
      if(role.value==='thumbnail'){
        const image=file.files[0];
        if(!image||image.size>1300000||!['image/jpeg','image/png','image/webp'].includes(image.type))throw Error('Select a JPEG, PNG or WebP up to 1.3 MB.');
        const encoded=await new Promise((resolve,reject)=>{
          const reader=new FileReader();
          reader.onload=()=>resolve(reader.result.split(',')[1]);
          reader.onerror=()=>reject(Error('Could not read image.'));
          reader.readAsDataURL(image);
        });
        options.images=[encoded];
      }
      const requested=role.value;
      const result=await send('consult_processing_model',{role:requested,options});
      answer.replaceChildren(strong([task(requested),modelName(result.model),result.used_alternate&&'Alternate model'].filter(Boolean).join(' · ')),
        el('p',{},result.response||'The model returned no text.'));
      answer.scrollIntoView({block:'nearest'});
    });
    return section('Try an editorial task',note('Use a tested local model. Rewind saves the response in activity history. This leaves projects unchanged.'),
      field('Task',role),current,field('Question',prompt),attachment,row(run),answer);
  }
  function advanced(){
    return stack(more('Hardware details',hardwareSummary(data.hardware||{})),preferences(),admin&&consult(),admin&&custom(),revisions());
  }
  const views={recommended,browse,installed:()=>browse(true),downloads,performance,advanced};
  const current=Object.hasOwn(views,view)?view:'recommended';
  const simple=current==='recommended';
  root.classList.toggle('mw-simple',simple);
  root.querySelector('nav').hidden=simple;
  for(const tab of tabs)if(tab.dataset.view===current)tab.setAttribute('aria-current','page');
  const activity=box('mw-activity');
  page.before(activity);
  function liveStatus(next){
    const queued=list(next.downloads).filter(d=>running(d.status)||d.status==='paused');
    const tests=list(next.benchmarks).filter(b=>running(b.status));
    root.querySelector('[data-mw-count]').textContent=queued.length?'('+queued.length+')':'';
    activity.replaceChildren(row(queued.length>0&&current!=='downloads'&&link('Downloads · '+queued.length,route('downloads')),
      tests.length>0&&current!=='performance'&&link('Tests in progress · '+tests.length,route('performance')),
      next.waiting_reason&&note(next.waiting_reason)));
    return queued.some(d=>running(d.status))||tests.length>0;
  }
  async function refresh(poll=false){
    clearTimeout(timer);
    const request=++serial;
    if(!poll)page.setAttribute('aria-busy','true');
    try{
      const next=await requestJSON(modelAPI,null,signal);
      if(signal.aborted||request!==serial)return;
      const ongoing=liveStatus(next);
      const editing=dirty||dialog||busy||page.contains(document.activeElement)||page.querySelector('details[open]');
      if(ongoing||poll&&editing)timer=setTimeout(()=>refresh(true),4000);
      if(poll&&editing)return;
      data=next;
      admin=data.admin===true&&root.dataset.level==='admin';
      actions.replaceChildren();
      if(admin)actions.append(action('Scan hardware',()=>one('scan_processing_hardware',{},'Hardware scan saved.')));
      if(!simple)actions.append(action('Refresh',()=>{
        if(dirty)showDialog('Discard unsaved changes?',note('Refreshing resets the current form.'),'Refresh',()=>refreshAfter(''));
        else return refreshAfter('');
      }));
      page.replaceChildren(stack(!admin&&note(adminOnly),list(data.warnings).map(text=>box('cw-failed',text)),views[current]()));
    }catch(error){
      if(signal.aborted||request!==serial)return;
      report(error.message,true);
      if(!data)page.replaceChildren(row(action('Try again',()=>refresh()),link('Continue editing','/clipping')));
      if(poll)timer=setTimeout(()=>refresh(true),12000);
    }finally{
      if(request===serial)page.setAttribute('aria-busy','false');
    }
  }
  if(!simple)page.addEventListener('input',()=>{dirty=true;},{signal});
  refresh();
  return ()=>{clearTimeout(timer);controller.abort();closeDialog();activity.remove();};
}

if(typeof document!=='undefined'){
  let current,cleanup;
  function stop(){cleanup?.();cleanup=null;current=null;}
  function mount(){
    const root=document.getElementById('model-workspace');
    if(root===current)return;
    stop();
    if(root){
      current=root;cleanup=modelWorkspace(root);
      window.RewindPage?.scope?.cleanup?.(stop);
    }
  }
  if(document.readyState==='loading')document.addEventListener('DOMContentLoaded',mount,{once:true});
  else mount();
  window.addEventListener('rewind:page-ready',mount);
  window.addEventListener('pagehide',stop);
  window.addEventListener('pageshow',mount);
}
