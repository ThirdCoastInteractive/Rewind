// The server owns revisions, permissions and readiness. This file only renders
// the effective state and sends explicit user actions back to the same API.
import {modelOperations} from './models.js';
const routes = {
  models: modelOperations.join(' '),
  'clipping-jobs': 'create_clipping_job get_clipping_job list_clipping_jobs update_clipping_job get_clipping_job_tasks claim_clipping_task checkpoint_clipping_task complete_clipping_task complete_clipping_job',
  'clipping-profiles': 'get_clipping_profile list_clipping_profiles update_clipping_profile get_profile_history restore_profile_revision propose_profile_change',
  'editorial-candidates': 'save_clip_candidates list_editorial_candidates get_editorial_candidate update_editorial_candidate create_project_from_candidate',
  'editorial-feedback': 'get_pending_revisions get_editorial_feedback get_approved_examples return_for_revision respond_to_revision',
  episodes: 'get_episode_coverage compare_episode_coverage get_coverage_gap_context',
  edits: 'extend_stitch_project preview_edit_changes get_edit_context get_review_audio_batch preview_project_contact_sheet get_project_preview cancel_project_preview',
  packaging: 'get_thumbnail_candidates get_clipping_examples preview_title_cover_pair select_project_packaging',
  validation: 'validate_stitch_project validate_clipping_job get_validation_evidence record_validation_evidence',
  'review-batches': 'get_review_batch prepare_review_batch submit_review_batch',
  setup: 'get_processing_readiness get_rewind_capabilities',
  'agent-connections': 'test_agent_connection',
};
export const operationPaths = Object.fromEntries(Object.entries(routes).flatMap(([group, names]) =>
  names.split(' ').map(name => [name, group + '/' + name])));
