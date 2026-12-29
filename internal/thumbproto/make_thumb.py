"""make_thumb.py - composite 1280x720 YouTube thumbnails from real Rewind source frames.
Spec JSON: {"style":"kino.jer","out":"path.jpg","layers":[
  {"type":"frame","t":8500,"crop":[x0,y0,x1,y1],"box":[x,y,w,h],"border":"#fff"|null,"fit":"cover"},
  {"type":"text","words":[["JER'S",null],["VIEWS","fill2"]],"xy":[x,y],"size":150,"effect":{...overrides}}]}
Crops are in 1920x1080 source coords. Styles resolve default -> show -> show.subject -> spec override.
"""
import sys,json,os,io
from PIL import Image,ImageDraw,ImageFont,ImageFilter,ImageEnhance,ImageOps
HERE=os.path.dirname(os.path.abspath(__file__)); W,H=1280,720
sys.path.insert(0,HERE)
def load_styles(p=os.path.join(HERE,'styles.json')): return json.load(open(p))
def resolve(name,S=None,override=None):
  S=S or load_styles(); chain=[]
  n=name
  while n:
    chain.append(S[n]); n=S[n].get('inherits')
  st={}
  for s in reversed(chain): st.update({k:v for k,v in s.items() if k!='inherits'})
  if override: st.update(override)
  return st
def rgba(c,a=255):
  c=c.lstrip('#'); return tuple(int(c[i:i+2],16) for i in (0,2,4))+(a,)
def font(st,size): return ImageFont.truetype(os.path.join(HERE,st['font']),size)

