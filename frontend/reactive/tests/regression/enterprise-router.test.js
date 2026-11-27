import test from 'node:test';
import assert from 'node:assert/strict';
const { EnterpriseRouter } = await import(process.env.TEST_ENTERPRISE_ROUTER_MODULE || new URL('../../router/EnterpriseRouter.js', import.meta.url));
import { AssetManager } from '../../assets/AssetManager.js';

const deferred = () => { let resolve, reject; const promise = new Promise((yes, no) => { resolve = yes; reject = no; }); return { promise, resolve, reject }; };
const tick = () => new Promise(resolve => setImmediate(resolve));
function runtime(assets = new AssetManager({ document: null })) {
  const scopes = [];
  return { assets, scopes, provide() {}, scope(type) { const scope = { type, closed: false, async close() { this.closed = true; } }; scopes.push(scope); return scope; } };
}
// Deliberately modeled DOM: exercises router ownership without claiming browser execution.
class ModelNode {
  constructor(tagName = 'DIV', text = '') { this.nodeType = tagName === '#text' ? 3 : 1; this.tagName = tagName; this.childNodes = []; this.parentNode = null; this._text = text; }
  replaceChildren(...nodes) { for (const child of this.childNodes) child.parentNode = null; this.childNodes = []; for (let node of nodes) { if (typeof node === 'string') node = new ModelNode('#text', node); if (node.parentNode) node.parentNode.childNodes = node.parentNode.childNodes.filter(item => item !== node); node.parentNode = this; this.childNodes.push(node); } }
  get firstChild() { return this.childNodes[0] || null; }
  get textContent() { return this.nodeType === 3 ? this._text : this.childNodes.map(node => node.textContent).join(''); }
  set textContent(value) { this.replaceChildren(new ModelNode('#text', String(value))); }
}
function modelDocument(t) { const before = globalThis.document; const outlet = new ModelNode(); const doc = { createElement: tag => new ModelNode(tag.toUpperCase()), createTextNode: text => new ModelNode('#text', text), querySelector: () => outlet }; globalThis.document = doc; t.after(() => { if (before === undefined) delete globalThis.document; else globalThis.document = before; }); return outlet; }

