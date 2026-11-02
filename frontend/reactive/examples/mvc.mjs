import {RadixRouter} from '@rawnode/reactive/mvc';
const routes=new RadixRouter();
routes.add('GET','/items/:id',({params})=>params.id,{name:'items.show'});
console.log(routes.url('items.show',{id:'42'}));