const labels = {
  shorts_min:'Minimum Shorts', shorts_max:'Maximum Shorts', seconds_min:'Minimum seconds per Short', seconds_max:'Preferred maximum seconds',
  extended:'Allow extended Shorts', tangents:'Keep relevant tangents', commentary:'Include commentary', watch_alongs:'Include watch-alongs',
  captions:'Caption Shorts', avoid_spoilers:'Keep the payoff out of the title', title_style:'Title style', thumbnail_style:'Cover style',
  longform:'Longform selection', censor:'Censor preference', critical_footage:'Third-party footage',
};
const formats = {longform:'Longform',shortform:'Shorts',compilation:'Compilation',revision:'Revisions'};
const word = value => String(value ?? '').replaceAll('_',' ').replace(/^\w/, c=>c.toUpperCase());
const entries = list => Array.isArray(list) ? list : [];
const asText = value => value == null ? 'Unknown' : typeof value === 'boolean' ? (value ? 'Yes' : 'No') : String(value);
const url = (view, fields={}) => '/clipping?' + new URLSearchParams({view,...fields});
const endpoint = (id, action) => '/api/videos/' + encodeURIComponent(id) + '/' + action;
const watch = (id, seconds=0) => '/videos/' + encodeURIComponent(id) + '?t=' + seconds;
const sec = us => Number(us)/1000000;
const us = seconds => Math.round(Number(seconds)*1000000);
export function clock(value) {
  const s = Math.floor(sec(value));
  if (!Number.isFinite(s) || s < 0) return '—';
  const pad = v=>String(v).padStart(2,'0');
  return (s >= 3600 ? Math.floor(s/3600)+':' : '') + pad(Math.floor(s/60)%60) + ':' + pad(s%60);
}
function el(tag, props={}, ...children) {
  const e=document.createElement(tag);
  for(const [key,v] of Object.entries(props)) {
    if(key.startsWith('aria-') || key.startsWith('data-'))e.setAttribute(key,v);
    else e[key]=v;
  }
  e.append(...children.flat(Infinity).filter(v=>v!==undefined && v!==null && v!==false));
  return e;
}
const box = (className,...nodes)=>el('div',{className},nodes);
const row = (...nodes)=>box('cw-row',nodes);
const split = (...nodes)=>box('cw-row cw-split',nodes);
const stack = (...nodes)=>box('cw-stack',nodes);
const grid = (...nodes)=>box('cw-grid',nodes);
const out = ()=>box('cw-stack cw-output');
const h = text=>el('h2',{},text);
const sub = text=>el('h3',{},text);
const note = text=>el('p',{className:'cw-muted'},text);
const badge = text=>el('span',{className:'cw-badge'},text);
const panel = (...nodes)=>box('cw-panel cw-stack',nodes);
const more = (title,...nodes)=>el('details',{},el('summary',{},title),stack(nodes));
const input = (value='',props={})=>el('input',{value:value??'',...props});
const area = (value='',props={})=>el('textarea',{rows:3,value:value??'',...props});
const field = (title,node,help)=>el('label',{},title,node,help&&el('small',{},help));
const tick = (title,node)=>el('label',{className:'cw-toggle'},node,title);
const check = (checked=false)=>input('yes',{type:'checkbox',checked});
const link = (title,href,primary=false)=>el('a',{href,className:primary?'cw-primary':'cw-action'},title);
const select = (opts,value)=>el('select',{},Object.entries(opts).map(([k,text])=>el('option',{value:k,selected:value===k},text)));
const projectLink = (id,title='Open in Stitch')=>link(title,'/stitch/'+encodeURIComponent(id));
function media(tag,src,props={}) {
  if(!src)return null;
  const path = new URL(src,location.origin);
  if(path.origin!==location.origin)return null;
  return el(tag,{src:path.href,...props});
}
const image=(src,alt='')=>media('img',src,{alt,loading:'lazy',className:'cw-preview'});
const changed = (a,b)=>Object.keys({...a,...b}).filter(k=>a[k]!==b[k]);
const differences = (a={},b={})=>stack(changed(a,b).map(k=>split(labels[k]||word(k), asText(a[k])+' → '+(b[k]==null?'Inherit':asText(b[k])))));
const facts = (data={})=>stack(Object.entries(data??{}).filter(([k,v])=>!/(^id$|_id$|secret|token|hash|path|url|key)/i.test(k) && v!=null && typeof v!=='object').map(([k,v])=>split(labels[k]||word(k),asText(v))));
export function rangeFor(video,start,end) {
  if(!video||String(start).trim()===''||String(end).trim()===''||!Number.isFinite(us(start))||!Number.isFinite(us(end))||us(start)<0||us(start)>=us(end))throw Error('Choose an end after the start.');
  return {video_id:video,start_us:us(start),end_us:us(end)};
}
function timeInput(value) { return input(value,{type:'number',min:0,step:'0.000001',required:true}); }
function revision(item) { return {expected_revision:item.revision}; }
const projectID = p=>p.project_id||p.id;
function message(root,text,failed=false) {
  const banner = root.querySelector('[data-cw-message]');
  banner.setAttribute('role',failed?'alert':'status');
  banner.textContent=text;
  if(failed) banner.scrollIntoView({block:'center'});
}
async function json(path,body) {
  const response=await fetch('/api/v1/'+path,{credentials:'same-origin',cache:'no-store',...(body?{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(body)}:{})});
  const result=await response.json().catch(()=>null);
  if(!response.ok || response.redirected || !result) throw Error(result?.message || result?.error?.message || result?.error ||
    (response.status===409?'Another editor changed this. Refresh before trying again.':'Unable to open this request. Check your connection and sign in again.'));
  return result;
}
const api=(name,body={})=>json(operationPaths[name],body);
const pending = new Map();
async function write(name,body) {
  const digest=JSON.stringify([name,body]);
  const key=pending.get(digest)||crypto.randomUUID();
  pending.set(digest,key);
  const saved=await api(name,{...body,operation_key:key});
  pending.delete(digest);
  return saved;
}
function button(label,fn,primary=false) {
  const b=el('button',{type:'button',className:primary?'cw-primary':''},label);
  b.onclick=async()=>{
    if(b.disabled)return;
    const root=b.closest('#clipping-workspace');
    if(root)message(root,'');
    const content=[...b.childNodes];
    b.disabled=true;b.setAttribute('aria-busy','true');b.textContent='Working…';
    try {await fn();} catch(e) {if(root)message(root,e.message,true);}
    finally {b.disabled=false;b.removeAttribute('aria-busy');if(b.textContent==='Working…')b.replaceChildren(...content);}
  };
  return b;
}
function pager(offset,count,show,limit=40) {
  return row(offset>0&&button('Previous',()=>show(Math.max(0,offset-limit))),count>=limit&&button('Next page',()=>show(offset+limit)));
}
function videoPicker(pick) {
  const search=input('',{type:'search',placeholder:'Title, uploader, creator, show or date'});
  const results=box('cw-scroll');
  let serial=0;
  async function load(offset=0) {
    const n=++serial;
    const {items}=await json('videos?'+new URLSearchParams({q:search.value,offset,limit:40}));
    if(serial!==n)return;
    results.replaceChildren(...entries(items).map(v=>{
      const b=button(v.title,()=>pick(v));
      b.className='cw-choice';
      b.prepend(media('img',endpoint(v.id,'thumbnail?w=sm'),{alt:'',loading:'lazy'}));
      const date=v.upload_date||(v.added_at?'Added '+v.added_at.slice(0,10):'');
      b.append(note([v.show||v.creator||v.channel||v.uploader,date,clock(us(v.duration_seconds))].filter(Boolean).join(' · ')));
      return b;
    }),items?.length?pager(offset,items.length,load):row(note('No matching recordings.'),link('Upload','/upload')));
  }
  const submit=button('Search',()=>load());
  search.onkeydown=e=>{if(e.key==='Enter'){e.preventDefault();submit.click();}};
  load().catch(e=>results.replaceChildren(note(e.message)));
  return panel(field('Recording',search),submit,results);
}
function targetsEditor(profile,{allowInherit=true}={}) {
  const edits={};
  const ui=grid();
  Object.entries(profile.values??{}).forEach(([k,v])=>{
    const control=typeof v==='boolean'?select({true:'Yes',false:'No'},String(v)):typeof v==='number'?input(v,{type:'number',min:1,max:1000}):area(v,{rows:2,maxLength:1500});
    const origin=String(profile.origins?.[k]||'default').split(':')[0];
    control.oninput=()=>{edits[k]=typeof v==='number'?Number(control.value):typeof v==='boolean'?control.value==='true':control.value; if(edits[k]===v) delete edits[k];};
    const reset=button('Inherit',()=>{edits[k]=null;reset.textContent='Will inherit';});
    ui.append(stack(field(labels[k]||word(k),control,'From '+word(origin)),allowInherit&&Object.hasOwn(profile.overrides||{},k)&&reset));
  });
  return {ui,edits};
}
function jobCard(j) {
  const status=word(j.status);
  return panel(split(sub(j.title),badge(status)),note(entries(j.formats).map(f=>formats[f]).join(' · ')),
    j.reason&&note(j.reason),row(link('Open assignment',url('episode',{job:j.id}),true),link('Projects',url('projects',{job:j.id}))));
}
async function overview() {
  const [jobs,requests]=await Promise.all([api('list_clipping_jobs'),api('get_pending_revisions')]);
  const list=out();
  async function render(offset,records) {
    const items=records??(await api('list_clipping_jobs',{offset})).items;
    list.replaceChildren(items.length?grid(items.map(jobCard)):panel(h('Choose the first recording'),note('Pick a stream, decide what to cut and work by hand or with your agent. Nothing starts automatically.'),row(link('Start clipping',url('new'),true),link('Upload a recording','/upload'))),pager(offset,items.length,render));
  }
  await render(0,entries(jobs.items));
  return stack(split(h('Assignments'),link(entries(requests.items).length+' pending revisions',url('review'))),list);
}
async function newAssignment() {
  const selected=new Map(), chosen=out(),title=input('',{placeholder:'Name this assignment'}),instructions=area(''), overrides=out();
  const preset=select({'':'Use recording preferences'});
  const morePresets=out();
  async function loadPresets(offset=0){
    const {items}=await api('list_clipping_profiles',{offset,limit:100});
    for(const p of entries(items))if(p.scope==='preset')preset.add(el('option',{value:p.target},p.target));
    morePresets.replaceChildren(...(items?.length===100?[button('Load more presets',()=>loadPresets(offset+100))]:[]));
  }
  loadPresets().catch(e=>morePresets.replaceChildren(note(e.message)));
  preset.onchange=()=>refresh().catch(e=>overrides.replaceChildren(note(e.message)));
  const agent=select({manual:'I’ll edit', 'built-in':'Built-in assistant', external:'My connected agent'});
  const kinds=Object.fromEntries(Object.keys(formats).map(k=>[k,check(['longform','shortform'].includes(k))]));
  let values={};
  async function refresh() {
    chosen.replaceChildren(...Array.from(selected.values()).map(v=>split(sub(v.title),button('Remove',async()=>{selected.delete(v.id);await refresh();}))));
    overrides.replaceChildren(); values={};
    const video=selected.values().next().value;
    if(!video)return;
    const name=preset.value;
    const p=await api('get_clipping_profile',{video_id:video.id,preset:name});
    if(video!==selected.values().next().value||name!==preset.value)return;
    const editor=targetsEditor(p,{allowInherit:false});
    values=editor.edits;
    overrides.replaceChildren(note('Starting preferences come from the first recording. Changes below apply to this assignment.'),more('Assignment preferences',editor.ui));
  }
  const picker=videoPicker(async v=>{if(selected.has(v.id))return;if(!title.value)title.value=v.title;selected.set(v.id,v);await refresh();});
  return box('cw-columns',picker,panel(h('New assignment'),chosen,field('Assignment name',title),row(Object.entries(kinds).map(([k,c])=>tick(formats[k],c))),field('Instructions',instructions),field('Who will edit?',agent),field('Starting preset',preset),morePresets,overrides,
    button('Start assignment',async()=>{
      const requested=Object.keys(kinds).filter(k=>kinds[k].checked);
      if(!title.value.trim()||!selected.size||!requested.length)throw Error('Select recordings, a name and at least one format.');
      const j=await write('create_clipping_job',{title:title.value.trim(),video_ids:[...selected.keys()],formats:requested,instructions:instructions.value,values,preset:preset.value,options:{agent:agent.value}});
      location.assign(url('episode',{job:j.id,agent:agent.value}));
    },true),note('You will review every project before publishing.')));
}

