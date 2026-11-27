export class StudioPanelRegistry{
 #panels=new Map();#cleanups=[];
 register(panel){if(!panel||typeof panel.id!=='string'||!panel.id)throw new TypeError('Panel id is required.');if(typeof panel.mount!=='function')throw new TypeError(`Panel "${panel.id}" requires mount().`);if(this.#panels.has(panel.id))throw new Error(`Studio panel "${panel.id}" is already registered.`);this.#panels.set(panel.id,Object.freeze({side:'right',order:100,...panel}));return()=>this.#panels.delete(panel.id);}
 list(side=null){return[...this.#panels.values()].filter((x)=>!side||x.side===side).sort((a,b)=>a.order-b.order||a.id.localeCompare(b.id));}
 mount(root,context){for(const panel of this.list()){const slot=root.querySelector(`[data-studio-slot="${CSS.escape(panel.slot??panel.id)}"]`);if(!slot)continue;const cleanup=panel.mount(slot,context);if(typeof cleanup==='function')this.#cleanups.push(cleanup);}}
 destroy(){for(const cleanup of this.#cleanups.splice(0))cleanup();this.#panels.clear();}
}
