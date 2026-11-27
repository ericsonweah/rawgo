'use strict';
export class EditorWorkflowPanel {
  constructor(options = {}) { this.workflow = options.workflow || null; this.transition = options.transition || null; this.state = options.state || 'draft'; this.abort = new AbortController(); }
  mount(root, context = {}) { this.root = root; this.context = context; this.render(); return () => this.destroy(); }
  update(input = {}) { this.workflow = input.workflow || this.workflow; this.state = input.state || this.state; this.render(); }
  render(){ this.root.replaceChildren(); const status=document.createElement('p'); status.className='rn-editor-workflow-state'; status.textContent=`State: ${this.state}`; this.root.append(status); const targets=this.workflow?.transitions?.[this.state] || []; for(const target of targets){ const button=document.createElement('button'); button.type='button'; button.textContent=`Move to ${String(target).replaceAll('_',' ')}`; button.addEventListener('click',async()=>{ const reason=globalThis.prompt?.(`Reason for transition to ${target}`) || ''; if(this.workflow?.requireReason && !reason)return; button.disabled=true; try{await this.transition?.(target,{...this.context,reason});this.state=target;this.render();}finally{button.disabled=false;} },{signal:this.abort.signal}); this.root.append(button); } }
  destroy(){this.abort.abort();}
}
export default EditorWorkflowPanel;
