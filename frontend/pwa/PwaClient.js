/** Browser-only entry point, safe to import without a DOM. No implicit registration. */
const MAGIC='rawnode-pwa-v1';
function fault(code) {return Object.assign(new Error(code),{code});}
const HEX=/^[0-9a-f]{64}$/;
function validateConfig(c) {
  if(!c || c.schemaVersion!==1 || !HEX.test(c.registrationId) || !HEX.test(c.generationId)
    || typeof c.applicationId!=='string' || typeof c.ownerId!=='string'
    || typeof c.scope!=='string' || !c.scope.startsWith('/') || !c.scope.endsWith('/')
    || typeof c.workerURL!=='string' || !c.workerURL.startsWith(c.scope)
    || !Number.isSafeInteger(c.requestTimeoutMs) || c.requestTimeoutMs<1 || c.requestTimeoutMs>60000
    || !Number.isSafeInteger(c.messageBytes) || c.messageBytes<256 || c.messageBytes>8192)throw fault('PWA_CLIENT_CONFIG');
  const origin=new URL(c.origin);if(origin.origin!==c.origin)throw fault('PWA_CLIENT_ORIGIN');
  const script=new URL(c.workerURL,c.origin),scope=new URL(c.scope,c.origin);
  if(script.origin!==c.origin || scope.origin!==c.origin || script.search || script.hash || scope.search || scope.hash
    || /(?:%|\\|\/\.|\/\/)/.test(c.workerURL) || /(?:%|\\|\/\.|\/\/)/.test(c.scope))throw fault('PWA_CLIENT_PATH');
  return Object.freeze({...c});
}

