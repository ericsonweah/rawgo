import {signal,computed,effect,effectScope,nextTick} from '@rawnode/reactive/reactivity';
const scope=effectScope();const count=signal(1);
scope.run(()=>{const double=computed(()=>count()*2);effect(()=>console.log({count:count(),double:double()}));});
await nextTick();count.set(3);await nextTick();scope.stop();
