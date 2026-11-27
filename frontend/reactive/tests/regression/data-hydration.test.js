import test from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { pathToFileURL, fileURLToPath } from 'node:url';
import { setTimeout as delay } from 'node:timers/promises';
const root = process.env.REVIEW_PACKAGE || fileURLToPath(new URL('../..', import.meta.url));
const from = async p => import(pathToFileURL(`${root}/${p}`));
const {HttpClient} = await from('data/HttpClient.js');
const {Resource, ResourceCache, PersistenceManager, MemoryPersistenceDriver, OfflineQueue} = await from('data/index.js');
const {HydrationRuntime} = await from('hydration/HydrationRuntime.js');

// All network is a task-owned loopback server; sockets and timer are bounded.
async function loopback(fn) {
  const server = createServer((req, res) => {
    res.writeHead(200, {'content-type':'text/plain'});
    res.write('first');
    const timer = setTimeout(() => res.end('-last'), 30);
    req.on('close', () => clearTimeout(timer));
  });
  await new Promise((resolve, reject) => {server.once('error', reject);server.listen(0, '127.0.0.1', resolve);});
  try { await fn(`http://127.0.0.1:${server.address().port}`); }
  finally {server.closeAllConnections(); await new Promise(resolve => server.close(resolve));}
}

test('HTTP: different Authorization headers must not deduplicate', async () => {
  const requests=[];
  let release;
  const gate = new Promise(r => release=r);
  const client = new HttpClient('https://fixture.invalid', {fetch: async (url, cfg) => {
    requests.push(cfg.headers.get('authorization')); await gate;
    return new Response(cfg.headers.get('authorization'));
  }});
  const a=client.get('/user', {headers:{Authorization:'Bearer A'}, parse:'text'});
  const b=client.get('/user', {headers:{Authorization:'Bearer B'}, parse:'text'});
  release();
  const values=await Promise.all([a,b]);
  client.close();
  assert.deepEqual({requests, values}, {requests:['Bearer A','Bearer B'], values:['Bearer A','Bearer B']});
});

test('HTTP: a returned native fetch Response body must remain readable', async () => {
  await loopback(async url => {
    const client = new HttpClient(url);
    try {const response = await client.get('/stream');assert.equal(await response.text(), 'first-last');}
    finally {client.close();}
  });
});

test('HTTP: parse text must await body before abort cleanup', async () => {
  await loopback(async url => {
    const client = new HttpClient(url);
    try {assert.equal(await client.get('/stream', {parse:'text'}), 'first-last');}
    finally {client.close();}
  });
});

test('ResourceCache: expired dehydrated data must not become immortal', () => {
  const cache=new ResourceCache();
  cache.hydrate([{key:'expired',value:'old',expiresAt:1,staleAt:1,createdAt:1,updatedAt:1}]);
  assert.equal(cache.get('expired'), undefined);
});

test('Resource: ttl expiry without staleMs must invoke loader again', async () => {
  let calls=0;
  const r = new Resource(async () => ++calls, {key:'ttl', ttlMs:1});
  await r.load();
  await delay(5);
  await r.load();
  assert.equal(calls,2);
  r.close();
});

test('PersistenceManager: clear must respect namespace isolation', async () => {
  const driver=new MemoryPersistenceDriver();
  const a=new PersistenceManager({driver,namespace:'a'}), b=new PersistenceManager({driver,namespace:'b'});
  await a.set('key','a-data');await b.set('key','b-data');await a.clear();
  assert.equal(await b.get('key'),'b-data');
});

test('OfflineQueue: persistence error after delivery cannot silently remove next undelivered item', async () => {
  let writes=0;const delivered=[];const dead=[];
  const persistence={set:async () => {if(++writes===3)throw new Error('disk full');}};
  const q=new OfflineQueue({persistence});await q.enqueue('first');await q.enqueue('second');
  await assert.rejects(q.flush(async x => delivered.push(x),{maxAttempts:1,deadLetter:async x=>dead.push(x.payload)}), /disk full/);
  assert.deepEqual({delivered,remaining:q.items.map(x=>x.payload),dead}, {delivered:['first'],remaining:['first','second'],dead:[]});
  await q.flush(async x => delivered.push(x));
  assert.deepEqual(delivered,['first','first','second']);
});

function hydrationFixture(module, policy='manual') {
  const listeners=new Map();
  const el={dataset:{},addEventListener(t,f){listeners.set(t,f)},removeEventListener(t,f){if(listeners.get(t)===f)listeners.delete(t)},getAttribute(){return 'x'}};
  const replay={start(){},close(){},replay(){}};
  const runtime={security:{imports:{import:async()=>module}}};
  const h=new HydrationRuntime({runtime,replay,root:{querySelector:()=>el},manifest:{boundaries:[{id:'x',module:'injected:x',policy}]}});
  return {h,el,listeners};
}

