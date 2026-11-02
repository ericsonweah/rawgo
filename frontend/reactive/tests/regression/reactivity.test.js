import test from 'node:test';
import assert from 'node:assert/strict';
import { fileURLToPath, pathToFileURL } from 'node:url';
const root = fileURLToPath(new URL('../../', import.meta.url));
const {signal, computed, effect, nextTick, batch, watch, watchSyncEffect, reactive, readonly, isReadonly, onCleanup, effectScope, ref, markDirty, install, getActiveSignalsSnapshot} = await import(pathToFileURL(`${root}/libs/reactivity.js`));

test('computed chains synchronously invalidate and continue after repeated updates', async () => {
 const source=signal(1), a=computed(()=>source()*2), b=computed(()=>a()+1), c=computed(()=>b()*3); const seen=[];
 const stop=effect(()=>seen.push(c()),null,{sync:true});
 try { source.set(2); assert.equal(c(),15); await nextTick(); source.set(3); await nextTick(); assert.equal(c(),21); assert.deepEqual(seen,[9,15,21]); }
 finally { stop(); a.stop(); b.stop(); c.stop(); }
});
test('batch invalidates long computed chains before synchronous reads and flushes one effect', async () => {
 const source=signal(1), a=computed(()=>source()*2), b=computed(()=>a()+1); const seen=[]; const stop=effect(()=>seen.push(b()),null,{sync:true});
 try { batch(()=>{source.set(2); assert.equal(b(),5); source.set(3);}); await nextTick(); assert.deepEqual(seen,[3,7]); }
 finally {stop();a.stop();b.stop();}
});
test('watchSyncEffect runs before signal.set returns',()=>{
 const value=signal(0);let seen=-1;const stop=watchSyncEffect(()=>seen=value());
 try {value.set(1);assert.equal(seen,1);}finally{stop();}
});
test('explicit effect dependencies remain subscribed after the initial run', async()=>{
 const value=signal(0);let runs=0;const stop=effect(()=>runs++,[value],{sync:true});
 try{value.set(1);await nextTick();assert.equal(runs,2);}finally{stop();}
});
test('registered and returned effect cleanup callbacks both execute',()=>{
 const seen=[];const stop=effect(()=>{onCleanup(()=>seen.push('registered'));return ()=>seen.push('returned');},null,{sync:true});stop();assert.deepEqual(seen,['registered','returned']);
});
test('watch cleanup runs exactly once on scope stop',()=>{
 const value=signal(0);let cleanups=0;const scope=effectScope();scope.run(()=>watch(value,(_v,_old,onInvalidate)=>onInvalidate(()=>cleanups++),{immediate:true,flush:'sync'}));scope.stop();scope.stop();assert.equal(cleanups,1);
});
test('once immediate synchronous watch stops after its first callback',async()=>{
 const value=signal(0);let calls=0;const stop=watch(value,()=>calls++,{immediate:true,once:true,flush:'sync'});value.set(1);await nextTick();stop();assert.equal(calls,1);
});
test('readonly can wrap an existing reactive proxy',()=>{
 const state=reactive({nested:{count:1}});const read=readonly(state);read.nested.count=2;assert.equal(state.nested.count,1);assert.equal(isReadonly(read),true);
});
test('array index extension invalidates length and truncation invalidates removed index',async()=>{
 const value=reactive([]);let length=-1,last='initial';const stop1=effect(()=>length=value.length,null,{sync:true});const stop2=effect(()=>last=value[2],null,{sync:true});
 try{value[2]='present';await nextTick();assert.equal(length,3);value.length=0;await nextTick();assert.equal(last,undefined);}finally{stop1();stop2();}
});

test('computed retains explicitly declared sources after evaluation',()=>{
 const source=signal(0);let outside=1;const derived=computed(()=>outside,[source]);try{assert.equal(derived(),1);outside=2;source.set(1);assert.equal(derived(),2);}finally{derived.stop();}
});
test('readonly keeps nested ref object values readonly',()=>{const source=reactive({object:ref({value:1})});const read=readonly(source);read.object.value=2;assert.equal(source.object.value,1);});
test('markDirty invalidates a manually mutated signal value',async()=>{const source=signal({count:0});let seen;const stop=effect(()=>seen=source().count,null,{sync:true});try{source().count=1;markDirty(source);await nextTick();assert.equal(seen,1);}finally{stop();}});
test('reactivity plugin errors include the phase context',()=>{let context;const off=install({onError:(_error,info)=>context=info});const stop=effect(()=>{throw new Error('synthetic');},null,{sync:true,onError:()=>{}});stop();off();assert.equal(context?.phase,'effect');});
test('named signals can explicitly opt out of the process-wide registry',()=>{const name='private-review-registry-optout';signal('secret',{name,registry:false});assert.equal(Object.hasOwn(getActiveSignalsSnapshot(),name),false);});

test('watch captures its initial value before an immediately following write',async()=>{const value=signal(0);const seen=[];const stop=watch(value,(next,old)=>seen.push([next,old]));try{value.set(1);await nextTick();assert.deepEqual(seen,[[1,0]]);}finally{stop();}});
test('deep array watch reacts to nested changes even when element identity is unchanged',async()=>{const values=reactive([{count:0}]);let calls=0;const stop=watch(values,()=>calls++,{deep:true,flush:'sync'});try{values[0].count=1;await nextTick();assert.equal(calls,1);}finally{stop();}});