const assignment = j=>({job_id:j.id,...revision(j)});
const reload=()=>location.reload();
function assignmentHeader(j,view) {
  const links={episode:'Episode',candidates:'Candidates',projects:'Projects',packaging:'Packaging',review:'Review'};
  const tabs=el('nav',{className:'cw-tabs','aria-label':'Current assignment'});
  for(const [key,text] of Object.entries(links)){
    const a=el('a',{href:url(key,{job:j.id})},text);
    if(key===view)a.setAttribute('aria-current','page');
    tabs.append(a);
  }
  return stack(split(h(j.title),badge(word(j.status))),j.reason&&note(j.reason),tabs);
}
function progress(j,agent) {
  const tasks=entries(j.tasks);
  const done=tasks.filter(t=>t.status==='complete').length;
  const items=tasks.map(t=>{
    const args={task_id:t.id,job_id:j.id,...revision(t)};
    const state=t.expired?'Released':word(t.status);
    const run=async(name,opts={})=>{await write(name,{...args,...opts});reload();};
    const checkpoint=input(t.checkpoint?.summary||'',{placeholder:'What has changed?'});
    return box('cw-entry cw-stack',split(sub(word(t.stage)),badge(state)),
      t.checkpoint?.summary&&note(t.checkpoint.summary),
      j.status==='active'&&t.status!=='complete'&&(t.status==='pending'||t.expired?
        row(button('Claim task',()=>run('claim_clipping_task'))):
        stack(note('Reserved until '+new Date(t.lease_until).toLocaleTimeString()),field('Progress',checkpoint),
          row(button('Save checkpoint',()=>run('checkpoint_clipping_task',{checkpoint:{summary:checkpoint.value}})),
              button('Finish task',()=>run('complete_clipping_task',{checkpoint:{summary:checkpoint.value}}))))));
  });
  const why=area('',{placeholder:'What happened? What should the next editor do?'});
  const change=async status=>{await write(status==='complete'?'complete_clipping_job':'update_clipping_job',{...assignment(j),...(status!=='complete'&&{status}),reason:why.value});reload();};
  const delegation=out(),delegationKey=crypto.randomUUID();
  const give=button('Ask built-in assistant',async()=>{
    await json('clipping-jobs/'+encodeURIComponent(j.id)+'/delegate',{operation_key:delegationKey,instructions:j.instructions});
    give.hidden=true;
    delegation.replaceChildren(note('Assistant request sent. Follow the run in Agents.'),link('Agent activity','/agents'));
  });
  const external=button('Copy assignment for agent',async()=>{
    const text='In Rewind, call get_clipping_job with job_id '+j.id+'. Read the saved preferences, claim an available task and continue from its checkpoint. Return completed drafts for human review. Leave them unpublished.';
    try{await navigator.clipboard.writeText(text);delegation.replaceChildren(note('Copied. Paste the assignment into a connected agent.'));}
    catch{const m=area(text,{readOnly:true,'aria-label':'Copy assignment manually'});delegation.replaceChildren(m);m.select();}
  });
  const refresh=out();
  const compare=button('Compare latest preferences',async()=>{
    const args={...assignment(j),refresh_profile:true};
    const result=await write('update_clipping_job',{...args,preview:true});
    const a=result.before.values,b=result.after.values;
    refresh.replaceChildren(changed(a,b).length?stack(differences(a,b),button('Apply to this assignment',async()=>{await write('update_clipping_job',args);reload();})):note('The current preferences match this assignment.'));
  });
  return panel(split(sub('Progress'),badge(done+' of '+tasks.length+' tasks')),el('progress',{value:done,max:tasks.length||1,'aria-label':'Assignment progress'}),
    j.instructions&&note(j.instructions),j.status==='active'&&stack(row(...(agent==='external'?[external,give]:[give,external])),delegation),
    entries(j.runs).length>0&&more('Assistant runs',entries(j.runs).map(run=>split(badge(word(run.status)),note(new Date(run.joined_at).toLocaleString()))),link('Agent activity','/agents')),
    more('Tasks and checkpoints',items),
    more('Preferences at start',facts(j.profile?.values),j.status==='active'&&compare,refresh),
    !['complete','cancelled'].includes(j.status)&&more('Change assignment status',field('Reason or completion summary',why),
      row((j.status==='active'?['paused','blocked','cancelled','complete']:['active']).map(s=>button(({paused:'Pause',blocked:'Mark blocked',cancelled:'Cancel assignment',complete:'Complete assignment',active:'Resume'})[s],()=>change(s))))),
    more('Activity',entries(j.events).map(e=>split(word(e.operation),note(new Date(e.created_at).toLocaleString())))));
}
const tracks={longform:['Longform','#5184d3'],shortform:['Shorts','#25a88c'],rejected:['Rejected','#9c849f'],breaks:['Breaks','#909090'],repeated:['Repeated','#e17a51'],teaser_reuse:['Teaser reuse','#8054ac'],uncovered:['Uncovered','#d8ae4d'],added:['Added','#229668'],removed:['Removed','#e15e4d']};
export function barBounds(range,duration) {
  const start=Math.min(duration,Math.max(0,Number(range.start_us)));
  const end=Math.min(duration,Math.max(start,Number(range.end_us)));
  return duration>0?{left:start/duration*100+'%',width:(end-start)/duration*100+'%'}:null;
}
function timeline(coverage,pick) {
  const duration=coverage.duration_us;
  if(!duration)return note('Recording length is unavailable. Open the recording to check its processing status.');
  const layers=stack();
  for(const [key,[title,color]] of Object.entries(tracks)) {
    if(!Array.isArray(coverage[key])&&!['uncovered','longform','shortform'].includes(key))continue;
    const track=box('cw-track');
    const cb=check(true);
    cb.onchange=()=>{track.hidden=!cb.checked;};
    const ranges=entries(coverage[key]);
    for(const r of ranges) {
      const name=title+' · '+clock(r.start_us)+' – '+clock(r.end_us);
      const b=button('',()=>pick(coverage.gaps?.find(g=>key==='uncovered'&&g.start_us===r.start_us)||r,key));
      b.className='cw-bar';b.title=name;b.setAttribute('aria-label',name);
      Object.assign(b.style,barBounds(r,duration));b.style.setProperty('--lane',color);track.append(b);
    }
    layers.append(box('cw-lane',tick(title,cb),track));
  }
  const metric=coverage.percent==null?'Unknown share':Number(coverage.percent).toFixed(1)+'% used';
  return panel(split(h('Source coverage'),badge(metric)),note(clock(coverage.unique_us)+' used · '+clock(coverage.eligible_us)+' eligible · '+clock(duration)+' total'),layers,
    note(clock(coverage.longform_us)+' longform · '+clock(coverage.shortform_us)+' Shorts · '+clock(coverage.repeated_us)+' repeated · '+clock(coverage.break_overlap_us)+' over breaks'),
    note('Choose a colored range to inspect it. Uncheck any layer to hide it.'),
    entries(coverage.unresolved).length>0&&note('Some edits could not be mapped. Coverage is incomplete.'));
}
function compareCoverage(j,report,pick) {
  const choices=entries(report.projects).filter(p=>p.revision>0);
  if(!choices.length)return null;
  const project=select(Object.fromEntries(choices.map(p=>[projectID(p),p.title])));
  const version=input(0,{type:'number',min:0,step:1}),result=out();
  function bounds(){
    version.max=choices.find(p=>projectID(p)===project.value).revision-1;
    version.value=version.max;
    result.replaceChildren();
  }
  project.onchange=bounds;bounds();
  return more('Compare a previous edit',field('Project',project),field('Previous version',version),
    button('Compare footage',async()=>{
      if(!version.reportValidity())return;
      const data=await api('compare_episode_coverage',{job_id:j.id,video_id:report.video_id,revisions:{[project.value]:Number(version.value)}});
      result.replaceChildren(sub(clock(Math.abs(data.delta_us))+(data.delta_us<0?' less unique footage':' more unique footage')),timeline(data,pick));
    }),result);
}
function candidateEditor(j,existing,ranges,onDone,player=null) {
  const title=input(existing?.title||'',{required:true}),format=select(formats,existing?.format||j.formats[0]);
  const parent=select({'':'Standalone clip',...Object.fromEntries(j.projects.map(p=>[projectID(p),p.title]))},existing?.evidence?.parent_project_id||'');
  const fields={};
  const prompts={premise:'Premise',hook:'Hook',payoff:'Payoff',callbacks:'Callbacks',speakers:'Speakers and subjects',concerns:'Editorial concerns',reason:'Decision and reason'};
  for(const [key,label]of Object.entries(prompts))fields[key]=input(existing?.evidence?.[key]||'');
  const sources=Object.fromEntries(j.sources.map(s=>[s.video_id,s.title]));
  const editable=stack(), rows=[];
  function add(r) {
    const video=select(sources,r.video_id);
    const start=timeInput(sec(r.start_us)),end=timeInput(sec(r.end_us));
    const range={video,start,end,role:r.role};
    const line=stack(field('Recording',video),box('cw-range',field('Start · seconds',start),field('End · seconds',end)),
      row(player&&button('Set start',()=>{start.value=player.currentTime.toFixed(3);}),player&&button('Set end',()=>{end.value=player.currentTime.toFixed(3);}),
        button('Remove range',()=>{line.remove();rows.splice(rows.indexOf(range),1);})));
    rows.push(range);editable.append(line);
  }
  ranges.forEach(add);
  const messageBox=out();
  const save=async state=>{
    if(!rows.length||!title.value.trim())throw Error('Give this candidate a title and at least one range.');
    const candidate={title:title.value.trim(),format:format.value,state,
      ranges:rows.map(r=>({...rangeFor(r.video.value,r.start.value,r.end.value),role:r.role||''})),
      evidence:{...existing?.evidence,parent_project_id:parent.value,...Object.fromEntries(Object.entries(fields).map(([k,v])=>[k,v.value]))}};
    const result=await write(existing?'update_editorial_candidate':'save_clip_candidates',{job_id:j.id,candidates:[candidate],
      ...(existing?{candidate_id:existing.id,...revision(existing)}:{})});
    await onDone(result,candidate);
  };
  return panel(sub(existing?'Edit candidate':'Propose a moment'),field('Working title',title),field('Format',format),editable,
    row(button('Add range',()=>add({video_id:ranges[0]?.video_id,start_us:0,end_us:0}))),
    more('Story and evidence',field('Parent project',parent),Object.entries(fields).map(([k,node])=>field(prompts[k],node))),
    row(button('Save proposal',()=>save('proposed')),button('Select for editing',()=>save('selected'),true),existing&&button('Reject',()=>save('rejected'))),messageBox);
}
async function episode(j,params) {
  const sources=Object.fromEntries(j.sources.map(s=>[s.video_id,s.title]));
  const source=select(sources,params.get('source'));
  const left=out(),right=out();
  async function render(){
    const id=source.value;
    left.replaceChildren(note('Loading recording…'));right.replaceChildren();
    const mediaRow=j.sources.find(v=>v.video_id===id);
    const player=media('video',endpoint(id,'stream'),{controls:true,preload:'metadata',poster:endpoint(id,'thumbnail'),playsInline:true});
    const details=out(),draft=out(),script=out(),selection=out();
    const jump=t=>{player.currentTime=Math.max(0,t);};
    const choose=(r,key='')=>{
      jump(sec(r.start_us));
      const span={video_id:id,start_us:r.start_us,end_us:r.end_us};
      const label=clock(span.start_us)+' – '+clock(span.end_us);
      const start=button('Make a candidate',()=>{
        draft.replaceChildren(candidateEditor(j,null,[span],()=>{draft.replaceChildren(note('Candidate saved.'),link('See candidates',url('candidates',{job:j.id})));},player));
        draft.scrollIntoView({block:'center'});
      });
      details.replaceChildren(split(sub((tracks[key]?.[0]||'Selection')+' · '+label),link('Open recording',watch(id,sec(span.start_us)))),j.status==='active'&&start);
      if(key==='uncovered')details.append(stack(entries(r.topics).map(t=>stack(sub(t.title),note(t.summary||'')))),button('Inspect gap',async()=>{
        const evidence=await api('get_coverage_gap_context',{job_id:j.id,video_id:id,ranges:[span]});
        const cues=entries(evidence.cues||evidence.transcript?.cues);
        details.append(stack(note(evidence.transcript?.text||cues.map(c=>c.text).join(' ')||'No indexed speech was found here.'),
          grid([span.start_us,(span.start_us+span.end_us)/2].map(t=>image(endpoint(id,'frame?t='+sec(t)),'Recording at '+clock(t))))));
      }));
    };
    const timelineView=out();
    const start=button('Mark a moment here',()=>choose({start_us:us(player.currentTime),end_us:us(Math.min(player.currentTime+90,player.duration||mediaRow.duration_seconds||Infinity))}));
    left.replaceChildren(player,row(j.status==='active'&&start,link('Open in Cut',watch(id).split('?')[0]+'/cut')),details,timelineView);
    right.replaceChildren(draft,script,selection,progress(j,params.get('agent')));
    fetch(endpoint(id,'transcript/index')).then(r=>{if(!r.ok)throw Error('Transcript unavailable.');return r.json();}).then(data=>{
      const cues=entries(data.cues);
      const q=input('',{type:'search',placeholder:'Find a spoken line'}),list=box('cw-scroll');
      function renderCues(offset=0) {
        const rows=cues.filter(c=>c.text.toLowerCase().includes(q.value.toLowerCase()));
        list.replaceChildren(...rows.slice(offset,offset+100).map(c=>{
          const b=button(c.text,()=>choose({start_us:us(c.start),end_us:us(c.end)}));
          b.className='cw-choice';b.prepend(el('time',{},clock(us(c.start))));return b;
        }),pager(offset,rows.slice(offset).length,renderCues,100));
      }
      q.oninput=()=>renderCues();renderCues();
      script.replaceChildren(cues.length?panel(field('Transcript',q),list):note('No transcript yet. You can still select footage by time.'));
    }).catch(e=>script.replaceChildren(note(e.message)));
    const report=await api('get_episode_coverage',{video_id:id,job_id:j.id});
    timelineView.replaceChildren(stack(timeline(report,choose),compareCoverage(j,report,choose)));
  }
  source.onchange=()=>render().catch(e=>left.replaceChildren(note(e.message)));
  await render();
  return stack(field('Source recording',source),box('cw-columns',left,right));
}

