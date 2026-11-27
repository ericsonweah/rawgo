import {renderToString} from '@rawnode/reactive/ssr';
const result=await renderToString(({runtime})=>{runtime.signal(1,{name:'counter'});return '<main>RawNode Reactive SSR</main>';},{fullResult:true,profile:'production',assets:{document:null},buildId:'example'});
console.log(result.html);console.log(result.state);