def text_layer(words,st,size=None,maxw=None):
  """Render words (list of [text, colorkey|hex|None]) on one line with all effects; returns RGBA image."""
  size=size or st['size']; f=font(st,size)
  ol=st.get('outline') or []; pad=sum(w for _,w in ol)+60
  gap=int(size*0.18); ws=[]
  for t,c in words:
    b=f.getbbox(t); ws.append((t,c,b[2]-b[0],b))
  tw=sum(w for *_,w,_ in [(a,b,c,d) for a,b,c,d in ws])+gap*(len(ws)-1)
  asc,desc=f.getmetrics(); th=asc+desc
  CW,CH=tw+2*pad,th+2*pad
  mask_all=Image.new('L',(CW,CH),0); dm=ImageDraw.Draw(mask_all)
  fills=Image.new('RGBA',(CW,CH),(0,0,0,0)); boxes=Image.new('RGBA',(CW,CH),(0,0,0,0)); db=ImageDraw.Draw(boxes)
  x=pad
  for t,c,w,b in ws:
    m=Image.new('L',(CW,CH),0); ImageDraw.Draw(m).text((x-b[0],pad),t,font=f,fill=255)
    dm.text((x-b[0],pad),t,font=f,fill=255)
    hb=st.get('highlight_box')
    if c=='box' and hb:  # colored highlight box behind word
      px,py=hb.get('pad',[20,6]); bb=m.getbbox()
      db.rounded_rectangle((bb[0]-px-ol[0][1] if ol else bb[0]-px,bb[1]-py-12,bb[2]+px+(ol[0][1] if ol else 0),bb[3]+py+12),radius=10,fill=rgba(hb['color']))
      c=None
    col=st['fill2'] if c=='fill2' else (c if c else None)
    if col: lay=Image.new('RGBA',(CW,CH),rgba(col))
    elif st.get('gradient'):  # vertical gradient fill
      g1,g2=rgba(st['gradient'][0]),rgba(st['gradient'][1]); bb=m.getbbox(); lay=Image.new('RGBA',(CW,CH))
      gd=ImageDraw.Draw(lay)
      for yy in range(CH):
        k=min(1,max(0,(yy-bb[1])/max(1,bb[3]-bb[1]))); gd.line((0,yy,CW,yy),fill=tuple(int(g1[i]*(1-k)+g2[i]*k) for i in range(4)))
    else: lay=Image.new('RGBA',(CW,CH),rgba(st['fill']))
    fills.paste(lay,(0,0),m); x+=w+gap
  out=Image.new('RGBA',(CW,CH),(0,0,0,0))
  # outer glow
  gl=st.get('glow')
  if gl:
    gm=mask_all.filter(ImageFilter.MaxFilter(9)).filter(ImageFilter.GaussianBlur(gl['radius']))
    g=Image.new('RGBA',(CW,CH),rgba(gl['color'])); g.putalpha(gm.point(lambda v:min(255,int(v*gl['opacity']/255*1.6)))); out.alpha_composite(g)
  # stacked multi-layer outline: outermost first
  total=sum(w for _,w in ol); layers=[]; acc=total
  for col,w in ol: layers.append((col,acc)); acc-=w
  sh=st.get('shadow')
  if sh:
    r=total; sm=mask_all.filter(ImageFilter.MaxFilter(2*(r//2)+1)) if r else mask_all
    sm=sm.filter(ImageFilter.GaussianBlur(sh['blur'])); s=Image.new('RGBA',(CW,CH),rgba(sh['color']))
    s.putalpha(sm.point(lambda v:int(v*sh['opacity']/255))); s2=Image.new('RGBA',(CW,CH),(0,0,0,0)); s2.paste(s,tuple(sh['offset']),s); out.alpha_composite(s2)
  out.alpha_composite(boxes)
  for col,r in layers:
    m=mask_all
    for _ in range(max(1,r//6)): m=m.filter(ImageFilter.MaxFilter(2*min(6,r)+1 if r>=6 else 2*r+1))
    l=Image.new('RGBA',(CW,CH),rgba(col)); l.putalpha(m); out.alpha_composite(l)
  out.alpha_composite(fills)
  out=out.crop(out.getbbox())
  rot=st.get('rotate',0)
  if rot: out=out.rotate(rot,expand=True,resample=Image.BICUBIC)
  if maxw and out.width>maxw: out=out.resize((maxw,int(out.height*maxw/out.width)),Image.LANCZOS)
  return out

def cover(im,w,h,focus=(.5,.4)):
  r=max(w/im.width,h/im.height); im=im.resize((int(im.width*r+.5),int(im.height*r+.5)),Image.LANCZOS)
  x=int((im.width-w)*focus[0]); y=int((im.height-h)*focus[1]); return im.crop((x,y,x+w,y+h))

def build(spec):
  from frames import frames
  st=resolve(spec['style'],override=spec.get('override'))
  canvas=Image.new('RGBA',(W,H),rgba(spec.get('bg','#111111')))
  ts=sorted({L['t'] for L in spec['layers'] if 't' in L}); F=frames(ts,vid=spec.get('video','27102576-1c38-5193-add4-e8fedfab63ac')) if ts else {}
  for L in spec['layers']:
    if L['type']=='frame':
      src=F[L['t']]; k=src.width/1920; im=src.crop(tuple(int(v*k) for v in L['crop'])); x,y,w,h=L['box']
      im=cover(im,w,h,tuple(L.get('focus',(.5,.4))))
      im=ImageEnhance.Contrast(ImageEnhance.Color(im).enhance(L.get('sat',1.25))).enhance(L.get('contrast',1.12))
      im=im.convert('RGBA')
      if L.get('vignette'):
        v=Image.new('L',(w,h),0); ImageDraw.Draw(v).ellipse((-w*.25,-h*.25,w*1.25,h*1.25),fill=255); v=v.filter(ImageFilter.GaussianBlur(80))
        dark=Image.new('RGBA',(w,h),(0,0,0,255)); im=Image.composite(im,dark,v)
      b=L.get('border')
      if b:
        bw=L.get('border_w',10); bc=st['accent'] if b=='accent' else b
        fr=Image.new('RGBA',(w+2*bw,h+2*bw),rgba(bc)); fr.paste(im,(bw,bw)); im=fr; x-=bw;y-=bw
        if L.get('shadow',True):
          s=Image.new('RGBA',(W,H),(0,0,0,0)); ImageDraw.Draw(s).rectangle((x+12,y+14,x+im.width+12,y+im.height+14),fill=(0,0,0,170))
          canvas.alpha_composite(s.filter(ImageFilter.GaussianBlur(10)))
      if L.get('rotate'): im=im.rotate(L['rotate'],expand=True,resample=Image.BICUBIC)
      canvas.alpha_composite(im,(x,y))
    elif L['type']=='bgblur':  # blurred, darkened frame as background
      src=F[L['t']]; k=src.width/1920; im=cover(src.crop(tuple(int(v*k) for v in L.get('crop',[0,0,1920,1080]))),W,H).filter(ImageFilter.GaussianBlur(L.get('blur',18)))
      im=ImageEnhance.Brightness(im).enhance(L.get('dim',0.45)); canvas.alpha_composite(im.convert('RGBA'))
      tint=st.get('accent'); t=Image.new('RGBA',(W,H),rgba(tint,L.get('tint',50))); canvas.alpha_composite(t)
    elif L['type']=='bar':  # accent stripe
      x,y,w,h=L['box']; ImageDraw.Draw(canvas).rectangle((x,y,x+w,y+h),fill=rgba(st['accent'] if L.get('color','accent')=='accent' else L['color']))
    elif L['type']=='text':
      s2=dict(st); s2.update(L.get('effect',{}))
      t=text_layer(L['words'],s2,L.get('size'),L.get('maxw'))
      x,y=L['xy']
      if L.get('anchor')=='center': x-=t.width//2
      if L.get('anchor')=='right': x-=t.width
      canvas.alpha_composite(t,(int(x),int(y)))
  out=spec['out']; os.makedirs(os.path.dirname(out),exist_ok=True)
  rgb=canvas.convert('RGB'); q=92
  while True:
    rgb.save(out,quality=q,optimize=True)
    if os.path.getsize(out)<2_000_000 or q<60: break
    q-=6
  return out,os.path.getsize(out)
if __name__=='__main__':
  for p in sys.argv[1:]: print(build(json.load(open(p))))