function saveResult(data) {
  const overlap=entries(data.items?.[0]?.overlaps);
  return stack(sub('Candidate saved'),overlap.length>0&&note('Review shared footage before assembly. Also used by '+overlap.map(o=>o.title).join(', ')),row(button('Refresh candidates',reload)));
}
function candidateCard(j,c,selection) {
  const preview=out();
  const selected=check();
  selected.onchange=()=>{if(selected.checked)selection.set(c.id,c);else selection.delete(c.id);};
  const ranges=c.ranges.map(r=>row(button('Preview '+clock(r.start_us)+' – '+clock(r.end_us),()=>{
    const video=media('video',endpoint(r.video_id,'stream')+'#t='+sec(r.start_us)+','+sec(r.end_us),{controls:true,autoplay:true,playsInline:true});
    preview.replaceChildren(video);
  }),link('Source',watch(r.video_id,sec(r.start_us)))));
  const edit=out();
  const frame=select({auto:'Use saved framing',preserve_scene:'Keep the whole scene',left:'Speaker on left',center:'Speaker in center',right:'Speaker on right',duo:'Two speakers side by side'});
  const create=button('Create project',async()=>{
    const options={};
    if(c.format==='shortform'&&frame.value!=='auto') {
      options.layout=frame.value==='preserve_scene'?{mode:'preserve_scene',crops:[]}:frame.value==='duo'?{mode:'two_speakers',split:'50/50',crops:[0,.5].map((x,i)=>({name:'Speaker '+(i+1),x,y:0,width:.5,height:1}))}:
        {mode:'single_speaker',crops:[{name:'Speaker',x:({left:0,center:.25,right:.5})[frame.value],y:0,width:.5,height:1}]};
    }
    const result=await write('create_project_from_candidate',{job_id:j.id,candidate_id:c.id,...revision(c),options});
    edit.replaceChildren(sub('Project created'),row(projectLink(result.project_id),link('Review projects',url('projects',{job:j.id}))));
    create.hidden=true;
  },true);
  return panel(split(badge(formats[c.format]||word(c.format)),badge(word(c.state))),sub(c.title),tick('Include in combined cut',selected),
    ranges,preview,c.evidence?.hook&&note(c.evidence.hook),c.evidence?.payoff&&note(c.evidence.payoff),
    c.project_id?projectLink(c.project_id):j.status==='active'&&stack(
      more('Edit, select or reject',candidateEditor(j,c,c.ranges,data=>{edit.replaceChildren(saveResult(data));})),
      c.state==='selected'&&c.format==='shortform'&&field('Portrait framing',frame),c.state==='selected'&&create),edit);
}
async function candidates(j) {
  const selection=new Map();
  const combined=out(),cards=out();
  async function render(offset,items) {
    const list=items??(await api('list_editorial_candidates',{job_id:j.id,offset})).items;
    selection.clear();
    cards.replaceChildren(list.length?grid(list.map(c=>candidateCard(j,c,selection))):panel(sub('No selections here yet'),note('Open the episode and mark a moment in the recording or transcript.')),pager(offset,list.length,render));
  }
  await render(0,entries(j.candidates));
  return stack(split(h('Candidate library'),row(link('Mark a moment',url('episode',{job:j.id})),j.status==='active'&&button('Combine selected',()=>{
    if(selection.size<2)throw Error('Choose two or more candidates in playback order.');
    combined.replaceChildren(candidateEditor(j,null,[...selection.values()].flatMap(c=>c.ranges),d=>combined.replaceChildren(saveResult(d))));
  }))),combined,cards);
}
function checks(report) {
  const checks=entries(report.checks);
  return stack(split(sub(report.title||'Saved edit'),badge(report.ready?'Ready for review':'Needs work')),
    checks.map(c=>box('cw-entry',c.status==='failed'?box('cw-failed',word(c.code)+' · '+word(c.status)):word(c.code)+' · '+word(c.status),
       typeof c.location==='string'&&note(c.location),
       c.evidence&&typeof c.evidence==='string'&&note(c.evidence),
       c.evidence&&typeof c.evidence==='object'&&facts(c.evidence),
       c.repair&&note(c.repair))));
}
function reportView(data) {
  return stack(entries(data.warnings).map(w=>note(typeof w==='string'?w:w.message||w.reason||w.code)),
     entries(data.projects).map(checks),data.checks&&checks(data));
}
function returnForm(j,p) {
  const cats='too_short too_long missing_context missing_payoff weak_opening weak_title bad_thumbnail framing captions audio excessive_censorship content missing_commentary other'.split(' ');
  const boxes=Object.fromEntries(cats.map(c=>[c,check()]));
  const reason=area('',{placeholder:'What should change? Include a timestamp where useful.'});
  const scope=select({project:'This project',assignment:'This assignment',format:'This format for this show',show:'This show',installation:'All shows'});
  return more('Send back for changes',row(cats.map(c=>tick(word(c),boxes[c]))),field('Review note',reason),field('Where does this feedback apply?',scope),
    note('Changing editorial defaults still requires a saved preference.'),row(button('Send back',async()=>{
      if(!reason.value.trim())throw Error('Describe the change you want.');
      await write('return_for_revision',{job_id:j.id,project_id:projectID(p),...revision(p),reason:reason.value,scope:scope.value,categories:cats.filter(c=>boxes[c].checked)});
      reload();
    })));
}
function extension(j,p,result) {
  const ctx={project_id:projectID(p),...revision(p)};
  return button('Extend a shot',async()=>{
    const context=await api('get_edit_context',{...ctx,at_us:0});
    const shots=entries(context.segments).filter(s=>s.video_id);
    if(!shots.length)throw Error('Open Stitch to inspect this source mapping.');
    const picker=select(Object.fromEntries(shots.map((s,i)=>[String(i), 'Shot '+(i+1)+' · '+clock(s.start_us)+' – '+clock(s.end_us)])));
    const preview=out(),start=timeInput(0),end=timeInput(0);
    function setBounds(){const s=shots[picker.value];start.value=sec(s.source_in_us);end.value=sec(s.source_out_us);preview.replaceChildren();}
    picker.onchange=setBounds;
    start.oninput=end.oninput=()=>preview.replaceChildren();
    setBounds();
    result.replaceChildren(field('Extend source footage',picker),box('cw-range',field('Start · source seconds',start),field('End · source seconds',end)),
      button('Preview changes',async()=>{
        const shot=shots[picker.value];
        const ranges=[{...rangeFor(shot.video_id,start.value,end.value),role:shot.id}];
        const plan=await api('preview_edit_changes',{...ctx,ranges});
        preview.replaceChildren(sub(clock(plan.before_us)+' → '+clock(plan.after_us)),note('Items moved'),facts(plan.moved),entries(plan.warnings).map(w=>note(w.message||w)),
          plan.preview_hash&&button('Apply this extension',async()=>{await write('extend_stitch_project',{...ctx,ranges,options:{preview_hash:plan.preview_hash}});reload();},true));
      }),preview);
  });
}
function projectSamples(j,p) {
  const root=out(),ctx={project_id:projectID(p),job_id:j.id};
  const actions={audio:'get_review_audio_batch',frames:'preview_project_contact_sheet'};
  const labels={audio:'Listen at joins',frames:'Contact sheet'};
  const buttons=Object.entries(labels).map(([kind,label])=>button(label,()=>start(kind)));
  let ticket=0,timer;
  const latest=async(task_id,serial)=>{
    try {
      const data=await api('get_project_preview',{...ctx,task_id});
      if(serial===ticket)show(data);
    }catch(error){
      if(serial===ticket)root.replaceChildren(note(error.message),button('Retry preview status',()=>latest(task_id,serial)));
    }
  };
  const start=async(kind,offset=0)=>{
    const serial=++ticket;
    clearTimeout(timer);
    try {
      const data=await write(actions[kind],{...ctx,...revision(p),offset,limit:6});
      if(serial===ticket)show(data);
    } catch(error) {
      if(serial===ticket)root.replaceChildren(note(error.message),button('Check last preview',()=>latest(undefined,serial)));
    }
  };
  function show(data) {
    const running=['queued','running'].includes(data.status);
    for(const b of buttons)b.hidden=running;
    if(data.status==='none'){root.replaceChildren();return;}
    const serial=ticket;
    const cancel=button('Cancel preview',async()=>{
      const update=await write('cancel_project_preview',{...ctx,task_id:data.task_id,expected_revision:data.revision});
      if(ticket!==serial)return;
      ++ticket;clearTimeout(timer);show(update);
    });
    const title=labels[data.kind]||'Preview';
    const summary=split(sub(title+' · '+word(data.status)),badge(data.completed+' of '+data.total));
    const stale=data.revision!==p.revision;
    const items=entries(data.items);
    root.replaceChildren(stack(summary,
      stale&&note('This preview belongs to an earlier edit. Request a new one to see the current project.'),
      running&&el('progress',{max:data.total||1,value:data.completed||0,'aria-label':'Preview progress'}),
      running&&row(cancel),data.error&&note(data.error),
      !running&&!stale&&items.length>0&&grid(items.map(s=>stack(note(word(s.role)+' · '+clock(s.at_us??s.start_us)),
        (s.warning||s.censor_timing==='unchecked')&&note(s.warning||'Censor timing is unchecked. Verify the final audio before approval.'),
        s.asset_url?media(data.kind==='audio'?'audio':'img',s.asset_url,data.kind==='audio'?{controls:true,preload:'none',className:'w-full'}:{alt:'Project preview',className:'cw-preview'}):note(s.reason||s.error||'Sample unavailable')))),
      data.status==='complete'&&!stale&&data.has_more&&button('Next samples',()=>start(data.kind,data.next_offset))));
    if(running)timer=setTimeout(()=>{if(root.isConnected&&ticket===serial)latest(data.task_id,serial);},1600);
  }
  latest(undefined,ticket);
  return {buttons,root};
}
function subjectBox(p,start) {
  const enabled=check(),body=out(),frames=out();
  const at=timeInput(''),pane=input(1,{type:'number',min:1,step:1});
  const coords=Object.fromEntries(['x','y','width','height'].map(key=>[key,input('',{type:'number',min:0,max:100,step:'any'})]));
  let segment;
  const inspect=button('Load source frame',async()=>{
    if(!at.reportValidity())return;
    const at_us=us(at.value);
    const data=await api('get_edit_context',{project_id:projectID(p),...revision(p),at_us,options:{skip_frame:true}});
    if(at_us!==us(at.value))return;
    const sources=entries(data.sources);
    if(!sources.length)throw Error('Choose a time mapped to the original recording.');
    const shot=select(Object.fromEntries(sources.map((s,i)=>[s.segment_id,'Shot '+(i+1)+' · '+clock(s.source_us)])));
    const view=out();
    function draw(){
      const item=sources.find(s=>s.segment_id===shot.value);
      segment=item.segment_id;
      const photo=media('img',endpoint(item.video_id,'frame?t='+sec(item.source_us)),{alt:'Frame from the original recording',draggable:false});
      const outline=box('cw-subject');
      const canvas=box('cw-frame',photo,outline);
      let origin;
      function show(){
        outline.hidden=!Number(coords.width.value)||!Number(coords.height.value);
        for(const [k,v] of Object.entries(coords))outline.style[({x:'left',y:'top'})[k]||k]=v.value+'%';
      }
      function position(event){
        const rect=canvas.getBoundingClientRect();
        return [Math.min(100,Math.max(0,(event.clientX-rect.left)*100/rect.width)),Math.min(100,Math.max(0,(event.clientY-rect.top)*100/rect.height))];
      }
      canvas.onpointerdown=e=>{origin=position(e);canvas.setPointerCapture(e.pointerId);};
      canvas.onpointermove=e=>{
        if(!origin)return;
        const [x,y]=position(e);
        coords.x.value=Math.min(origin[0],x);
        coords.y.value=Math.min(origin[1],y);
        coords.width.value=Math.abs(x-origin[0]);
        coords.height.value=Math.abs(y-origin[1]);
        show();
      };
      canvas.onpointerup=canvas.onpointercancel=()=>{origin=null;};
      for(const v of Object.values(coords)){v.value='';v.oninput=show;}
      show();
      view.replaceChildren(canvas);
    }
    shot.onchange=draw;draw();
    frames.replaceChildren(field('Source shot',shot),view);
  });
  at.oninput=()=>{segment=undefined;frames.replaceChildren();};
  body.hidden=true;
  body.append(grid(field('Edit time · seconds',at),field('Pane number',pane)),row(inspect),frames,
    note('Drag a box around the speaker on the original frame or enter percentages of the frame.'),
    box('cw-range',field('Left edge %',coords.x),field('Top edge %',coords.y),field('Width %',coords.width),field('Height %',coords.height)));
  enabled.onchange=()=>{body.hidden=!enabled.checked;if(!at.value)at.value=start.value;};
  const ui=stack(tick('Measure a subject against the crop',enabled),body);
  return {ui,options(){
    if(!enabled.checked)return {};
    if(!segment||!pane.value||!pane.reportValidity()||Object.values(coords).some(v=>!v.value||!v.reportValidity()))throw Error('Load a source frame and mark the complete subject.');
    return {subject_box:{segment_id:segment,time_us:us(at.value),pane:Number(pane.value)-1,...Object.fromEntries(Object.entries(coords).map(([key,v])=>[key,Number(v.value)/100]))}};
  }};
}
function observationForm(j,p) {
  const category=select({framing:'Framing',rendered_audio:'Rendered audio',editorial_context:'Editorial context',platform:'Platform suitability',monetization:'Monetization',rights:'Rights'});
  const status=select({reviewed:'Reviewed',concern:'Needs another look',confirmed:'Confirmed framing defect'});
  category.onchange=()=>{
    subject.ui.hidden=category.value!=='framing';
    status.options[2].disabled=category.value!=='framing';
    if(status.options[2].disabled&&status.value==='confirmed')status.value='concern';
  };
  const start=timeInput(0),end=timeInput(''),reason=area('',{maxLength:4000}),result=out();
  const subject=subjectBox(p,start);
  const submit=button('Save observation',async()=>{
    const project_id=projectID(p);
    const {start_us,end_us}=rangeFor(project_id,start.value,end.value);
    if(!reason.value.trim())throw Error('Describe what you observed in this edit.');
    const measurement=category.value==='framing'?subject.options():{};
    const saved=await write('record_validation_evidence',{job_id:j.id,project_id,...revision(p),reason:reason.value.trim(),options:{category:category.value,status:status.value,start_us,end_us,...measurement}});
    result.replaceChildren(note('Observation saved on revision '+p.revision+'.'));
    if(saved.measurement)result.append(badge('Subject · '+word(saved.measurement.classification)));
    const evidence=await api('get_validation_evidence',{job_id:j.id,project_id});
    result.append(reportView(evidence));
  },true);
  return more('Record an observation',note('Use playback times from this saved edit. A confirmed framing defect blocks review until the shot is corrected. Rights and platform assessments remain editorial guidance.'),
    grid(field('What did you check?',category),field('Finding',status)),box('cw-range',field('Start · seconds',start),field('End · seconds',end)),
    subject.ui,field('What did you see or hear?',reason),row(submit),result);
}
function projectCard(j,p) {
  const result=out(),project_id=projectID(p),ctx={project_id,...revision(p)};
  const samples=projectSamples(j,p);
  return panel(split(sub(p.title),badge(word(p.review_status||'Working')+' · r'+p.revision)),
    p.note&&note(p.note),row(projectLink(project_id),link('Cover and title',url('packaging',{job:j.id,project:project_id})),
      button('Check project',async()=>result.replaceChildren(reportView(await api('get_validation_evidence',{...ctx,job_id:j.id})))),
      samples.buttons,
      !p.review_status&&!p.archived&&extension(j,p,result)),
    !p.archived&&!['upload','dropped'].includes(p.review_status)&&observationForm(j,p),
    p.review_status==='review'&&returnForm(j,p),samples.root,result);
}
async function projects(j) {
  const attach=out();
  return stack(split(h('Projects'),j.status==='active'&&button('Find existing work',async()=>{
    const reports=await Promise.all(j.sources.map(v=>api('get_episode_coverage',{video_id:v.video_id})));
    const rows=new Map(reports.flatMap(r=>entries(r.projects)).map(p=>[projectID(p),p]));
    j.projects.forEach(p=>rows.delete(projectID(p)));
    const choices=new Map([...rows.keys()].map(id=>[id,check()]));
    if(!rows.size){attach.replaceChildren(note('No additional projects on these recordings.'));return;}
    attach.replaceChildren(panel(sub('Link existing projects'),note('The saved timelines stay unchanged.'),[...rows].map(([id,p])=>tick(p.title,choices.get(id))),button('Link selected',async()=>{
      const ids=[...choices.keys()].filter(k=>choices.get(k).checked);
      if(!ids.length)throw Error('Choose a project first.');
      await write('update_clipping_job',{...assignment(j),project_ids:ids});reload();
    })));
  })),attach,j.projects.length?stack(j.projects.map(p=>projectCard(j,p))):panel(sub('No linked projects'),row(link('Choose candidates',url('candidates',{job:j.id})),link('Open Stitch','/stitch'))));
}
function revisionCard(p) {
  const reason=area('',{placeholder:'Describe the changes and any remaining issues.'});
  return panel(split(sub(p.title),badge('Revision '+p.revision)),note(p.note),entries(p.marks).map(m=>note(clock(m.start_us)+' '+(m.label||''))),
    row(projectLink(projectID(p))),field('Response',reason),button('Resubmit for review',async()=>{
      await write('respond_to_revision',{project_id:projectID(p),expected_note_version:p.note_version,...revision(p),reason:reason.value});reload();
    },true));
}
async function review(j) {
  const pending=out(),reports=out();
  async function fill(offset) {
    const r=await api('get_pending_revisions',{offset,...(j?{job_id:j.id}:{})});
    const items=entries(r.items).filter(p=>!j||j.projects.some(a=>projectID(a)===projectID(p)));
    pending.replaceChildren(items.length?grid(items.map(revisionCard)):note('No pending revisions on this page.'),pager(offset,r.items.length,fill));
  }
  await fill(0);
  const prepare=async()=>{
    const report=await api('prepare_review_batch',{job_id:j.id});
    const eligible=entries(report.projects).filter(p=>entries(report.eligible).includes(projectID(p)));
    const checks=eligible.map(p=>({p,cb:check(true)}));
    reports.replaceChildren(reportView(report),eligible.length?panel(sub('Submit to human review'),checks.map(({p,cb})=>tick(p.title,cb)),button('Submit selected',async()=>{
      const rows=checks.filter(c=>c.cb.checked).map(c=>c.p);
      if(!rows.length)throw Error('Choose at least one ready project.');
      const result=await write('submit_review_batch',{job_id:j.id,project_ids:rows.map(projectID),revisions:Object.fromEntries(rows.map(p=>[projectID(p),p.revision]))});
      reports.replaceChildren(sub('Review results'),reportView(result),row(link('Open review gallery','/review'),button('Refresh',reload)));
    },true)):note('No additional drafts are ready. Handle returned work separately below.'));
  };
  return stack(split(h('Human review'),link('Approve or drop in gallery','/review',true)),
    j&&stack(panel(sub('Prepare the batch'),note('Check drafts before submission. Unchecked evidence still needs human inspection.'),row(button('Prepare review',prepare,true),
      button('Check current batch',async()=>reports.replaceChildren(reportView(await api('get_review_batch',{job_id:j.id}))))),reports),
      j.projects.filter(p=>p.review_status==='review').map(p=>projectCard(j,p))),
    h('Pending revisions'),pending);
}

