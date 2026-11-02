import test from 'node:test';
import assert from 'node:assert/strict';
import {fileURLToPath, pathToFileURL} from 'node:url';
const root=fileURLToPath(new URL('../../', import.meta.url));
const {ComponentInstance: NativeComponentInstance}=await import(pathToFileURL(`${root}/components/ComponentInstance.js`));
const {createReactiveComponentDomHarness}=await import(pathToFileURL(`${root}/testing/ReactiveComponentDomHarness.js`));
const {signal,nextTick}=await import(pathToFileURL(`${root}/libs/reactivity.js`));
class ComponentInstance extends NativeComponentInstance { constructor(definition, options) { super({ suspense: {}, ...definition }, options); } }
const text=(context,value)=>context.instance.target.ownerDocument.createTextNode(String(value));

// Native Node with the package's modeled DOM harness; these are not browser runs.
test('modeled DOM: loader/setup/render share current state and retained contexts see prop updates',async()=>{
 const dom=createReactiveComponentDomHarness();let retained,loaded;
 const instance=new ComponentInstance({props:['name'],loader:()=>({loaded:2}),setup:context=>{retained=context;loaded=context.state;return {state:{count:3}};},render:context=>text(context,context.state?.count)});
 try{const target=dom.createElement('div');await instance.mount(target,{name:'first'});await instance.update({name:'second'});assert.deepEqual(loaded,{loaded:2});assert.equal(target.textContent,'3');assert.equal(retained.props.name,'second');}
 finally{await instance.close();dom.restore();}
});
test('modeled DOM: standalone context effects and cleanup execute and stop at close',async()=>{
 const dom=createReactiveComponentDomHarness();const value=signal(0);let runs=0,cleanups=0;
 const instance=new ComponentInstance({setup:context=>{context.effect(()=>{value();runs++;},{sync:true});context.onCleanup(()=>cleanups++);}});
 try{await instance.mount(dom.createElement('div'));value.set(1);await nextTick();await instance.close();value.set(2);await nextTick();assert.equal(runs,2);assert.equal(cleanups,1);assert.equal(instance.scope.state,'closed');}
 finally{await instance.close();dom.restore();}
});
test('modeled DOM: unmount attempts every cleanup and preserves all failures',async()=>{
 const dom=createReactiveComponentDomHarness();const seen=[];let released=0;
 const instance=new ComponentInstance({setup:context=>{context.onCleanup(()=>seen.push('scope'));return {cleanup:()=>{seen.push('cleanup');throw new Error('cleanup');}};},render:context=>text(context,'mounted'),lifecycle:{beforeUnmount(){seen.push('before');throw new Error('before');},unmounted(){seen.push('after');throw new Error('after');}}},{runtime:{assets:{release:async()=>released++}}});
 try{const target=dom.createElement('div');await instance.mount(target);let error;try{await instance.close();}catch(value){error=value;}assert.deepEqual(seen,['before','cleanup','scope','after']);assert.equal(released,1);assert.equal(instance.status,'closed');assert.equal(target.childNodes.length,0);assert.equal(error.errors.length,3);}
 finally{await instance.close().catch(()=>{});dom.restore();}
});
test('modeled DOM: concurrent close waits for all cleanup',async()=>{
 const dom=createReactiveComponentDomHarness();let release;const gate=new Promise(resolve=>release=resolve);const instance=new ComponentInstance({setup:()=>({cleanup:()=>gate})});
 try{await instance.mount(dom.createElement('div'));const first=instance.close();let finished=false;const second=instance.close().then(()=>finished=true);await Promise.resolve();const premature=finished;release();await Promise.all([first,second]);assert.equal(premature,false);}
 finally{release();await instance.close();dom.restore();}
});
test('modeled DOM: named slots survive updates and lifecycle receives them',async()=>{
 const dom=createReactiveComponentDomHarness();const values=[];const instance=new ComponentInstance({render:context=>{values.push(context.slots.default);return text(context,context.slots.default);},lifecycle:{beforeUnmount:context=>values.push(context.slots.default)}});
 try{await instance.mount(dom.createElement('div'),{}, {default:'slot-value'});await instance.update();await instance.close();assert.deepEqual(values,['slot-value','slot-value','slot-value']);}
 finally{await instance.close();dom.restore();}
});
test('modeled DOM: error-boundary retry starts a fresh attempt and releases failed setup resources',async()=>{
 const dom=createReactiveComponentDomHarness();let attempts=0,cleanups=0;const instance=new ComponentInstance({setup:context=>{context.onCleanup(()=>cleanups++);if(++attempts===1)throw new Error('first attempt');return {state:{ready:true}};},errorBoundary:(_error,context)=>context.retry()});
 try{await instance.mount(dom.createElement('div'));assert.equal(instance.status,'mounted');assert.equal(attempts,2);assert.equal(cleanups,1);await instance.close();assert.equal(cleanups,2);}
 finally{await instance.close();dom.restore();}
});
test('modeled DOM: close during an async mount prevents later DOM publication',async()=>{
 const dom=createReactiveComponentDomHarness();let release;const gate=new Promise(resolve=>release=resolve);const instance=new ComponentInstance({loader:()=>gate,render:context=>text(context,'stale')});
 try{const target=dom.createElement('div');const mounting=instance.mount(target);const outcome=mounting.then(()=>null,error=>error);await Promise.resolve();await instance.close();release({ready:true});const error=await outcome;assert.equal(instance.status,'closed');assert.equal(target.childNodes.length,0);assert.equal(error?.name,'AbortError');}
 finally{release();await instance.close();dom.restore();}
});
test('modeled DOM: declarative provider values are available to standalone children',async()=>{
 const dom=createReactiveComponentDomHarness();const parent=new ComponentInstance({provide:{theme:'dark'}});let observed;const child=new ComponentInstance({setup:context=>observed=context.inject('theme','fallback')},{parent});
 try{await parent.mount(dom.createElement('div'));await child.mount(dom.createElement('div'));assert.equal(observed,'dark');}
 finally{await child.close();await parent.close();dom.restore();}
});

