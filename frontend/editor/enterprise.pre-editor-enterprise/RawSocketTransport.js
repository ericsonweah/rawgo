import { EventHub } from './EventHub.js';

export class EditorTransportError extends Error{constructor(message,code='ERR_EDITOR_TRANSPORT',details={}){super(message);this.name='EditorTransportError';this.code=code;this.details=details;}}

/**
 * Thin adapter over the existing RawSocketClient. It owns no WebSocket and
 * delegates reconnects, ACKs, framing, authentication and backpressure to the
 * canonical client.
 */
export class RawSocketTransport{
 #socket;#events=new EventHub();#unsubscribers=[];#connected=false;
 constructor(socket,{ackTimeout=10_000}={}){if(!socket)throw new TypeError('RawSocketTransport requires a RawSocketClient instance.');this.#socket=socket;this.ackTimeout=ackTimeout;this.#bridge();}
 get socket(){return this.#socket;}get connected(){return this.#connected||Boolean(this.#socket.connected??this.#socket.isConnected?.());}
 #bridge(){
  const bind=(source,target=source)=>{if(typeof this.#socket.on!=='function')return;const handler=(payload)=>{if(target==='connected')this.#connected=true;if(target==='disconnected')this.#connected=false;this.#events.emit(target,payload);};const result=this.#socket.on(source,handler);this.#unsubscribers.push(typeof result==='function'?result:()=>this.#socket.off?.(source,handler));};
  for(const [source,target]of[['connect','connected'],['connected','connected'],['open','connected'],['disconnect','disconnected'],['disconnected','disconnected'],['close','disconnected'],['error','error'],['reconnecting','reconnecting'],['backpressure','backpressure'],['editor:transaction','editor:transaction'],['editor:presence','editor:presence'],['editor:comment','editor:comment'],['editor:sync:delta','editor:sync:delta']])bind(source,target);
 }
 on(event,listener){return this.#events.on(event,listener);}
 async connect(){if(this.connected)return this;if(typeof this.#socket.connect==='function')await this.#socket.connect();else if(typeof this.#socket.open==='function')await this.#socket.open();this.#connected=true;return this;}
 async disconnect(reason='editor-client-disconnect'){if(typeof this.#socket.disconnect==='function')await this.#socket.disconnect(reason);else if(typeof this.#socket.close==='function')await this.#socket.close(1000,reason);this.#connected=false;}
 async request(event,payload,{timeout=this.ackTimeout,signal}={}){
  if(signal?.aborted)throw signal.reason??new DOMException('Aborted','AbortError');
  if(typeof this.#socket.request==='function')return this.#withTimeout(this.#socket.request(event,payload,{timeout,signal}),timeout,event,signal);
  if(typeof this.#socket.emitWithAck==='function')return this.#withTimeout(this.#socket.emitWithAck(event,payload,{timeout,signal}),timeout,event,signal);
  if(typeof this.#socket.sendWithAck==='function')return this.#withTimeout(this.#socket.sendWithAck(event,payload,{timeout,signal}),timeout,event,signal);
  if(typeof this.#socket.emit!=='function'&&typeof this.#socket.send!=='function')throw new EditorTransportError('RawSocketClient has no ACK-capable request method.','ERR_EDITOR_TRANSPORT_API');
  return this.#withTimeout(new Promise((resolve,reject)=>{
   let settled=false;const ack=(value,error)=>{if(settled)return;settled=true;if(error)reject(error);else if(value?.ok===false)reject(new EditorTransportError(value.error?.message??value.message??'Editor request rejected.',value.error?.code??'ERR_EDITOR_ACK',value));else resolve(value);};
   try{const method=typeof this.#socket.emit==='function'?'emit':'send';const result=this.#socket[method](event,payload,ack,{ack:true,timeout});if(result&&typeof result.then==='function')result.then((value)=>{if(!settled){settled=true;resolve(value);}},reject);}catch(error){reject(error);}
  }),timeout,event,signal);
 }
 send(event,payload){if(typeof this.#socket.emit==='function')return this.#socket.emit(event,payload);if(typeof this.#socket.send==='function')return this.#socket.send(event,payload);throw new EditorTransportError('RawSocketClient cannot send events.');}
 destroy(){for(const off of this.#unsubscribers.splice(0))off?.();this.#events.clear();}
 #withTimeout(promise,timeout,event,signal){return new Promise((resolve,reject)=>{let done=false;const finish=(fn,value)=>{if(done)return;done=true;clearTimeout(timer);signal?.removeEventListener?.('abort',onAbort);fn(value);};const onAbort=()=>finish(reject,signal.reason??new DOMException('Aborted','AbortError'));const timer=setTimeout(()=>finish(reject,new EditorTransportError(`ACK timed out for "${event}".`,'ERR_EDITOR_ACK_TIMEOUT',{event,timeout})),timeout);timer.unref?.();signal?.addEventListener?.('abort',onAbort,{once:true});Promise.resolve(promise).then((v)=>finish(resolve,v),(e)=>finish(reject,e));});}
}