function examples() {
  const list=out();
  async function load(offset=0) {
    const {items}=await api('get_approved_examples',{offset,limit:12});
    list.replaceChildren(items?.length?grid(items.map(p=>panel(sub(p.title),projectLink(projectID(p),'Inspect example')))):note('No approved examples yet.'),pager(offset,items?.length,load,12));
  }
  return more('Approved examples',button('Browse examples',()=>load()),list);
}
function pairCard(p,index,data) {
  const id=projectID(p),variant='ABC'[index];
  const saved=data.variants?.[index]||data.variants?.[variant]||{};
  const thumbs=entries(data.thumbnails);
  const chosen=thumbs.find(t=>t.thumbnail_id===saved.thumbnail_id)||thumbs.find(t=>t.is_project_thumbnail)||thumbs[0];
  const title=input(saved.title||data.title||p.title,{maxLength:100});
  const cover=select(Object.fromEntries(thumbs.map(t=>[t.thumbnail_id,t.name||'Project cover'])),chosen?.thumbnail_id);
  const card=out(),result=out();
  const selected=()=>thumbs.find(t=>t.thumbnail_id===cover.value);
  function feed(src) {
    card.replaceChildren(src?image(src,'Cover '+variant):note('Render a cover in Stitch first.'),sub(title.value));
  }
  function preview() {
    result.replaceChildren();
    feed(selected()?.preview_url||selected()?.url||data.preview_url);
  }
  title.oninput=cover.onchange=preview;
  preview();
  const verify=button('Check this pair',async()=>{
    const thumb=selected();
    if(!thumb||!title.value.trim())throw Error('Choose a rendered cover and enter a title.');
    const args={project_id:id,...revision(p),title:title.value.trim(),options:{variant,thumbnail_id:thumb.thumbnail_id,rev:thumb.rev}};
    const pair=await api('preview_title_cover_pair',args);
    if(selected()!==thumb||title.value.trim()!==args.title)return;
    feed(pair.preview_url||thumb.preview_url||thumb.url);
    result.replaceChildren(stack(entries(pair.warnings).map(note),button('Use pair '+variant,async()=>{
      await write('select_project_packaging',args);reload();
    },true)));
  });
  return panel(sub('Option '+variant),card,field('Title',title),thumbs.length>0&&field('Rendered cover',cover),thumbs.length>0&&verify,result);
}
async function packaging(j,params) {
  const all=entries(j.projects);
  if(!all.length)return panel(h('Packaging'),note('Assemble or link a project to compare title and cover ideas.'),link('Projects',url('projects',{job:j.id})));
  const pick=select(Object.fromEntries(all.map(p=>[projectID(p),p.title])),params.get('project'));
  const id=pick.value,p=all.find(x=>projectID(x)===id);
  pick.onchange=()=>location.assign(url('packaging',{job:j.id,project:pick.value}));
  const frames=out(),pairs=out(),args={project_id:id,...revision(p)};
  const load=async()=>{
    const data=await api('preview_title_cover_pair',args);
    pairs.replaceChildren(grid([0,1,2].map(i=>pairCard(p,i,data))));
  };
  load().catch(e=>pairs.replaceChildren(note(e.message),button('Reload pairs',load)));
  return stack(h('Packaging'),field('Project',pick),
    row(link('Edit cover','/stitch/projects/'+encodeURIComponent(id)+'/thumbnail'),projectLink(id,'Description and timeline'),
      button('Find subject and prop frames',async()=>{
        const data=await api('get_thumbnail_candidates',args);
        const picks=entries(data.suggestions);
        frames.replaceChildren(data.partial?note('Only some frames could be checked.'):note('Open a frame to check the surrounding reaction.'),
          picks.length?grid(picks.map(f=>panel(image(endpoint(f.video_id,'frame?t='+Number(f.source_time)),'Suggested frame'),link('Watch at '+clock(us(f.source_time)),watch(f.video_id,f.source_time))))):note('No suggestions available.'));
      })),frames,note('Leave the payoff for the clip. Does the image add a surprising detail? Check the title against the story and the text against the edges on a small screen.'),
    pairs,examples());
}
async function previewProfile(name,args,result) {
  const preview=await write(name,{...args,preview:true});
  const save=button('Apply these changes',async()=>{await write(name,args);reload();},true);
  result.replaceChildren(changed(preview.before,preview.after).length?
    panel(sub('Review changes'),differences(preview.before,preview.after),row(save,button('Discard preview',()=>result.replaceChildren()))):note('No differences to apply.'));
}
async function profileEditor(admin,cfg,name) {
  const p=await api('get_clipping_profile',cfg);
  const {ui,edits}=targetsEditor(p);
  const reason=area(),slug=input('',{placeholder:'Active page slug'}),result=out(),history=out();
  const args=()=>({...cfg,...revision(p),reason:reason.value.trim()});
  const propose=async fromWiki=>{
    if(!Object.keys(edits).length)throw Error('Edit the fields to propose first.');
    if(fromWiki&&!slug.value.trim())throw Error('Enter the active page slug first.');
    await write('propose_profile_change',{...args(),values:{...edits},...(fromWiki?{wiki_slug:slug.value.trim()}:{})});
    result.replaceChildren(note('Proposal saved for review. Your preferences have not changed.'),link('Review proposals',url('preferences')));
  };
  async function revisions(offset=0) {
    const {items}=await api('get_profile_history',{...cfg,limit:10,offset});
    history.replaceChildren(items?.length?stack(items.map(r=>panel(split(sub('Version '+r.revision),badge(new Date(r.created_at).toLocaleString())),
      note([r.reason,publicActor(r.actor)].filter(Boolean).join(' · ')),r.revision===p.revision?note('Current version'):differences(p.overrides||{},r.values_json||{}),
      admin&&r.revision!==p.revision&&button('Preview restore',async()=>{
        await previewProfile('restore_profile_revision',{...args(),restore_revision:r.revision},result);
        result.scrollIntoView({block:'center'});
      })))):note('No saved versions yet.'),pager(offset,items?.length,revisions,10));
  }
  ui.addEventListener('input',()=>result.replaceChildren());
  return panel(split(h(name),badge('Version '+p.revision)),note('Edit only the fields you want to override. Each assignment keeps its starting preferences until you explicitly refresh them. Human review stays required.'),ui,
    field('Why change these settings?',reason),
    row(admin&&button('Preview changes',()=>previewProfile('update_clipping_profile',{...args(),values:{...edits}},result),true),button('Propose changes',()=>propose(false))),
    more('Import guidance from the wiki',note('Read an active page, choose the corresponding preferences above and enter its slug here. Rewind records the page revision on the proposal and keeps the original page intact.'),
      link('Open wiki','/wiki'),field('Page slug',slug),button('Propose from page',()=>propose(true))),
    result,more('Version history',button('Compare saved versions',()=>revisions()),history));
}
function publicActor(value) {
  return String(value||'').replace(/[0-9a-f]{8}-[a-f0-9-]{27,}/gi,'account');
}
async function preferences(admin) {
  const editor=out(),scopes=out(),proposals=out(),preset=input();
  const defaults={scope:'installation',target:'default'};
  async function open(cfg,name) {
    editor.replaceChildren(await profileEditor(admin,cfg,name));
    editor.scrollIntoView({block:'start'});
  }
  const picker=videoPicker(async v=>{
    const opts=['creator','show','channel'].filter(k=>v[k+'_id']).map(k=>{
      const title=word(k)+' · '+(v[k]||v.title);
      return button(title,()=>open({scope:k,target:v[k+'_id'],video_id:v.id},title));
    });
    scopes.replaceChildren(sub(v.title),opts.length?row(opts):note('Assign this recording to a channel or show first.'));
  });
  const presets=out();
  async function list(offset=0) {
    const {items}=await api('list_clipping_profiles',{limit:40,offset});
    presets.replaceChildren(row(entries(items).filter(p=>p.scope==='preset').map(p=>button(p.target,()=>open({scope:'preset',target:p.target},p.target)))),pager(offset,items?.length,list));
  }
  async function feedback(offset=0) {
    const {items}=await api('get_editorial_feedback',{offset,limit:40});
    const pending=entries(items).filter(item=>item.state==='proposed'&&item.proposal);
    proposals.replaceChildren(pending.length?grid(pending.map(item=>{
      const {scope,target,values,wiki_slug,revision:version}=item.proposal;
      const result=out();
      return panel(sub(word(scope)+' proposal'),note(item.note||'Preference change'),wiki_slug&&note(wiki_slug+' · Version '+version),facts(values),
        admin&&button('Preview proposal',async()=>{
          const p=await api('get_clipping_profile',{scope,target});
          await previewProfile('update_clipping_profile',{scope,target,...revision(p),feedback_id:item.id,reason:item.note},result);
        }),result);
    })):note('No proposals on this page.'),pager(offset,items?.length,feedback));
  }
  list().catch(e=>presets.replaceChildren(note(e.message)));
  feedback().catch(e=>proposals.replaceChildren(note(e.message)));
  editor.replaceChildren(await profileEditor(admin,defaults,'Installation defaults'));
  return stack(row(button('Installation defaults',()=>open(defaults,'Installation defaults')),link('Start an assignment',url('new'))),
    more('Choose a creator, show or channel',picker,scopes),
    more('Named presets',presets,field('Preset name',preset),button('Open or create preset',()=>{
      const name=preset.value.trim();if(!name)throw Error('Name your preset first.');return open({scope:'preset',target:name},name);
    })),more('Proposals for review',proposals),editor,examples());
}