test('HydrationRuntime: concurrent hydration must mount a boundary once',async()=>{
  let mounts=0;let release;const gate=new Promise(r=>release=r);
  const {h}=hydrationFixture({hydrate:async()=>{mounts++;await gate}});
  const a=h.hydrate('x'), b=h.hydrate('x');
  await Promise.resolve();release();await Promise.all([a,b]);h.close();
  assert.equal(mounts,1);
});

test('HydrationRuntime: close must detach pending interaction listeners',async()=>{
  let mounts=0;const {h,listeners}=hydrationFixture({hydrate:async()=>mounts++},'interaction');
  await h.start();h.close();
  assert.equal(listeners.size,0);
});

test('HydrationRuntime: close must cancel scheduled idle hydration in native Node',async()=>{
  let mounts=0;const {h}=hydrationFixture({hydrate:async()=>mounts++},'idle');
  await h.start();h.close();await delay(10);
  assert.equal(mounts,0);
});

test('HydrationRuntime: missing module hydrate export must not mark hydrated',async()=>{
  const {h,el}=hydrationFixture({unrelated:true});
  const result=await h.hydrate('x');h.close();
  assert.equal(result,false);assert.notEqual(el.dataset.rnHydrated,'true');
});

test('HTTP: shared GET responses remain independently readable',async()=>{
  let requests=0;const client=new HttpClient('https://fixture.invalid',{fetch:async()=>{requests++;await delay(2);return new Response('same')}});
  const [a,b]=await Promise.all([client.get('/x'),client.get('/x')]);
  assert.deepEqual(await Promise.all([a.text(),b.text()]),['same','same']);assert.equal(requests,1);client.close();
});

test('HTTP: parser modes and interceptor authorization are isolated',async()=>{
  let n=0;const seen=[];const client=new HttpClient('https://fixture.invalid',{fetch:async(_,cfg)=>{seen.push(cfg.headers.get('authorization'));await delay(2);return new Response('{"ok":true}')}});
  client.interceptors.request.use(cfg=>{cfg.headers.set('authorization',String(++n));return cfg});
  const [a,b]=await Promise.all([client.get('/x',{parse:'json'}),client.get('/x',{parse:'text'})]);
  assert.deepEqual(seen,['1','2']);assert.deepEqual(a,{ok:true});assert.equal(b,'{"ok":true}');client.close();
});

test('HTTP: deadline settles even when injected fetch ignores cancellation',async()=>{
  let signal;const client=new HttpClient('https://fixture.invalid',{timeoutMs:5,fetch:async(_,cfg)=>{signal=cfg.signal;return new Promise(()=>{})}});
  await assert.rejects(client.get('/x'),{code:'HTTP_TIMEOUT'});assert.equal(signal.aborted,true);client.close();
});

test('HTTP: closing aborts requests and forbids later requests',async()=>{
  let began;const started=new Promise(r=>began=r);
  const client=new HttpClient('https://fixture.invalid',{fetch:async()=>{began();return new Promise(()=>{})}});
  const pending=client.get('/x');await started;client.close();
  await assert.rejects(pending,{code:'HTTP_CLIENT_CLOSED'});await assert.rejects(client.get('/x'),{code:'HTTP_CLIENT_CLOSED'});
});

test('HTTP: one caller cancellation cannot cancel another caller',async()=>{
  let count=0;const controller=new AbortController();const client=new HttpClient('https://fixture.invalid',{fetch:async()=>{count++;await delay(5);return new Response('ok')}});
  const a=client.get('/x',{signal:controller.signal,parse:'text'});const b=client.get('/x',{parse:'text'});
  await Promise.resolve();await Promise.resolve();controller.abort();
  await assert.rejects(a,{code:'HTTP_ABORTED'});assert.equal(await b,'ok');assert.ok(count>=1);client.close();
});

test('PersistenceManager: failed later migrations do not repeat committed earlier migrations',async()=>{
  const driver=new MemoryPersistenceDriver();let first=0,second=0;
  const manager=new PersistenceManager({driver,namespace:'x',version:2,migrations:{1:()=>first++,2:()=>{if(++second===1)throw new Error('retry')}}});
  await assert.rejects(manager.initialize(),/retry/);assert.equal(await manager.get('__version'),1);
  await manager.initialize();assert.equal(first,1);assert.equal(second,2);
  const old=new PersistenceManager({driver,namespace:'x',version:1});await assert.rejects(old.initialize(),/downgrade/);
  manager.close();assert.equal(await manager.get('__version'),2,'injected driver remains caller-owned');
});

