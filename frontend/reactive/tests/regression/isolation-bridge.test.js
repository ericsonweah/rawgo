import test from 'node:test';
import assert from 'node:assert/strict';
import {createReactiveRuntime} from '../../runtime/ReactiveRuntime.js';
import {getActiveSignalsSnapshot, signal} from '../../libs/reactivity.js';
import {createBladeSsrRenderer} from '../../isomorphic/server/createBladeSsrRenderer.js';
import * as bridgeAPI from '../../isomorphic/hydrateBladeView.js';
const {hydrateBladeView}=bridgeAPI;

test('runtime-owned named signals do not enter compatibility global snapshots', async()=>{
 const rt=createReactiveRuntime({assets:{document:null}});
 try {rt.signal('private-user', {name:'request-secret'}); assert.equal(getActiveSignalsSnapshot()['request-secret'],undefined);}finally {await rt.close();}
});
test('Blade SSR snapshots only explicit request state',async()=>{
 signal('never-serialize-other-request',{name:'legacy-cross-request'});
 class RawView {async render(){return '<html><body>safe</body></html>';}async clientModule(){return 'export const bindings = {};';}}
 const bridge=createBladeSsrRenderer({RawView});
 const response=await bridge.renderPage({viewName:'home',props:{title:'safe'}});
 assert.equal(response.body.includes('never-serialize-other-request'),false);
 const explicit=await bridge.renderPage({viewName:'home',signals:{count:2},routerState:{path:'/home'}});
 assert.match(explicit.body,/"signals":\{"count":2\}/);
});
test('injected View bindings hydration uses no ambient runtime or module service',async()=>{
 const previous=globalThis.__RAWNODE_VIEW_HYDRATION_STRICT__;globalThis.__RAWNODE_VIEW_HYDRATION_STRICT__=true;
 try {
  const root={};const ctx={};const Reactive={};const bindings={textExprs:{one:()=>1}};const calls=[];
  const ok=await hydrateBladeView({root,ctx,Reactive,moduleUrl:'fixture:bindings',strict:true,viewRuntime:{hydrate(...args){calls.push(args);}},loadModule:async url=>{assert.equal(url,'fixture:bindings');return {bindings};}});
  assert.equal(ok,true);assert.deepEqual(calls[0].slice(0,4),[root,bindings,ctx,Reactive]);
 }finally{if(previous===undefined)delete globalThis.__RAWNODE_VIEW_HYDRATION_STRICT__;else globalThis.__RAWNODE_VIEW_HYDRATION_STRICT__=previous;}
});
test('concurrent runtime close callers wait for complete disposal',async()=>{
 const runtime=createReactiveRuntime({assets:{document:null}});let release;let done=false;
 runtime.rootScope.defer(()=>new Promise(resolve=>{release=()=>{done=true;resolve();};}));
 const first=runtime.close();await new Promise(resolve=>setTimeout(resolve,0));
 let early=false;const second=runtime.close().then(()=>{early=!done;});
 await new Promise(resolve=>setTimeout(resolve,0));release();await Promise.all([first,second]);assert.equal(early,false);assert.equal(runtime.state,'closed');
});

test('View binding factory modules take precedence over flat bindings',async()=>{
 const root={},ctx={rows:[{name:'first'}]},Reactive={};
 const mod={bindings:{textExprs:{}},createBindings(live){assert.equal(live,ctx);return {textExprs:{row:()=>live.rows[0].name}};}};
 let called=false;
 assert.equal(await hydrateBladeView({root,ctx,Reactive,moduleUrl:'fixture:factory',strict:true,loadModule:async()=>mod,viewRuntime:{hydrate(r,module,c,reactive){assert.equal(module,mod);assert.equal(r,root);assert.equal(reactive,Reactive);assert.equal(module.createBindings(c).textExprs.row(),'first');called=true;}}}),true);
 assert.equal(called,true);
});

test('View bridge owns returned hydration scope and exposes deterministic disposal',async()=>{
 const root={},closed=[];let observed;let count=0;
 const options={root,ctx:{},Reactive:{},strict:true,moduleUrl:'fixture:owned',loadModule:async()=>({bindings:{}}),viewRuntime:{hydrate(){const id=++count;return {async dispose(){await Promise.resolve();closed.push(id);}};}},onHydrated:handle=>{observed=handle;}};
 assert.equal(await hydrateBladeView(options),true);assert.equal(typeof observed?.dispose,'function');
 assert.equal(await hydrateBladeView(options),true);assert.deepEqual(closed,[1]);
 await Promise.all([bridgeAPI.disposeBladeView(root),bridgeAPI.disposeBladeView(root)]);assert.deepEqual(closed,[1,2]);
});

test('disposing View bridge while module loads prevents later DOM hydration',async()=>{
 const root={};let release,called=false;
 const pending=hydrateBladeView({root,Reactive:{},strict:true,moduleUrl:'fixture:late',loadModule:()=>new Promise(resolve=>release=resolve),viewRuntime:{hydrate(){called=true;}}});
 await new Promise(resolve=>setImmediate(resolve));await bridgeAPI.disposeBladeView(root);
 release({bindings:{}});assert.equal(await pending,false);assert.equal(called,false);
});

test('Blade preload graph cache isolates different public roots',async()=>{
 const {mkdtemp,mkdir,writeFile,rm}=await import('node:fs/promises');const {tmpdir}=await import('node:os');const path=await import('node:path');
 const tmp=await mkdtemp(path.join(tmpdir(),'reactive-preload-'));
 try{
  class RawView {async render(){return '<head></head><body>ok</body>';}}
  for(const site of ['alpha','beta']){await mkdir(path.join(tmp,site),{recursive:true});await writeFile(path.join(tmp,site,'boot.js'),`import './${site}.js';`);}
  const first=createBladeSsrRenderer({RawView,bootModuleUrl:'/boot.js',preloadGraph:true,publicRoot:path.join(tmp,'alpha')});
  const second=createBladeSsrRenderer({RawView,bootModuleUrl:'/boot.js',preloadGraph:true,publicRoot:path.join(tmp,'beta')});
  assert.match((await first.renderPage({viewName:'home'})).body,/alpha\.js/);
  const html=(await second.renderPage({viewName:'home'})).body;assert.match(html,/beta\.js/);assert.doesNotMatch(html,/alpha\.js/);
 }finally{await rm(tmp,{recursive:true,force:true});}
});

test('View module bridge delegates freshness to the injected View cache',async()=>{
 let generation=1;
 class RawView {async clientModule(){return `export const generation=${generation};`;}}
 const renderer=createBladeSsrRenderer({RawView});
 assert.match(await renderer.getViewModule('home'),/generation=1/);generation=2;
 assert.match(await renderer.getViewModule('home'),/generation=2/);
});