const size=n=>n>0?(n/2**30).toFixed(1)+' GiB':'Unavailable';
function mediaBudget(info){
  const b=info.media_budget;
  if(info.media_budget_error)return note(info.media_budget_error);
  if(!b)return null;
  const amount=n=>n===0?'0 GiB':size(n);
  return stack(sub('Recording space'),grid(facts({media_limit:b.limit_bytes===0?'Disabled':amount(b.limit_bytes),used:amount(b.used_bytes)}),
    facts({reserved:amount(b.reserved_bytes),remaining:b.limit_bytes===0?'No limit':amount(b.remaining_bytes)})),
    note('To change this limit, open Start Rewind and choose 8 · Media limit.'));
}
async function setup(admin) {
  const info=await json('setup');
  const readiness=out();
  const picker=videoPicker(async v=>{
    const data=await api('get_processing_readiness',{video_id:v.id});
    readiness.replaceChildren(panel(sub(v.title),facts(data.video),data.video?.transcript&&facts(data.video.transcript),link('Open recording',watch(v.id))));
  });
  return stack(split(h('Set up your studio'),button('Check again',reload)),
    panel(sub('1. Check your computer'),grid(facts({architecture:info.arch,processors:info.cpu_count,memory:size(info.memory_bytes),acceleration:info.acceleration}),
      facts({free_storage:size(info.free_bytes),total_storage:size(info.total_bytes)})),mediaBudget(info)),
    panel(sub('2. Choose how much help you want'),grid(entries(info.presets).map(p=>panel(split(sub(p.name),p.name.toLowerCase()===info.setup_preset?.toLowerCase()&&badge('Selected at startup')),note(p.description)))),
      note(info.model_help||'You can edit manually or choose a model for editing and transcription.'),
      row(link(admin?'Install and test models':'View models','/models',true))),
    panel(sub('3. Bring in a recording'),row(link('Upload a recording','/upload',true),link('Connect an assistant',url('agents'),info.setup_agent),link('Set editing preferences',url('preferences'))),
      more('Check a recording',picker,readiness)),
    panel(sub('4. Start clipping'),note('Choose a recording, the formats you want, and who will edit. Rewind waits for you to start each assignment.'),row(link('New assignment',url('new'),true))));
}
async function agents(admin) {
  const {items}=await json('agent-connections');
  const endpoint=new URL('/mcp',location.origin).href;
  return stack(h('Agents'),panel(split(sub('External assistant'),link('Add or revoke access','/settings?section=connections#connect-agent',true)),
    field('Streamable HTTP address',input(endpoint,{readOnly:true})),
    note('Create a separate credential for each client. Choose read-only, editing or trusted preference access. Copy the configuration directly to your private Codex settings or another MCP client. Keep credentials out of prompts and shared files.'),
    note('Ask the connected assistant to run test_agent_connection, then check again. If you cannot connect, confirm the address and that the token is still active. A remote client cannot reach localhost on your computer.'),
    split(sub('Connections'),button('Check again',reload)),
    entries(items).length?grid(items.map(x=>panel(split(sub(x.name),badge(x.revoked_at?'Revoked':x.last_used_at?'Authenticated':'Waiting for first request')),
      note(Array.isArray(x.scopes)?x.scopes.join(' · '):String(x.scopes||'')),x.last_used_at&&note('Last request '+new Date(x.last_used_at).toLocaleString())))):note('No external agents yet.')),
    panel(sub('Built-in assistant'),note('Install and test a compatible local model, then choose an assignment and ask the assistant to work on it. You can also edit without a model.'),
    row(link('Agent activity','/agents'),link('Choose assistant model','/models'),link('Assignments',url('overview')))));
}

