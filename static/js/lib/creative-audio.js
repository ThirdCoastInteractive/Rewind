// Audio productions keep references to shared media. The transient working mix
// never mutates the project snapshot, even when the user auditions an edit.
const sessions = new Map()
const us = seconds => Math.round(Number(seconds || 0) * 1e6)
const sec = value => Number(value || 0) / 1e6
const length = c => (c.fit_us || c.duration_us) * Math.max(1, c.loops || 1)
const endOf = clips => Math.max(1e6, ...clips.map(c=>c.start_us + length(c)))
const byTime = (a,b) => (a.data.start_us || 0) - (b.data.start_us || 0)
const effects = {bass:3,treble:3,highpass:100,lowpass:7500,compress:3,limit:-1,saturate:2,delay:150,reverb:.3,reverse:0,stutter:120,tape_stop:.65,center:0,side:0}
const types = ['master','alternate','instrumental','remaster','edit','vocals','drums','bass','effects','stem']
const sections = ['verse','chorus','bridge','intro','outro','spoken','ad-lib','instrumental']
const moods = ['#242424','#555','#333','#666']
const shortTime = value => `${Math.floor(sec(value)/60)}:${(sec(value)%60).toFixed(2).padStart(5,'0')}`
function paint(canvas,map,start,duration,cursor,modes,compact=false) {
 const ctx = canvas.getContext('2d')
 const w = canvas.width, h = canvas.height
 const x = t => w*(t-start)/duration
 ctx.fillStyle='#101010'
 ctx.fillRect(0,0,w,h)
 if (map) {
   const points = map.waveform || []
   const waveHeight = compact?h:h*.6
   for (let i=0;i<points.length;i++) {
     const left=x(map.start_us+map.duration_us*i/points.length)
     ctx.fillStyle='#aaa'
     ctx.fillRect(left,waveHeight*(1-points[i])/2,Math.max(1,w*map.duration_us/duration/points.length-.5),Math.max(1,waveHeight*points[i]))
   }
   if (!compact) {
     const energy=map.energy||[]
     ctx.lineWidth=2
     ctx.beginPath()
     energy.forEach(p=>ctx.lineTo(x(p.time_us),h*(.96-p.tension*.28)))
     ctx.strokeStyle='#f5f5f5'
     ctx.stroke()
   }
   let idx=0
   for (const m of map.markers || []) {
     if (!modes.includes(m.kind) || m.time_us<start || m.time_us>start+duration) continue
     const px=x(m.time_us)
     if (m.kind==='section'&&!compact) {
       ctx.fillStyle=moods[idx++%moods.length]
       ctx.fillRect(px,0,x(m.end_us)-px,24)
       ctx.fillStyle='white'
       ctx.font='16px sans-serif'
       ctx.fillText(m.label,px+6,18)
     } else if(m.kind!=='section'){
       ctx.fillStyle=({beat:'#ffffff55',downbeat:'#fff',hit:'#ccc',pause:'#999',word:'#ddd'})[m.kind]||'#777'
       ctx.fillRect(px,compact?0:24,m.kind==='downbeat'?3:1,h*(m.kind==='hit'?.25:.62))
     }
   }
 }
 ctx.fillStyle='white'
 ctx.fillRect(x(cursor)-1,0,3,h)
}

