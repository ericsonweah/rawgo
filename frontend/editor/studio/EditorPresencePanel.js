'use strict';
export class EditorPresencePanel {
  constructor(options = {}) { this.client = options.client || null; this.members = []; this.abort = new AbortController(); }
  mount(root) { this.root = root; this.render(); this.off = this.client?.on?.('presence', (value) => { this.members = value?.members || (value?.member ? [value.member] : []); this.render(); }); return () => this.destroy(); }
  render(){ this.root.replaceChildren(); if (!this.members.length) return this.root.append(empty('No other collaborators online.')); const list=document.createElement('ul'); list.className='rn-editor-presence'; for(const member of this.members){ const row=document.createElement('li'); const label=document.createElement('span'); label.textContent=String(member.name || member.actorId || member.id || 'Collaborator'); const state=document.createElement('small'); state.textContent=member.status || 'online'; row.append(label,state); list.append(row); } this.root.append(list); }
  destroy(){ this.abort.abort(); this.off?.(); }
}
function empty(text){const value=document.createElement('p');value.className='rn-editor-panel-empty';value.textContent=text;return value;}
export default EditorPresencePanel;