let active,events;
function stopEvents() {
  events?.close();
  events=undefined;
}
async function mount() {
  const root=document.getElementById('clipping-workspace');
  if(active===root)return;
  stopEvents();
  active=root;
  if(!root)return;
  window.RewindPage?.scope?.cleanup(()=>{stopEvents();active=null;});
  const params=new URLSearchParams(location.search),view=params.get('view')||'overview';
  const host=root.querySelector('[data-cw-page]');
  root.querySelectorAll('[data-view]').forEach(a=>{if(a.dataset.view===view)a.setAttribute('aria-current','page');else a.removeAttribute('aria-current');});
  const admin=root.dataset.level==='admin',job=params.get('job');
  const sections={overview,new:newAssignment,setup,preferences,agents,review:()=>review(null)};
  const workspace={episode,candidates,projects,packaging,review};
  try {
    if(job&&Object.hasOwn(workspace,view)){
      const j=await api('get_clipping_job',{job_id:job});
      for(const key of ['projects','tasks','events','sources','candidates'])j[key]=entries(j[key]);
      host.replaceChildren(assignmentHeader(j,view),await workspace[view](j,params));
    }else{
      host.replaceChildren(await (Object.hasOwn(sections,view)?sections[view]:overview)(admin));
    }
    if(active!==root||!window.EventSource)return;
    const updates=out();host.prepend(updates);
    events=new EventSource('/api/v1/events');
    events.onmessage=e=>{
      let change;
      try {change=JSON.parse(e.data);}catch{return;}
      if(job&&change.job_id&&change.job_id!==job)return;
      updates.replaceChildren(row(note('There is new activity. Save any drafts before refreshing.'),button('Refresh',reload)));
    };
  } catch(e) {
    message(root,e.message,true);
    host.replaceChildren(row(button('Try again',reload),link('Back to overview',url('overview'))));
  } finally {
    host.setAttribute('aria-busy','false');
  }
}
if(typeof document!=='undefined'){
  if(document.readyState==='loading')document.addEventListener('DOMContentLoaded',mount,{once:true});
  else mount();
  window.addEventListener('rewind:page-ready',mount);
  window.addEventListener('pagehide',()=>{stopEvents();active=null;});
  window.addEventListener('pageshow',mount);
}