export default function audio(root,api) {
 const {id,project,items,media,esc,notify} = api
 const find = key=>items.find(i=>i.id===key)
 const all = kind=>items.filter(i=>i.kind===kind)
 const playable = items.filter(i=>(i.kind==='music_take'||i.data.blob||i.data.video_id||i.data.bed_id||i.data.library_version_id)&&!String(i.data.mime||'').startsWith('image/'))
 const state = sessions.get(project.id) || {view:'Recordings',clips:[],index:0,modes:['beat','downbeat','hit','pause','section','word'],snap:true,source:playable[0]?.id||'',cursor:0,at:0,start:0,span:30e6,title:'Rough mix',history:[],feedback:''}
 sessions.set(project.id,state)
 state.maps ||= new Map()
 state.unit ||= 'seconds'
 state.zoom ||= 1
 if(state.feedback==='Working…') state.feedback=''
 if(!find(state.song)) state.song=all('song')[0]?.id||''
 if(!state.source) state.source=playable[0]?.id||''
 const bySong=kind=>all(kind).filter(i=>i.data.song===state.song)
 const sourceMap=src=>state.map?.source===src?state.map:state.maps.get(src)||all('audio_map').find(i=>i.data.source===src)?.data
 const item=(kind,name,data,refs=[])=>({id:id(),kind,name,status:'draft',data,refs:[...new Set(refs.filter(find))]})
 let scope=root
 const get=q=>scope.querySelector(q)
 const many=q=>[...scope.querySelectorAll(q)]
 const val=key=>get('#au-'+key)?.value||''
 const set=(key,v)=>{const el=get('#au-'+key); if(el) el.value=v}
 const options=(rows,selected)=>rows.map(i=>{
   const [v,n]=typeof i==='string'?[i,i]:[i.id,i.name]
   return `<option value="${esc(v)}" ${selected===v?'selected':''}>${esc(n)}</option>`
 }).join('')
 const field=(key,name,control)=>`<div class="ui-field"><label class="ui-field-label" for="au-${key}">${esc(name)}</label>${control}</div>`
 const input=(key,name,v='',number=false)=>field(key,name,`<input class="ui-control" id="au-${key}" value="${esc(String(v))}" ${number?'type="number" step="any"':''}>`)
 const select=(key,name,rows,v)=>field(key,name,`<select class="ui-control" id="au-${key}">${options(rows,v)}</select>`)
 const btn=(action,name,primary=false)=>`<button type="button" data-audio-action="${esc(action)}" class="ui-button ui-button-sm ui-button-${primary?'primary':'secondary'}">${esc(name)}</button>`
 const area=(key,name,v,rows=3)=>field(key,name,`<textarea class="ui-control form-textarea" id="au-${key}" rows="${rows}">${esc(v||'')}</textarea>`)
 const feedback=message=>{state.feedback=message; if(get('#au-feedback')) get('#au-feedback').textContent=message}
 const player=()=>get('#au-player')
 const selection=()=>({source:state.source,start_us:state.start,duration_us:state.span})
 const current=()=>state.clips[state.index]
 const clip=(source,at=state.at)=>({source,name:find(source)?.name||'Audio',in_us:source===state.source?state.start:0,start_us:at,duration_us:source===state.source?state.span:(find(source)?.data.duration_us||5e6),gain_db:0,loops:1,volume:[],effects:[]})
 const mix=()=>({clips:state.clips,title:state.title,target_lufs:state.target||0})
 const progress=async fn=>{
   if(state.running) return
   state.running=true
   feedback('Working…')
   try{await fn();if(state.feedback==='Working…')feedback('')}
   catch(err){feedback(err.message);notify(err.message)}
   finally{state.running=false}
 }
 const action=async (name,args)=>(await api.call(name,args)).value
 const view=name=>{state.view=name;draw()}
 function populate(key,rows,selected){
  const control=get('#au-'+key)
  control.innerHTML=options(rows,selected)
 }
 function fill(key,content){
  get('#au-'+key).innerHTML=content
 }
 function top(){
  const selected=find(state.source)
  populate('song',[{id:'',name:'Unsorted'},...all('song')],state.song)
  populate('source',[{id:'',name:'Archive UUID'},...playable],selected?.id||'')
  set('archive',selected?'':state.source)
  set('start',sec(state.start))
  set('span',sec(state.span))
  get('#au-out').textContent=sec(state.start+state.span).toFixed(3)
  if(state.source)player().src=media(state.source)
  feedback(state.feedback)
 }
 function recordings(){
  const takes=bySong('music_take')
  const prompt=find(state.prompt)?.data||{}
  set('takeName',find(state.source)?.name||'')
  populate('type',types,'alternate')
  populate('other',playable,state.other)
  set('otherStart',sec(state.otherStart))
  populate('prompt',[{id:'',name:'New'},...all('music_prompt')],state.prompt||'')
  set('preset',find(state.prompt)?.name||'')
  for(const key of ['style','exclude','model','inspiration'])set(key,prompt[key]||'')
  set('text',prompt.lyrics||bySong('lyric').sort(byTime).map(i=>i.data.text).join('\n\n'))
  set('settings',JSON.stringify(prompt.settings||{},null,2))
  fill('takes',takes.map(i=>`<div class="au-take">
    <div>${btn('source:'+i.id,i.name)} <small>${esc(i.data.take_type)} · ${shortTime(i.data.duration_us)} · ${esc(String(i.data.created||'').slice(0,10))} · ${esc(i.status)}</small></div>
    <div class="au-fields">${btn('fav:'+i.id,i.data.favorite?'★ Favorite':'☆ Favorite')} ${i.status==='draft'?btn('approve:'+i.id,'Approve'):''}</div></div>`).join('')||'<p class="ui-field-help">Select a recording or enter an archive ID above. Link takes, remasters and stems to this song.</p>')
  fill('favorites',bySong('music_section').map(i=>btn('section:'+i.id,'★ '+i.name)).join(''))
 }
 function modes(){
  return `<div class="au-fields">${['beat','downbeat','hit','pause','section','word'].map(k=>`<label><input type="checkbox" data-mode="${k}" ${state.modes.includes(k)?'checked':''}> ${k}</label>`).join('')}
  <label><input type="checkbox" id="au-snap" ${state.snap?'checked':''}> Snap within 120 ms</label></div>`
 }
 function analysis(){
  const map=sourceMap(state.source)
  populate('map',[{id:'',name:'Choose a map'},...all('audio_map')],'')
  populate('method',[{id:'bands',name:'Frequency bands'},{id:'demucs',name:'Local Demucs'}],'bands')
  if(!map){
   get('#au-map-edit').remove()
   get('[data-audio-action="saveMap"]').disabled=true
   get('#au-signal').textContent='Select a saved map or analyze up to ten minutes of a recording.'
   return
  }
  const m=map.mastering
  fill('levels',`<strong>${shortTime(map.start_us)} – ${shortTime(map.start_us+map.duration_us)}</strong>${m?`<strong>${esc(m.integrated_lufs)} LUFS</strong><span>${esc(m.true_peak_db)} dBTP</span><span>${esc(m.lra)} LU range</span><span>${esc(m.correlation)} stereo correlation</span><span>${esc(m.clipped_samples)} clipped samples</span><output id="au-short"></output>`:''}`)
  fill('markers',modes())
  get('#au-warnings').textContent=(map.warnings||[]).join(' · ')
  fill('pacing',(map.direction||[]).map(d=>`<div>${shortTime(d.start_us)} – ${shortTime(d.end_us)} · ${sec(d.suggested_shot_us).toFixed(2)} s shots · ${esc(d.camera)}</div>`).join(''))
  fill('tempo',(map.tempo||[]).map((t,i)=>tempoRow(t,i)).join(''))
  fill('events',(map.markers||[]).map((m,i)=>!state.modes.includes(m.kind)||m.kind==='beat'?'':`<div class="au-fields">${btn('seek:'+i,shortTime(m.time_us))}
  ${m.kind==='section'?`<input class="ui-control" data-section="${i}" value="${esc(m.label)}" aria-label="Section name">`:esc(m.label||m.kind)}
  <small>${Math.round(m.confidence*100)}%</small>${m.kind==='section'?btn('range:'+i,'Select'):''}</div>`).join(''))
 }
 function tempoRow(t,i){
  return `<div class="au-fields" data-tempo="${i}">${input('time'+i,'Start (s)',sec(t.start_us),true)}${input('bpm'+i,'BPM',t.bpm,true)}${input('meter'+i,'Beats',t.meter,true)}${input('unit'+i,'Unit',t.unit||4,true)}${input('swing'+i,'Swing',t.swing||.5,true)}${btn('dropTempo:'+i,'Remove')}</div>`
 }
 function readTempo(){
  return many('[data-tempo]').map(el=>el.dataset.tempo).map(i=>({start_us:us(val('time'+i)),bpm:+val('bpm'+i),meter:+val('meter'+i),unit:+val('unit'+i),swing:+val('swing'+i)})).sort((a,b)=>a.start_us-b.start_us)
 }
 function mixer(){
  const c=current()
  const map=sourceMap(c?.source)
  const title=state.title
  const effectRows=(c?.effects||[]).map((f,i)=>`<div class="au-fields">${input('fx'+i,f.kind,f.value,true)}
  ${btn('up:'+i,'↑')}${btn('down:'+i,'↓')}${btn('removeFX:'+i,'Remove')}</div>`).join('')
  populate('mix',[{id:'',name:'New mix'},...all('audio_mix')],state.mix||'')
  set('title',title)
  populate('zoom',['1','2','4','8'],String(state.zoom))
  populate('edge',['stretch','trim'],state.edge||'stretch')
  populate('unit',['seconds','samples','frames','beat','bar','word'],state.unit)
  populate('format',['mp3','wav'],state.format||'mp3')
  populate('target',[{id:'0',name:'Original level'},{id:'-14',name:'−14 LUFS'},{id:'-16',name:'−16 LUFS'},{id:'-23',name:'−23 LUFS'}],String(state.target||0))
  if(state.unit==='frames')fill('rate',input('fps','FPS',state.fps||30,true))
  set('at',position())
  get('#au-lanes').style.width=state.zoom*100+'%'
  fill('lanes',state.clips.map((lane,i)=>`<div class="au-lane">
   ${btn('lane:'+i,(i+1)+' · '+(lane.name||find(lane.source)?.name||lane.source),i===state.index)}
   ${btn('mute:'+i,lane.mute?'Muted':'Mute',lane.mute)}${btn('solo:'+i,'Solo',lane.solo)}
   <canvas data-lane="${i}" width="1200" height="86" aria-label="${esc(lane.name||'Audio clip')} timeline"></canvas></div>`).join('')||'<p class="ui-field-help">Choose Add to mix or drop a recording here. Each lane can use a separate source or another part of the same performance.</p>')
  fill('snapping',modes())
  fill('recordings',playable.map(i=>`<button class="ui-button ui-button-sm ui-button-secondary" draggable="true" data-drag="${esc(i.id)}" data-audio-action="append:${esc(i.id)}">${esc(i.name)}</button>`).join(''))
  if(c)fill('lane-editor',`<p class="ui-field-help">Click to place the playhead. ${!map?'Analyze this source to see its waveform and snap to beats.':''}</p>
  <div class="au-fields">${btn('split','Split')}${btn('trim_in','Trim left')}${btn('trim_out','Trim right')}${btn('fit','Stretch to playhead')}${btn('crossfade','Crossfade to next')}${btn('delete','Remove lane')}</div>
  <div class="au-columns"><div class="au-stack">
  <h3>Lane ${state.index+1}</h3>
  <div class="au-fields">${input('laneName','Name',c.name||'')}${btn('replace','Replace with selection')}${btn('inspect','Analyze clip')}</div>
  <div class="au-fields">${input('in','Source in (s)',sec(c.in_us),true)}${input('duration','Length (s)',sec(c.duration_us),true)}
  ${input('place','Position (s)',sec(c.start_us),true)}${input('gain','Gain (dB)',c.gain_db||0,true)}${input('loop','Plays',c.loops||1,true)}</div>
  <div class="au-fields">${input('fadeIn','Fade in (s)',sec(c.fade_in_us),true)}${input('fadeOut','Fade out (s)',sec(c.fade_out_us),true)}
  ${input('fit','Stretch to (s)',sec(c.fit_us||c.duration_us),true)}
  ${input('pitch','Semitones',c.pitch||0,true)}${select('quality','Stretch',['standard','studio'],c.quality||'standard')}</div>
  <small class="ui-field-help">Studio uses Rubber Band where installed. ${Math.abs((c.fit_us||c.duration_us)/c.duration_us-1)>.1?'Stretch exceeds 10%. Check the transients.':''}</small>
  <h3>Gain automation</h3>
  <canvas id="au-gain-curve" width="600" height="126" style="width:100%;height:110px;cursor:crosshair" aria-label="Click to add a volume point"></canvas>
  <div class="au-fields">${btn('clearGain','Clear curve')}${btn('duck','Duck under selected speech')}${input('depth','Depth (dB)',12,true)}</div>
  <details><summary>Envelope and protected ranges</summary>
  ${area('points','Gain points in clip microseconds and dB',JSON.stringify(c.volume||[],null,1),5)}
  ${area('protect','Protected speech-source ranges in microseconds','[]',2)}</details>
  </div>
  <div class="au-stack"><h3>Effects rack</h3>
  <div class="au-fields">${select('effect','Effect',Object.keys(effects),'bass')}${btn('addFX','Add effect')}</div>
  ${effectRows||'<small class="ui-field-help">Effects run from top to bottom.</small>'}
  <small class="ui-field-help">Bass and treble use dB. Filters use Hz. Delay and stutter use milliseconds. Reverb uses 0–1, tape stop 0.25–0.99, compression 1–20 and saturation 1–10.</small>
  <div class="au-fields">${select('rack','Preset',all('audio_preset'))}${btn('loadRack','Apply')}</div>
  <div class="au-fields">${input('rackName','Preset name')}${btn('saveRack','Save rack')}</div>
  <label><input type="checkbox" id="au-autoPreview" ${state.autoPreview?'checked':''}> Update preview when a control changes</label></div></div>`)
 }
 function lyrics(){
  const lines=bySong('lyric').sort(byTime)
  const line=lines.find(i=>i.id===state.lyric)
  const data=line?.data||{}
  const words=state.alignment?.words||data.words||[]
  const revisions=lines.filter(i=>i.id!==line?.id)
  populate('sectionType',sections,data.section||'verse')
  set('group',data.group||'')
  set('lyrics',data.text||'')
  set('transcript',state.transcript||'')
  set('language','en')
  if(line?.status==='draft')fill('approval',btn('approve:'+line.id,'Approve'))
  fill('lines',lines.map(i=>`<details class="ui-disclosure" ${line?.id===i.id?'open':''}><summary>${shortTime(i.data.start_us)} · ${esc(i.name)} · ${esc(i.status)}</summary>
  <p class="au-line">${esc(i.data.text||'')}</p>${btn('line:'+i.id,'Open')}</details>`).join(''))
  fill('karaoke',words.map((w,i)=>`<span data-word="${i}">${esc(w.text)}</span>`).join(' '))
  get('#au-review').textContent=(state.alignment?.review||data.review||[]).join(' · ')
  fill('words',words.map((w,i)=>`<div class="au-stack" data-word-row="${i}">
  <div class="au-fields">${btn('word:'+i,w.text)} ${input('startWord'+i,'In',sec(w.start_us),true)}${input('endWord'+i,'Out',sec(w.end_us),true)}</div>
  <input type="range" min="${Number(state.start)}" max="${Number(state.start+state.span)}" step="1000" value="${Number(w.start_us)}" data-time="${i}" aria-label="Adjust word onset">
  <input type="range" min="${Number(state.start)}" max="${Number(state.start+state.span)}" step="1000" value="${Number(w.end_us)}" data-end-time="${i}" aria-label="Adjust word end">
  <small>${Number.isFinite((state.alignment||data).confidence?.[i])?'Word confidence '+Math.round((state.alignment||data).confidence[i]*100)+'%':'Confidence unavailable'}</small>
  <small class="ui-field-help">${(state.alignment?.estimated_syllables?.[i]||data.estimated_syllables?.[i]||[]).map(s=>shortTime(s.start_us)).join(' · ')}</small></div>`).join('')||'<p>Use the local alignment service to set word boundaries and estimate syllables.</p>')
  if(revisions.length)fill('compare-lines',select('otherLine','Compare with',revisions)+area('otherText','Comparison',revisions[0].data.text,6))
 }
 function timelineMarkers(c){
  if(!c)return []
  const ratio=(c.fit_us||c.duration_us)/c.duration_us
  const marks=[...(sourceMap(c.source)?.markers||[])]
  for(const line of bySong('lyric')){
    if(line.data.source!==c.source)continue
    for(const w of line.data.words||[])marks.push({kind:'word',time_us:w.start_us,end_us:w.end_us,label:w.text,confidence:1})
  }
  const kept=marks.filter(m=>m.time_us>=c.in_us&&m.time_us<c.in_us+c.duration_us)
  return Array.from({length:Math.max(1,c.loops||1)},(_,i)=>{
   const at=t=>c.start_us+(c.fit_us||c.duration_us)*i+Math.round((t-c.in_us)*ratio)
   return kept.map(m=>({...m,time_us:at(m.time_us),end_us:m.end_us?at(Math.min(m.end_us,c.in_us+c.duration_us)):0}))
  }).flat().sort((a,b)=>a.time_us-b.time_us)
 }
 function unitMarkers(){
  return timelineMarkers(current()).filter(m=>state.unit==='bar'?m.kind==='downbeat':m.kind===state.unit||state.unit==='beat'&&m.kind==='downbeat')
 }
 function position(){
  if(state.unit==='seconds')return sec(state.at)
  if(state.unit==='samples')return Math.round(state.at*.048)
  if(state.unit==='frames')return Math.round(sec(state.at)*(state.fps||30))
  return unitMarkers().filter(m=>m.time_us<=state.at).length
 }
 function locate(n){
  if(!Number.isFinite(n))throw new Error('Enter a valid playhead position')
  if(state.unit==='seconds')state.at=Math.max(0,snap(us(n),timelineMarkers(current())))
  else if(state.unit==='samples')state.at=Math.max(0,Math.round(Math.round(n)*1000/48))
  else if(state.unit==='frames')state.at=Math.max(0,us(Math.round(n)/(state.fps||30)))
  else{
   const m=unitMarkers()[n-1]
   if(!m)throw new Error('Select a numbered marker in the active lane')
   state.at=m.time_us
  }
  set('at',position())
  paintLanes()
 }
 function snap(t,markers){
  if(!state.snap)return t
  let nearest=t,dist=120001
  for(const m of markers){
   const diff=Math.abs(m.time_us-t)
   if(diff<dist&&state.modes.includes(m.kind)){nearest=m.time_us;dist=diff}
  }
  return nearest
 }
 function paintLanes(){
  const end=endOf(state.clips)
  for(const canvas of many('[data-lane]')){
   const i=Number(canvas.dataset.lane), c=state.clips[i]
   const ctx=canvas.getContext('2d')
   const w=canvas.width,h=canvas.height
   ctx.fillStyle='#080808'
   ctx.fillRect(0,0,w,h)
   const left=w*c.start_us/end
   const each=w*(c.fit_us||c.duration_us)/end
   const map=sourceMap(c.source)
   const offscreen=document.createElement('canvas')
   offscreen.width=Math.max(1,Math.ceil(each))
   offscreen.height=h
   paint(offscreen,map,c.in_us,c.duration_us,-1e6,state.modes,true)
   for(let n=0;n<Math.max(c.loops||1,1);n++){
    ctx.drawImage(offscreen,left+each*n,0,each,h)
    ctx.fillStyle= i===state.index?'#ffffff22':'#ffffff0c'
    ctx.fillRect(left+each*n,0,each,h)
   }
   ctx.strokeStyle=i===state.index?'#fff':'#777'
   ctx.strokeRect(left+.5,.5,w*length(c)/end-1,h-1)
   ctx.fillStyle=ctx.strokeStyle
   ctx.fillRect(left+w*length(c)/end-7,0,7,h)
   ctx.fillStyle='white'
   ctx.fillRect(w*state.at/end,0,2,h)
  }
  if(get('#au-position'))get('#au-position').textContent=`${shortTime(state.at)} / ${shortTime(end)} · ${Math.round(state.at*.048)} samples`
  const canvas=get('#au-gain-curve')
  if(canvas){
   const ctx=canvas.getContext('2d')
   const c=current()
   const x=t=>canvas.width*t/(c.fit_us||c.duration_us)
   const y=g=>canvas.height*(24-g)/84
   ctx.fillStyle='#101010'
   ctx.fillRect(0,0,canvas.width,canvas.height)
   ctx.fillStyle='#ffffff60'
   ctx.fillRect(0,y(0),canvas.width,1)
   ctx.beginPath()
   ctx.moveTo(0,y(c.volume?.[0]?.value||0))
   ctx.fillStyle='#fff'
   for(const p of c.volume||[]){ctx.lineTo(x(p.time_us),y(p.value));ctx.fillRect(x(p.time_us)-4,y(p.value)-4,8,8)}
   ctx.lineTo(canvas.width,y(c.volume?.at(-1)?.value||0))
   ctx.strokeStyle='#f5f5f5'
   ctx.lineWidth=2
   ctx.stroke()
  }
 }
 function paintAnalysis(){
  const graph=get('#au-graph'),map=sourceMap(state.source)
  if(!graph||!map)return
  paint(graph,map,map.start_us,map.duration_us,state.cursor,state.modes)
  get('#au-time').textContent=shortTime(state.cursor)
  const loud=map.mastering?.short_term_lufs?.[Math.floor(sec(state.cursor-map.start_us))]
  if(get('#au-short'))get('#au-short').textContent=loud> -100?'Short-term '+loud+' LUFS':''
 }
 function draw(){
  if(!root.isConnected)return
  many('audio').forEach(el=>el.pause())
  const template=document.getElementById('creative-audio-template')
  if(!template)throw new Error('Audio controls unavailable. Reload the page.')
  const fragment=template.content.cloneNode(true)
  scope=fragment
  const workspace=get('[data-audio-workspace]')
  workspace.setAttribute('data-signals',JSON.stringify({_creativeAudioTime:0,_creativeAudioPlaying:false,_creativeAudioStart:sec(state.start),_creativeAudioDuration:sec(state.span)}))
  for(const pane of many('[role="tabpanel"]')){
   if(pane.id!=='au-pane-'+state.view)pane.remove()
  }
  for(const tab of many('[role="tab"]')){
   const selected=tab.id==='au-tab-'+state.view
   tab.setAttribute('aria-selected',String(selected))
   tab.tabIndex=selected?0:-1
  }
  top()
  const populatePane={Recordings:recordings,Analysis:analysis,Mixer:mixer,Lyrics:lyrics}
  populatePane[state.view]()
  root.replaceChildren(fragment)
  scope=root
  get('[role="tablist"]').addEventListener('keydown',e=>{
   const tabs=many('[role="tab"]')
   const i=tabs.indexOf(e.target)
   const next={ArrowRight:(i+1)%tabs.length,ArrowLeft:(i-1+tabs.length)%tabs.length,Home:0,End:tabs.length-1}[e.key]
   if(next==null||i<0)return
   e.preventDefault()
   tabs[next].click()
   get('[role="tab"][aria-selected="true"]').focus()
  })
  workspace.addEventListener('click',e=>{
   const action=e.target.closest('[data-audio-action]')?.dataset.audioAction
   if(action)progress(()=>perform(action))
  })
  workspace.addEventListener('change',e=>progress(()=>change(e.target)))
  workspace.addEventListener('input',e=>{
   if(e.target.dataset.time)set('startWord'+e.target.dataset.time,sec(e.target.value))
   if(e.target.dataset.endTime)set('endWord'+e.target.dataset.endTime,sec(e.target.value))
  })
  player().ontimeupdate=()=>{
   const at=us(player().currentTime)
   if(player().dataset.stop&&at>=Number(player().dataset.stop)){player().pause();delete player().dataset.stop}
   state.cursor=at;paintAnalysis()
   for(const el of many('[data-word]')){
    const i=el.dataset.word
    el.classList.toggle('au-spoken',at>=us(val('startWord'+i))&&at<us(val('endWord'+i)))
   }
  }
  const graph=get('#au-graph')
  if(graph){
   paintAnalysis()
   graph.onclick=e=>{
    const map=sourceMap(state.source)
    seek(snap(Math.round(map.start_us+map.duration_us*e.offsetX/graph.clientWidth),map.markers))
   }
  }
  if(state.view==='Mixer') bindMixer()
 }
 function backup(){
  state.history.push(structuredClone(state.clips))
  if(state.history.length>30)state.history.shift()
 }
 async function append(source,at=state.at){
  if(!source)throw new Error('Choose a recording first')
  backup()
  state.index=state.clips.length
  state.clips.push(clip(source,at))
  view('Mixer')
  const added=current()
  if(!sourceMap(source)&&added.duration_us>=100000&&added.duration_us<=120e6){
   try{
    const map=await action('audio_analyze',{source,start_us:added.in_us,duration_us:added.duration_us})
    state.maps.set(source,map)
    if(added.duration_us>map.duration_us){
     added.duration_us=map.duration_us
     set('duration',sec(added.duration_us))
     set('fit',sec(added.duration_us))
    }
    paintLanes()
   }catch{feedback('No waveform available. Check this clip with Analyze.')}
  }
 }
 function bindMixer(){
  paintLanes()
  for(const b of many('[data-drag]'))b.ondragstart=e=>e.dataTransfer.setData('text/plain',b.dataset.drag)
  get('#au-drop').ondragover=e=>e.preventDefault()
  get('#au-drop').ondrop=e=>{
   e.preventDefault()
   const source=e.dataTransfer.getData('text/plain')
   if(playable.some(i=>i.id===source))progress(()=>append(source))
  }
  for(const canvas of many('[data-lane]')){
   canvas.onpointerdown=e=>{
    const index=Number(canvas.dataset.lane)
    const c=state.clips[index]
    const end=endOf(state.clips)
    const t=event=>Math.round((event.clientX-canvas.getBoundingClientRect().left)/canvas.clientWidth*end)
    const at=t(e)
    const edge=Math.abs(at-c.start_us-length(c))<14*end/canvas.clientWidth
    const left=Math.abs(at-c.start_us)<14*end/canvas.clientWidth
    const previous=c.start_us
    const markers=timelineMarkers(c)
    canvas.setPointerCapture(e.pointerId)
    canvas.onpointerup=event=>{
     const where=Math.max(0,t(event))
     state.index=index
     if(Math.abs(event.clientX-e.clientX)<4){
      state.at=snap(where,markers)
      draw()
     }else if((edge||left) && (c.loops||1)<=1){
      state.at=snap(where,markers)
      progress(()=>edit(left?'trim_in':state.edge==='trim'?'trim_out':'fit'))
     }else if(at>=previous&&at<=previous+length(c)){
      backup()
      c.start_us=Math.max(0,snap(previous+where-at,timelineMarkers(state.clips.find((_,i)=>i!==index))))
      draw()
     }
    }
   }
  }
  const curve=get('#au-gain-curve')
  if(curve)curve.onclick=e=>{
   const c=current()
   const time_us=Math.round(e.offsetX/curve.clientWidth*(c.fit_us||c.duration_us))
   const value=Math.round(24-84*e.offsetY/curve.clientHeight)
   backup()
   c.volume=[...(c.volume||[]).filter(p=>p.time_us!==time_us),{time_us,value}].sort((a,b)=>a.time_us-b.time_us)
   set('points',JSON.stringify(c.volume,null,1))
   paintLanes()
  }
  const audio=get('#au-mix-preview')
  audio.ontimeupdate=()=>{
   if(!audio.dataset.origin)return
   state.at=Number(audio.dataset.origin)+us(audio.currentTime)
   set('at',position())
   paintLanes()
  }
 }
 function seek(t){
  state.cursor=t
  player().currentTime=sec(t)
  paintAnalysis()
 }
 function changeSelection(start,duration){
  if(duration<=0)throw new Error('The out point must follow the in point')
  state.start=start;state.span=duration
  set('start',sec(start));set('span',sec(duration))
  for(const id of ['#au-start','#au-span']) get(id).dispatchEvent(new Event('input'))
  get('#au-out').textContent=sec(start+duration).toFixed(3)
 }
 function choose(source){
  state.source=source
  state.start=0;state.cursor=0
  state.span=find(source)?.data.duration_us||30e6
  state.alignment=null
  draw()
 }
 async function analyze(tempo){
  const args=tempo?{...selection(),start_us:sourceMap(state.source).start_us,duration_us:sourceMap(state.source).duration_us,tempo}:selection()
  const map=await action('audio_analyze',args)
  if(tempo){
   const old=sourceMap(state.source).markers.filter(m=>m.kind==='section')
   for(const m of map.markers.filter(m=>m.kind==='section')){
    m.label=old.find(o=>o.time_us===m.time_us)?.label||m.label
   }
  }
  state.map=map
  state.maps.set(state.source,map)
  state.cursor=map.start_us
  state.span=map.duration_us;state.start=map.start_us
  view('Analysis')
 }
 async function preview(){
  const audio=get('#au-mix-preview')
  const at=state.at>=endOf(state.clips)?0:state.at
  const result=await api.call('audio_mix',{...mix(),preview_us:at})
  audio.dataset.origin=at
  audio.src='data:audio/mpeg;base64,'+result.media
  feedback((result.value.warnings||[]).join(' · '))
  await audio.play()
 }
 async function edit(kind){
  const result=await action('audio_edit',{...mix(),edit:kind,index:state.index,at_us:state.at})
  backup()
  state.clips=result.clips
  draw()
  feedback(result.warning||'')
 }
 function readWords(){
  const line=find(state.lyric)
  const words=state.alignment?.words||line?.data.words||[]
  return words.map((w,i)=>({...w,start_us:us(val('startWord'+i)),end_us:us(val('endWord'+i))}))
 }
 async function change(el){
  const key=el.id.replace(/^au-/,'')
  if(el.dataset.mode){
   state.modes=many('[data-mode]:checked').map(e=>e.dataset.mode)
   if(state.view==='Analysis')draw()
   else paintLanes()
   return
  }
  if(el.dataset.section){
   state.map=structuredClone(sourceMap(state.source))
   state.map.markers[el.dataset.section].label=el.value
   paintAnalysis();return
  }
  switch(key){
   case 'source':return choose(el.value)
   case 'archive':return choose(el.value.trim())
   case 'start':case 'span':return changeSelection(us(val('start')),us(val('span')))
   case 'song':state.song=el.value;state.lyric=null;state.alignment=null;return draw()
   case 'prompt':state.prompt=el.value;return draw()
   case 'map':{
    const saved=find(el.value)
    if(!saved)return
    state.map=structuredClone(saved.data)
    state.source=saved.data.source
    state.maps.set(state.source,state.map)
    state.start=saved.data.start_us;state.span=saved.data.duration_us;state.cursor=state.start
    return draw()
   }
   case 'other':state.other=el.value;return
   case 'otherStart':state.otherStart=us(el.value);return
   case 'otherLine':return set('otherText',find(el.value)?.data.text)
   case 'snap':state.snap=el.checked;return
   case 'mix':{
    const saved=find(el.value)
    backup()
    state.mix=el.value;state.title=saved?.name||'Rough mix'
    state.target=saved?.data.target_lufs||0
    state.clips=structuredClone(saved?.data.clips||[])
    state.index=0;state.at=0
    return draw()
   }
   case 'at':return locate(+el.value)
   case 'unit':state.unit=el.value;return draw()
   case 'edge':state.edge=el.value;return
   case 'zoom':state.zoom=+el.value;return draw()
   case 'fps':state.fps=Math.max(1,Math.min(120,+el.value));return draw()
   case 'target':state.target=+el.value;return
   case 'format':state.format=el.value;return
   case 'title':state.title=el.value;return
   case 'autoPreview':state.autoPreview=el.checked;return
  }
  if(state.view!=='Mixer'||!current())return
  const keys={laneName:'name',in:'in_us',duration:'duration_us',place:'start_us',gain:'gain_db',loop:'loops',fadeIn:'fade_in_us',fadeOut:'fade_out_us',fit:'fit_us',pitch:'pitch',quality:'quality'}
  if(!Object.hasOwn(keys,key)&&!key.startsWith('fx')&&key!=='points')return
  const c=current()
  backup()
  if(key==='points'){
   const pts=JSON.parse(el.value)
   if(!Array.isArray(pts)||pts.some(p=>!Number.isFinite(p.time_us)||!Number.isFinite(p.value)))throw new Error('Enter an array of gain points')
   c.volume=pts
  }else if(key.startsWith('fx'))c.effects[+key.slice(2)].value=+el.value
  else{
   const field=keys[key]
   const n=field.endsWith('_us')?us(el.value):el.type==='number'?Number(el.value):el.value
   if((field==='loops'&&(!Number.isInteger(n)||n<1||n>32))||(field.endsWith('_us')&&(n<0||n>7*86400e6))||(field==='duration_us'&&!n)){state.history.pop();throw new Error('Use 1–32 plays and valid nonnegative times')}
   if(field==='duration_us'&&(!c.fit_us||c.fit_us===c.duration_us)){c.fit_us=0;set('fit',sec(n))}
   c[field]=n
  }
  paintLanes()
  if(state.autoPreview)await preview()
 }
 async function compare(self){
  const other=self?'':val('other')
  const otherStart=us(val('otherStart'))
  const r=await action('audio_compare',{...selection(),other,other_start_us:otherStart})
  const box=get('#au-comparison')
  box.innerHTML=`<small>B minus A · ${r.lufs_difference} LU · ${r.range_difference_lu} LU range · ${sec(r.duration_difference_us)} s</small>
   ${[r.a,r.b].map((part,i)=>`<div>${i?'B':'A'} · ${part.mastering.integrated_lufs} LUFS · ${part.tempo?.[0]?.bpm||'?'} BPM · ${esc((part.sections||[]).map(s=>s.label).join(' / '))}</div>`).join('')}
   <div class="au-fields"><button class="ui-button ui-button-sm ui-button-secondary" type="button" id="au-a">Listen A</button><button class="ui-button ui-button-sm ui-button-secondary" type="button" id="au-b">Listen B</button></div>
   ${(r.matches||[]).map(m=>`<div class="au-fields">${btn('passage:'+m.start_us,shortTime(m.start_us))} ↔ ${shortTime(m.other_start_us)} · ${sec(m.duration_us)} s · ${Math.round(m.score*100)}%</div>`).join('')||'<small>No matching passages found.</small>'}`
  const parts=[state.source,other||state.source]
  const offsets=[state.start,other?otherStart:state.start]
  const pair=parts.map((src,i)=>{
   const audio=document.createElement('audio')
   audio.src=media(src)
   audio.preload='auto'
   audio.volume=10**((i?r.gain_b_db:r.gain_a_db)/20)
   audio.ontimeupdate=()=>{if(audio.currentTime>=sec(offsets[i]+state.span))audio.pause()}
   box.append(audio)
   return audio
  })
  let previous=0
  function toggle(i){
   const from=pair[previous]
   let elapsed=from.currentTime-sec(offsets[previous])
   if(elapsed<0||elapsed>=sec(state.span))elapsed=0
   from.pause();player().pause()
   pair[i].currentTime=sec(offsets[i])+elapsed
   pair[i].play().catch(err=>feedback(err.message))
   previous=i
  }
  get('#au-a').onclick=()=>toggle(0)
  get('#au-b').onclick=()=>toggle(1)
 }
 async function saveLyric(mode){
  const active=find(state.lyric)
  const text=val('lyrics'),group=val('group').trim()
  if(!text.trim())throw new Error('Enter words or direction')
  if(active&&['approved','locked'].includes(active.status)&&mode!=='duplicate')throw new Error('Start a new section to revise accepted lyrics')
  const data={...selection(),song:state.song,section:val('sectionType'),group,text,end_us:state.start+state.span}
  const alignment=state.alignment||active?.data
  if(mode!=='duplicate'&&alignment?.text===text&&alignment.source===state.source){
   const words=readWords()
   if(words.some((w,i)=>w.start_us<state.start||w.end_us>data.end_us||w.end_us<=w.start_us||i&&words[i-1].end_us>w.start_us))throw new Error('Word boundaries must increase within the selection')
   Object.assign(data,{estimated_syllables:alignment.estimated_syllables,confidence:alignment.confidence,review:alignment.review,untimed_indices:alignment.untimed_indices,words})
  }
  const line=item('lyric',data.section+' · '+shortTime(data.start_us),data,[state.song,state.source])
  if(active&&mode!=='duplicate')line.id=active.id
  const changes=[line]
  if(mode==='allLines'&&group){
   for(const i of bySong('lyric')){
    if(i.id===line.id||i.status!=='draft'||i.data.group!==group)continue
    const changed={...i.data,text}
    delete changed.words;delete changed.estimated_syllables;delete changed.review
    changes.push({...i,data:changed})
   }
  }
  state.lyric=line.id
  state.alignment=null
  await api.save(changes)
 }
 async function perform(raw){
  const [name,...parts]=raw.split(':')
  const key=parts.join(':')
  const src=find(state.source), entry=find(key), c=current()
  const map=sourceMap(state.source)
  switch(name){
   case 'view':return view(key)
   case 'back':return locate(position()-1)
   case 'forward':return locate(position()+1)
   case 'play':case 'lyricsPlay':
    if(!player().paused){player().pause();return}
    seek(state.start);player().dataset.stop=state.start+state.span
    return player().play()
   case 'song':{
    if(!val('songTitle').trim())throw new Error('Give the song a name')
    const song=item('song',val('songTitle'),{})
    state.song=song.id
    return api.save(song)
   }
   case 'source':return choose(key)
   case 'take':{
    if(!state.source)throw new Error('Select a recording first')
    const data={song:state.song,source:state.source,take_type:val('type'),prompt:state.prompt||'',created:new Date().toISOString(),duration_us:us(Number.isFinite(player().duration)?player().duration:0)||src?.data.duration_us||state.span}
    if(src){
     for(const k of ['blob','video_id','library_version_id','bed_id','mime'])if(src.data[k])data[k]=src.data[k]
    }else data.video_id=state.source
    const take=item('music_take',val('takeName')||src?.name||'Take',data,[state.song,state.source,state.prompt])
    return api.save(take)
   }
   case 'fav':return api.save({...entry,data:{...entry.data,favorite:!entry.data.favorite}})
   case 'favorite-section':return api.save(item('music_section',(src?.name||'Excerpt')+' · '+shortTime(state.start),{...selection(),song:state.song,favorite:true},[state.song,state.source]))
   case 'section':state.source=entry.data.source;changeSelection(entry.data.start_us,entry.data.duration_us);return draw()
   case 'approve':return api.save({...entry,status:'approved'})
   case 'compare':case 'repeat':return compare(name==='repeat')
   case 'passage':seek(+key);return player().play()
   case 'savePrompt':{
    const data={song:state.song,previous:state.prompt||'',style:val('style'),lyrics:val('text'),exclude:val('exclude'),model:val('model'),settings:JSON.parse(val('settings')),inspiration:val('inspiration'),created:new Date().toISOString()}
    const preset=item('music_prompt',val('preset')||'Prompt',data,[state.song,state.prompt])
    state.prompt=preset.id
    return api.save(preset)
   }
   case 'analyze':return analyze()
   case 'saveMap':{
    const saved=item('audio_map',(src?.name||'Recording')+' · '+shortTime(map.start_us),map,[state.source])
    return api.save(saved)
   }
   case 'stems':{
    const stems=await action('audio_stems',{...selection(),method:val('method')})
    return api.save(stems.map(d=>item('music_take',d.name,{...d,take_type:d.take_type||'stem',song:state.song,created:new Date().toISOString()},[state.source,state.song])))
   }
   case 'region':{
    const n=many('[data-tempo]').reduce((max,el)=>Math.max(max,+el.dataset.tempo+1),0)
    get('#au-tempo').insertAdjacentHTML('beforeend',tempoRow({start_us:state.cursor,bpm:120,meter:4},n))
    return
   }
   case 'dropTempo':get('[data-tempo="'+Number(key)+'"]')?.remove();return
   case 'regrid':return analyze(readTempo())
   case 'seek':return seek(map.markers[+key].time_us)
   case 'range':{
    const m=map.markers[+key]
    changeSelection(m.time_us,m.end_us-m.time_us)
    return seek(m.time_us)
   }
   case 'markIn':return changeSelection(state.cursor,state.start+state.span-state.cursor)
   case 'markOut':return changeSelection(state.start,state.cursor-state.start)
   case 'add':return append(state.source)
   case 'append':return append(key)
   case 'lane':state.index=+key;return draw()
   case 'mute':case 'solo':
    backup();state.clips[+key][name]=!state.clips[+key][name]
    draw()
    if(state.autoPreview)return preview()
    return
   case 'undo':
    if(state.history.length)state.clips=state.history.pop()
    state.index=Math.max(0,Math.min(state.index,state.clips.length-1))
    return draw()
   case 'delete':backup();state.clips.splice(state.index,1);state.index=0;return draw()
   case 'replace':backup();c.source=state.source;c.in_us=state.start;c.name=src?.name||'Recording';return draw()
   case 'inspect':state.source=c.source;state.start=c.in_us;state.span=c.duration_us;return analyze()
   case 'split':case 'trim_in':case 'trim_out':case 'crossfade':case 'fit':return edit(name)
   case 'saveRack':return api.save(item('audio_preset',val('rackName')||'Rack',{effects:c.effects||[],pitch:c.pitch||0}))
   case 'loadRack':{
    const rack=find(val('rack'))
    if(!rack)throw new Error('Choose a saved rack')
    backup();c.effects=structuredClone(rack.data.effects);c.pitch=rack.data.pitch
    return draw()
   }
   case 'addFX':case 'removeFX':case 'up':case 'down':{
    backup()
    c.effects ||= []
    const kind=val('effect')
    if(name==='addFX')c.effects.push({kind,value:effects[kind]})
    else if(name==='removeFX')c.effects.splice(+key,1)
    else{
     const to=+key+(name==='up'?-1:1)
     if(to>=0&&to<c.effects.length)c.effects.splice(to,0,c.effects.splice(+key,1)[0])
    }
    draw()
    if(state.autoPreview)return preview()
    return
   }
   case 'clearGain':backup();c.volume=[];return draw()
   case 'duck':{
    const result=await action('audio_duck',{...selection(),duration_us:c.fit_us||c.duration_us,depth_db:+val('depth'),protect:JSON.parse(val('protect'))})
    backup();c.volume=result.volume||[];return draw()
   }
   case 'preview':return preview()
   case 'render':{
    const result=await action('audio_render',{...mix(),format:val('format')})
    const asset=item('music_take',state.title,{...result,...mix(),song:state.song,take_type:'edit',created:new Date().toISOString()},[state.song,...state.clips.map(c=>c.source)])
    state.source=asset.id;state.start=0;state.span=result.duration_us;state.view='Recordings'
    return api.save(asset)
   }
   case 'saveMix':case 'copyMix':{
    const data=mix()
    const saved=item('audio_mix',state.title,data,state.clips.map(c=>c.source))
    if(name==='saveMix'&&find(state.mix))saved.id=state.mix
    state.mix=saved.id
    return api.save(saved)
   }
   case 'stitch':{
    const markers=timelineMarkers(c).filter(m=>m.kind!=='word')
    const result=await action('audio_stitch',{...mix(),markers})
    feedback('Stitch project ready')
    const link=document.createElement('a')
    link.href='/stitch/'+encodeURIComponent(result.project_id);link.textContent='Open in Stitch'
    get('#au-feedback').append(' · ',link)
    return
   }
   case 'newLine':state.lyric=null;state.alignment=null;return draw()
   case 'line':
    state.lyric=entry.id;state.alignment=null
    state.source=entry.data.source||state.source
    state.start=entry.data.start_us||0;state.span=entry.data.end_us-state.start||30e6
    return draw()
   case 'align':{
    const text=val('lyrics'),section=val('sectionType'),group=val('group'),language=val('language')
    state.transcript=val('transcript')
    state.alignment={...await action('audio_align',{...selection(),text,language,transcript:state.transcript}),text,source:state.source}
    draw()
    set('lyrics',text);set('sectionType',section);set('group',group);set('language',language)
    return
   }
   case 'word':seek(us(val('startWord'+key)));player().dataset.stop=us(val('endWord'+key));return player().play()
   case 'saveLine':case 'allLines':case 'duplicate':return saveLyric(name)
  }
 }
 draw()
}