/** Application-owned registration, installation guidance, observations and scoped offboarding. */
export class PwaClient {
  #config;#env;#container;#registration=null;#pending=null;#listeners=[];#subscribers=new Set();
  #offboarding=false;#state='idle';#prompt=null;#installedEvent=false;#lastError=null;#closed=false;#requests=new Set();#watched=new WeakSet();
  constructor(config,{environment=globalThis,createScriptURL}={}) {
    this.#config=validateConfig(config);this.#env=environment;this.#container=environment.navigator?.serviceWorker;
    this.createScriptURL=createScriptURL;
  }
  get config(){return this.#config;}
  get registration(){return this.#registration;}
  #listen(target,name,handler) {
    if(!target?.addEventListener)return;
    target.addEventListener(name,handler);
    const remove=()=>{target.removeEventListener(name,handler);const i=this.#listeners.indexOf(remove);if(i>=0)this.#listeners.splice(i,1);};
    this.#listeners.push(remove);return remove;
  }
  #emit() {
    const snapshot=this.snapshot();for(const fn of this.#subscribers)try{const result=fn(snapshot);result?.catch?.(()=>{});}catch{}
  }
  #checkOpen(){if(this.#closed)throw fault('PWA_CLIENT_DISPOSED');}
  subscribe(listener) {
    this.#checkOpen();if(typeof listener!=='function')throw new TypeError('Listener must be a function');
    if(this.#subscribers.size>=64)throw fault('PWA_LISTENER_LIMIT');this.#subscribers.add(listener);
    return ()=>this.#subscribers.delete(listener);
  }
  snapshot() {
    const r=this.#registration;
    return Object.freeze({state:this.#state,applicationId:this.#config.applicationId,
      registrationPresent:Boolean(r),active:r?.active?.state??null,waiting:r?.waiting?.state??null,
      installing:r?.installing?.state??null,controlled:Boolean(r&&this.#container?.controller&&[r.active,r.waiting,r.installing].includes(this.#container.controller)),
      installation:Object.freeze({promptAvailable:Boolean(this.#prompt),installedEventObserved:this.#installedEvent,
        displayModeStandalone:Boolean(this.#env.matchMedia?.('(display-mode: standalone)').matches)}),lastError:this.#lastError});
  }
  async inspect() {
    this.#checkOpen();const c=this.#config;
    if(!this.#container || this.#env.isSecureContext!==true)return {supported:false,registrations:[],conflicts:[]};
    if(this.#env.location?.origin!==c.origin)throw fault('PWA_PAGE_ORIGIN');
    const registrations=await this.#container.getRegistrations();const expectedScope=c.origin+c.scope,expectedScript=c.origin+c.workerURL;
    const overlapping=registrations.filter(r=>expectedScope.startsWith(r.scope)||r.scope.startsWith(expectedScope));
    const conflicts=overlapping.filter(r=>r.scope!==expectedScope||![r.active,r.waiting,r.installing].some(Boolean)||[r.active,r.waiting,r.installing].some(w=>w&&w.scriptURL!==expectedScript));
    if(overlapping.length>1&&!conflicts.length)conflicts.push(...overlapping);
    return {supported:true,registrations:overlapping,conflicts};
  }
  #watchWorker(worker) {
    if(!worker||this.#watched.has(worker))return;this.#watched.add(worker);
    const remove=this.#listen(worker,'statechange',()=>{
      if(worker.state==='redundant'){remove?.();this.#watched.delete(worker);}
      this.#emit();
    });
  }
  #watchRegistration(r) {
    for(const w of [r.installing,r.waiting,r.active])this.#watchWorker(w);
    this.#listen(r,'updatefound',()=>{this.#watchWorker(r.installing);this.#emit();});
  }
  start({confirmOwnership=false}={}) {
    this.#checkOpen();if(this.#offboarding)return Promise.reject(fault('PWA_CLIENT_BUSY'));if(confirmOwnership!==true)return Promise.reject(fault('PWA_OWNERSHIP_CONFIRMATION_REQUIRED'));
    if(this.#pending)return this.#pending;if(this.#registration)return Promise.resolve(this.snapshot());
    this.#pending=this.#start().finally(()=>{this.#pending=null;});return this.#pending;
  }
  async #start() {
    this.#state='starting';this.#emit();
    try {
      const inspection=await this.inspect();this.#checkOpen();
      if(!inspection.supported){this.#state='unsupported';this.#emit();return this.snapshot();}
      if(inspection.conflicts.length)throw fault('PWA_REGISTRATION_CONFLICT');
      this.#listen(this.#env,'beforeinstallprompt',event=>{event.preventDefault();this.#prompt=event;this.#emit();});
      this.#listen(this.#env,'appinstalled',()=>{this.#prompt=null;this.#installedEvent=true;this.#emit();});
      this.#listen(this.#container,'controllerchange',()=>this.#emit());
      const raw=this.#config.origin+this.#config.workerURL;
      const script=this.createScriptURL?this.createScriptURL(raw):raw;
      if(String(script)!==raw)throw fault('PWA_TRUSTED_URL_MISMATCH');
      const r=await this.#container.register(script,{scope:this.#config.scope,type:'module',updateViaCache:'none'});
      this.#checkOpen();this.#registration=r;this.#watchRegistration(r);this.#state='registered';this.#lastError=null;this.#emit();return this.snapshot();
    }catch(e){for(const remove of this.#listeners.splice(0))remove();this.#state=this.#closed?'disposed':'error';this.#lastError=e.code??'PWA_REGISTRATION_FAILED';this.#emit();throw e;}
  }
  /** Must be invoked directly by an application user-action handler. */
  async promptInstall() {
    this.#checkOpen();const prompt=this.#prompt;if(!prompt)return {available:false,outcome:'unavailable'};
    this.#prompt=null;this.#emit();
    await prompt.prompt();const choice=await prompt.userChoice;return {available:true,outcome:choice.outcome};
  }
  async checkForUpdate() {
    this.#checkOpen();if(this.#offboarding)throw fault('PWA_CLIENT_BUSY');if(!this.#registration)throw fault('PWA_NOT_REGISTERED');
    const inspection=await this.inspect();this.#checkOpen();if(inspection.conflicts.length)throw fault('PWA_REGISTRATION_CONFLICT');
    if(this.#offboarding)throw fault('PWA_CLIENT_BUSY');
    await this.#registration.update();return this.snapshot();
  }
  requestStatus({target='active'}={}) {return this.#request('status',target);}
  #request(operation,target='active',confirm) {
    this.#checkOpen();const r=this.#registration;
    if(!r||!['active','waiting','installing'].includes(target)||!r[target])return Promise.reject(fault('PWA_TARGET_UNAVAILABLE'));
    if(this.#requests.size>=16)return Promise.reject(fault('PWA_MESSAGE_CONCURRENCY'));
    const worker=r[target];if(worker.scriptURL!==this.#config.origin+this.#config.workerURL)return Promise.reject(fault('PWA_REGISTRATION_CONFLICT'));
    const Channel=this.#env.MessageChannel??globalThis.MessageChannel;const channel=new Channel();
    const requestId=(this.#env.crypto??globalThis.crypto).randomUUID();
    const message={protocol:MAGIC,operation,applicationId:this.#config.applicationId,registrationId:this.#config.registrationId,generationId:this.#config.generationId,requestId};
    if(confirm!==undefined)message.confirm=confirm;
    return new Promise((resolve,reject)=>{
      let settled=false;let timer;
      const finish=(e,value)=>{if(settled)return;settled=true;clearTimeout(timer);channel.port1.close();channel.port2.close();this.#requests.delete(cancel);e?reject(e):resolve(value);};
      const cancel=()=>finish(fault('PWA_CLIENT_DISPOSED'));this.#requests.add(cancel);
      timer=setTimeout(()=>finish(fault('PWA_MESSAGE_TIMEOUT')),this.#config.requestTimeoutMs);
      channel.port1.onmessage=event=>{
        const data=event.data;
        try {
          if(!data||new TextEncoder().encode(JSON.stringify(data)).length>this.#config.messageBytes||data.protocol!==MAGIC||data.requestId!==requestId)throw fault('PWA_MESSAGE_REPLY');
          if(data.ok!==true)throw fault(data.code??'PWA_MESSAGE_FAILED');
          if(data.registrationId!==this.#config.registrationId||!HEX.test(data.generationId))throw fault('PWA_MESSAGE_REPLY');
          if(operation!=='status'&&data.generationId!==this.#config.generationId)throw fault('PWA_MESSAGE_GENERATION');
          finish(null,data.payload);
        }catch(e){finish(e);}
      };
      channel.port1.onmessageerror=()=>finish(fault('PWA_MESSAGE_REPLY'));
      try{if(new TextEncoder().encode(JSON.stringify(message)).length>this.#config.messageBytes)throw fault('PWA_MESSAGE_LIMIT');worker.postMessage(message,[channel.port2]);}catch(e){finish(e);}
    });
  }
  /** Explicit user action; only this registered application's caches are touched. */
  async clearOffline({confirm=false}={}) {
    this.#checkOpen();if(confirm!==true)throw fault('PWA_CONFIRMATION_REQUIRED');
    const i=await this.inspect();this.#checkOpen();if(i.conflicts.length)throw fault('PWA_REGISTRATION_CONFLICT');
    if(this.#registration?.installing||this.#registration?.waiting)throw fault('PWA_OFFBOARD_BUSY');
    return this.#request('offline.clear','active',this.#config.applicationId);
  }
  async unregister({confirm=false,clearOffline=false}={}) {
    this.#checkOpen();if(confirm!==true)throw fault('PWA_CONFIRMATION_REQUIRED');
    if(this.#pending||this.#offboarding)throw fault('PWA_CLIENT_BUSY');
    this.#offboarding=true;
    try {
      const i=await this.inspect();this.#checkOpen();if(i.conflicts.length)throw fault('PWA_REGISTRATION_CONFLICT');
      const r=this.#registration??i.registrations[0];if(!r)return {unregistered:false,alreadyAbsent:true};
      let cleanup=null;if(clearOffline)cleanup=await this.clearOffline({confirm:true});
      this.#checkOpen();const unregistered=await r.unregister();
      // Reusing this client may register again; old listeners must not accumulate.
      for(const remove of this.#listeners.splice(0))remove();this.#watched=new WeakSet();this.#prompt=null;
      this.#registration=null;this.#state=this.#closed?'disposed':'unregistered';this.#emit();
      return {unregistered,cleanup,documentsMayRemainControlled:Boolean(this.#container?.controller)};
    } finally {this.#offboarding=false;}
  }
  dispose() {
    if(this.#closed)return;this.#closed=true;for(const remove of this.#listeners.splice(0))remove();
    for(const cancel of [...this.#requests])cancel();this.#prompt=null;this.#subscribers.clear();this.#state='disposed';
    // Disposing UI observers intentionally does not unregister or delete data.
  }
}
export function createPwaClient(config,options) {return new PwaClient(config,options);}

/** Optional accessible DOM binding. Rendering ownership remains with the application. */
export function bindPwaControls(client,{installButton,updateNotice,statusElement}={}) {
  const render=s=>{
    if(installButton){installButton.hidden=!s.installation.promptAvailable;installButton.disabled=!s.installation.promptAvailable;}
    if(updateNotice){updateNotice.hidden=!s.waiting;updateNotice.textContent=s.waiting?'An update is ready. Finish your work and close all application windows to use it.':'';updateNotice.setAttribute('role','status');}
    if(statusElement){statusElement.textContent=s.lastError??s.state;statusElement.setAttribute('role','status');}
  };
  const click=()=>{void client.promptInstall().catch(()=>{if(statusElement)statusElement.textContent='Installation was not completed.';});};
  installButton?.addEventListener('click',click);const unsubscribe=client.subscribe(render);render(client.snapshot());
  return ()=>{unsubscribe();installButton?.removeEventListener('click',click);};
}
