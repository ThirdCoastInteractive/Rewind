(()=>{var G=window.RewindPage?.scope;var R=new Map;function $(m){return G?.cleanup(m)||(()=>{})}function C(m,u,v,y){m.addEventListener(u,v,y),$(()=>m.removeEventListener(u,v,y))}var T=class extends MutationObserver{constructor(u){super(u),$(()=>this.disconnect())}};function N(m){if(G?.signal.aborted)return 0;let u=requestAnimationFrame(y=>{R.delete(u),v(),m(y)}),v=$(()=>{cancelAnimationFrame(u),R.delete(u)});return R.set(u,v),u}function s(m,u,v,y){let d=Number(m);return Number.isFinite(d)?Math.max(u,Math.min(v,d)):y}function I(m){if(typeof m!="string")return null;let u=m.trim().match(/^(\d+(?:\.\d+)?)\s*:\s*(\d+(?:\.\d+)?)$/);if(!u)return null;let v=s(u[1],.001,1e3,0),y=s(u[2],.001,1e3,0),d=v/y;return!Number.isFinite(d)||d<=0?null:d}(function(){let m="remote-player-bg-canvas",u="player-scene",v="remote-player-video-frame",y=1.7777777777777777,d={speed:1,seed:0,tint:[1,1,1]};function D(){return document.getElementById(m)}function P(){return document.getElementById(u)}function U(){return document.getElementById(v)}function E(){let e=P();if(!e||!e.dataset)return null;let t=e.dataset.sceneB64;if(!t)return null;try{let n=atob(t);return JSON.parse(n)}catch{return null}}function V(e){if(typeof e!="string")return null;let t=e.trim();if(t.startsWith("#")&&(t=t.slice(1)),t.length===3&&(t=t.split("").map(i=>i+i).join("")),!/^[0-9a-fA-F]{6}$/.test(t))return null;let n=parseInt(t.slice(0,2),16)/255,o=parseInt(t.slice(2,4),16)/255,r=parseInt(t.slice(4,6),16)/255;return[n,o,r]}function K(e){let t=V(e);if(t)return t;if(Array.isArray(e)&&e.length>=3){let n=Number(e[0]),o=Number(e[1]),r=Number(e[2]);if(![n,o,r].every(Number.isFinite))return null;let i=n>1||o>1||r>1?255:1;return[Math.max(0,Math.min(1,n/i)),Math.max(0,Math.min(1,o/i)),Math.max(0,Math.min(1,r/i))]}return null}let k=null;function W(e){if(typeof e!="string")return null;let t=e.match(/rgba?\(\s*(\d+(?:\.\d+)?)\s*,\s*(\d+(?:\.\d+)?)\s*,\s*(\d+(?:\.\d+)?)/i);if(t){let o=s(t[1],0,255,255)/255,r=s(t[2],0,255,255)/255,i=s(t[3],0,255,255)/255;return[o,r,i]}let n=e.match(/color\(\s*srgb\s+([0-9.]+)\s+([0-9.]+)\s+([0-9.]+)/i);if(n){let o=s(n[1],0,1,1),r=s(n[2],0,1,1),i=s(n[3],0,1,1);return[o,r,i]}return null}function q(){if(k)return k;if(!document.body)return null;let e=document.createElement("span");return e.style.position="absolute",e.style.left="-9999px",e.style.top="-9999px",e.style.visibility="hidden",document.body.appendChild(e),k=e,e}function j(e,t,n){try{if(!window.CSS||typeof CSS.supports!="function"||!CSS.supports("color","oklch(50% 0.1 120)"))return null;let o=q();if(!o)return null;let r=s(e,0,1,1)*100,i=s(t,0,1,0),l=s(n,0,360,0);return o.style.color=`oklch(${r}% ${i} ${l})`,W(getComputedStyle(o).color)}catch{return null}}function Y(e,t,n){let o=s(e,0,1,1),r=s(t,0,1,0),i=s(n,0,360,0)*Math.PI/180,l=r*Math.cos(i),f=r*Math.sin(i),c=o+.3963377774*l+.2158037573*f,a=o-.1055613458*l-.0638541728*f,b=o-.0894841775*l-1.291485548*f,h=c*c*c,x=a*a*a,p=b*b*b,w=4.0767416621*h-3.3077115913*x+.2309699292*p,g=-1.2684380046*h+2.6097574011*x-.3413193965*p,_=-.0041960863*h-.7034186147*x+1.707614701*p,F=A=>(A=Math.max(0,Math.min(1,A)),A<=.0031308?12.92*A:1.055*Math.pow(A,1/2.4)-.055);return[F(w),F(g),F(_)]}function J(e,t,n){return j(e,t,n)||Y(e,t,n)}function B(e){let t=e&&e.background?e.background:null,n=s(t&&t.speed,0,10,d.speed),o=s(t&&t.seed,-1e6,1e6,d.seed),r=null;if(t&&t.tint_oklch&&typeof t.tint_oklch=="object"){let l=t.tint_oklch.l,f=t.tint_oklch.c,c=t.tint_oklch.h;r=J(l,f,c)}r||(r=K(t&&t.tint));let i=s(t&&t.epoch_ms,0,9e15,0);return{speed:n,seed:o,tint:r||d.tint,epochMs:i}}let S={x:.5,y:.5,width:.9,height:.9,aspect:"",border:{enabled:!0,size:2,opacity:.1}};function X(e){let t=e&&e.stage?e.stage:null;return I(t&&t.aspect)||y}function Q(e,t,n,o){let l=e*o/n,f=t*n/o,c=e,a=l;if(Number.isFinite(l)&&Number.isFinite(f)){let p=Math.abs(l-t);Math.abs(f-e)<p&&(c=f,a=t)}if(!Number.isFinite(c)||!Number.isFinite(a)||c<=0||a<=0)return{width:e,height:t};let b=Math.min(1,1/c,1/a);c*=b,a*=b;let h=Math.max(1,.1/c,.1/a);c*=h,a*=h;let x=Math.min(1,1/c,1/a);return c*=x,a*=x,{width:c,height:a}}function Z(e){let t=Math.max(1,window.innerWidth||1),n=Math.max(1,window.innerHeight||1);if(t/n>=e){let f=n,c=f*e;return{left:(t-c)/2,top:0,width:c,height:f}}let r=t,i=r/e;return{left:0,top:(n-i)/2,width:r,height:i}}function tt(e){let t=e&&e.video?e.video:null,n=t&&t.border?t.border:null;return{x:s(t&&t.x,0,1,S.x),y:s(t&&t.y,0,1,S.y),width:s(t&&(t.width??t.w),.05,1,S.width),height:s(t&&(t.height??t.h),.05,1,S.height),aspect:typeof(t&&t.aspect)=="string"?t.aspect:S.aspect,border:{enabled:!!(n&&typeof n.enabled<"u"?n.enabled:S.border.enabled),size:s(n&&n.size,0,50,S.border.size),opacity:s(n&&n.opacity,0,1,S.border.opacity)}}}function et(e){let t=U();if(!t)return;let n=tt(e),o=X(e),r=Z(o),i=n.width,l=n.height,f=I(n.aspect);if(f){let x=Q(i,l,f,o);i=x.width,l=x.height}let c=r.left+n.x*r.width,a=r.top+n.y*r.height,b=i*r.width,h=l*r.height;t.style.left=`${c.toFixed(1)}px`,t.style.top=`${a.toFixed(1)}px`,t.style.width=`${b.toFixed(1)}px`,t.style.height=`${h.toFixed(1)}px`,t.style.transform="translate(-50%, -50%)",n.border.enabled&&n.border.size>0&&n.border.opacity>0?(t.style.borderStyle="solid",t.style.borderWidth=Math.round(n.border.size)+"px",t.style.borderColor=`rgba(255,255,255,${n.border.opacity})`):t.style.borderWidth="0px"}function O(e,t,n){let o=e.createShader(t);return!o||(e.shaderSource(o,n),e.compileShader(o),!e.getShaderParameter(o,e.COMPILE_STATUS))?null:o}function nt(e,t,n){let o=O(e,e.VERTEX_SHADER,t),r=O(e,e.FRAGMENT_SHADER,n);if(!o||!r)return null;let i=e.createProgram();return!i||(e.attachShader(i,o),e.attachShader(i,r),e.linkProgram(i),!e.getProgramParameter(i,e.LINK_STATUS))?null:i}let ot=`
    attribute vec2 a_position;
    varying vec2 v_uv;
    void main() {
      v_uv = a_position * 0.5 + 0.5;
      gl_Position = vec4(a_position, 0.0, 1.0);
    }
  `,rt=`
    precision highp float;

    varying vec2 v_uv;
    uniform vec2 u_resolution;
    uniform float u_time;
    uniform float u_seed;
    uniform vec3 u_tint;

    // Hash-based gradient noise (2D)
    float hash12(vec2 p) {
      vec3 p3 = fract(vec3(p.xyx) * 0.1031);
      p3 += dot(p3, p3.yzx + 33.33);
      return fract((p3.x + p3.y) * p3.z);
    }

    vec2 hash22(vec2 p) {
      float n = hash12(p);
      float m = hash12(p + 19.19);
      return vec2(n, m) * 2.0 - 1.0;
    }

    float gradNoise(vec2 p) {
      vec2 i = floor(p);
      vec2 f = fract(p);

      // Quintic fade
      vec2 u = f * f * f * (f * (f * 6.0 - 15.0) + 10.0);

      vec2 g00 = normalize(hash22(i + vec2(0.0, 0.0)));
      vec2 g10 = normalize(hash22(i + vec2(1.0, 0.0)));
      vec2 g01 = normalize(hash22(i + vec2(0.0, 1.0)));
      vec2 g11 = normalize(hash22(i + vec2(1.0, 1.0)));

      float n00 = dot(g00, f - vec2(0.0, 0.0));
      float n10 = dot(g10, f - vec2(1.0, 0.0));
      float n01 = dot(g01, f - vec2(0.0, 1.0));
      float n11 = dot(g11, f - vec2(1.0, 1.0));

      float nx0 = mix(n00, n10, u.x);
      float nx1 = mix(n01, n11, u.x);
      return mix(nx0, nx1, u.y);
    }

    float fbm(vec2 p) {
      float sum = 0.0;
      float amp = 0.55;
      float freq = 1.0;
      for (int i = 0; i < 6; i++) {
        sum += amp * gradNoise(p * freq);
        freq *= 2.0;
        amp *= 0.5;
      }
      return sum;
    }

    void main() {
      vec2 uv = v_uv;

      // Normalize to preserve aspect
      float aspect = u_resolution.x / max(1.0, u_resolution.y);
      vec2 p = (uv - 0.5) * vec2(aspect, 1.0);

      // Seed sync: shift the domain deterministically.
      // Keep the scale small so large seeds stay well-behaved.
      p += vec2(u_seed * 0.013, u_seed * 0.021);

      // Subtle, slow animation
      float t = u_time * 0.06;
      vec2 drift = vec2(0.18 * t, -0.11 * t);

      // Domain warp for a more "nebula" feel
      float w1 = fbm(p * 2.3 + drift);
      float w2 = fbm(p * 3.7 - drift * 1.3);
      vec2 warp = vec2(w1, w2) * 0.55;

      float n = fbm(p * 3.0 + warp + drift);

      // Contrast curve
      n = 0.5 + 0.5 * n;
      n = smoothstep(0.15, 0.95, n);

      // Vignette
      float r = length(p);
      float vignette = smoothstep(1.1, 0.25, r);

      float intensity = (n * 0.75 * 0.8) * vignette;

      // Output tint on black.
      vec3 col = u_tint * intensity;
      gl_FragColor = vec4(col, 1.0);
    }
  `;function it(e){let t=D();if(!t)return null;let n=t.getContext("webgl",{alpha:!1,antialias:!1,depth:!1,stencil:!1,premultipliedAlpha:!1,preserveDrawingBuffer:!1,powerPreference:"high-performance"});if(!n)return null;let o=nt(n,ot,rt);if(!o)return null;let r=n.getAttribLocation(o,"a_position"),i=n.getUniformLocation(o,"u_resolution"),l=n.getUniformLocation(o,"u_time"),f=n.getUniformLocation(o,"u_seed"),c=n.getUniformLocation(o,"u_tint"),a=n.createBuffer();n.bindBuffer(n.ARRAY_BUFFER,a),n.bufferData(n.ARRAY_BUFFER,new Float32Array([-1,-1,1,-1,-1,1,1,1]),n.STATIC_DRAW);function b(){let g=Math.min(2,window.devicePixelRatio||1),_=Math.max(1,Math.floor(t.clientWidth*g)),F=Math.max(1,Math.floor(t.clientHeight*g));(t.width!==_||t.height!==F)&&(t.width=_,t.height=F,n.viewport(0,0,_,F))}let h=0,x=Date.now(),p={speed:e&&e.speed||d.speed,seed:e&&e.seed||d.seed,tint:e&&e.tint||d.tint,epochMs:e&&e.epochMs||0};function w(g){if(h=N(w),document.visibilityState==="hidden")return;b(),n.useProgram(o),n.enableVertexAttribArray(r),n.bindBuffer(n.ARRAY_BUFFER,a),n.vertexAttribPointer(r,2,n.FLOAT,!1,0,0),n.uniform2f(i,t.width,t.height);let _=p.epochMs&&p.epochMs>0?p.epochMs:x;n.uniform1f(l,(Date.now()-_)/1e3*(p.speed||0)),n.uniform1f(f,p.seed||0),n.uniform3f(c,p.tint[0],p.tint[1],p.tint[2]),n.drawArrays(n.TRIANGLE_STRIP,0,4)}return C(window,"resize",b,{passive:!0}),C(document,"visibilitychange",()=>{document.visibilityState==="visible"&&(x=Date.now())}),b(),h=N(w),{setConfig:g=>{g&&(p={speed:s(g.speed,0,10,d.speed),seed:s(g.seed,-1e6,1e6,d.seed),tint:Array.isArray(g.tint)&&g.tint.length>=3?g.tint:d.tint,epochMs:s(g.epochMs,0,9e15,0)})},stop:()=>{h&&cancelAnimationFrame(h),h=0}}}let M=null;function z(e){let t=D();if(t){if(!e){t.style.display="none",M&&(M.stop(),M=null);return}t.style.display="",M||(M=it(B(E())))}}function L(e){let t=e&&e.background&&e.background.mode?String(e.background.mode):"perlin-nebula";z(t!=="none"),t!=="none"&&M&&M.setConfig(B(e)),et(e)}function H(){L(E());let e=null,t=null;function n(){let r=P();r!==e&&(t&&t.disconnect(),t=null,e=r,e&&(t=new T(()=>{L(E())}),t.observe(e,{attributes:!0,attributeFilter:["data-scene-b64"]})))}n();let o=document.body||document.documentElement;o&&new T(()=>{n(),L(E())}).observe(o,{childList:!0,subtree:!0}),window.__rewindRemotePlayerBg={setEnabled:z}}document.readyState==="loading"?C(document,"DOMContentLoaded",H):H()})();})();
