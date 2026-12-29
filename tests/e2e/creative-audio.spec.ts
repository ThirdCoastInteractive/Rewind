import {test,expect} from '@playwright/test'
import {readFile} from 'node:fs/promises'
import {creativeTemplates} from './creative-templates'

test('music workspace saves reusable analysis, mix and lyric items',async({page})=>{
 test.setTimeout(180_000)
 const templates=creativeTemplates()
 const errors:string[]=[]
 page.on('pageerror',e=>errors.push(e.message))
 const module=await readFile('static/js/lib/creative-audio.js','utf8')
 const datastar=await readFile('static/dist/datastar.js','utf8')
 const css=await readFile('static/css/creative-audio.css','utf8')
 await page.route('http://localhost/datastar.js',route=>route.fulfill({contentType:'text/javascript',body:datastar}))
 await page.route('http://localhost/audio.js',route=>route.fulfill({contentType:'text/javascript',body:module}))
 await page.route('http://localhost/mix',route=>route.fulfill({contentType:'text/html',body:`
  <style>${css}</style>
  ${templates}
  <main></main>
  <script type="module">
   import './datastar.js'
   import audio from './audio.js'
   const items=[{id:'source',name:'Source',kind:'media',data:{blob:'file',mime:'audio/mpeg'}}]
   const api={
    items,project:{id:'test'},id:()=>crypto.randomUUID(),
    media:()=>'',esc:String,notify:message=>{throw new Error(message)},
    call:async(kind,data)=>{
     if(kind==='audio_analyze')return {value:{...data,waveform:[.1,.3,.7,.2],energy:[],markers:[{kind:'beat',time_us:1000000}],tempo:data.tempo||[{bpm:120,meter:4,start_us:0}]}}
     throw new Error('Unexpected action '+kind)
    },
    save:async updates=>{
     for(const i of [updates].flat())items.push(i)
     document.body.dataset.saved=JSON.stringify([updates].flat()[0])
     audio(document.querySelector('main'),api)
    }
   }
   audio(document.querySelector('main'),api)
  </script>`}))
 await page.goto('http://localhost/mix')
 await expect(page.getByRole('tab',{name:'Recordings'})).toHaveAttribute('aria-selected','true')
 await expect(page.locator('#au-start')).toHaveClass(/ui-control/)
 await expect(page.locator('#au-player')).toHaveAttribute('data-on:timeupdate',/creativeAudioTime/)
 await page.locator('#au-span').fill('17.5')
 await expect(page.locator('#au-out')).toHaveText('17.500')
 await page.locator('#au-span').blur()
 await page.getByRole('tab',{name:'Recordings'}).press('ArrowRight')
 await expect(page.getByRole('tab',{name:'Analysis'})).toBeFocused()
 await page.getByRole('tab',{name:'Analysis'}).press('ArrowLeft')
 const click=(name:string)=>page.getByRole('button',{name,exact:true}).click()
 const saved=async()=>JSON.parse(await page.locator('body').getAttribute('data-saved')||'{}')
 await page.locator('#au-songTitle').fill('Music fixture')
 await click('Create')
 expect((await saved()).kind).toBe('song')
 await click('Analyze')
 await page.locator('#au-meter0').fill('7')
 await click('Rebuild beats')
 await click('Save analysis')
 expect((await saved()).data.tempo[0].meter).toBe(7)
 await click('Add to mix')
 await page.locator('#au-at').fill('1.05')
 await page.locator('#au-at').blur()
 await expect(page.locator('#au-at')).toHaveValue('1')
 await page.locator('#au-unit').selectOption('samples')
 await expect(page.locator('#au-at')).toHaveValue('48000')
 await click('+1')
 await expect(page.locator('#au-at')).toHaveValue('48001')
 await page.locator('#au-unit').selectOption('beat')
 await expect(page.locator('#au-at')).toHaveValue('1')
 await click('Add effect')
 await page.locator('#au-fx0').fill('-3')
 await click('Save mix')
 const mix=await saved()
 expect(mix.kind).toBe('audio_mix')
 expect(mix.data.clips[0].effects).toEqual([{kind:'bass',value:-3}])
 expect(mix.refs).toContain('source')
 await page.getByRole('tab',{name:'Lyrics'}).click()
 await page.locator('#au-lyrics').fill('[spoken]')
 await click('Save')
 expect((await saved()).kind).toBe('lyric')
 expect(errors).toEqual([])
})
