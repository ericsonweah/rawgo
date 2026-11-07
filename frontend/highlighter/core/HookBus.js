'use strict';

export class HighlighterHookBus {
  constructor(options = {}) {
    this.hooks = new Map();
    this.errorPolicy = options.errorPolicy || 'isolate';
    this.maxDepth = Math.max(1, Number(options.maxDepth) || 32);
    this.depth = 0;
    this.errors = 0;
  }
  on(name, listener, options = {}) {
    if (typeof listener !== 'function') throw new TypeError('Highlighter hook listener must be a function.');
    const key = String(name); const list = this.hooks.get(key) || [];
    const entry = { listener, priority: Number(options.priority) || 0, once: options.once === true };
    list.push(entry); list.sort((a,b)=>b.priority-a.priority); this.hooks.set(key,list);
    return () => this.off(key, listener);
  }
  off(name, listener) { const key=String(name);const list=this.hooks.get(key);if(!list)return false;const next=list.filter((entry)=>entry.listener!==listener);if(next.length)this.hooks.set(key,next);else this.hooks.delete(key);return next.length!==list.length; }
  emit(name, payload) {
    if (this.depth >= this.maxDepth) throw Object.assign(new Error('Highlighter hook recursion limit exceeded.'), { code: 'HIGHLIGHTER_HOOK_DEPTH' });
    const list = [...(this.hooks.get(String(name)) || []), ...(this.hooks.get('*') || [])];
    this.depth++;
    try { for (const entry of list) { try { const result=entry.listener(payload,name); if(result&&typeof result.then==='function')throw new TypeError('Async hook returned from synchronous highlighter path.'); } catch(error){this.errors++;if(this.errorPolicy==='propagate')throw error;} if(entry.once)this.off(name,entry.listener); } }
    finally { this.depth--; }
  }
  async emitAsync(name, payload) { const list=[...(this.hooks.get(String(name))||[]),...(this.hooks.get('*')||[])];for(const entry of list){try{await entry.listener(payload,name);}catch(error){this.errors++;if(this.errorPolicy==='propagate')throw error;}if(entry.once)this.off(name,entry.listener);} }
  snapshot(){return Object.freeze({events:this.hooks.size,listeners:[...this.hooks.values()].reduce((n,list)=>n+list.length,0),errorPolicy:this.errorPolicy,errors:this.errors});}
  clear(){this.hooks.clear();}
}
export default HighlighterHookBus;
