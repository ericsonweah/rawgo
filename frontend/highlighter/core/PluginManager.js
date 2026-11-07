'use strict';

export class HighlighterPluginManager {
  constructor(runtime, options = {}) { this.runtime=runtime;this.plugins=new Map();this.frozen=false;this.duplicatePolicy=options.duplicatePolicy||'reject'; }
  use(plugin, options = {}) {
    if(this.frozen)throw Object.assign(new Error('Highlighter plugin registry is frozen.'),{code:'HIGHLIGHTER_PLUGIN_REGISTRY_FROZEN'});
    const definition=normalize(plugin);const duplicate=options.duplicate||this.duplicatePolicy;
    if(this.plugins.has(definition.name)){if(duplicate==='ignore')return this.plugins.get(definition.name);if(duplicate!=='replace')throw Object.assign(new Error(`Highlighter plugin '${definition.name}' already exists.`),{code:'HIGHLIGHTER_PLUGIN_DUPLICATE'});this.remove(definition.name);}
    const cleanup=definition.setup?.(this.runtime,{hooks:this.runtime.hooks,registry:this.runtime.registry,metrics:this.runtime.metrics})||null;
    const record=Object.freeze({...definition,cleanup:typeof cleanup==='function'?cleanup:null});this.plugins.set(definition.name,record);return record;
  }
  remove(name){const record=this.plugins.get(String(name));if(!record)return false;try{record.cleanup?.();record.dispose?.(this.runtime);}finally{this.plugins.delete(String(name));}return true;}
  freeze(){this.frozen=true;return this;}
  close(){for(const name of [...this.plugins.keys()].reverse())this.remove(name);}
  snapshot(){return Object.freeze({frozen:this.frozen,plugins:Object.freeze([...this.plugins.values()].map((item)=>Object.freeze({name:item.name,version:item.version,owner:item.owner})))});}
}
function normalize(plugin){if(typeof plugin==='function')return{name:plugin.name||'anonymous-plugin',version:'1.0.0',owner:'application',setup:plugin};if(!plugin||typeof plugin!=='object'||!plugin.name)throw new TypeError('Highlighter plugin requires a stable name.');return{name:String(plugin.name),version:String(plugin.version||'1.0.0'),owner:String(plugin.owner||'application'),setup:plugin.setup,dispose:plugin.dispose};}
export default HighlighterPluginManager;
