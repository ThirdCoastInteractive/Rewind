// Shot specs remain shared production items. The server resolves overlaps,
// nested sequences, source trims and timing notes for both web and MCP.
const transitions = ['cut','fade','fade_black','smoothleft','smoothright','zoomin','pixelize','wipeleft','wiperight','circleopen','dissolve','slideup','radial','hblur','squeezeh'];
const presets = [
  ['Slow push-in','M5 16H34m-7 -6 7 6-7 6M39 5h7v22h-7'],
  ['Orbit','M35 6a18 11 0 1 0 7 14M34 2l3 6-7 1'],
  ['Track','M4 20h39l-5 -5m0 10 5-5M3 12h40'],
  ['Whip pan','M3 12h25M9 18h33l-8 -8m0 16 8 -8M16 24h10'],
  ['Crane reveal','M5 26Q23 26 40 5m-9 0h9v9']
];
let previous, selected = '', mode='Grid', lastProject='', output=null;
const us = n => Math.round(+n*1e6);
const seconds = n => +(n/1e6).toFixed(6);
const order = (a,b)=>a.name.localeCompare(b.name, undefined, {numeric:true});
export function storyClock(time,unit,fps,points) {
  if(unit==='Frames') return Math.round(time*fps/1e6)+'f';
  if(unit==='Bars'){
    let bar=0, beat=0;
    for(const p of points){
      if(p.time_us>time)break;
      if(p.kind==='downbeat'){bar++;beat=1}
      if(p.kind==='beat')beat++;
    }
    if(beat)return Math.max(1,bar)+'.'+beat;
  }
  const ms=Math.floor(time/1000);
  return Math.floor(ms/60000)+':'+String(Math.floor(ms/1000)%60).padStart(2,'0')+'.'+String(ms%1000).padStart(3,'0');
}
export function moveStoryShot(ids,from,to){
  if(!Number.isInteger(from)||!Number.isInteger(to)||Math.min(from,to)<0||Math.max(from,to)>=ids.length)return ids;
  const next=ids.slice();
  next.splice(to,0,...next.splice(from,1));
  return next;
}
export function storyPosition(keys,t){
  return keys?.filter(x=>x.at_us<=t).at(-1);
}

