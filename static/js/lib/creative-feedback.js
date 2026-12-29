// Capture displayed frame times in microseconds and normalized still-image regions.
export function openFeedback(item,api){
 const {esc,save,id,preview,items}=api;
 const dialog=document.createElement('dialog');
 dialog.className='ui-panel cr-feedback cr-card';
 const notes=items.filter(i=>i.kind==='comment'&&i.refs?.includes(item.id));
 dialog.innerHTML=`<div class="cr-stack"><div class="cr-row"><h2>${esc(item.name)}</h2><button class="ui-button ui-button-secondary ui-button-sm" data-close>Close</button></div>
 <div class="cr-proof">${preview(item)}<span hidden></span></div>
 <small class="cr-muted" data-instruction></small>
 <form class="cr-stack"><div class="cr-row" data-times><label class="ui-field-label">Start (s)<input class="ui-control" type="number" min="0" step="any" name="start" value="0"></label><button class="ui-button ui-button-secondary ui-button-sm" type="button" data-in>Mark in</button>
 <label class="ui-field-label">End (s)<input class="ui-control" type="number" min="0" step="any" name="end"></label><button class="ui-button ui-button-secondary ui-button-sm" type="button" data-out>Mark out</button></div>
 <label class="ui-field-label">Feedback<textarea class="ui-control" name="note" required maxlength="300"></textarea></label>
 <div class="cr-row"><button class="ui-button ui-button-secondary ui-button-sm" type="button" data-clear>Reset selection</button><button class="ui-button ui-button-primary ui-button-sm">Add comment</button></div></form>
 <div class="cr-stack">${notes.map((c,j)=>`<div class="cr-row"><button class="ui-button ui-button-secondary ui-button-sm" data-seek="${j}">${c.data.region?'Region':c.data.start_us!=null?(c.data.start_us/1e6).toFixed(3)+'s':'Whole asset'}</button>${esc(c.name)}
 ${c.status==='approved'?`<small>Resolved · Rev ${esc(c.data.resolved_revision)}</small>`:`<button class="ui-button ui-button-secondary ui-button-sm" data-done="${j}">Resolve</button>`}</div>`).join('')}</div><output></output></div>`;
 document.querySelector('#creative .cr-shell').append(dialog);
 const $=s=>dialog.querySelector(s),area=$('.cr-proof'),player=$('video,audio'),box=$('.cr-proof span'),f=$('form').elements;
 const bind=fn=>async e=>{
  e.preventDefault();
  try{await fn(e);dialog.close()}catch(err){$('output').textContent=err.message}
 };
 let region,origin,loopEnd,frameCallback,displayedTime;
 function draw(b){
  region=b;box.hidden=!b;
  if(!b)return;
  for(const [j,k] of ['left','top','width','height'].entries())box.style[k]=b[j]*100+'%';
 }
 function setTimes(lo,hi){
   if(!player)return;
   player.pause();player.currentTime=lo;loopEnd=hi;f.start.value=lo;f.end.value=hi??'';
 }
 if(player){
   $('[data-instruction]').textContent='Pause on a frame and mark its time, or set both ends of a range.';
   // On variable-frame-rate footage currentTime can be between two frames.
   // Record the timestamp of the frame actually presented by the decoder.
   if(player.requestVideoFrameCallback){
     const observe=(_,meta)=>{
       if(!dialog.isConnected)return;
       displayedTime=meta.mediaTime;
       frameCallback=player.requestVideoFrameCallback(observe);
     };
     player.onseeking=()=>{displayedTime=undefined};
     frameCallback=player.requestVideoFrameCallback(observe);
   }
   const mark=()=>Math.max(0,displayedTime??player.currentTime).toFixed(6);
   $('[data-in]').onclick=()=>{f.start.value=mark()};
   $('[data-out]').onclick=()=>{f.end.value=mark()};
   player.ontimeupdate=()=>{if(loopEnd&&player.currentTime>=loopEnd){player.pause();loopEnd=null}};
 }else{
   $('[data-times]').hidden=true;
   $('[data-instruction]').textContent='Drag over the image to comment on a specific region.';
   const point=e=>{const r=area.getBoundingClientRect();return [(e.clientX-r.left)/r.width,(e.clientY-r.top)/r.height].map(n=>Math.min(1,Math.max(0,n)))};
   area.onpointerdown=e=>{e.preventDefault();origin=point(e);area.setPointerCapture(e.pointerId)};
   area.onpointermove=e=>{
    if(!origin)return;
    const [x,y]=point(e),[a,b]=origin;
    draw([Math.min(x,a),Math.min(y,b),Math.abs(x-a),Math.abs(y-b)]);
   };
   area.onlostpointercapture=()=>{origin=null;if(region&&(!region[2]||!region[3]))draw(null)};
 }
 $('[data-close]').onclick=()=>dialog.close();
 $('[data-clear]').onclick=()=>{draw(null);setTimes(0)};
 dialog.onclose=()=>{
   if(frameCallback!=null)player.cancelVideoFrameCallback(frameCallback);
   player?.pause();dialog.remove();
 };
 $('form').onsubmit=bind(()=>{
  const data={revision:api.project.revision};
  if(player){
    data.start_us=Math.round(f.start.value*1e6);
    if(f.end.value){
      data.end_us=Math.round(f.end.value*1e6);
      if(data.end_us<=data.start_us)throw Error('Mark an end after the start or clear the end to comment on one frame.');
    }
    if((data.end_us??data.start_us)>Math.round(player.duration*1e6))throw Error('Choose a time within the recording.');
  }
  if(region)data.region=region;
  return save({id:id(),kind:'comment',name:f.note.value,refs:[item.id],data});
 });
 dialog.querySelectorAll('[data-seek]').forEach(b=>b.onclick=()=>{
   const d=notes[b.dataset.seek].data;
   draw(d.region);setTimes((d.start_us||0)/1e6,d.end_us?d.end_us/1e6:null);
 });
 dialog.querySelectorAll('[data-done]').forEach(b=>b.onclick=bind(()=>{
   const c=notes[b.dataset.done];
   return save({...c,status:'approved',data:{...c.data,resolved_revision:api.project.revision}});
 }));
 dialog.showModal();
}
