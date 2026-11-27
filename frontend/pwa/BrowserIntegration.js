function fault(code){return Object.assign(new Error(code),{code});}
function validateRecoveryOptions(options) {
  if(!options||typeof options.canLeave!=='function'||(options.onPending!==undefined&&typeof options.onPending!=='function'))throw fault('PWA_RECOVERY_CALLBACKS');
  if(options.generationId!==undefined&&!/^[0-9a-f]{64}$/.test(options.generationId))throw fault('PWA_DOCUMENT_GENERATION_CONFIG');
}

function guardDocumentGeneration(client,{generationId}={}) {
  if(generationId===undefined)return;
  if(!/^[0-9a-f]{64}$/.test(generationId)||typeof client.fetch!=='function')throw fault('PWA_DOCUMENT_GENERATION_CONFIG');
  const fetchPage=client.fetch.bind(client);
  client.fetch=async(...args)=>{
    const response=await fetchPage(...args);
    // This opt-in contract applies to the host navigator's page fetches only.
    // Preserve ordinary HTTP errors and require explicit identity on success.
    if(response.ok&&response.headers.get('x-rnpwa-generation')!==generationId) {
      await response.body?.cancel().catch(()=>{});
      const input=args[0],url=response.url||(typeof input==='string'||input instanceof URL?String(input):input.url);
      client.pwaRecovery.request(url);
      throw fault('PWA_DOCUMENT_GENERATION_CHANGED');
    }
    return response;
  };
}

/** Explicit per-document recovery. Never changes worker activation or installs navigation listeners. */
export class PwaNavigationRecovery {
  #origin;#canLeave;#navigate;#onPending;#pending=null;#sequence=0;#closed=false;
  constructor({origin,canLeave,navigate,onPending=()=>{}}={}) {
    const u=new URL(origin);if(u.origin!==origin||!['http:','https:'].includes(u.protocol))throw fault('PWA_RECOVERY_ORIGIN');
    if(typeof canLeave!=='function'||typeof navigate!=='function'||typeof onPending!=='function')throw fault('PWA_RECOVERY_CALLBACKS');
    this.#origin=origin;this.#canLeave=canLeave;this.#navigate=navigate;this.#onPending=onPending;
  }
  request(url) {
    if(this.#closed)throw fault('PWA_RECOVERY_DISPOSED');
    const u=new URL(String(url),this.#origin);
    if(u.origin!==this.#origin||u.username||u.password)throw fault('PWA_RECOVERY_TARGET');
    // Only one latest request is retained; observers receive no URL/query/body or user state.
    this.#pending={requestId:String(++this.#sequence),href:u.href};
    const state=this.snapshot();try{const result=this.#onPending(state);result?.catch?.(()=>{});}catch{}
    return state;
  }
  snapshot(){return Object.freeze({pending:Boolean(this.#pending),requestId:this.#pending?.requestId??null,disposed:this.#closed});}
  confirm({requestId,confirm=false}={}) {
    if(this.#closed)throw fault('PWA_RECOVERY_DISPOSED');
    if(confirm!==true||!this.#pending||requestId!==this.#pending.requestId)throw fault('PWA_RECOVERY_CONFIRMATION');
    const pending=this.#pending;
    // Synchronous readiness and immediate dispatch avoid a new async gap. This is not a global multi-tab barrier.
    const permission=this.#canLeave();
    if(permission?.then){permission.catch?.(()=>{});throw fault('PWA_RECOVERY_ASYNC_PERMISSION');}
    if(permission!==true)return {navigated:false,reason:'PWA_RECOVERY_UNSAVED_WORK'};
    if(this.#closed||this.#pending!==pending)throw fault('PWA_RECOVERY_CHANGED');
    const result=this.#navigate(pending.href);
    if(result?.then){result.catch?.(()=>{});throw fault('PWA_RECOVERY_ASYNC_NAVIGATION');}
    this.#pending=null;return {navigated:true};
  }
  cancel(){this.#pending=null;}
  dispose(){this.#closed=true;this.#pending=null;}
}

/**
 * Opt-in subclass for the inspected SDSPA _hardNavigate extension boundary.
 * Does not patch a prototype or relax its parser/build-mismatch checks.
 * Cross-origin explicit navigation remains with the base client.
 */
export function withPwaNavigationRecovery(SdspaClient) {
  if(typeof SdspaClient!=='function'||typeof SdspaClient.prototype?._hardNavigate!=='function')throw fault('PWA_SDSPA_BOUNDARY');
  return class PwaAwareSdspaClient extends SdspaClient {
    // The actual SDSPA factory constructs its base class explicitly. Inheriting
    // it would silently return a client without our unsaved-work guard.
    static async create(options={}) {
      if(typeof SdspaClient.create!=='function')return new this(options);
      const {pwaRecovery,...hostOptions}=options;
      validateRecoveryOptions(pwaRecovery);
      const client=await SdspaClient.create(hostOptions);
      const navigate=client._hardNavigate.bind(client),destroy=client.destroy.bind(client);
      client.pwaRecovery=new PwaNavigationRecovery({origin:client.window.location.origin,canLeave:pwaRecovery.canLeave,onPending:pwaRecovery.onPending,navigate});
      // Only this explicitly created instance is adapted; host prototypes and
      // other clients keep their original behavior and lifecycle.
      client._hardNavigate=url=>new URL(String(url),client.window.location.href).origin===client.window.location.origin
        ?client.pwaRecovery.request(url):navigate(url);
      client.destroy=async()=>{client.pwaRecovery.dispose();return await destroy();};
      try{guardDocumentGeneration(client,pwaRecovery);}catch(e){await client.destroy();throw e;}
      return client;
    }
    constructor(options={}) {
      const {pwaRecovery,...hostOptions}=options;
      validateRecoveryOptions(pwaRecovery);
      super(hostOptions);
      this.pwaRecovery=new PwaNavigationRecovery({origin:this.window.location.origin,
        canLeave:pwaRecovery.canLeave,onPending:pwaRecovery.onPending,
        navigate:url=>super._hardNavigate(url)});
      guardDocumentGeneration(this,pwaRecovery);
    }
    _hardNavigate(url) {
      const u=new URL(String(url),this.window.location.href);
      if(u.origin!==this.window.location.origin)return super._hardNavigate(url);
      return this.pwaRecovery.request(u.href);
    }
    async destroy(){this.pwaRecovery.dispose();return await super.destroy();}
  };
}