export default async function renderStory(root,api){
  previous?.();
  const {project,items,id,esc,media}=api;
  const all=k=>items.filter(x=>x.kind===k).sort(order);
  const boards=all('storyboard');
  const get=key=>project.items[key];
  const onError=err=>{const msg=err.message||String(err);const alert=root.querySelector('dialog[open] [role=alert]');if(alert)alert.textContent=msg;else api.notify(msg)};
  const safe=fn=>async ev=>{try{await fn(ev)}catch(e){onError(e)}};
  const pick=(name,list,value,empty='—',multiple=false)=>`<select class="ui-control" name="${name}" ${multiple?'multiple size="4"':''}>${multiple?'':`<option value="">${esc(empty)}</option>`}${list.map(o=>{
    const key=typeof o==='string'?o:o.id;
    return `<option value="${esc(key)}" ${(multiple?value?.includes(key):value===key)?'selected':''}>${esc(typeof o==='string'?o:o.name)}</option>`
  }).join('')}</select>`;
  const btn=(act,name,primary=false)=>`<button type="button" data-story="${act}" class="ui-button ui-button-sm ui-button-${primary?'primary':'secondary'}">${esc(name)}</button>`;
  const group=(title,html,open=false)=>`<details class="sb-section" ${open?'open':''}><summary>${esc(title)}</summary><div class="cr-stack">${html}</div></details>`;
  const field=(label,html)=>`<label>${esc(label)}${html}</label>`;
  const input=(name,value='',type='text',extra='')=>`<input class="${type==='range'?'':'ui-control'}" name="${name}" value="${esc(String(value??''))}" type="${type}" ${extra}>`;
  const number=(name,n=0)=>input(name,n,'number','step="any" min="0"');
  const area=(name,text='')=>`<textarea class="ui-control form-textarea" rows="2" name="${name}">${esc(text||'')}</textarea>`;
  const check=(name,checked,label)=>`<label class="sb-check"><input type="checkbox" name="${name}" ${checked?'checked':''}>${esc(label)}</label>`;
  const status=v=>field('Review',pick('status',['draft','proposed','approved','locked','rejected','superseded'],v||'draft','Draft'));
  const save=(...list)=>api.save(list);
  if(lastProject!==project.id){
    lastProject=project.id;
    selected=new URLSearchParams(location.search).get('board')||'';
    output=null;mode='Grid';
  }
  const board=boards.find(b=>b.id===selected)||boards[0];
  selected=board?.id;
  const data=board?.data||{};
  const shotIDs=data.shot_ids||[];
  const template=document.getElementById('creative-story-template');
  if(!template)throw Error('Missing storyboard template. Reload the production.');
  const rootBox=template.content.firstElementChild.cloneNode(true);
  if(board)rootBox.querySelector('[data-story-empty]').remove();
  else rootBox.querySelector('.sb-page').remove();
  root.replaceChildren(rootBox);
  const $=sel=>rootBox.querySelector(sel);
  const $$=sel=>[...rootBox.querySelectorAll(sel)];
  const click=(key,fn)=>{const b=$(`[data-story="${key}"]`);if(b)b.onclick=safe(fn)};
  const choose=key=>{selected=key;output=null;return renderStory(root,api)};
  let dispose=()=>{};
  previous=()=>dispose();
  const dialog=$('.sb-dialog');
  const open=(title,content,submit,action='Save')=>{
    dialog.innerHTML=`<form class="cr-stack"><header class="cr-row"><strong>${esc(title)}</strong><button type="button" class="ui-button ui-button-ghost ui-button-sm" data-close>Close</button></header>${content}${submit?`<footer class="cr-row"><span role="alert"></span><button type="submit" class="ui-button ui-button-primary ui-button-sm">${esc(action)}</button></footer>`:''}</form>`;
    dialog.querySelector('[data-close]').onclick=()=>dialog.close();
    const form=dialog.querySelector('form');
    form.onsubmit=safe(async e=>{
      e.preventDefault();
      if(!submit)return;
      e.submitter?.setAttribute('disabled','');
      try{await submit(new FormData(form));dialog.close()}finally{e.submitter?.removeAttribute('disabled')}
    });
    if(!dialog.open)dialog.showModal();
    return form
  };
  const addBoard=()=>open('New storyboard',field('Title',input('name','','text','required maxlength="160" autofocus')),async f=>{
    selected=id();output=null;
    await save({id:selected,kind:'storyboard',name:f.get('name'),status:'draft',data:{shot_ids:[],fps:30,width:1920,height:1080}})
  },'Create board');
  const page=$('.sb-page');
  if(!board)click('start',addBoard);
  else{
    click('new',addBoard);
    const select=$('[name=board]');
    select.replaceChildren(...boards.map(b=>new Option(b.name,b.id,false,b.id===selected)));
    select.onchange=e=>choose(e.target.value);
    $('.sb-menu').addEventListener('click',e=>{
      if(e.target.closest('button'))$('.sb-menu').open=false
    });
  }
  const mediaItems=items.filter(i=>['media','music_take','bumper','sample','take'].includes(i.kind)&&!i.data.mime?.startsWith?.('image/')&&(i.kind!=='take'||i.data.video_id)).sort(order);
  const images=items.filter(i=>i.kind==='reference'||i.kind==='media'&&i.data.mime?.startsWith('image/')).sort(order);
  const lines=items.filter(i=>['lyric','script_line','line'].includes(i.kind)).sort((a,b)=>a.data.start_us-b.data.start_us);
  const showOutput=val=>{
    output=val;
    const dest=$('.sb-output');
    if(dest){
      dest.innerHTML=`<a href="/stitch/${encodeURIComponent(val.stitch_id)}">Open in Stitch ↗</a> · Revision ${esc(String(val.stitch_revision))} ${btn('conform','Replace footage')}`;
      click('conform',conform)
    }
  };
  click('template',()=>templateDialog());
  function templateDialog(){
    const templates=all('edit_template');
    const form=open('Reuse a Stitch timeline',field('Saved arrangement',pick('template',templates,'','Capture from Stitch'))+
      field('Stitch project ID',input('stitch_id','','text','required'))+
      field('New title',input('title','','text','required maxlength="150"'))+
      field('Replace picture with',pick('video_id',mediaItems,'','Keep original sources'))+
      check('store',false,'Save this arrangement as a template')+'<p class="cr-muted">Uses the current revision when capturing a template. A saved template requires the same source revision.</p>',
      async f=>{
        const tmpl=get(f.get('template'));
        const a={stitch_id:f.get('stitch_id'),title:f.get('title'),video_id:f.get('video_id'),stitch_revision:tmpl?.data.stitch_revision};
        const {value:v}=await api.call('story_template',{...a,commit:!f.get('store')});
        if(f.get('store'))await save({id:id(),name:a.title,kind:'edit_template',status:'draft',data:{stitch_id:a.stitch_id,stitch_revision:v.stitch_revision}});
        else location.assign('/stitch/'+encodeURIComponent(v.stitch_id))
      },'Apply');
    form.elements.template.onchange=()=>{
      const i=get(form.elements.template.value);
      form.elements.stitch_id.value=i?.data.stitch_id||'';
      form.elements.stitch_id.readOnly=!!i;
      form.elements.title.value=i?.name||'';
    }
  }
  if(!board)return;
  const updateOrder=list=>save({...board,status:'draft',data:{...data,shot_ids:list},refs:[...new Set([...(board.refs||[]).filter(x=>!shotIDs.includes(x)),...list])]});
  const insert=async item=>{
    const list=[...shotIDs,item.id];
    await save(item,{...board,status:'draft',data:{...data,shot_ids:list},refs:[...new Set([...(board.refs||[]),item.id])]})
  };
  function branch(){
    open('Create alternate cut',field('Branch name',input('name',board.name+' · Alternate','text','required'))+
      check('freeze',false,'Freeze linked sequences as independent shots'),async f=>{
        const {value:v}=await api.call('story_branch',{board_id:selected,expected_revision:project.revision,operation_key:id(),name:f.get('name'),freeze:!!f.get('freeze')});
        selected=v.board_id;output=null;
        await api.reload()
      },'Branch')
  }
  click('branch',branch);
  click('compare',()=>{
    const form=open('Compare cuts',field('Compare against',pick('compare',boards.filter(i=>i.id!==selected),data.branch_of,'Choose another board'))+'<div class="sb-diff"></div>');
    const select=form.elements.compare;
    select.onchange=safe(async()=>{
      if(!select.value)return;
      const {value:v}=await api.call('story_plan',{board_id:selected,compare_id:select.value});
      form.querySelector('.sb-diff').innerHTML=v.changes?.map(c=>`<article class="cr-card"><b>${esc(c.field)}</b><div class="sb-pair"><del>${esc(JSON.stringify(c.from))}</del><ins>${esc(JSON.stringify(c.to))}</ins></div></article>`).join('')||'No changes.'
    });
    if(select.value)select.onchange()
  });
  const boardSettings=()=>{
    const style=data.caption_style||{};
    const form=open('Board settings',field('Title',input('name',board.name,'text','required maxlength="160"'))+
      `<div class="sb-pair">${status(board.status)}${field('FPS',number('fps',data.fps||30))}${field('Width',number('width',data.width||1920))}${field('Height',number('height',data.height||1080))}</div>`+
      field('Soundtrack',pick('music_id',mediaItems,data.music_id,'No music'))+
      field('Music in-point (s)',number('music_in',seconds(data.music_in_us||0)))+
      field('Tempo, events and waveform',pick('map_id',all('audio_map'),data.map_id,'No audio map'))+
      field('Script and lyrics',pick('lyric_ids',lines,data.lyric_ids,'',true))+
      group('Dialogue ducking',field('Reduction (dB)',number('duck_db',data.duck_db??8))+btn('generate','Use detected speech')+field('Gain points in seconds and dB, one pair per line',area('points',(data.envelope||[]).map(x=>seconds(x.time_us)+' '+x.value).join('\n'))))+
      group('Caption style',`<div class="sb-pair">${field('Text',input('color',style.color||'#ffffff','color'))}${field('Highlight',input('highlight',style.highlight_color||'#ffbe54','color'))}${field('Size',number('size',style.font_size||50))}${field('Animation',pick('animation',['none','fade','pop','scale','bounce'],style.animation))}</div>`+check('words',style.word_highlight,'Highlight timed words')),
      async f=>{
        const d={...data,lyric_ids:f.getAll('lyric_ids'),music_id:f.get('music_id'),map_id:f.get('map_id'),music_in_us:us(f.get('music_in')),duck_db:+f.get('duck_db'),width:+f.get('width'),height:+f.get('height'),fps:+f.get('fps'),
          envelope:f.get('points').trim().split('\n').filter(Boolean).map(line=>{
            const [t,g]=line.trim().split(/\s+/).map(Number);
            if(!Number.isFinite(t)||!Number.isFinite(g))throw Error('Use one seconds and dB pair per line.');
            return {time_us:us(t),value:g}
          }),
          caption_style:{...style,color:f.get('color'),highlight_color:f.get('highlight'),font_size:+f.get('size'),animation:f.get('animation'),word_highlight:!!f.get('words')}};
        await save({...board,data:d,name:f.get('name'),status:f.get('status')||'draft',refs:[...new Set([...shotIDs,...d.lyric_ids,d.music_id,d.map_id].filter(Boolean))]})
      });
    form.querySelector('[data-story=generate]').onclick=()=>{
      form.elements.points.value=(plan.ducking||[]).map(x=>seconds(x.time_us)+' '+x.value).join('\n');
    }
  };
  click('settings',boardSettings);
  let plan={shots:[],notes:[],lines:[],duration_us:0};
  let issue='';
  try{plan=(await api.call('story_plan',{board_id:selected})).value}catch(err){issue=err.message}
  if(!rootBox.isConnected)return;
  const shots=plan.shots;
  const markers=(plan.markers||[]).slice().sort((a,b)=>a.time_us-b.time_us);
  let unit='Timecode';
  const clock=t=>storyClock(t,unit,data.fps||30,markers);
  const still=(key,alt='Guide frame')=>key?`<img src="${esc(media(key))}" alt="${esc(alt)}" loading="lazy">`:'<span class="sb-blank">No frame</span>';
  const source=key=>get(key)?.data||{};
  const write=async animatic=>{
    const {value:v}=await api.call('story_stitch',{board_id:selected,expected_revision:project.revision,animatic});
    showOutput(v)
  };
  function conform(){
    const f=open('Replace a shot in Stitch',field('Timeline shot',pick('segment_id',shots.map(e=>({id:e.segment_id,name:e.number+' · '+e.name})),'','Choose shot'))+
      field('New source',pick('video_id',mediaItems,'','Choose footage'))+field('Source in (s)',number('source_in',0))+
      check('separate_audio',false,'Separate source audio in Stitch')+
      field('Stitch revision',number('revision',output.stitch_revision))+'<output></output>',async form=>{
        const a={separate_audio:!!form.get('separate_audio'),segment_id:form.get('segment_id'),video_id:form.get('video_id'),source_in_us:us(form.get('source_in')),stitch_id:output.stitch_id,stitch_revision:+form.get('revision')};
        const {value:v}=await api.call('story_replace',a);
        if(!confirm('Keep '+clock(v.segment.start_us)+' – '+clock(v.segment.start_us+v.segment.duration_us)+' and update '+v.changed_ids.join(', ')+'?'))return;
        const {value:r}=await api.call('story_replace',{...a,commit:true,operation_key:id()});
        showOutput({...output,stitch_revision:r.stitch_revision})
      },'Preview replacement');
    f.elements.segment_id.onchange=()=>{const e=shots.find(x=>x.segment_id===f.elements.segment_id.value);f.elements.video_id.value=e?.spec.video_id||''}
  }

  function editShot(item,index=-1){
    const x=item?.data||{};
    const entry=shots.find(e=>e.id===item?.id);
    const prev=entry?shots[entry.number-2]:shots.at(-1);
    const picture=(label,key)=>field(label,pick(key,images,x[key],'Select still')+`<div class="sb-frame" data-picture="${key}">${still(x[key])}</div>`);
    const sel=(label,key,options,multi=false)=>field(label,pick(key,options,x[key],'—',multi));
    const keys=['scene','camera','lens','framing','movement','lighting','palette','environment','dialogue','narration','lyrics','music','sound_effects','lip_sync','prompt','negative_prompt','model','production_status','kinetic_text','start_description','end_description'];
    const text=(key,label,large=false)=>field(label,large?area(key,x[key]):input(key,x[key]));
    const castRow=a=>`<div class="sb-cast cr-card cr-stack">
      <div class="cr-row">${pick('character_id',all('character'),a.character_id,'Character')}<button type="button" data-remove>Remove</button></div>
      <div class="sb-pair">${field('Skin',pick('skin_id',all('skin').filter(s=>s.data.character_id===a.character_id),a.skin_id,'Default'))}${field('Expression',pick('expression_id',all('expression').filter(s=>s.data.character_id===a.character_id),a.expression_id))}${['pose','position','blocking','performance','clothing','makeup','accessories'].map(k=>field(k[0].toUpperCase()+k.slice(1),input(k,a[k]))).join('')}</div>
    </div>`;
    const contents=`<div class="sb-pair">${field('Shot title',input('name',item?.name||'Shot '+(shots.length+1),'text','required autofocus'))}${status(item?.status)}
      ${field('Duration (s)',number('duration',seconds(x.duration_us||3000000)))}${text('production_status','Production stage')}</div>
      <small>${entry?'Current position '+clock(entry.start_us)+' – '+clock(entry.end_us):'Starts after '+clock(plan.duration_us)}</small>
      <div class="sb-pair">${picture('Start frame','start_frame_id')}${picture('End frame','end_frame_id')}${text('start_description','Opening pose')}${text('end_description','Closing pose')}</div>
      <div class="sb-frame sb-scrub"></div>${field('Review motion',input('scrub',0,'range','min="0" max="100"'))}
      ${prev?group('Continuity from '+prev.name,`<div class="sb-pair"><div>Outgoing<div class="sb-frame">${still(prev.spec.end_frame_id||prev.spec.start_frame_id)}</div></div><div>Incoming<div class="sb-frame" data-picture="start_frame_id">${still(x.start_frame_id)}</div></div></div>`):''}
      ${group('Scene and cast',`<div class="sb-pair">${text('scene','Scene')}${sel('Location','location_id',all('location'))}${sel('Props','prop_ids',all('prop'),true)}${sel('References','reference_ids',images,true)}</div>`+`<div class="sb-people cr-stack">${(x.cast||[]).map(castRow).join('')}</div>`+btn('actor','Add cast member'))}
      ${group('Camera and light',`<div class="sb-pair">${text('camera','Camera position')}${text('lens','Lens')}${text('framing','Framing')}${text('movement','Movement')}</div>
       <div class="sb-presets">${presets.map(([name,path],j)=>`<button type="button" data-preset="${j}"><svg viewBox="0 0 48 32" aria-hidden="true"><path d="${path}" stroke="currentColor" stroke-width="2" fill="none"/></svg>${name}</button>`).join('')}</div>
       <div class="sb-pair">${field('Speed',pick('speed',['slow','normal','fast'],x.speed||'slow'))}${field('Direction',pick('direction',['forward','back','left','right','up','down'],x.direction||'forward'))}${field('Intensity',input('intensity',x.intensity||50,'range','min="1" max="100"'))}${text('lighting','Lighting')}${text('palette','Palette')}${text('environment','Environmental motion')}</div>`)}
      ${group('Script and soundtrack',sel('Timed lines','lyric_ids',lines,true)+text('dialogue','Dialogue',true)+text('narration','Narration',true)+text('lyrics','Lyrics',true)+text('lip_sync','Lip sync')+
        `<div class="sb-pair">${sel('Voice','voice_id',mediaItems)}${sel('Music cue','music_id',mediaItems)}${sel('Effects clip','sound_id',mediaItems)}${field('Effect in-point (s)',number('sound_in',seconds(x.sound_in_us||0)))}${text('music','Score direction')}${text('sound_effects','Sound direction')}</div>`+check('protect_music',x.protect_music,'Keep music at full level'))}
      ${group('Typography',text('kinetic_text','Animated text')+`<div class="sb-pair">${field('Size',number('text_size',x.text_size||50))}${field('Color',input('text_color',x.text_color||'#ffffff','color'))}</div>`+
        field('Position keyframes · seconds, x, y',area('text_keys',(x.text_keyframes||[]).map(k=>[seconds(k.at_us),k.x,k.y].join(' ')).join('\n')))+'<div class="cr-row">'+btn('glitch','Glitch',true)+btn('jitter','Jitter')+btn('dropout','Vertical jump')+btn('previewtype','Preview')+'</div>'+'<div class="sb-screen sb-type-demo"><span></span></div>')}
      ${group('Transitions and footage',`<div class="sb-pair">${sel('In','transition_in',transitions)}${sel('Out','transition_out',transitions)}${field('Overlap (s)',number('overlap',seconds(x.transition_us||250000)))}${sel('End card','end_card_id',all('end_card'))}${sel('Video','video_id',mediaItems)}${field('Source in (s)',number('source_in',seconds(x.source_in_us||0)))}</div>`+field('Or archive video ID',input('archive',x.video_id&&!get(x.video_id)?x.video_id:''))+check('separate_audio',x.separate_audio,'Separate source audio in Stitch'))}
      ${group('Generation',sel('Style','style_id',all('style'))+text('prompt','Prompt',true)+text('negative_prompt','Exclusions',true)+text('model','Preferred model'))}
    `;
    function typeKeys(raw){
      return raw.trim().split('\n').filter(Boolean).map(row=>{
        const [t,x,y]=row.trim().split(/[ ,]+/).map(Number);
        if(![t,x,y].every(Number.isFinite))throw Error('Enter time, x and y on each line.');
        return {at_us:us(t),x,y}
      })
    }
    const form=open(item?'Edit shot':'New shot',contents,async f=>{
      const d={...x,duration_us:us(f.get('duration')),source_in_us:us(f.get('source_in')),transition_us:us(f.get('overlap')),sound_in_us:us(f.get('sound_in')),
        separate_audio:!!f.get('separate_audio'),protect_music:!!f.get('protect_music'),video_id:f.get('video_id')||f.get('archive').trim(),text_size:+f.get('text_size'),text_keyframes:typeKeys(f.get('text_keys'))};
      for(const key of [...keys,'transition_in','transition_out','start_frame_id','end_frame_id','voice_id','sound_id','music_id','style_id','location_id','end_card_id','speed','direction','intensity','text_color'])d[key]=f.get(key);
      for(const key of ['lyric_ids','prop_ids','reference_ids'])d[key]=f.getAll(key);
      d.cast=[...form.querySelectorAll('.sb-cast')].map(row=>Object.fromEntries([...row.querySelectorAll('[name]')].map(el=>[el.name,el.value]))).filter(a=>a.character_id);
      if(d.video_id!==x.video_id)delete d.take_id;
      const linked=[d.take_id,d.video_id,d.end_card_id,d.start_frame_id,d.end_frame_id,d.voice_id,d.sound_id,d.music_id,d.style_id,d.location_id,...d.lyric_ids,...d.prop_ids,...d.reference_ids,...d.cast.flatMap(a=>[a.character_id,a.skin_id,a.expression_id])];
      const shot={id:item?.id||id(),kind:'shot',name:f.get('name'),status:f.get('status')||'draft',data:d,refs:[...new Set(linked.filter(k=>get(k)))]};
      if(!item)await insert(shot);
      else await save(shot)
    });
    const el=form.elements;
    const renderFrames=()=>{
      for(const key of ['start_frame_id','end_frame_id']){
        const k=el[key].value;
        form.querySelectorAll(`[data-picture="${key}"]`).forEach(node=>node.innerHTML=still(k));
      }
      const box=form.querySelector('.sb-scrub');
      const k=el.start_frame_id.value,l=el.end_frame_id.value;
      box.innerHTML=still(k||l)+still(l||k);box.lastElementChild.style.opacity=el.scrub.value/100;
    };
    el.start_frame_id.onchange=el.end_frame_id.onchange=renderFrames;
    el.scrub.oninput=()=>form.querySelector('.sb-scrub').lastElementChild.style.opacity=el.scrub.value/100;
    renderFrames();
    form.querySelector('[data-story=actor]').onclick=()=>form.querySelector('.sb-people').insertAdjacentHTML('beforeend',castRow({}));
    form.addEventListener('click',e=>{if(e.target.hasAttribute('data-remove'))e.target.closest('.sb-cast').remove()});
    form.addEventListener('change',e=>{
      if(e.target.name!=='character_id')return;
      const row=e.target.closest('.sb-cast');
      for(const kind of ['skin','expression'])row.querySelector('[name='+kind+'_id]').outerHTML=pick(kind+'_id',all(kind).filter(i=>i.data.character_id===e.target.value),'')
    });
    for(const b of form.querySelectorAll('[data-preset]'))b.onclick=()=>{
      el.movement.value=`${presets[+b.dataset.preset][0]} · ${el.speed.value} · ${el.direction.value} · ${el.intensity.value}%`
    };
    const w=data.width||1920,h=data.height||1080;
    for(const [effect,offsets] of Object.entries({
      glitch:[[0,0],[14,2],[-8,-1],[4,0],[0,0]],
      jitter:[[0,0],[5,-1],[-3,3],[2,-4],[-5,-3],[4,2],[-2,1],[0,0]],
      dropout:[[0,0],[0,-24],[0,18],[0,-8],[0,0]]
    })){
      form.querySelector('[data-story='+effect+']').onclick=()=>{
        const step=Math.min(.05,+el.duration.value/offsets.length);
        el.text_keys.value=offsets.map(([dx,dy],n)=>[
          +(n*step).toFixed(6),Math.round(w*(.25+dx/1920)),Math.round(h*(.45+dy/1080))
        ].join(' ')).join('\n');
        form.querySelector('[data-story=previewtype]').click()
      }
    }
    form.querySelector('[data-story=previewtype]').onclick=safe(()=>{
      const k=typeKeys(el.text_keys.value),target=form.querySelector('.sb-type-demo span');
      target.getAnimations().forEach(anim=>anim.cancel());
      target.textContent=el.kinetic_text.value||'Preview';
      target.style.color=el.text_color.value;
      target.style.fontSize=el.text_size.value/w*target.parentNode.clientWidth+'px';
      if(k.length)target.animate(k.map(x=>({left:x.x/w*100+'%',top:x.y/h*100+'%',offset:x.at_us/us(el.duration.value),easing:'steps(1, end)'})),{duration:+el.duration.value*1000,fill:'both'})
    });
  }


  $('.sb-issue').textContent=issue;
  $('.sb-issue').hidden=!issue;
  $('.sb-screen').style.aspectRatio=(+data.width||1920)+'/'+(+data.height||1080);
  $('[name=time]').max=plan.duration_us;
  $('.sb-total').textContent=shots.length+' shot'+(shots.length===1?'':'s')+' · '+clock(plan.duration_us);
  $('.sb-approval').textContent=plan.approved?'Approved sequence':'Approve the board and its shots to create a production cut.';
  $('.sb-review summary').textContent='Review · '+plan.notes.length+' note'+(plan.notes.length===1?'':'s');
  $('.sb-review .cr-stack').innerHTML=plan.notes.map(n=>`<button class="sb-note" data-seek="${shots[n.shot-1]?.start_us||0}"><b>${n.shot?'#'+n.shot+' · ':''}${esc(n.field)}</b> ${esc(n.message)}</button>`).join('')||'<small>No timing or continuity issues found.</small>';
  $('.sb-review').open=!!plan.notes.length;
  page.hidden=false;
  click('shot',()=>editShot());
  click('script',()=>open('Timed line',field('Script',area('text'))+field('Start (s)',number('start',0))+field('End (s)',number('end',3)),async f=>{
    const text=f.get('text').trim(),start=us(f.get('start')),end=us(f.get('end'));
    if(!text||end<=start)throw Error('Add a line with a positive duration.');
    const line={id:id(),kind:'script_line',name:text.slice(0,70),status:'draft',data:{text,start_us:start+(data.music_in_us||0),end_us:end+(data.music_in_us||0)}};
    await save(line,{...board,status:'draft',refs:[...(board.refs||[]),line.id],data:{...data,lyric_ids:[...(data.lyric_ids||[]),line.id]}})
  }));
  click('link',()=>open('Insert existing shot or sequence',field('Reference',pick('linked',[...all('shot'),...boards.filter(b=>b!==board)],'','Choose item'))+'<small>Linked shots follow edits to the original. Branch with Freeze to preserve this arrangement.</small>',async f=>{
    if(f.get('linked'))await updateOrder([...shotIDs,f.get('linked')])
  },'Insert'));
  click('animatic',()=>write(true));
  click('stitch',()=>write(false));
  $('[data-story=stitch]').disabled=!plan.approved||!shots.length;
  $('[data-story=animatic]').disabled=!shots.length;
  if(output)showOutput(output);
  let at=0,playing=false,epoch=0,raf=0;
  const screen=$('.sb-screen'),player=$('.sb-player'),layers=$('.sb-layers'),slider=$('[name=time]');
  const channels=new Map();
  const stop=()=>{
    playing=false;cancelAnimationFrame(raf);
    $('[data-story=play]').textContent='Play';
    for(const el of channels.values())el.pause()
  };
  dispose=()=>{stop();for(const el of channels.values()){el.removeAttribute('src');el.load()}channels.clear()};
  const activeAt=t=>shots.filter(e=>e.start_us<=t&&e.end_us>t);
  const script=[...plan.lines,...shots.filter(e=>!e.spec.lyric_ids?.length&&(e.spec.dialogue||e.spec.narration||e.spec.lyrics)).map(e=>({text:[e.spec.dialogue,e.spec.narration,e.spec.lyrics].filter(Boolean).join(' '),start_us:e.start_us,end_us:e.end_us}))].sort((a,b)=>a.start_us-b.start_us);
  $('.sb-lines').innerHTML=script.map(l=>`<button data-seek="${l.start_us}"><small>${clock(l.start_us)}</small> ${esc(l.text)}</button>`).join('')||'<small>Link lyrics in board settings or add a timed line.</small>';
  const scriptEls=$$('.sb-lines button');
  function draw(){
    const c=$('canvas'),ctx=c.getContext('2d'),w=c.width,h=c.height;
    const theme=getComputedStyle(c);
    const color=(key,opacity)=>'rgb('+(theme.getPropertyValue('--rw-'+key+'-rgb')||'128 128 128')+' / '+opacity+')';
    ctx.clearRect(0,0,w,h);
    const map=source(data.map_id);
    const px=t=>w*t/Math.max(plan.duration_us,1);
    ctx.fillStyle=color('ink',.55);
    const wave=map.waveform||[];
    const span=map.duration_us||plan.duration_us;
    for(let n=0;n<w;n++){
      const sourceTime=n/w*plan.duration_us+(data.music_in_us||0)-(map.start_us||0);
      const y=Math.abs(wave[Math.floor(sourceTime/span*wave.length)]||0)*26;
      ctx.fillRect(n,50-y,1,2*y)
    }
    for(const e of shots){
      ctx.fillStyle=color('accent',e.number%2 ? .45 : .72);
      ctx.fillRect(px(e.start_us),0,Math.max(1,px(e.duration_us)-1),15)
    }
    for(const l of script){
      ctx.fillStyle=color('accent',.75);ctx.fillRect(px(l.start_us),77,Math.max(1,px(l.end_us-l.start_us)-1),8)
    }
    for(const p of markers){
      ctx.fillStyle=color('ink',p.kind==='downbeat'?1:p.kind==='beat' ? .5 : .35);
      ctx.fillRect(px(p.time_us),p.kind==='downbeat'?0:20,2,p.kind==='downbeat'?74:24)
    }
  }
  draw();
  function paint(){
    if(!rootBox.isConnected){dispose();return}
    const time=Math.min(at,Math.max(0,plan.duration_us-1));
    const active=activeAt(time),e=active.at(-1);
    const using=new Set();
    function sync(channel,src,t,video=false,volume=1){
      if(!src)return;
      const spec=source(src);
      if(spec.duration_us&&t>=spec.duration_us)return;
      using.add(channel);
      let el=channels.get(channel);
      if(!el){
        el=document.createElement(video?'video':'audio');
        let stream=src;for(let n=0;n<32&&get(stream)?.kind==='music_take';n++){const d=source(stream);if(d.video_id||d.blob||!d.source)break;stream=d.source} el.src=media(stream);el.playsInline=true;el.preload='auto';
        el.onerror=()=>{if(el.hasAttribute('src'))api.notify('Preview unavailable for '+(get(src)?.name||src))};
        channels.set(channel,el)
      }
      el.volume=Math.min(1,Math.max(0,volume));
      const target=Math.max(0,t/1e6);
      if(Math.abs(el.currentTime-target)>(playing ? .15 : .001))el.currentTime=target;
      if(playing&&el.paused&&!el.ended)el.play().catch(()=>{});
      return el
    }
    let db=0;
    for(const [n,point] of (plan.ducking||[]).entries()){
      if(point.time_us>time){
        const before=plan.ducking[n-1];
        if(before)db=before.value+(point.value-before.value)*(time-before.time_us)/(point.time_us-before.time_us);
        break
      }
      db=point.value
    }
    sync('score',data.music_id,time+(data.music_in_us||0),false,10**(db/20));
    for(const entry of active){
      const x=entry.spec,t=time-entry.start_us,tag=entry.segment_id;
      let layer=[...layers.children].find(el=>el.dataset.layer===tag);
      if(!layer){
        layer=document.createElement('div');layer.className='sb-layer';layer.dataset.layer=tag;
        if(!x.video_id){
          layer.innerHTML=still(x.start_frame_id||x.end_frame_id);
          if(x.end_frame_id&&x.start_frame_id&&x.end_frame_id!==x.start_frame_id)layer.insertAdjacentHTML('beforeend',still(x.end_frame_id))
        }
        layers.append(layer)
      }
      const video=sync('video:'+tag,x.video_id,t+(x.source_in_us||0),true);
      if(video&&video.parentElement!==layer)layer.prepend(video);
      if(!x.video_id&&layer.children.length>1)layer.children[1].style.opacity=t/entry.duration_us;
      const mix=Math.min(1,t/Math.max(1,entry.overlap_us));
      layer.style.opacity=entry.overlap_us?mix:1;
      layer.style.zIndex=entry.number;
      sync('voice:'+tag,x.voice_id,t);
      sync('cue:'+tag,x.music_id,t);
      sync('fx:'+tag,x.sound_id,t+(x.sound_in_us||0));
      sync('card:'+tag,source(x.end_card_id).music_id,t);
    }
    for(const layer of [...layers.children])if(!active.some(e=>e.segment_id===layer.dataset.layer))layer.remove();
    for(const [key,el]of channels)if(!using.has(key)){el.pause();el.removeAttribute('src');el.load();channels.delete(key)}
    const sub=$('.sb-sub'),style=data.caption_style||{};
    let current;
    script.forEach((l,j)=>{
      const yes=l.start_us<=time&&l.end_us>time;
      if(yes)current=l;
      scriptEls[j].classList.toggle('is-active',yes)
    });
    sub.style.color=style.color||'white';
    sub.style.fontSize=(style.font_size||50)/(data.width||1920)*screen.clientWidth+'px';
    if(current?.words?.length&&style.word_highlight){
      sub.innerHTML=current.words.map(w=>w.start_us<=time&&time<w.end_us?`<mark>${esc(w.text)}</mark>`:esc(w.text)).join(' ');
      const mark=sub.querySelector('mark');if(mark)mark.style.color=style.highlight_color||'#ffbf60'
    }else sub.textContent=current?.text||'';
    const type=$('.sb-type'),x=e?.spec;
    const pos=storyPosition(x?.text_keyframes,time-e?.start_us);
    type.textContent=x?.text_keyframes?.length&&!pos?'':x?.kinetic_text||'';
    type.style.left=(pos?.x||0)/(data.width||1920)*100+'%';
    type.style.top=(pos?.y||0)/(data.height||1080)*100+'%';
    type.style.color=x?.text_color||'#fff';
    type.style.fontSize=(x?.text_size||50)/(data.width||1920)*screen.clientWidth+'px';
    slider.value=at;
    $('.sb-time').textContent=clock(at);
    $('.sb-current').textContent=e?e.number+' · '+e.name:'No shots yet';
    $('.sb-needle').style.left=at/Math.max(1,plan.duration_us)*100+'%';
    if(playing){
      if(at>=plan.duration_us){stop();return}
      raf=requestAnimationFrame(now=>{at=Math.min(plan.duration_us,Math.round((now-epoch)*1000));paint()})
    }
  }
  function seek(t){
    stop();at=Math.min(plan.duration_us,Math.max(0,Math.round(t)));paint()
  }
  slider.oninput=()=>seek(+slider.value);
  $('.sb-ruler').onclick=ev=>{const b=ev.currentTarget.getBoundingClientRect();seek((ev.clientX-b.left)*plan.duration_us/b.width)};
  click('play',()=>{
    if(playing){stop();return}
    if(at>=plan.duration_us)at=0;
    playing=true;epoch=performance.now()-at/1000;
    $('[data-story=play]').textContent='Pause';paint()
  });
  click('full',()=>document.fullscreenElement?document.exitFullscreen():player.requestFullscreen());
  click('snap',async()=>{
    const modes=$$('.sb-snaps input:checked').map(el=>el.name);
    if(!modes.length)throw Error('Enable a snap type first.');
    const {value:v}=await api.call('story_plan',{board_id:selected,near_us:at,modes});
    if(!v.snap?.length)throw Error('No matching edit point within half a second.');
    seek(v.snap[0].time_us)
  });
  click('cut',async()=>{
    const shot=shots.findLast(e=>e.start_us<at&&e.end_us>=at);
    if(!shot||!shotIDs.includes(shot.id))throw Error('Seek inside a direct shot to trim it.');
    const i=get(shot.id);
    if(confirm('Set '+i.name+' to '+seconds(at-shot.start_us)+' seconds and ripple later shots?')){
      await save({...i,status:'draft',data:{...i.data,duration_us:at-shot.start_us}})
    }
  });
  for(const el of $$('[data-seek]'))el.onclick=()=>seek(+el.dataset.seek);
  function renderCards(){
    const cards=$('.sb-cards');
    cards.className='sb-cards sb-'+mode.toLowerCase();
    rootBox.classList.toggle('sb-present',mode==='Presentation');
    player.hidden=!shots.length;
    $('.sb-views').hidden=!shots.length;
    for(const b of $$('[data-mode]'))b.setAttribute('aria-pressed',String(mode===b.dataset.mode));
    let next=0;
    function count(key){
      const item=get(key);
      if(item?.kind==='storyboard')return (item.data.shot_ids||[]).reduce((sum,x)=>sum+count(x),0);
      return 1
    }
    cards.innerHTML=shotIDs.map((key,j)=>{
      const item=get(key);
      const n=count(key),start=shots[next],end=shots[next+n-1];
      next+=n;
      const x=item.data;
      return `<article class="sb-card" draggable="true" data-index="${j}" style="--sb-width:${Math.max(165,Math.min(600,(end?.end_us-start?.start_us||0)*.000055))}px">
       <button class="sb-open" type="button"><div class="sb-frame">${item.kind==='storyboard'?`<span>Linked · ${n} shots</span>`:still(x.start_frame_id||x.end_frame_id)}</div>
       <b>${String(start?.number||j+1).padStart(2,'0')} · ${esc(item.name)}</b>
       <small>${clock(start?.start_us||0)} – ${clock(end?.end_us||0)}</small></button>
       ${item.kind==='shot'?`<a class="sb-generate" href="/creative?tab=visual&amp;project=${encodeURIComponent(project.id)}&amp;shot=${encodeURIComponent(key)}">Prepare generation ↗</a>`:''}
       <div class="cr-row"><span class="sb-state">${esc(item.status)}</span><button data-jump="${start?.start_us||0}" title="Seek">▶</button><button data-move="-1" title="Move earlier">←</button><button data-move="1" title="Move later">→</button><button data-unlink title="Remove from this board">×</button></div>
      </article>`
    }).join('')||'<p class="sb-empty">Add a shot or insert an existing sequence.</p>';
    for(const card of $$('.sb-card')){
      const j=+card.dataset.index,i=get(shotIDs[j]);
      card.querySelector('.sb-open').onclick=()=>{stop();if(i.kind==='storyboard')choose(i.id);else editShot(i,j)};
      card.ondragstart=ev=>ev.dataTransfer.setData('application/x-rewind-story',String(j));
      card.ondragover=ev=>ev.preventDefault();
      card.ondrop=safe(ev=>{
        ev.preventDefault();
        const from=ev.dataTransfer.getData('application/x-rewind-story');
        if(from!=='')return updateOrder(moveStoryShot(shotIDs,+from,j))
      });
      card.querySelector('[data-jump]').onclick=ev=>seek(+ev.target.dataset.jump);
      card.querySelector('[data-unlink]').onclick=safe(()=>updateOrder(shotIDs.filter((_,n)=>j!==n)));
      for(const m of card.querySelectorAll('[data-move]')){
        const dest=j+Number(m.dataset.move);
        m.disabled=dest<0||dest>=shotIDs.length;
        m.onclick=safe(()=>updateOrder(moveStoryShot(shotIDs,j,dest)));
      }
    }
  }
  for(const el of $$('[data-mode]'))el.onclick=()=>{mode=el.dataset.mode;renderCards()};
  $('[name=units]').onchange=ev=>{unit=ev.target.value;renderCards();seek(at)};
  renderCards();paint()
}