test('OfflineQueue: failed enqueue persistence leaves queue unchanged',async()=>{
  const q=new OfflineQueue({persistence:{set:async()=>{throw new Error('write failed')}}});
  await assert.rejects(q.enqueue({x:1}),/write failed/);assert.equal(q.snapshot().items,0);assert.equal(q.snapshot().bytes,0);
});

test('OfflineQueue: restore recalculates bytes and rejects capacity overflow',async()=>{
  const q=new OfflineQueue({maxBytes:5,persistence:{get:async()=>[{id:'x',payload:'large payload',bytes:0,attempts:0}]}});
  await assert.rejects(q.restore(),/capacity/);assert.equal(q.snapshot().items,0);
});

test('OfflineQueue: cancellation does not consume delivery attempts',async()=>{
  const q=new OfflineQueue();await q.enqueue('x');const abort=new AbortController();abort.abort();
  await assert.rejects(q.flush(async()=>{}, {signal:abort.signal,maxAttempts:1}));
  assert.equal(q.items.length,1);assert.equal(q.items[0].attempts,0);
});

test('Resource: invalidate and cancel settle uncooperative loads without stale commits',async()=>{
  const r=new Resource(()=>new Promise(()=>{}));const loading=r.load();await Promise.resolve();r.invalidate();
  assert.equal(await loading,undefined);assert.equal(r.status(),'idle');r.close();
  await assert.rejects(r.mutate('x'),/closed/);
});

test('Resource: late optimistic rollback cannot overwrite a later mutation',async()=>{
  const r=new Resource(async()=>0,{initialValue:0});let reject;
  const first=r.mutate(1,{commit:()=>new Promise((_,r)=>reject=r)});
  await r.mutate(2);reject(new Error('old mutation failed'));await assert.rejects(first,/old mutation/);
  assert.equal(r.data(),2);r.close();
});

test('HydrationRuntime: dependency cycles fail before scheduling work',async()=>{
  const {h}=hydrationFixture({});h.manifest.add({id:'a',dependencies:['b']});h.manifest.add({id:'b',dependencies:['a']});
  await assert.rejects(h.start(),/Cyclic hydration/);assert.equal(h.pending.size,0);await h.close();
});

test('HydrationRuntime: close during import prevents mount',async()=>{
  let mounts=0,release;const imported=new Promise(r=>release=r);const {h}=hydrationFixture({});
  h.runtime.security.imports.import=()=>imported;
  const job=h.hydrate('x');await Promise.resolve();await h.close();release({hydrate:()=>mounts++});
  assert.equal(await job,false);assert.equal(mounts,0);
});

test('HydrationRuntime: module cleanup runs once and receives scope cancellation',async()=>{
  let cleanups=0,signal;const {h}=hydrationFixture({hydrate:(_,context)=>{signal=context.signal;return ()=>cleanups++}});
  assert.equal(await h.hydrate('x'),true);await h.close();await h.close();
  assert.equal(cleanups,1);assert.equal(signal.aborted,true);
});

test('EventReplayBuffer: modeled target preserves keyboard fields and root identity without duplicate listeners',async()=>{
  const {EventReplayBuffer}=await from('hydration/EventReplayBuffer.js');let registered=0,removed=0;const delivered=[];
  const boundary={id:'root:quoted"',dataset:{},getAttribute:()=> 'x',closest(){return this},addEventListener(){registered++},removeEventListener(){removed++},dispatchEvent(event){delivered.push(event)},contains(){return true}};
  const replay=new EventReplayBuffer({types:['keydown']});replay.start(boundary);replay.start(boundary);
  replay.capture({target:boundary,type:'keydown',key:'Enter',code:'Enter',ctrlKey:true});
  assert.equal(replay.replay(boundary),1);assert.equal(delivered[0].key,'Enter');assert.equal(delivered[0].ctrlKey,true);assert.equal(registered,1);
  replay.close();assert.equal(removed,1);
});

test('OfflineQueue: falsy handler rejections are retained as failed attempts',async()=>{
  const q=new OfflineQueue();await q.enqueue('x');let rejected=false;
  try {await q.flush(async()=>{throw null})} catch(error){rejected=true;assert.equal(error,null)}
  assert.equal(rejected,true);assert.equal(q.items.length,1);assert.equal(q.items[0].attempts,1);
});

test('OfflineQueue: returned records cannot mutate persisted queue state',async()=>{
  const q=new OfflineQueue();const item=await q.enqueue({x:1});item.payload.x=2;item.bytes=0;
  let seen;await q.flush(async value=>{seen=value.x;value.x=3});assert.equal(seen,1);assert.equal(q.snapshot().bytes,0);
});
