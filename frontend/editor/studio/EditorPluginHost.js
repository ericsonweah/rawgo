export class EditorPluginHost{
 #plugins=[];#cleanups=[];
 constructor({capabilities=new Set(),policy=async()=>true}={}){this.capabilities=capabilities;this.policy=policy;}
 async install(plugin,context={}){if(!plugin||typeof plugin.name!=='string')throw new TypeError('Studio plugin requires a name.');for(const capability of plugin.requires??[])if(!this.capabilities.has(capability))throw new Error(`Studio plugin "${plugin.name}" requires capability "${capability}".`);if(!await this.policy('plugin.install',plugin,context))throw new Error(`Studio plugin "${plugin.name}" is not permitted.`);const cleanup=await plugin.mount?.(Object.freeze({...context,capabilities:this.capabilities}));this.#plugins.push(plugin);if(typeof cleanup==='function')this.#cleanups.push(cleanup);return plugin;}
 async destroy(){for(const cleanup of this.#cleanups.splice(0).reverse())await cleanup();for(const plugin of this.#plugins.splice(0).reverse())await plugin.teardown?.();}
}
