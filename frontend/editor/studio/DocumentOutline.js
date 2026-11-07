const heading=(block)=>block.type==='heading';
function collect(blocks,out=[]){for(const block of blocks??[]){if(heading(block))out.push({id:block.id,level:block.attrs?.level??2,text:block.text?.trim()||'Untitled heading'});if(block.children)collect(block.children,out);}return out;}
export class DocumentOutline{
 constructor({editor,onSelect=null}={}){this.editor=editor;this.onSelect=onSelect;this.abort=new AbortController();}
 mount(root){this.root=root;this.render();this.editor?.addEventListener?.('change',()=>this.render(),{signal:this.abort.signal});return()=>this.destroy();}
 render(){const documentValue=this.editor?.getDocument?.()??this.editor?.value??{};const rows=collect(documentValue.blocks);this.root.replaceChildren();if(!rows.length){const empty=document.createElement('p');empty.className='rn-editor-panel-empty';empty.textContent='Add headings to build an outline.';this.root.append(empty);return;}const nav=document.createElement('nav');nav.setAttribute('aria-label','Document outline');for(const row of rows){const button=document.createElement('button');button.type='button';button.className='rn-editor-outline-item';button.style.setProperty('--outline-depth',String(Math.max(0,row.level-1)));button.textContent=row.text;button.addEventListener('click',()=>{this.editor?.focusBlock?.(row.id);this.onSelect?.(row);});nav.append(button);}this.root.append(nav);}
 destroy(){this.abort.abort();}
}
