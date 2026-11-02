import test from 'node:test';
import assert from 'node:assert/strict';
import {createReactiveComponentDomHarness} from '../../testing/ReactiveComponentDomHarness.js';
const {HeadManager}=await import(process.env.RAWNODE_TEST_HEAD_MODULE || '../../assets/HeadManager.js');
import {installLegacyGlobals} from '../../compat/v1/installLegacyGlobals.js';
import {signal,computed,effect} from '../../libs/reactivity.js';
test('modeled head nodes contain metadata content and release cleanly',()=>{
 const harness=createReactiveComponentDomHarness();
 harness.document.head=harness.createElement('head');harness.document.documentElement.appendChild(harness.document.head);
 try {const head=new HeadManager({document:harness.document});head.apply({description:'first',robots:'index,follow'},'page');const description=head.records.get('meta:description').node;assert.equal(description.getAttribute('content'),'first');head.apply({description:'next'},'page');assert.equal(description.getAttribute('content'),'next');head.release('page');assert.equal(head.records.size,0);}finally{harness.restore();}
});
test('compatibility global facade preserves canonical graph identities',()=>{
 const facade=installLegacyGlobals({});assert.equal(facade.signal,signal);assert.equal(facade.computed,computed);assert.equal(facade.effect,effect);
});
