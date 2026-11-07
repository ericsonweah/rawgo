export class EventHub{
 #listeners=new Map();
 on(event,listener){if(typeof listener!=='function')throw new TypeError('listener must be a function.');const set=this.#listeners.get(event)??new Set();set.add(listener);this.#listeners.set(event,set);return()=>this.off(event,listener);}
 once(event,listener){const off=this.on(event,(...args)=>{off();listener(...args);});return off;}
 off(event,listener){const set=this.#listeners.get(event);set?.delete(listener);if(set?.size===0)this.#listeners.delete(event);}
 emit(event,...args){for(const listener of [...(this.#listeners.get(event)??[])]){try{listener(...args);}catch(error){queueMicrotask(()=>{throw error;});}}}
 clear(){this.#listeners.clear();}
}
