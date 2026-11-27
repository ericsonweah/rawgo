import test from 'node:test';
import assert from 'node:assert/strict';
import {signal,nextTick} from '../../libs/reactivity.js';
import {_installRouteSig,useParams,useQuery} from '../../router/router.js';
import {createHistory} from '../../router/history.js';

test('public route installation feeds reactive params and query',async()=>{
 const route=signal({params:{id:'one'},query:{q:'first'}});_installRouteSig(route);
 const params=useParams(),query=useQuery();await nextTick();assert.deepEqual(params(),{id:'one'});assert.deepEqual(query(),{q:'first'});
 route.set({params:{id:'two'},query:{q:'next'}});await nextTick();assert.deepEqual(params(),{id:'two'});assert.deepEqual(query(),{q:'next'});
 params.stop?.();query.stop?.();_installRouteSig(null);
});
test('history listener is removed by destroy',()=>{
 const old={window:globalThis.window,history:globalThis.history,location:globalThis.location};let active=0;
 globalThis.window={addEventListener(){active++;},removeEventListener(){active--;}};globalThis.history={pushState(){}};globalThis.location={pathname:'/',search:'',hash:''};
 try {const h=createHistory({onChange(){}});assert.equal(active,1);h.destroy();h.destroy();assert.equal(active,0);}finally{for(const[k,v]of Object.entries(old)){if(v===undefined)delete globalThis[k];else globalThis[k]=v;}}
});
