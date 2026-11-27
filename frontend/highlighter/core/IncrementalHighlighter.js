'use strict';

import { normalizeNewlines } from './safe.js';

/** Editor-oriented incremental session. Uses line-state grammars when available and a safe full-tokenization fallback otherwise. */
export class IncrementalHighlighter {
  constructor(runtime, language, source = '', options = {}) {
    if (!runtime) throw new TypeError('IncrementalHighlighter requires a runtime.');
    this.runtime=runtime;this.language=language||'text';this.options={...options};this.source='';this.lines=[];this.lineTokens=[];this.states=[];this.version=0;this.setSource(source);
  }
  setSource(source){this.source=normalizeNewlines(source);this.lines=this.source.split('\n');this.retokenize(0);return this;}
  updateLine(index,value){const line=Math.max(0,Number(index)||0);while(this.lines.length<=line)this.lines.push('');this.lines[line]=String(value??'');this.source=this.lines.join('\n');this.retokenize(line);return this;}
  updateRange(startLine,endLine,replacement){const start=Math.max(0,Number(startLine)||0);const end=Math.max(start,Number(endLine)||start);const incoming=normalizeNewlines(replacement).split('\n');this.lines.splice(start,end-start+1,...incoming);this.source=this.lines.join('\n');this.retokenize(start);return this;}
  retokenize(startLine=0){const definition=this.runtime.registry.get(this.language);if(typeof definition?.tokenizeLine!=='function'){const result=this.runtime.tokenizeDetailed(this.source,this.language,this.options);this.lineTokens=splitTokensByLine(result.tokens);this.states=[];this.version++;return;}
    let state=startLine>0?this.states[startLine-1]?.after:null;for(let index=startLine;index<this.lines.length;index++){const lineSource=this.lines[index]+(index<this.lines.length-1?'\n':'');const result=definition.tokenizeLine(lineSource,state,{line:index,language:definition.name});const tokens=Array.isArray(result)?result:result.tokens;const after=Array.isArray(result)?null:result.state;const previous=this.states[index];this.lineTokens[index]=tokens;this.states[index]={before:state,after};state=after;if(previous&&stable(previous.after)===stable(after)&&index>startLine)break;}this.lineTokens.length=this.lines.length;this.states.length=this.lines.length;this.version++;}
  tokens(){return Object.freeze(this.lineTokens.flat());}
  highlight(options={}){return this.runtime.renderer.render(this.tokens(),{...this.options,...options});}
  snapshot(){return Object.freeze({language:this.language,version:this.version,lines:this.lines.length,incremental:typeof this.runtime.registry.get(this.language)?.tokenizeLine==='function'});}
}
function splitTokensByLine(tokens){const lines=[[]];for(const token of tokens||[]){const parts=String(token.value).split('\n');for(let index=0;index<parts.length;index++){if(parts[index])lines[lines.length-1].push({...token,value:parts[index]});if(index<parts.length-1){lines[lines.length-1].push({type:token.type,value:'\n'});lines.push([]);}}}return lines;}
function stable(value){try{return JSON.stringify(value);}catch{return String(value);}}
export default IncrementalHighlighter;
