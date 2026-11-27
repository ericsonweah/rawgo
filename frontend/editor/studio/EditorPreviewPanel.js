'use strict';
export class EditorPreviewPanel {
  constructor(options = {}) { this.renderPreview = options.render || null; this.abort = new AbortController(); }
  mount(root, context = {}) { this.root=root; this.context=context; const button=document.createElement('button');button.type='button';button.textContent='Refresh preview';this.frame=document.createElement('iframe');this.frame.setAttribute('sandbox','');this.frame.title='Document preview';button.addEventListener('click',()=>this.refresh(),{signal:this.abort.signal});root.replaceChildren(button,this.frame);void this.refresh();return()=>this.destroy(); }
  async refresh(){ if(!this.renderPreview)return; const value=await this.renderPreview(this.context); this.frame.srcdoc=String(value?.formats?.page || value?.formats?.html || value?.html || value || ''); }
  destroy(){this.abort.abort();}
}
export default EditorPreviewPanel;