test('enterprise router supports selector outlets in server-only execution', async () => {
  const router = new EnterpriseRouter({ outlet: '#app', routes: [{ path: '/', view: 'server' }] });
  assert.equal((await router.navigate('/')).route.path, '/'); await router.close();
});
test('prefetch deduplicates pending calls and navigation consumes the shared result', async () => {
  const gate = deferred(); let calls = 0;
  const router = new EnterpriseRouter({ routes: [{ path: '/a', loader: async () => { calls++; return gate.promise; } }] });
  const a = router.prefetch('/a'), b = router.prefetch('/a'); const nav = router.navigate('/a'); await tick(); gate.resolve(42);
  assert.equal((await a).data, 42); assert.equal((await b).data, 42); assert.equal((await nav).data, 42); assert.equal(calls, 1); await router.close();
});
test('navigation rejects expired prefetch entries but preserves cached null data', async () => {
  let calls = 0; const router = new EnterpriseRouter({ routes: [{ path: '/a', cache: { ttlMs: 100 }, loader: () => ++calls }, { path: '/null', loader: () => { calls++; return null; } }] });
  await router.prefetch('/a'); [...router.prefetchCache.values()][0].expiresAt = Date.now() - 1;
  assert.equal((await router.navigate('/a')).data, 2); await router.prefetch('/null'); await router.navigate('/null'); assert.equal(calls, 3); await router.close();
});
test('close aborts inflight prefetch and prevents late cache writes and new work', async () => {
  const gate = deferred(); let signal; const router = new EnterpriseRouter({ routes: [{ path: '/a', loader: context => { signal = context.signal; return gate.promise; } }] });
  const pending = router.prefetch('/a'); const rejected = assert.rejects(pending, /closed|abort/i); await tick(); await router.close(); const aborted = signal.aborted; gate.resolve(42); await rejected;
  assert.equal(aborted, true); assert.equal(router.prefetchCache.size, 0); await assert.rejects(router.prefetch('/a'), /closed/); await assert.rejects(router.start({ navigate: false }), /closed/);
});
test('prefetch respects external abort and rolls back failed preload transactions', async () => {
  const gate = deferred(); const controller = new AbortController(); let signal; let rollbacks = 0;
  const router = new EnterpriseRouter({ runtime: runtime({ begin() { return { plan() {}, async preload() { throw new Error('preload failed'); }, async rollback() { rollbacks++; } }; } }), routes: [{ path: '/assets', assets: ['a'] }, { path: '/data', loader: context => { signal = context.signal; return gate.promise; } }] });
  await assert.rejects(router.prefetch('/assets'), /preload failed/); assert.equal(rollbacks, 1);
  const pending = router.prefetch('/data', { signal: controller.signal }); const rejected = assert.rejects(pending, /cancelled/); controller.abort(new Error('cancelled')); gate.resolve(42); await rejected; assert.equal(signal.aborted, true); await router.close();
});
test('stale async views cannot replace a newer view (modeled DOM)', async t => {
  const outlet = modelDocument(t); const gate = deferred(); const entered = deferred(); const router = new EnterpriseRouter({ outlet, routes: [{ path: '/slow', view: async () => { entered.resolve(); await gate.promise; return 'old'; } }, { path: '/new', view: 'new' }] });
  const stale = router.navigate('/slow'); await entered.promise; await router.navigate('/new'); gate.resolve(); await stale; assert.equal(outlet.textContent, 'new'); await router.close();
});
test('stale head resolution cannot apply obsolete metadata', async () => {
  const gate = deferred(); const entered = deferred(); const applied = []; const router = new EnterpriseRouter({ runtime: runtime({ head: { apply(head) { applied.push(head.title); }, release() {} }, async release() {} }), routes: [{ path: '/slow', head: async () => { entered.resolve(); await gate.promise; return { title: 'old' }; } }, { path: '/new', head: { title: 'new' } }] });
  const stale = router.navigate('/slow'); await entered.promise; await router.navigate('/new'); gate.resolve(); await stale; assert.deepEqual(applied, ['new']); await router.close();
});
test('aborted navigation does not set a newer pending navigation to idle', async () => {
  const a = deferred(), b = deferred(), entered = deferred(); const router = new EnterpriseRouter({ routes: [{ path: '/a', loader: () => a.promise }, { path: '/b', loader: () => { entered.resolve(); return b.promise; } }] });
  const old = router.navigate('/a'); await tick(); const current = router.navigate('/b'); await entered.promise; a.resolve(1); await old; const status = router.status(); b.resolve(2); await current; assert.equal(status, 'navigating'); await router.close();
});
test('assetless routes and router close release route assets and head owners', async () => {
  const assets = new AssetManager({ document: null, manifest: [{ id: 'a', type: 'style', url: '/a.css' }] }); const router = new EnterpriseRouter({ runtime: runtime(assets), routes: [{ path: '/a', assets: ['a'], head: { description: 'a' } }, { path: '/b', head: { description: 'b' } }, { path: '/c' }] });
  await router.navigate('/a'); await router.navigate('/b'); assert.equal(assets.snapshot().owners, 0); assert.equal(assets.head.owners.size, 1); await router.navigate('/c'); assert.equal(assets.head.owners.size, 0); await router.navigate('/a'); await router.close(); assert.equal(assets.snapshot().owners, 0); assert.equal(assets.head.owners.size, 0); await assets.close();
});
test('leaving route controls KeepAlive and reused components retain open scopes (modeled DOM)', async t => {
  const outlet = modelDocument(t); const rt = runtime(); let mounts = 0;
  const router = new EnterpriseRouter({ runtime: rt, outlet, routes: [{ path: '/a', keepAlive: true, component: { suspense: {}, name: 'A', setup() { mounts++; }, render: () => 'A' } }, { path: '/b', component: { suspense: {}, name: 'B', render: () => 'B' } }] });
  await router.navigate('/a'); const a = router.currentComponent; await router.navigate('/b'); assert.equal(a.status, 'mounted'); assert.equal(a.scope.closed, false); await router.navigate('/a'); assert.equal(router.currentComponent, a); assert.equal(mounts, 1); assert.equal(outlet.textContent, 'A'); await router.close(); assert.equal(a.status, 'closed'); assert.equal(a.scope.closed, true); assert.equal(outlet.textContent, '');
});
test('failed new component preserves committed component and outlet (modeled DOM)', async t => {
  const outlet = modelDocument(t); const router = new EnterpriseRouter({ outlet, routes: [{ path: '/a', component: { suspense: {}, name: 'A', render: () => 'A' } }, { path: '/broken', component: { suspense: {}, name: 'Broken', setup() { throw new Error('broken setup'); } } }] });
  await router.navigate('/a'); const a = router.currentComponent; await assert.rejects(router.navigate('/broken'), /broken setup/); assert.equal(router.currentComponent, a); assert.equal(a.status, 'mounted'); assert.equal(outlet.textContent, 'A'); await router.close();
});
test('hook unsubscribe is idempotent and leaves other hooks registered', async () => {
  let calls = 0; const router = new EnterpriseRouter({ routes: [{ path: '/' }] }); const off = router.beforeEach(() => {}); router.beforeEach(() => { calls++; }); off(); off(); await router.navigate('/'); assert.equal(calls, 1); await router.close();
});

