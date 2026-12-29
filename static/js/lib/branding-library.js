const roles = {end_card:'End cards', intro:'Intros', station_id:'Station IDs', bumper:'Bumpers', bed:'Beds', logo:'Logos', package:'Packages'};
const modes = {included:'Sound included', paired:'Paired cue', cue:'Audio cue', silent:'Silent video', unknown:'Check audio', none:'Visual'};
const escape = value => String(value ?? '').replaceAll('&','&amp;').replaceAll('<','&lt;').replaceAll('>','&gt;').replaceAll('"','&quot;');
const seconds = us => (us / 1e6).toFixed(3) + 's';
const selection = a => ({asset_id:a.asset_id, version:a.version});
const media = (a, part='') => '/api/branding/preview?' + new URLSearchParams({...selection(a),part});
const approved = item => ['approved','locked'].includes(item?.status);
const edit = a => '/creative?' + new URLSearchParams({project:a.project_id,tab:a.role==='package'||a.guides?.heading?'branding':'home',item:a.item_id});
const key = () => Array.from(crypto.getRandomValues(new Uint32Array(4))).join('-');

async function request(url, data) {
  const response = await fetch(url, {method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify(data)});
  const result = await response.json().catch(()=>null);
  if (!response.ok || !result) throw new Error(result?.error || result?.message || 'Could not load Branding. Try again.');
  return result;
}

function thumbnail(a) {
  const part = a.artwork ? 'artwork' : a.render ? 'thumbnail' : a.cue ? 'waveform' : '';
  return part ? `<img alt="" loading="lazy" class="br-${part}" src="${escape(media(a,part))}">` : `<span>${escape(a.title||a.name)}</span>`;
}

function guides(a) {
  const box = (id,label) => {
    const rect = a.guides?.[id];
    if (!rect || rect.length!==4 || !rect.every(Number.isFinite)) return '';
    const [x,y,w,h] = rect.map(v=>100*v+'%');
    return `<span class="br-${id}" style="left:${x};top:${y};width:${w};height:${h}">${escape(label)}</span>`;
  };
  return (!a.render && a.title ? box('heading',a.title) : '') +
    `<div class="br-guides" hidden>${box('video','Recommended video')}${box('subscribe','Subscribe')}</div>`;
}