test('component defaults accept the absence of suspense options',async()=>{const instance=new NativeComponentInstance({});await instance.close();});

test('modeled DOM: asynchronous lifecycle hooks complete before the next phase',async()=>{
 const dom=createReactiveComponentDomHarness();const seen=[];const instance=new ComponentInstance({lifecycle:{async beforeMount(){await Promise.resolve();seen.push('before');},async mounted(){await Promise.resolve();seen.push('mounted');}},setup(){seen.push('setup');}});
 try{await instance.mount(dom.createElement('div'));assert.deepEqual(seen,['before','setup','mounted']);}finally{await instance.close();dom.restore();}
});
test('modeled DOM: failed asset acquisition rolls back the open transaction and closes its scope',async()=>{
 const dom=createReactiveComponentDomHarness();let rollbacks=0;const tx={plan(){},async preload(){},async acquire(){throw new Error('asset failed');},async rollback(){rollbacks++;}};const instance=new ComponentInstance({assets:['synthetic']},{runtime:{assets:{begin:()=>tx,release:async()=>{}}}});
 try{await assert.rejects(instance.mount(dom.createElement('div')),/asset failed/);assert.equal(rollbacks,1);assert.equal(instance.scope.state,'closed');}finally{await instance.close();dom.restore();}
});
test('modeled DOM: slower superseded updates cannot replace newer DOM output',async()=>{
 const dom=createReactiveComponentDomHarness();let release;const gate=new Promise(resolve=>release=resolve);let started;const didStart=new Promise(resolve=>started=resolve);const instance=new ComponentInstance({props:['name'],async render(context){const name=context.props.name;if(name==='slow'){started();await gate;}return text(context,name);}});
 try{const target=dom.createElement('div');await instance.mount(target,{name:'initial'});const slow=instance.update({name:'slow'}).then(()=>null,error=>error);await didStart;await instance.update({name:'fast'});release();const error=await slow;assert.equal(target.textContent,'fast');assert.equal(error?.name,'AbortError');}finally{release();await instance.close();dom.restore();}
});
test('modeled DOM: missing target failures close the allocated component scope',async()=>{
 const dom=createReactiveComponentDomHarness();const instance=new ComponentInstance({});try{await assert.rejects(instance.mount('#does-not-exist'),/target not found/);assert.equal(instance.scope.state,'closed');}finally{await instance.close();dom.restore();}
});
