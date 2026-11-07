import { EventHub } from './EventHub.js';
import { EditorTransportError } from './RawSocketTransport.js';

/**
 * Explicit legacy adapter. This is the only enterprise Editor file permitted
 * to construct a native WebSocket. New applications must inject RawSocketTransport.
 */
export class NativeWebSocketCompatibilityAdapter{
 #url;#protocols;#socket=null;#events=new EventHub();#pending=new Map();#counter=0;
 constructor(url,{protocols,ackTimeout=10_000,WebSocketImpl=globalThis.WebSocket}={}){if(!WebSocketImpl)throw new EditorTransportError('WebSocket is unavailable.');this.#url=url;this.#protocols=protocols;this.WebSocketImpl=WebSocketImpl;this.ackTimeout=ackTimeout;}
 get connected(){return this.#socket?.readyState===this.WebSocketImpl.OPEN;}
 on(event,listener){return this.#events.on(event,listener);}
 async connect(){if(this.connected)return this;if(this.#socket)await this.disconnect();return new Promise((resolve,reject)=>{const socket=new this.WebSocketImpl(this.#url,this.#protocols);this.#socket=socket;socket.addEventListener('open',()=>{this.#events.emit('connected');resolve(this);},{once:true});socket.addEventListener('error',(event)=>{this.#events.emit('error',event);reject(new EditorTransportError('Legacy WebSocket connection failed.'));},{once:true});socket.addEventListener('close',(event)=>{this.#events.emit('disconnected',event);for(const pending of this.#pending.values())pending.reject(new EditorTransportError('Legacy WebSocket closed.'));this.#pending.clear();});socket.addEventListener('message',(event)=>this.#message(event.data));});}
 async disconnect(reason='editor-client-disconnect'){this.#socket?.close(1000,reason);this.#socket=null;}
 request(event,payload,{timeout=this.ackTimeout}={}){if(!this.connected)throw new EditorTransportError('Legacy WebSocket is not connected.');const requestId=`legacy-${Date.now()}-${++this.#counter}`;return new Promise((resolve,reject)=>{const timer=setTimeout(()=>{this.#pending.delete(requestId);reject(new EditorTransportError(`ACK timed out for "${event}".`,'ERR_EDITOR_ACK_TIMEOUT'));},timeout);this.#pending.set(requestId,{resolve:(v)=>{clearTimeout(timer);resolve(v);},reject:(e)=>{clearTimeout(timer);reject(e);}});this.#socket.send(JSON.stringify({event,payload,requestId,ack:true}));});}
 send(event,payload){if(!this.connected)throw new EditorTransportError('Legacy WebSocket is not connected.');this.#socket.send(JSON.stringify({event,payload}));}
 destroy(){this.disconnect();this.#events.clear();}
 #message(raw){let message;try{message=JSON.parse(raw);}catch{return;}if(message.requestId&&this.#pending.has(message.requestId)){const pending=this.#pending.get(message.requestId);this.#pending.delete(message.requestId);if(message.ok===false)pending.reject(new EditorTransportError(message.error?.message??'Legacy request failed.',message.error?.code));else pending.resolve(message.payload??message);return;}this.#events.emit(message.event??message.type,message.payload??message);}
}