export function mountBranding(host, stitch) {
  const dialog = host.querySelector('[data-brand-picker]');
  const root = host.querySelector('[data-brand-browser]');
  const find = selector => root.querySelector(selector);
  const form = find('[data-br-filter]');
  const detail = find('[data-br-detail]');
  const results = find('[data-br-results]');
  const error = find('[data-br-error]');
  const group = find('[data-br-roles]');
  let assets=[], active, generation=0, timer, session, saving=false;
  let role=stitch?'end_card':'';
  const audio = () => detail.querySelector('audio,video[data-br-media]');
  function stop() {
    generation++;
    clearTimeout(timer);
    detail.querySelectorAll('audio,video').forEach(el=>{el.pause(); el.removeAttribute('src'); el.load()});
    detail.replaceChildren();
    active=null;
    error.textContent='';
  }
  async function load() {
    stop();
    results.replaceChildren();
    const ticket=generation;
    try {
      const rows=await request('/api/branding/search',stitch?{role} : {});
      if(ticket!==generation) return;
      assets=rows;
      for(const field of ['brand','show','aspect','vocals','status']) {
        const select=form.elements[field], current=select.value;
        select.options.length=1;
        for(const v of [...new Set(rows.map(a=>a[field]).filter(Boolean))].sort()) select.add(new Option(v,v));
        if([...select.options].some(o=>o.value===current)) select.value=current;
      }
      if(group) group.innerHTML=Object.entries({'':'All assets',...roles}).map(([id,label])=>
        `<button type="button" data-role="${id}">${label} <span>${rows.filter(a=>!id||a.role===id).length}</span></button>`).join('');
      filter();
    } catch(e) { if(ticket===generation){error.textContent=e.message;find('[data-br-count]').textContent='Unavailable'} }
  }
  function filter() {
    const f=Object.fromEntries(new FormData(form));
    const terms=f.query.toLowerCase().trim().split(/\s+/);
    const rows=assets.filter(a=>{
      if(role && role!==a.role || f.favorite&&!a.favorite || f.min&&a.duration_us<+f.min*1e6 || f.max&&a.duration_us>+f.max*1e6) return false;
      if(['brand','show','aspect','vocals','status'].some(k=>f[k] && a[k]!==f[k])) return false;
      const text=[a.name,a.code,a.item_id,a.production,a.brand,a.show,roles[a.role],a.tags?.join(' '),a.cue?.name].join(' ').toLowerCase();
      return terms.every(t=>text.includes(t));
    });
    group?.querySelectorAll('button').forEach(b=>b.setAttribute('aria-pressed',String(b.dataset.role===role)));
    find('[data-br-count]').textContent=rows.length+' '+(rows.length===1?'asset':'assets');
    results.innerHTML=Object.entries(roles).map(([kind,label])=>{
      const entries=rows.filter(a=>a.role===kind).sort((a,b)=>Number(!!b.render)-Number(!!a.render));
      if(!entries.length)return '';
      return (role?'':`<h3>${label}</h3>`)+entries.map(a=>`<article data-asset="${escape(a.asset_id)}">
        <button class="br-play" aria-label="Play ${escape(a.name)}">▶</button>
        <button class="br-row" aria-label="Inspect ${escape(a.name)}">
          <span class="br-thumb">${thumbnail(a)}</span>
          <span class="br-summary"><strong>${escape(a.name)}${a.favorite?' <span class="br-star">★</span>':''}</strong>
          <small>${escape(a.brand)} · ${modes[a.audio_mode]} · ${escape(a.status)}</small></span>
          <span class="br-time">${a.duration_us?seconds(a.duration_us):'Still'}</span>
        </button>
        <a class="br-edit" title="Edit in Creative" aria-label="Edit in Creative — ${escape(a.name)}" href="${escape(edit(a))}" target="_blank" rel="noopener">↗</a>
      </article>`).join('');
    }).join('') || '<p class="br-empty">No assets match these filters.</p>';
    if (!rows.length) {stop();return}
    if (!rows.includes(active)) select(assets.find(a=>a.asset_id===results.querySelector('article').dataset.asset));
    else mark();
  }
  function mark() {
    for (const row of results.querySelectorAll('article')) {
      const current=row.dataset.asset===active?.asset_id;
      row.toggleAttribute('data-current',current);
      const playing=current && audio() && !audio().paused;
      const button=row.querySelector('.br-play');
      button.textContent=playing?'Ⅱ':'▶';
      if (current) button.setAttribute('aria-label',(playing?'Pause ':'Play ')+active.name);
    }
  }
  results.onclick=e=>{
    const row=e.target.closest('article');
    if(!row || e.target.closest('a') || saving)return;
    const a=assets.find(item=>item.asset_id===row.dataset.asset);
    if(active!==a)select(a);
    if(e.target.closest('.br-play'))play();
  };
  form.onsubmit=e=>e.preventDefault();
  form.oninput=filter;
  form.onreset=()=>setTimeout(filter);
  if(group)group.onclick=e=>{const b=e.target.closest('button');if(b){role=b.dataset.role;filter()}};
  find('[data-br-expand]').onclick=e=>{
    const more=find('[data-br-more]');
    more.hidden=!more.hidden;
    e.currentTarget.setAttribute('aria-expanded',String(!more.hidden));
  };
  function play() {
    const el=audio();
    if(el){
      if(el.paused)el.play().catch(e=>{if(el===audio()&&e.name!=='AbortError')error.textContent='Preview unavailable. Check the media in Creative.'});
      else el.pause();
    } else {
      const stage=find('.br-stage');
      stage?.animate([{opacity:.2},{opacity:1}],{duration:400});
    }
  }

  function select(a) {
    stop();
    active=a;
    const hasGuides=a.guides?.video||a.guides?.subscribe;
    const video=a.render && `<video controls playsinline preload="metadata" data-br-media poster="${escape(media(a,'thumbnail'))}" src="${escape(media(a,a.audio_mode==='paired'?'':'video'))}"></video>`;
    const picture=video||(a.guides?.heading&&!a.artwork?'':thumbnail(a));
    const missing=[a.render,a.audio_mode==='paired'?a.cue:null].find(m=>m&&!m.video_id);
    detail.innerHTML=`<div class="br-pair"><span>${escape(a.code||roles[a.role])}</span><span class="br-status" data-status="${escape(a.status)}">${escape(a.status)}</span></div>
      <h3>${escape(a.name)}</h3>
      <div class="br-stage">${picture}${guides(a)}</div>
      ${!video&&a.cue?`<audio controls data-br-media preload="none" src="${escape(media(a,'cue'))}"></audio>`:''}
      <div class="br-pair"><strong>${modes[a.audio_mode]}</strong>
        ${hasGuides?'<label><input type="checkbox" data-br-guides> Placement guides</label>':''}
      </div>
      <p class="br-meta">${[a.duration_us&&seconds(a.duration_us),a.aspect,a.width&&a.height&&a.width+' × '+a.height,a.vocals&&'Vocals: '+a.vocals].filter(Boolean).map(escape).join(' · ')}</p>
      ${a.cue&&a.render?`<p class="br-cue">${escape(a.cue.name)} ${a.audio_included?'· Already in video':''}</p>`:''}
      <div class="br-provenance"><span>${escape(a.production)} · v${a.version}</span>
       <span>Brand · ${escape(a.brand)}${a.show?' &nbsp; Show · '+escape(a.show):''}</span></div>
      <div class="br-links">
       <a target="_blank" rel="noopener" href="${escape(edit(a))}">Edit in Creative ↗</a>
       ${a.cue?`<a href="${escape(media(a,'cue'))}" download>Source ${a.cue.mime==='audio/wav'?'WAV':'cue'} ↓</a>`:''}
      </div>
      ${missing?'<div data-br-ingest></div>':''}
      ${stitch?'<div class="br-placement"></div>':''}`;
    const stage=find('.br-stage');
    if(a.width&&a.height){
      stage.style.aspectRatio=a.width+'/'+a.height;
      stage.style.maxWidth=(42*a.width/a.height)+'vh';
    }
    const title=stage.querySelector('.br-heading');
    if(title)title.style.color=a.color||'white';
    const toggle=find('[data-br-guides]');
    if(toggle)toggle.onchange=()=>find('.br-guides').hidden=!toggle.checked;
    const el=audio();
    if(el) {
      el.onplay=()=>{
        mark();
        if(title && a.motion && a.motion!=='none') title.animate(a.motion==='fade'?[{opacity:0},{opacity:1}]:[0,1,-.5,.25,-.25,0].map(x=>({transform:'translateX('+x*1.2+'%)'})),{duration:360});
      };
      el.onpause=mark;
      el.onerror=()=>{if(el===audio())error.textContent='Preview unavailable. Reload the library or check the source in Creative.'};
    }
    mark();
    if(missing) ingest(a,missing);
    if(stitch) place(a);
  }

  function ingest(a,source) {
    const mount=find('[data-br-ingest]');
    const ticket=generation;
    const run=async(retry=false,status_only=false)=>{
      mount.textContent='Checking shared archive…';
      try {
        const {value}=await request('/api/creative/projects/'+a.project_id+'/run/archive_media',{id:source.item_id,expected_revision:a.version,retry,status_only});
        if(ticket!==generation)return;
        if(value.revision){await load();return}
        const progress=value.progress||{};
        mount.textContent='Archive · '+value.status+' '+(progress.stage||progress.message||'')+(progress.percent!=null?' '+progress.percent+'%':'');
        if(value.status==='failed')button('Retry ingest',true);
        else if(value.status==='succeeded')button('Link archive video');
        else timer=setTimeout(()=>run(false,true),3500);
      } catch(e) {if(ticket===generation){mount.textContent=e.message;button('Check again')}}
    };
    function button(label,retry=false){
      const b=document.createElement('button');
      b.textContent=label;b.onclick=()=>run(retry);
      mount.append(' ',b);
    }
    if(source.status==='locked'){mount.textContent='Finish linking this locked media in Creative.';return}
    if(source.archive_job)run(false,true);
    else button('Add '+(source===a.render?'video':'cue')+' to shared archive');
  }

  function place(a) {
    const panel=find('.br-placement');
    const {tail,marked,duration,revision}=session;
    panel.innerHTML=`<div class="br-pair"><label for="br-mode">Placement</label>
      <select id="br-mode"><option value="append">Append</option>
      ${tail?`<option value="replace">${marked?'Replace end card':'Replace final segment · '+escape(tail)}</option>`:''}</select></div>
      <p data-br-diff></p><p data-br-warning role="status"></p>
      <div class="br-actions"><button data-br-transition disabled>Preview transition</button><button data-br-save disabled></button></div>`;
    const select=find('#br-mode'),save=find('[data-br-save]'),transition=find('[data-br-transition]');
    const diff=find('[data-br-diff]'),warning=find('[data-br-warning]');
    select.value=marked?'replace':'append';
    let attempt=0;
    async function check() {
      const run=++attempt, replace=select.value==='replace';
      const input={...selection(a),project_id:stitch.projectID,expected_revision:revision,mode:select.value,operation_key:key()};
      if(replace && !marked) input.target_segment=tail;
      save.disabled=transition.disabled=true;
      save.textContent=replace?'Replace end card':'Append';
      diff.textContent=(replace?'Current '+seconds(duration)+' → ':'')+'New '+seconds(a.duration_us);
      if(!a.render){warning.textContent='Audition only. Select a rendered end card to place it.';return}
      if(!approved(a)||!approved(a.render)||a.audio_mode==='paired'&&!approved(a.cue)){
        warning.textContent='Audition only. The card and its playback media need approval.';return
      }
      warning.textContent='Checking timeline and sound…';
      try {
        const plan=await request('/api/branding/apply',{...input,dry_run:true});
        if(run!==attempt||!panel.isConnected)return;
        const delta=(plan.new_end_us-plan.old_end_us)/1e6;
        diff.textContent=(replace?'Current '+seconds(plan.old_duration_us)+' → ':'')+'New '+seconds(plan.added.duration_us)+'  ('+(delta>0?'+':'')+delta.toFixed(3)+'s)';
        warning.textContent=plan.warnings.join(' ');
        if(plan.warnings.length)return;
        if(replace&&!marked)warning.textContent='This will replace the entire selected final segment.';
        transition.disabled=plan.added.start_us<=0;
        transition.onclick=()=>previewCut(plan.added.start_us,revision,transition);
        save.disabled=false;
        save.onclick=async()=>{
          if(saving)return;
          saving=save.disabled=select.disabled=true;
          form.inert=results.inert=true;
          try {
            const saved=await request('/api/branding/apply',input);
            if(!saved.saved)throw new Error(saved.warnings.join(' '));
            dialog.close();
          } catch(e) {
            warning.textContent=e.message;
            save.disabled=false;
          } finally {
            saving=select.disabled=form.inert=results.inert=false;
          }
        };
      } catch(e){if(run===attempt)warning.textContent=e.message}
    }
    select.onchange=check;
    check();
  }

  async function previewCut(boundary,revision,button) {
    const el=audio(),stage=find('.br-stage'),ticket=generation;
    el.pause();el.currentTime=0;
    button.disabled=true;
    button.textContent='Preparing…';
    const duration=Math.min(boundary,3000000);
    const query=new URLSearchParams({revision,frame_time_us:boundary-Math.floor(duration/2),duration_us:duration});
    const clip=document.createElement('video');
    el.inert=true;
    const playButton=results.querySelector('[data-current] .br-play');
    if(playButton)playButton.disabled=true;
    clip.playsInline=true;
    clip.className='br-lead';
    clip.src='/api/stitch/projects/'+encodeURIComponent(stitch.projectID)+'/proxy?'+query;
    function finish(ok){
      clip.remove();
      if(ticket!==generation)return;
      el.inert=false;
      if(playButton)playButton.disabled=false;
      button.disabled=false;
      button.textContent='Preview transition';
      if(ok)el.play().catch(()=>{error.textContent='Could not play the card.'});
      else error.textContent='Could not preview this cut. Check the project revision and source media.';
    }
    stage.append(clip);
    clip.onended=()=>finish(true);
    try {await clip.play()} catch {finish(false)}
  }

  window.RewindPage?.scope?.cleanup(stop);
  if(!stitch){load();return}
  dialog.addEventListener('keydown',e=>e.stopPropagation());
  dialog.addEventListener('cancel',e=>{if(saving)e.preventDefault()});
  dialog.addEventListener('close',stop);
  find('[data-br-close]').onclick=()=>{if(!saving)dialog.close()};
  host.addEventListener('click',e=>{
    if(!e.target.closest('[data-choose-card]')||dialog.open)return;
    stitch.player?.pause();
    const last=host.querySelector('[data-final-segment]');
    session={tail:last?.dataset.finalSegment,marked:last?.hasAttribute('data-end-card'),duration:Number(last?.dataset.tailDuration),revision:Number(host.querySelector('[data-segment-revision]').dataset.segmentRevision)};
    dialog.showModal();
    form.elements.query.focus();
    load();
  });
}
