import test from 'node:test';
import assert from 'node:assert/strict';
import {AssetManager} from '../../assets/AssetManager.js';
import {AssetCollector} from '../../ssr/AssetCollector.js';
test('SSR asset attributes cannot escape their quoted HTML boundary',async()=>{
 const manager=new AssetManager({document:null});
 try {manager.register([{id:'asset',type:'script',url:'/ok.js',nonce:'safe" onload="bad',integrity:'abc" data-injected="yes'}]);const collector=new AssetCollector(manager);collector.add('asset');const html=collector.renderScripts();assert.doesNotMatch(html,/ nonce="safe" onload=/);assert.match(html,/&quot;/);}finally{await manager.close();}
});
