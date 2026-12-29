import test from 'node:test';
import assert from 'node:assert/strict';
import {sectionURL,applySection,matchesSetting,personalSettingMatches,updateWebhookReceiver} from './settings-sections.js';

test('section links preserve unrelated query state and remove stale save feedback',()=>{
 assert.equal(sectionURL('http://localhost/settings?msg=Saved&err=Old&keep=yes#settings-interface','connections'),'/settings?keep=yes&section=connections');
});

test('tabs display one panel, keep form state, and reject unknown sections',()=>{
 const tabs=['account','connections','interface'].map(section=>({dataset:{sectionTab:section},attrs:{},setAttribute(k,v){this.attrs[k]=v}}));
 const panels=['account','connections','interface'].map(section=>({dataset:{sectionPanel:section},hidden:false,value:'unsaved input'}));
 const root={dataset:{},querySelectorAll(selector){return selector==='[data-section-tab]'?tabs:panels}};
 assert.equal(applySection(root,'connections'),true);
 assert.deepEqual(panels.map(panel=>panel.hidden),[true,false,true]);
 assert.deepEqual(tabs.map(tab=>tab.tabIndex),[-1,0,-1]);
 assert.equal(panels[0].value,'unsaved input');
 assert.equal(applySection(root,'missing'),false);
 assert.equal(root.dataset.sectionSelected,'connections');
});

test('only the revealed panel requests its lazy workbench without replacing form DOM',()=>{
 const events=[];
 const tabs=['account','fonts'].map(section=>({dataset:{sectionTab:section},setAttribute(){}}));
 const panels=['account','fonts'].map(section=>({dataset:{sectionPanel:section},hidden:true,value:'unsaved',querySelectorAll(){return section==='fonts'?[{dispatchEvent(event){events.push(event.type)}}]:[]}}));
 const root={dataset:{},querySelectorAll(selector){return selector==='[data-section-tab]'?tabs:panels}};
 applySection(root,'account');
 assert.deepEqual(events,[]);
 applySection(root,'fonts');
 assert.deepEqual(events,['rewind-section-reveal']);
 assert.equal(panels[0].value,'unsaved');
 applySection(root,'account');
 assert.equal(events.length,1);
});

test('settings search matches labels and dot-separated identifiers without reading values',()=>{
 assert.ok(matchesSetting('downloads MIN free','Disk space','storage.downloads_min_free_bytes'));
 assert.ok(matchesSetting('free_bytes','storage.downloads_min_free_bytes'));
 assert.ok(!matchesSetting('uploads free','storage.downloads_min_free_bytes'));
});

test('selecting a section synchronizes the compact settings picker',()=>{
 const picker={value:'agent'};
 const tab={dataset:{sectionTab:'access'},setAttribute(){}};
 const root={dataset:{},querySelector(){return picker},querySelectorAll(selector){return selector==='[data-section-tab]'?[tab]:[]}};
 assert.equal(applySection(root,'access'),true);
 assert.equal(picker.value,'access');
 assert.equal(applySection(root,'invalid'),false);
 assert.equal(picker.value,'access');
});

test('personal settings search matches aliases without reading private input values',()=>{
 const field={dataset:{settingsLabel:'Keyboard shortcuts',settingsKeywords:'keybindings hardware'},get value(){throw Error('read private input')}};
 assert.ok(personalSettingMatches(field,'keybindings','Interface'));
 assert.ok(personalSettingMatches(field,'interface shortcuts','Interface'));
 assert.equal(personalSettingMatches(field,'private','Interface'),false);
});

test('webhook receiver enables only the selected form’s routine key',()=>{
 const input={value:'kept until save'};
 const label={querySelector:()=>input};
 const select={form:{querySelector:()=>label},value:'rewind'};
 updateWebhookReceiver(select);
 assert.ok(label.hidden && input.disabled);
 select.value='grok_bot';
 updateWebhookReceiver(select);
 assert.equal(label.hidden,false);
 assert.equal(input.disabled,false);
 assert.equal(input.value,'kept until save');
});
