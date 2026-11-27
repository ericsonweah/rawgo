import { EventHub } from './EventHub.js';

const protocolEnvelope=(type,payload,{requestId,documentId}={})=>({protocol:'rawnode.editor',version:3,type,payload,requestId:requestId??crypto.randomUUID(),documentId:documentId??null,timestamp:Date.now()});
export class EditorRealtimeClientError extends Error{constructor(message,code='ERR_EDITOR_CLIENT',details={}){super(message);this.name='EditorRealtimeClientError';this.code=code;this.details=details;}}

export class EditorRealtimeClient{
 #transport;#events=new EventHub();#off=[];#queue=[];#draining=false;#destroyed=false;#rejoin=false;
 constructor({transport,documentId,clientId=crypto.randomUUID(),user=null,initialVersion=0,maxPending=256,applyRemote=null,applySnapshot=null,rebase=null,offlineQueue=null}={}){
  if(!transport)throw new TypeError('EditorRealtimeClient requires a transport.');if(!documentId)throw new TypeError('documentId is required.');
  this.#transport=transport;this.documentId=documentId;this.clientId=clientId;this.user=user;this.serverVersion=initialVersion;this.maxPending=maxPending;this.applyRemote=applyRemote;this.applySnapshot=applySnapshot;this.rebase=rebase;this.offlineQueue=offlineQueue;this.status='idle';this.#bind();
 }
 get connected(){return this.#transport.connected;}get pending(){return this.#queue.length+(this.#draining?1:0);}
 on(event,listener){return this.#events.on(event,listener);}
 #bind(){
  const bind=(event,handler)=>this.#off.push(this.#transport.on(event,handler));
  bind('editor:transaction',(value)=>this.#remoteTransaction(value));bind('editor:presence',(value)=>this.#events.emit('presence',value));bind('editor:comment',(value)=>this.#events.emit('comment',value));
  bind('disconnected',(reason)=>{this.status='offline';this.#rejoin=true;this.#events.emit('status',{status:this.status,reason});});
  bind('connected',()=>{if(this.#rejoin)this.join().catch((error)=>this.#events.emit('error',error));});bind('error',(error)=>this.#events.emit('error',error));bind('backpressure',(value)=>this.#events.emit('backpressure',value));
 }
 async connect({presence={}}={}){if(this.#destroyed)throw new EditorRealtimeClientError('Client is destroyed.');this.status='connecting';this.#events.emit('status',{status:this.status});await this.#transport.connect();return this.join({presence});}
 async join({presence={}}={}){
  const reply=await this.#transport.request('editor:join',protocolEnvelope('editor:join',{documentId:this.documentId,presence,version:this.serverVersion},{documentId:this.documentId}));const envelope=reply?.payload?.protocol?reply.payload:reply;
  const data=envelope?.payload??envelope;if(data?.document){this.serverVersion=data.serverVersion??data.document.version??this.serverVersion;await this.applySnapshot?.(data.document);}
  this.status='online';this.#rejoin=false;this.#events.emit('status',{status:this.status});this.#events.emit('joined',data);await this.#restoreOffline();this.#drain();return data;
 }
 submit(transaction){
  if(this.#destroyed)return Promise.reject(new EditorRealtimeClientError('Client is destroyed.'));if(this.pending>=this.maxPending)return Promise.reject(new EditorRealtimeClientError('Editor transaction queue is full.','ERR_EDITOR_BACKPRESSURE',{maxPending:this.maxPending}));
  return new Promise((resolve,reject)=>{this.#queue.push({transaction:{...transaction,clientId:this.clientId,baseVersion:transaction.baseVersion??this.serverVersion},resolve,reject});if(!this.connected||this.status!=='online')this.offlineQueue?.put?.(transaction).catch?.((error)=>this.#events.emit('error',error));this.#events.emit('pending',{count:this.pending});this.#drain();});
 }
 async #drain(){if(this.#draining||this.status!=='online'||!this.connected)return;this.#draining=true;try{while(this.#queue.length&&this.status==='online'&&this.connected){const item=this.#queue.shift();try{const reply=await this.#transport.request('editor:transact',protocolEnvelope('editor:transact',{transaction:item.transaction},{documentId:this.documentId}));const data=reply?.payload??reply;this.serverVersion=data?.documentVersion??data?.version??this.serverVersion+1;await this.offlineQueue?.delete?.(item.transaction.id);item.resolve(data);this.#events.emit('ack',data);}catch(error){if(!this.connected||error?.code==='ERR_EDITOR_ACK_TIMEOUT'){this.#queue.unshift(item);this.status='offline';break;}item.reject(error);this.#events.emit('rejected',{transaction:item.transaction,error});}}}finally{this.#draining=false;this.#events.emit('pending',{count:this.pending});}}
 async #remoteTransaction(envelope){const data=envelope?.payload??envelope;const transaction=data?.transaction;if(!transaction)return;if(transaction.clientId===this.clientId){this.serverVersion=data.documentVersion??this.serverVersion;return;}let remote=transaction;if(this.#queue.length&&this.rebase)remote=await this.rebase(remote,this.#queue.map((x)=>x.transaction));await this.applyRemote?.(remote);this.serverVersion=data.documentVersion??this.serverVersion+1;this.#events.emit('transaction',remote);}
 async sync(){const reply=await this.#transport.request('editor:sync',protocolEnvelope('editor:sync',{version:this.serverVersion},{documentId:this.documentId}));const data=reply?.payload??reply;for(const tx of data?.transactions??[])await this.#remoteTransaction({payload:{transaction:tx,documentVersion:tx.version}});return data;}
 updatePresence(state){if(this.status!=='online')return;return this.#transport.send('editor:presence',protocolEnvelope('editor:presence',{state},{documentId:this.documentId}));}
 async comment(action,input={}){return this.#transport.request('editor:comment',protocolEnvelope('editor:comment',{action,...input},{documentId:this.documentId}));}
 async #restoreOffline(){const rows=await this.offlineQueue?.list?.(this.documentId);if(!Array.isArray(rows))return;for(const transaction of rows)if(!this.#queue.some((x)=>x.transaction.id===transaction.id))this.#queue.push({transaction,resolve:()=>{},reject:(e)=>this.#events.emit('error',e)});}
 async disconnect(){if(this.status==='online')await this.#transport.request('editor:leave',protocolEnvelope('editor:leave',{documentId:this.documentId},{documentId:this.documentId})).catch(()=>{});await this.#transport.disconnect();this.status='closed';}
 async destroy(){if(this.#destroyed)return;this.#destroyed=true;await this.disconnect().catch(()=>{});for(const off of this.#off.splice(0))off?.();this.#transport.destroy?.();for(const item of this.#queue.splice(0))item.reject(new EditorRealtimeClientError('Client was destroyed.'));this.#events.clear();}
}
