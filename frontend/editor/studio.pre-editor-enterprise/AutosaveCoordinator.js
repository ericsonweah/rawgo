export class AutosaveCoordinator{
 #timer=null;#generation=0;#inflight=null;
 constructor({save,delay=1500,onStatus=()=>{},retry={attempts:3,baseDelay:500}}={}){if(typeof save!=='function')throw new TypeError('AutosaveCoordinator requires save().');this.save=save;this.delay=delay;this.onStatus=onStatus;this.retry=retry;}
 schedule(value){clearTimeout(this.#timer);const generation=++this.#generation;this.onStatus('dirty');this.#timer=setTimeout(()=>this.flush(value,generation),this.delay);}
 async flush(value,generation=this.#generation){clearTimeout(this.#timer);if(generation!==this.#generation)return null;if(this.#inflight)await this.#inflight.catch(()=>{});this.#inflight=this.#attempt(value,generation);try{return await this.#inflight;}finally{this.#inflight=null;}}
 async #attempt(value,generation){let error;for(let attempt=0;attempt<this.retry.attempts;attempt++){if(generation!==this.#generation)return null;try{this.onStatus('saving');const result=await this.save(value);this.onStatus('saved');return result;}catch(cause){error=cause;this.onStatus('retrying');if(attempt+1<this.retry.attempts)await new Promise((resolve)=>setTimeout(resolve,this.retry.baseDelay*2**attempt));}}this.onStatus('error');throw error;}
 destroy(){clearTimeout(this.#timer);this.#generation++;}
}
