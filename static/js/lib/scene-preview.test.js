import test from 'node:test';
import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import vm from 'node:vm';
import {privatePreviewSource} from './scene/preview-source.js';
const note='50000000-0000-4000-8000-000000000001',video='10000000-0000-4000-8000-000000000001',origin='http://localhost:19115';
const canonical=`/api/show-notes/${note}/content/${video}`;
test('private preview resolves only own local Show sources; public URLs and persisted scenes stay canonical',()=>{
 const scene={program:{src:canonical}};const before=JSON.stringify(scene);
 assert.equal(privatePreviewSource(scene.program.src,note,origin),`/api/videos/${video}/stream`);
 assert.equal(JSON.stringify(scene),before);
 assert.equal(privatePreviewSource(canonical,'',origin),canonical);
 assert.equal(privatePreviewSource(canonical,'another-show',origin),canonical);
 assert.equal(privatePreviewSource('https://external.test'+canonical,note,origin),'https://external.test'+canonical);
});
test('SceneCore preload uses authenticated URL while retaining canonical cache identity and public default',async()=>{
 const source=(await readFile(new URL('./scene/scene-core.js',import.meta.url),'utf8')).replace(/^import .*;\r?\n/gm,'').replace('export class SceneCore','class SceneCore');
 const videoElement={addEventListener(){},load(){}};
 const Core=vm.runInNewContext(source+'\nSceneCore',{document:{createElement:()=>videoElement}});
 const core=Object.create(Core.prototype);core._videoCache=new Map();core.resolveMediaSrc=src=>privatePreviewSource(src,note,origin);
 core.preload([canonical]);assert.equal(videoElement.src,`/api/videos/${video}/stream`);assert.equal(core._videoCache.get(canonical),videoElement);
 core._videoCache.clear();core.resolveMediaSrc=src=>src;core.preload([canonical]);assert.equal(videoElement.src,canonical);
});