function serverSpaModel(t, outlet) {
  const saved = Object.fromEntries(['DOMParser', 'location', 'fetch', 'history'].map(key => [key, Object.getOwnPropertyDescriptor(globalThis, key)]));
  t.after(() => { for (const [key, descriptor] of Object.entries(saved)) { if (descriptor) Object.defineProperty(globalThis, key, descriptor); else delete globalThis[key]; } });
  globalThis.location = { href: 'http://rawnode.local/', origin: 'http://rawnode.local' };
  globalThis.history = { pushState() {}, replaceState() {} };
  globalThis.fetch = async () => ({ ok: true, async text() { return 'remote'; } });
  globalThis.DOMParser = class { parseFromString() { const incoming = new ModelNode(); incoming.textContent = 'remote'; return { title: 'Remote', querySelector: selector => selector === '#app' ? incoming : null }; } };
  globalThis.document.importNode = node => new ModelNode(node.tagName, node.textContent);
  return outlet;
}
test('server-SPA declares its browser-only execution boundary', async () => {
  const router = new EnterpriseRouter({ outlet: '#app', serverSpa: { enabled: true } });
  await assert.rejects(router.navigate('/remote'), error => error.code === 'ROUTER_BROWSER_REQUIRED'); await router.close();
});
test('server-SPA retires local components and keeps transport query flags out of route state (modeled DOM)', async t => {
  const outlet = serverSpaModel(t, modelDocument(t)); const rt = runtime(); const router = new EnterpriseRouter({ runtime: rt, outlet, serverSpa: { enabled: true, selector: '#app' }, routes: [{ path: '/a', component: { suspense: {}, name: 'A', render: () => 'A' } }] });
  let completions = 0; router.on('navigation:complete', () => { completions++; });
  await router.navigate('/a'); const old = router.currentComponent, scope = router.currentScope;
  const current = await router.navigate('/remote?x=1'); assert.equal(current.url.search, '?x=1'); assert.deepEqual(current.query, { x: '1' }); assert.equal(old.status, 'closed'); assert.equal(scope.closed, true); assert.equal(outlet.textContent, 'remote'); assert.equal(completions, 2); await router.close();
});
test('server-SPA asset commit cannot publish stale route state (modeled DOM)', async t => {
  const outlet = serverSpaModel(t, modelDocument(t)); const gate = deferred(), entered = deferred(); let first = true;
  const assets = { begin() { const blocked = first; first = false; return { plan() {}, async preload() {}, async acquire() {}, async commit() { if (blocked) { entered.resolve(); await gate.promise; } }, async rollback() {} }; }, async release() {}, head: { apply() {}, release() {} } };
  globalThis.DOMParser = class { parseFromString() { const incoming = new ModelNode(); incoming.textContent = 'remote'; return { title: 'Remote', querySelector: selector => selector === '#app' ? incoming : { innerHTML: '["asset"]' } }; } };
  const router = new EnterpriseRouter({ runtime: runtime(assets), outlet, serverSpa: { enabled: true, selector: '#app' }, routes: [{ path: '/new', view: 'new' }] });
  const old = router.navigate('/remote'); await entered.promise; await router.navigate('/new'); gate.resolve(); await old; assert.equal(router.current().route.path, '/new'); assert.equal(outlet.textContent, 'new'); await router.close();
});
test('notFound route options receive the normal route contract', async () => {
  const router = new EnterpriseRouter({ notFound: { path: '*', view: 'missing' } }); assert.equal((await router.navigate('/missing')).route.path, '/*'); await router.close();
});

test('closing during component setup cancels its scope and cannot publish late DOM (modeled DOM)', async t => {
  const outlet = modelDocument(t), gate = deferred(), entered = deferred(); let component;
  const router = new EnterpriseRouter({ outlet, routes: [{ path: '/slow', component: { suspense: {}, name: 'Slow', setup(context) { component = context.instance; entered.resolve(); return gate.promise; }, render: () => 'late' } }] });
  const pending = router.navigate('/slow'); await entered.promise; await router.close(); const closedBeforeResolve = component.status; gate.resolve({ state: {} }); await pending;
  assert.equal(closedBeforeResolve, 'closed'); assert.equal(component.scope.signal.aborted, true); assert.equal(outlet.textContent, ''); assert.equal(router.current(), null);
});
