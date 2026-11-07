const el=(tag,{className,text,attrs}={})=>{const node=document.createElement(tag);if(className)node.className=className;if(text!==undefined)node.textContent=text;for(const[k,v]of Object.entries(attrs??{}))node.setAttribute(k,v);return node;};
const iconLabel=(label)=>el('span',{className:'rn-editor-studio__button-label',text:label});

const BaseElement = typeof HTMLElement === 'function' ? HTMLElement : class {};

export class RawEditorStudioElement extends BaseElement{
 #built=false;#abort=new AbortController();
 connectedCallback(){if(this.#abort.signal.aborted)this.#abort=new AbortController();if(this.#built){this.#bindEvents();return;}this.#built=true;this.classList.add('rn-editor-studio');this.#render();}
 disconnectedCallback(){this.#abort.abort();}
 get editorElement(){return this.querySelector('raw-editor,[data-editor-canvas]');}
 setStatus(status,message=status){this.dataset.status=status;this.querySelector('[data-studio-status]')?.replaceChildren(document.createTextNode(message));}
 setTitle(title){const input=this.querySelector('[data-document-title]');if(input&&input.value!==title)input.value=title??'';}
 setDefinition(manifest){this.dataset.definition=manifest?.id||'';const target=this.querySelector('[data-studio-definition-badge]');if(target)target.textContent=manifest?`${manifest.title||manifest.id} · ${manifest.mode} · v${manifest.version}`:'';}
 togglePanel(panel,force){const element=this.querySelector(`[data-studio-panel="${CSS.escape(panel)}"]`);if(!element)return false;const visible=force??element.hidden;element.hidden=!visible;this.dispatchEvent(new CustomEvent('editor-studio:panel',{detail:{panel,visible},bubbles:true}));return visible;}
 #button(command,label,{pressed=false,title=label}={}){const button=el('button',{className:'rn-editor-studio__button',attrs:{type:'button','data-command':command,title,'aria-label':title}});if(pressed)button.setAttribute('aria-pressed','false');button.append(iconLabel(label));return button;}
 #render(){
  const skip=el('a',{className:'rn-editor-studio__skip',text:'Skip to editor',attrs:{href:'#rawnode-editor-canvas'}});
  const header=el('header',{className:'rn-editor-studio__header'});const brand=el('div',{className:'rn-editor-studio__brand'});brand.append(el('span',{className:'rn-editor-studio__logo',text:'RG',attrs:{'aria-hidden':'true'}}),el('strong',{text:'RawGo Studio'}),el('small',{attrs:{'data-studio-definition-badge':''}}));
  const title=el('input',{className:'rn-editor-studio__title',attrs:{type:'text','data-document-title':'','aria-label':'Document title',placeholder:'Untitled'}});
  const actions=el('div',{className:'rn-editor-studio__header-actions'});actions.append(this.#button('document.preview','Preview'),this.#button('document.save','Save'),this.#button('document.publish','Publish'));
  header.append(brand,title,actions);
  const toolbar=el('nav',{className:'rn-editor-studio__toolbar',attrs:{'aria-label':'Editor toolbar'}});toolbar.append(this.#button('history.undo','Undo'),this.#button('history.redo','Redo'),this.#button('mark.bold','Bold',{pressed:true}),this.#button('mark.italic','Italic',{pressed:true}),this.#button('block.link','Link'),this.#button('studio.insert','Add block'),this.#button('studio.palette','Commands'),this.#button('studio.toggleInspector','Inspector',{pressed:true}));
  const workspace=el('div',{className:'rn-editor-studio__workspace'});
  const left=el('aside',{className:'rn-editor-studio__sidebar rn-editor-studio__sidebar--left',attrs:{'data-studio-panel':'left','aria-label':'Document tools'}});left.append(this.#panel('Insert','studio-inserter'),this.#panel('Outline','studio-outline'));
  const main=el('main',{className:'rn-editor-studio__canvas',attrs:{id:'rawnode-editor-canvas'}});const paper=el('section',{className:'rn-editor-studio__paper',attrs:{'aria-label':'Document canvas'}});let editor=this.querySelector(':scope > raw-editor');if(!editor){editor=el('raw-editor',{attrs:{'data-editor-canvas':'','aria-label':'Document editor'}});}paper.append(editor);main.append(paper);
  const right=el('aside',{className:'rn-editor-studio__sidebar rn-editor-studio__sidebar--right',attrs:{'data-studio-panel':'inspector','aria-label':'Inspector'}});right.append(this.#panel('Block','studio-block-inspector'),this.#panel('Definition','studio-definition'),this.#panel('Comments','studio-comments'),this.#panel('History','studio-history'),this.#panel('Workflow','studio-workflow'),this.#panel('Presence','studio-presence'),this.#panel('Preview','studio-preview'));
  workspace.append(left,main,right);
  const status=el('footer',{className:'rn-editor-studio__statusbar'});status.append(el('span',{text:'Ready',attrs:{'data-studio-status':'','role':'status','aria-live':'polite'}}),el('span',{attrs:{'data-studio-presence':'','aria-label':'Collaborators'}}),el('span',{text:'Protocol v3'}));
  this.replaceChildren(skip,header,toolbar,workspace,status);
  this.#bindEvents();
 }
 #bindEvents(){
  const title=this.querySelector('[data-document-title]');
  this.addEventListener('click',(event)=>{const button=event.target.closest('[data-command]');if(button)this.dispatchEvent(new CustomEvent('editor-studio:command',{detail:{id:button.dataset.command,source:button},bubbles:true}));},{signal:this.#abort.signal});
  title?.addEventListener('change',()=>this.dispatchEvent(new CustomEvent('editor-studio:title',{detail:{title:title.value},bubbles:true})),{signal:this.#abort.signal});
 }
 #panel(title,slotName){const section=el('section',{className:'rn-editor-studio__panel'});section.append(el('h2',{className:'rn-editor-studio__panel-title',text:title}));const slot=el('div',{className:'rn-editor-studio__panel-content',attrs:{'data-studio-slot':slotName}});section.append(slot);return section;}
}
export function defineRawEditorStudio(tagName='raw-editor-studio'){if(!customElements.get(tagName))customElements.define(tagName,RawEditorStudioElement);return customElements.get(tagName);}
