const TEXT_TYPES=new Set(['text/plain','text/markdown']);
export class ClipboardPipeline{
 constructor({parseHTML=null,parseText=null,serializeHTML=null,serializeText=null,maxBytes=2_000_000}={}){this.parseHTML=parseHTML;this.parseText=parseText;this.serializeHTML=serializeHTML;this.serializeText=serializeText;this.maxBytes=maxBytes;}
 async read(event,context={}){const data=event.clipboardData;if(!data)return null;const html=data.getData('text/html');const text=data.getData('text/plain');if(new Blob([html||text]).size>this.maxBytes)throw new RangeError('Clipboard payload exceeds editor limit.');if(html&&this.parseHTML)return this.parseHTML(html,context);if(this.parseText)return this.parseText(text,context);return{text};}
 async write(event,selection,context={}){const data=event.clipboardData;if(!data)return false;const text=await this.serializeText?.(selection,context)??String(selection?.text??'');const html=await this.serializeHTML?.(selection,context);data.setData('text/plain',text);if(html)data.setData('text/html',html);event.preventDefault();return true;}
}
