export class SlashCommandController{
 constructor({editor,registry,palette}={}){this.editor=editor;this.registry=registry;this.palette=palette;this.abort=new AbortController();}
 mount(){this.editor?.addEventListener?.('editor:slash-command',(event)=>this.palette.open(event.detail?.query??''),{signal:this.abort.signal});this.editor?.addEventListener?.('beforeinput',(event)=>{if(event.inputType==='insertText'&&event.data==='/'&&this.editor?.isAtBlockStart?.())queueMicrotask(()=>this.palette.open('/'));},{signal:this.abort.signal});return()=>this.destroy();}
 destroy(){this.abort.abort();}
}
