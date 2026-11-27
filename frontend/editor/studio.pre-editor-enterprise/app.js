import { EditorRealtimeClient, RawSocketTransport } from '../enterprise/index.js';

function resolveSocketClient(explicit){if(explicit)return explicit;return globalThis.RawNode?.ws?.client??globalThis.rawnode?.ws?.client??globalThis.RawSocketClient?.default??null;}
export async function createEditorStudioRuntime({root,documentId,socketClient=null,editor=null,offlineQueue=null,realtime=true}={}){
 const editorElement=editor??root?.editorElement??root?.querySelector?.('raw-editor');if(!editorElement)throw new Error('RawNode Editor element was not found.');
 let realtimeClient=null;if(realtime){const socket=resolveSocketClient(socketClient);if(socket){const transport=new RawSocketTransport(socket);realtimeClient=new EditorRealtimeClient({transport,documentId,offlineQueue,applySnapshot:(document)=>editorElement.setDocument?.(document),applyRemote:(transaction)=>editorElement.applyTransaction?.(transaction),rebase:(remote,pending)=>editorElement.rebaseRemote?.(remote,pending)});}}
 return{editor:editorElement,realtime:realtimeClient,onSave:async(document)=>{const result=await editorElement.save?.(document);return result??document;}};
}
