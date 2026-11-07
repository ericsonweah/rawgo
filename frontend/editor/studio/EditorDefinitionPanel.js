'use strict';
export class EditorDefinitionPanel {
  constructor(options = {}) { this.manifest = options.manifest || null; }
  mount(root){ this.root=root; this.render(); return()=>{}; }
  update(manifest){this.manifest=manifest;this.render();}
  render(){this.root?.replaceChildren();if(!this.root)return;const manifest=this.manifest;if(!manifest){const p=document.createElement('p');p.className='rn-editor-panel-empty';p.textContent='Definition manifest unavailable.';this.root.append(p);return;}const dl=document.createElement('dl');for(const [key,value] of [['Definition',manifest.id],['Mode',manifest.mode],['Version',manifest.version],['Schema',manifest.documentSchemaVersion],['Fingerprint',manifest.fingerprint]]){const dt=document.createElement('dt');dt.textContent=key;const dd=document.createElement('dd');dd.textContent=String(value ?? '');dl.append(dt,dd);}this.root.append(dl);}
}
export default EditorDefinitionPanel;
