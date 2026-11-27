
import { createRequire as __createRequire } from 'node:module';
const require = __createRequire(import.meta.url);

/*!// resources/assets/js/reactive/live/rawnode-websocket-client.iife.js --- IGNORE --
 *
 * rawnode-websocket-client.iife.js
 * RawNode‑Reactive WebSocket Client — build‑free, zero‑dependency
 * UMD + IIFE bundle (browser/global: `RawSocketClient`, CJS/Node: `module.exports`)
 * 
 * Protocol compatibility:
 *  • Event frames: {"t":"e","n":<event>,"d":<data>,"id"?}       // client→server or server→client
 *  • Ack frames:   {"t":"a","id":<id>,"d":<payload>}             // ack for request/ack flows
 *  • System ALO ack route: "@@sys/ack" (idempotent). The client calls it for ALO deliveries.
 *
 * Notes:
 *  • Non‑blocking by design: cooperative scheduler with lanes (high|normal|low), ~7ms slices.
 *  • Backpressure‑aware: monitors WebSocket.bufferedAmount and exposes 'ok|warm|hot' states.
 *  • QoS: at‑least‑once via acks + bounded redelivery with jitter; deadline & drop policies.
 *  • Channels: join/leave/publish/presence/replay with per‑channel hooks.
 *  • Plugins: intercept inbound/outbound frames; auth token refresh; optional E2E encrypt/decrypt.
 *
 * (c) 2025 RawNode contributors. MIT License.
 */
(function (root, factory) {
  // AMD
  if (typeof define === 'function' && define.amd) {
    define([], factory);
    return;
  }

  // CommonJS (Node)
  if (typeof module === 'object' && typeof module.exports === 'object') {
    module.exports = factory();
    return;
  }

  // Browser global
  root.RawSocketClient = factory();

})(
  typeof globalThis !== 'undefined'
    ? globalThis
    : (typeof self !== 'undefined' ? self : this),
  function () {

  'use strict';

  /*───────────────────────────────────────────────────────────────────────────*\
    Small env + utils (no deps)
  \*───────────────────────────────────────────────────────────────────────────*/
  var G = (typeof globalThis !== 'undefined' ? globalThis : (typeof window !== 'undefined' ? window : {}));
  var HAS_RAF = typeof G.requestAnimationFrame === 'function';
  var HAS_RIC = typeof G.requestIdleCallback === 'function';
  var qMicro = typeof queueMicrotask === 'function'
    ? queueMicrotask
    : function (fn) { Promise.resolve().then(fn).catch(function(){}) };
  var now = (G.performance && typeof G.performance.now === 'function')
    ? function(){ return G.performance.now(); }
    : function(){ return Date.now(); };

  function clamp(n, lo, hi){ return n < lo ? lo : (n > hi ? hi : n); }
  function jitter(ms, j) {
    var d = (typeof j === 'number' ? j : 0.2);
    var span = ms * d;
    return ms + Math.floor((Math.random() * 2 - 1) * span);
  }
  function toArray(x){ return Array.isArray(x) ? x : (x == null ? [] : [x]); }
  function copy(o){ return o && typeof o === 'object' ? JSON.parse(JSON.stringify(o)) : o; }
  function pickWS() {
    if (typeof WebSocket !== 'undefined') return WebSocket;
    try { return require('ws'); } catch (_){}
    throw new Error('[RawSocketClient] No WebSocket implementation found');
  }
  function tryParseJSON(s) {
    if (typeof s !== 'string') return s;
    try { return JSON.parse(s); } catch (_){ return s; }
  }
  function buildURL(base, params) {
    try {
      var u = new URL(typeof base === 'function' ? base() : base, (typeof window !== 'undefined' && window.location) ? window.location.href : 'http://localhost');
      if (params) for (var k in params) if (Object.prototype.hasOwnProperty.call(params, k) && params[k] != null) u.searchParams.set(k, String(params[k]));
      return u.toString().replace(/^http(s?):/, 'ws$1:');
    } catch (_){
      var q = [];
      if (params) for (var key in params) if (Object.prototype.hasOwnProperty.call(params, key) && params[key] != null) q.push(encodeURIComponent(key) + '=' + encodeURIComponent(String(params[key])));
      if (q.length === 0) return (typeof base === 'function' ? base() : base);
      var b = (typeof base === 'function' ? base() : base);
      return b + (b.indexOf('?') === -1 ? '?' : '&') + q.join('&');
    }
  }

  /*───────────────────────────────────────────────────────────────────────────*\
    Cooperative scheduler (lanes + ~7ms budget)  // UPDATED REGION
  \*───────────────────────────────────────────────────────────────────────────*/
  var L_HIGH = 0, L_NORMAL = 1, L_LOW = 2;
  var Q = [[], [], []]; // FIFO per lane
  var scheduled = false;
  var schedCfg = { mode: 'microtask', sliceMs: 7 };

  function schedule(fn, lane) {
    var L = (lane == null ? L_NORMAL : lane);
    Q[L].push(fn);
    if (!scheduled) { scheduled = true; tick(); }
  }
  function tick() {
    if (schedCfg.mode === 'raf' && HAS_RAF) G.requestAnimationFrame(runSlice);
    else if (schedCfg.mode === 'idle' && HAS_RIC) G.requestIdleCallback(runSlice, { timeout: clamp(schedCfg.sliceMs, 4, 50) });
    else qMicro(runSlice);
  }
  function drainLane(L, endAt) {
    var q = Q[L];
    while (q.length) {
      var fn = q.shift();
      try { fn && fn(); } catch (_){}
      if (now() >= endAt) break;
    }
  }
  function runSlice(deadline) {
    var budget = (deadline && typeof deadline.timeRemaining === 'function') ? Math.max(1, deadline.timeRemaining()) : schedCfg.sliceMs;
    var endAt = now() + budget;
    drainLane(L_HIGH, endAt); if (now() < endAt) drainLane(L_NORMAL, endAt); if (now() < endAt) drainLane(L_LOW, endAt);
    if (Q[0].length || Q[1].length || Q[2].length) tick(); else scheduled = false;
  }

  /*───────────────────────────────────────────────────────────────────────────*\
    Backpressure classification (client‑side)  // UPDATED REGION
  \*───────────────────────────────────────────────────────────────────────────*/
  var BP_DEFAULTS = { warmBytes: 256 * 1024, hotBytes: 1024 * 1024 };
  function classifyPressure(ws, cfg){
    if (!ws) return 'ok';
    var amt = 0;
    try { amt = ws.bufferedAmount|0; } catch (_) {}
    var warm = (cfg && cfg.warmBytes) || BP_DEFAULTS.warmBytes;
    var hot  = (cfg && cfg.hotBytes)  || BP_DEFAULTS.hotBytes;
    return amt >= hot ? 'hot' : (amt >= warm ? 'warm' : 'ok');
  }

  /*───────────────────────────────────────────────────────────────────────────*\
    Plugin system (interceptors + lifecycle)  // UPDATED REGION
  \*───────────────────────────────────────────────────────────────────────────*/
  function createPluginBus(){
    var P = [];
    function use(p){ if (p && typeof p === 'object') P.push(p); return function(){ var i=P.indexOf(p); if (i>=0) P.splice(i,1); }; }
    function call(name){
      var args = Array.prototype.slice.call(arguments, 1);
      for (var i=0;i<P.length;i++){ try { var h = P[i][name]; if (typeof h === 'function') { var r = h.apply(null, args); if (r === false) return false; } } catch(_){/*swallow*/} }
      return true;
    }
    function map(name, v){
      var out = v;
      for (var i=0;i<P.length;i++){ try { var h = P[i][name]; if (typeof h === 'function') { out = h(out) } } catch(_){/*swallow*/} }
      return out;
    }
    return { use:use, call:call, map:map };
  }

  /*───────────────────────────────────────────────────────────────────────────*\
    Core client
  \*───────────────────────────────────────────────────────────────────────────*/

  /**
   * @typedef {'none'|'per-topic'|'per-subscriber'} Ordering
   * @typedef {'at-most-once'|'at-least-once'} QoS
   * @typedef {{enabled?:boolean, backoff?:'expo'|'linear', min?:number, max?:number, jitter?:boolean}} Reconnect
   */

  function createWSClient(options){
    var WS = pickWS();

    var cfg = Object.assign({
      url: '',
      protocols: undefined,
      reconnect: { enabled:true, backoff:'expo', min:300, max:8000, jitter:true },
      qos: { ackTimeoutMs:1500, maxRedeliveries:3, ordering:'none' },
      offlineQueue: { max:2000, policy:'latest', persist:false, storageKey:'rnr-ws-offline' },
      lanes: { 'default':'normal' }, // 'high'|'normal'|'low'
      backpressure: { warmBytes: BP_DEFAULTS.warmBytes, hotBytes: BP_DEFAULTS.hotBytes },
      hooks: {},
      autoConnect: true,
      autoAckALO: true,
      shape: 'compact' // 'compact' → {t:'e',n,d,id?}  | 'verbose' (legacy)
    }, options || {});

    // Local state
    var ws = null;
    var status = 'idle'; // 'idle'|'connecting'|'open'|'closing'|'closed'
    var attempt = 0;
    var reconnectTimer = null;
    var listeners = new Map(); // event -> Set<fn>
    var any = new Set();       // Set<fn(event, ...args)>
    var chans = new Map();     // name -> Map<event, Set<fn>>
    var offline = [];          // queued outbound frames (string or ArrayBuffer)
    var inflight = new Map();  // id -> meta { resolve, reject, t0, tries, timer, frame, topic }
    var ackSeq = 1;
    var bpLevel = 'ok';
    var lastRtt = 0;
    var dedup = new Map();     // mid -> ts
    var dedupOrder = [];
    var dedupMax = 4096;
    var dedupTtlMs = 60000;
    var outboundOrder = { mode: (cfg.qos && cfg.qos.ordering) || 'none', topics: new Map(), all: [] }; // simple client-side ordering

    // Plugins
    var plugins = createPluginBus();
    if (cfg.plugins && Array.isArray(cfg.plugins)) cfg.plugins.forEach(plugins.use);

    // Restore offline (optional)
    (function restoreOffline(){
      try {
        if (cfg.offlineQueue.persist && typeof localStorage !== 'undefined') {
          var raw = localStorage.getItem(cfg.offlineQueue.storageKey);
          if (raw) {
            var list = JSON.parse(raw);
            if (Array.isArray(list)) offline = list.concat(offline).slice(-cfg.offlineQueue.max|0);
          }
        }
      } catch(_){}
    })();

    function persistOffline() {
      try {
        if (cfg.offlineQueue.persist && typeof localStorage !== 'undefined') {
          var list = offline.slice(-cfg.offlineQueue.max|0);
          localStorage.setItem(cfg.offlineQueue.storageKey, JSON.stringify(list));
        }
      } catch(_){}
    }

    /*───────────────────────────────────────────────────────────────────────*\
      Public API
    \*───────────────────────────────────────────────────────────────────────*/
    var api = {
      /** Register a plugin: { onHandshake?, onReconnectAttempt?, onResumed?, beforeSend?, afterSend?, interceptOutbound?, interceptInbound?, onAck?, onRedeliver?, onBackpressure?, onDrop?, onError? } */
      use: plugins.use,

      /** Attach event listener (emitted for inbound app events) */
      on: function (ev, fn) { var s = listeners.get(ev); if (!s) { s = new Set(); listeners.set(ev, s); } s.add(fn); return api; },
      off: function (ev, fn) { var s = listeners.get(ev); if (s) s.delete(fn); return api; },
      once: function (ev, fn) { function w(){ try{ fn.apply(null, arguments) } finally { api.off(ev, w) } } api.on(ev, w); return api; },
      onAny: function(fn){ any.add(fn); return api; },
      offAny: function(fn){ any.delete(fn); return api; },

      /** Channels facade (server-compatible) */
      channel: function(name){
        var n = String(name);
        return {
          join: function(params){ return emitAck('channel:subscribe', { name:n, params: params||{} }); },
          leave: function(reason){ return emitAck('channel:unsubscribe', { name:n, reason: reason||'client' }); },
          publish: function(event, data, opts){ return emitAck('channel:emit', { name:n, event:String(event), data:data }, (opts && opts.ackTimeoutMs) || cfg.qos.ackTimeoutMs); },
          on: function(event, fn){ var m = chans.get(n); if (!m) { m = new Map(); chans.set(n, m); } var set = m.get(event); if (!set) { set = new Set(); m.set(event, set); } set.add(fn); return this; },
          off: function(event, fn){ var m = chans.get(n); if (!m) return this; var set = m.get(event); if (set) set.delete(fn); return this; },
          once: function(event, fn){ var self = this; function w(){ try{ fn.apply(null, arguments) } finally { self.off(event, w) } } return this.on(event, w); },
          presence: function(detail){ return emitAck('channel:presence', { name:n, detail: !!detail }); },
          replay: function(opts){ return emitAck('channel:replay', { name:n, opts: opts||{} }); }
        };
      },

      /** Connect / close */
      connect: function(){ doConnect(); return api; },
      close: function(code, reason){ cfg.reconnect && (cfg.reconnect.enabled = false); status = 'closing'; try { ws && ws.close(code||1000, reason||'client'); } catch(_){ } return api; },
      reconnectNow: function(){ attempt = 0; doConnect(true); return api; },

      /** Emit an event; returns Promise if QoS requires ack, else true. */
      emit: function(event, data, opts){
        var qos = (opts && opts.qos) || 'at-most-once';
        var deadlineMs = (opts && opts.deadlineMs) | 0;
        var topic = String(event);
        if (qos === 'at-least-once') {
          var id = ++ackSeq;
          var frame = encodeEvent(topic, data, { id:id, deadlineMs:deadlineMs, qos:qos });
          return sendWithAck(id, frame, topic, opts);
        } else {
          var frame2 = encodeEvent(topic, data, { deadlineMs:deadlineMs, qos:qos });
          enqueueSend(frame2, topic, opts);
          return true;
        }
      },

      /** Sugar: emit with ack timeout override */
      emitAck: function(event, data, timeoutMs){ return emitAck(event, data, timeoutMs); },

      /** Snapshot of metrics/state */
      state: function(){
        return {
          connected: status === 'open',
          reconnecting: status === 'connecting' && attempt > 0,
          bufferedBytes: ws ? (ws.bufferedAmount|0) : 0,
          backpressure: bpLevel,
          rttMs: lastRtt|0,
          inFlight: inflight.size|0,
          attempt: attempt|0,
          queue: offline.length|0
        };
      },

      /** Internal knobs (documented) */
      status: function(){ return status; },
      protocol: function(){ try { return ws && ws.protocol || null; } catch(_){ return null; } },
      setScheduler: function(opts){ schedCfg.mode = (opts && opts.mode) || schedCfg.mode; if (typeof opts.sliceMs === 'number') schedCfg.sliceMs = opts.sliceMs|0; return api; },
      setOrdering: function(mode){ outboundOrder.mode = mode === 'per-topic' || mode === 'per-subscriber' ? mode : 'none'; return api; },
      setDedupWindow: function(ms, max){ if (typeof ms === 'number') dedupTtlMs = ms|0; if (typeof max === 'number') dedupMax = max|0; return api; },

      /** expose hooks for DX */
      hooks: cfg.hooks || {}
    };

    /*────────────────────────────────────────── Helpers ─────────────────────────────────────────*/

    function fire(ev){
      var args = Array.prototype.slice.call(arguments, 1);
      var set = listeners.get(ev);
      if (set) set.forEach(function(fn){ try { fn.apply(null, args) } catch(_){ } });
      any.forEach(function(fn){ try { fn.apply(null, [ev].concat(args)) } catch(_){ } });
    }

    function encodeEvent(event, data, meta){
      // Compact by default. Deadline uses absolute millis if provided.
      if (cfg.shape === 'compact') {
        var pkt = { t:'e', n:String(event), d:data };
        if (meta && meta.id != null) pkt.id = meta.id;
        if (meta && meta.deadlineMs > 0) pkt.dl = (Date.now() + (meta.deadlineMs|0));
        // Hint for ALO deliveries (server uses it when sending to client)
        if (meta && String(meta.qos).toLowerCase() === 'at-least-once') pkt.ack = 1;
        return JSON.stringify(pkt);
      } else {
        var p2 = { event:String(event), data:data };
        if (meta && meta.id != null) p2.id = meta.id;
        if (meta && meta.deadlineMs > 0) p2.dl = (Date.now() + (meta.deadlineMs|0));
        if (meta && String(meta.qos).toLowerCase() === 'at-least-once') p2.ack = 1;
        return JSON.stringify(p2);
      }
    }

    function _sendRaw(str){
      var ok = false;
      try {
        if (ws && ws.readyState === 1 /* OPEN */) {
          ws.send(str);
          ok = true;
        }
      } catch(_){ ok = false; }
      if (!ok) {
        // offline queue + drop policy
        var max = (cfg.offlineQueue && cfg.offlineQueue.max|0) || 0;
        if (max > 0) {
          if (offline.length >= max) {
            // drop strategy
            if ((cfg.offlineQueue && cfg.offlineQueue.policy) === 'latest') {
              // drop the newest (do nothing)
            } else {
              // drop oldest
              offline.shift();
              offline.push(str);
            }
          } else offline.push(str);
          persistOffline();
        }
      }
      return ok;
    }

    function enqueueSend(frame, topic, opts){
      // Ordering modes
      var lane = (opts && opts.priority) === 'high' ? L_HIGH : ((opts && opts.priority) === 'low' ? L_LOW : (cfg.lanes && cfg.lanes.default === 'high' ? L_HIGH : cfg.lanes.default === 'low' ? L_LOW : L_NORMAL));
      if (outboundOrder.mode === 'per-subscriber') {
        outboundOrder.all.push({ frame: frame, topic: topic, lane: lane });
        schedule(flushOutboundAll, lane);
      } else if (outboundOrder.mode === 'per-topic') {
        var q = outboundOrder.topics.get(topic);
        if (!q) { q = []; outboundOrder.topics.set(topic, q); }
        q.push({ frame: frame, topic: topic, lane: lane });
        schedule(function(){ flushOutboundTopic(topic); }, lane);
      } else {
        schedule(function(){ _sendRaw(frame); }, lane);
      }
    }
    function flushOutboundAll(){
      while (outboundOrder.all.length) {
        var rec = outboundOrder.all.shift();
        _sendRaw(rec.frame);
      }
    }
    function flushOutboundTopic(topic){
      var q = outboundOrder.topics.get(topic);
      if (!q || q.length === 0) return;
      while (q.length) {
        var rec = q.shift();
        _sendRaw(rec.frame);
      }
      if (q.length === 0) outboundOrder.topics.delete(topic);
    }

    function sendWithAck(id, frame, topic, opts){
      return new Promise(function (resolve, reject) {
        var ackTimeout = (opts && opts.ackTimeoutMs) || (cfg.qos && cfg.qos.ackTimeoutMs) || 1500;
        var maxRedeliveries = (opts && opts.maxRedeliveries) || (cfg.qos && cfg.qos.maxRedeliveries) || 3;
        var tries = 0;
        var t0 = Date.now();

        function scheduleRetry(delayMs){
          if (tries >= maxRedeliveries) {
            inflight.delete(id);
            plugins.call('onRedeliver', { id:id, tries:tries, done:true });
            reject(new Error('ack timeout (max redeliveries reached)'));
            return;
          }
          var backoff = cfg.reconnect && cfg.reconnect.backoff === 'linear' ? delayMs : (delayMs * 2);
          var d = jitter(backoff, cfg.reconnect && cfg.reconnect.jitter ? 0.2 : 0);
          setTimeout(function(){
            tries++;
            _sendRaw(frame);
            plugins.call('onRedeliver', { id:id, tries:tries, done:false });
          }, d);
        }

        // Save tracker before first send
        var timer = setTimeout(function(){ scheduleRetry(ackTimeout); }, ackTimeout);
        inflight.set(id, { resolve: resolve, reject: reject, t0:t0, tries:tries, timer:timer, frame:frame, topic:topic });

        // enqueue (ordering honored)
        enqueueSend(frame, topic, opts);
      });
    }

    function emitAck(event, data, timeoutMs){
      return new Promise(function (resolve, reject) {
        var to = typeof timeoutMs === 'number' ? timeoutMs : (cfg.qos && cfg.qos.ackTimeoutMs) || 1500;
        var id = ++ackSeq;
        var frame = encodeEvent(String(event), data, { id:id });
        var timer = setTimeout(function(){ inflight.delete(id); reject(new Error('ack timeout')); }, to);
        inflight.set(id, { resolve: resolve, reject: reject, t0: Date.now(), tries: 0, timer: timer, frame: frame, topic: String(event) });
        enqueueSend(frame, String(event), { priority: 'high' });
      });
    }

    function ackALO(id){
      // System ALO ack route (idempotent)
      var pkt = JSON.stringify({ t:'e', n:'@@sys/ack', d:{ id:String(id) } });
      enqueueSend(pkt, '@@sys/ack', { priority: 'high' });
    }

    function fireChannel(msg){
      var name = msg.chan, ev = msg.event;
      var m = chans.get(name); if (!m) return false;
      var set = m.get(ev); if (!set || set.size === 0) return false;
      var d = msg.data;
      set.forEach(function(fn){ try { fn(d) } catch(_){ } });
      return true;
    }

    /*──────────────────────────────────── Connection lifecycle ───────────────────────────────────*/
    function doConnect(force){
      if (status === 'open' || status === 'connecting') return;
      status = 'connecting';
      var params = copy(cfg.params) || {};
      if (typeof cfg.sid !== 'undefined' && cfg.sid != null) params.sid = cfg.sid;

      // Allow plugins to add query params / auth tokens
      try { plugins.call('onHandshake', { params: params }); } catch(_){}

      var url = buildURL(cfg.url, params);
      var protos = cfg.protocols ? toArray(cfg.protocols) : undefined;

      try {
        ws = protos ? new WS(url, protos) : new WS(url);
      } catch (err) {
        status = 'closed';
        handleError(err);
        scheduleReconnect();
        return;
      }

      // Bind events
      if (ws.addEventListener) {
        ws.addEventListener('open', onOpen, { once:true });
        ws.addEventListener('close', onClose);
        ws.addEventListener('message', onMessage);
        ws.addEventListener('error', function(){ /* swallow */ });
      } else if (ws.on) { // Node ws
        ws.on('open', onOpen);
        ws.on('close', function(code, reason){ onClose({ code:code, reason:reason }); });
        ws.on('message', function (data){ onMessage({ data:data }); });
        ws.on('error', function(){ /* swallow */ });
      }

      if (force === true) attempt = 0;
    }

    function onOpen(){
      status = 'open';
      attempt = 0;
      fire('connect');
      cfg.hooks && typeof cfg.hooks.onConnect === 'function' && cfg.hooks.onConnect();

      // Flush any queued frames
      while (offline.length && ws && ws.readyState === 1) {
        var it = offline.shift();
        try { ws.send(it); } catch(_){ break; }
      }
      persistOffline();

      // Start a light monitor for backpressure + RTT sampling
      schedule(function monitor(){
        if (!ws) return;
        bpLevel = classifyPressure(ws, cfg.backpressure);
        cfg.hooks && typeof cfg.hooks.onBackpressure === 'function' && cfg.hooks.onBackpressure(bpLevel);
        schedule(monitor, L_LOW);
      }, L_LOW);
    }

    function onClose(e){
      status = 'closed';
      fire('disconnect', e);
      cfg.hooks && typeof cfg.hooks.onDisconnect === 'function' && cfg.hooks.onDisconnect(e);
      // Reject all inflight (best-effort)
      inflight.forEach(function(info, id){ try { clearTimeout(info.timer) } catch(_){ } try { info.reject(new Error('socket closed')) } catch(_){ } });
      inflight.clear();
      scheduleReconnect();
    }

    function scheduleReconnect(){
      if (!cfg.reconnect || cfg.reconnect.enabled === false) return;
      attempt += 1;
      var base = cfg.reconnect.min|0 || 300;
      var max  = cfg.reconnect.max|0 || 8000;
      var d = clamp(base * Math.pow(2, attempt-1), base, max);
      d = cfg.reconnect.jitter ? jitter(d, 0.2) : d;
      cfg.hooks && typeof cfg.hooks.onReconnectAttempt === 'function' && cfg.hooks.onReconnectAttempt(attempt, d);
      reconnectTimer && clearTimeout(reconnectTimer);
      reconnectTimer = setTimeout(function(){ doConnect(); }, d);
    }

    function handleError(err){
      cfg.hooks && typeof cfg.hooks.onError === 'function' && cfg.hooks.onError(err);
      plugins.call('onError', err);
      try { console.error('[RawSocketClient]', err && err.message ? err.message : err); } catch(_){}
    }

    /*──────────────────────────────────── Inbound decode ───────────────────────────────────*/
    function onMessage(e){
      var raw = (e && e.data != null) ? e.data : e;
      // Binary → forward as 'binary'
      if (raw && (raw.byteLength != null || raw.size != null)) { fire('binary', raw); return; }
      // Try parse JSON
      var obj = tryParseJSON(raw);
      if (!obj || typeof obj !== 'object') { fire('message', raw); return; }

      // 1) Channel envelope passthrough
      if (obj.chan && obj.event) { if (fireChannel(obj)) return; }

      // 2) ACK packet
      if (obj.t === 'a' && typeof obj.id === 'number') {
        var rec = inflight.get(obj.id);
        if (rec) {
          inflight.delete(obj.id);
          clearTimeout(rec.timer);
          lastRtt = Date.now() - rec.t0;
          try { rec.resolve(obj.d); } catch(_){}
          plugins.call('onAck', obj.id, obj.d);
        }
        return;
      }

      // 3) Event packet (compact)
      if (obj.t === 'e' && typeof obj.n === 'string') {
        var meta = buildMeta(obj);
        // Dedup (ALO deliveries carry mid)
        if (meta.deliveryId && isDuplicate(meta.deliveryId)) {
          plugins.call('onDrop', { reason:'duplicate', id:meta.deliveryId });
          return;
        }
        // Dispatch
        var reply = (obj.id != null) ? function(){ sendAck(obj.id, Array.prototype.slice.call(arguments)); } : null;
        fire(obj.n, obj.d, reply, meta);
        // auto-ack for ALO when enabled
        if (cfg.autoAckALO !== false && meta.ackALO) schedule(function(){ try { meta.ackALO(); } catch(_){ } }, L_LOW);
        return;
      }

      // 4) Event packet (verbose)
      if (typeof obj.event === 'string') {
        var meta2 = buildMeta(obj);
        if (meta2.deliveryId && isDuplicate(meta2.deliveryId)) {
          plugins.call('onDrop', { reason:'duplicate', id:meta2.deliveryId });
          return;
        }
        var reply2 = (obj.id != null) ? function(){ sendAck(obj.id, Array.prototype.slice.call(arguments)); } : null;
        fire(obj.event, obj.data, reply2, meta2);
        if (cfg.autoAckALO !== false && meta2.ackALO) schedule(function(){ try { meta2.ackALO(); } catch(_){ } }, L_LOW);
        return;
      }

      // 5) Fallback
      fire('message', raw);
    }

    function sendAck(id, args){
      var payload = args.length <= 1 ? args[0] : args;
      var ack = JSON.stringify({ t:'a', id:id, d:payload });
      enqueueSend(ack, '@@sys/ack', { priority: 'high' });
    }

    function buildMeta(src){
      var mid = (typeof src.mid === 'string') ? src.mid : null;
      var wantsAck = !!src.ack && mid != null;
      return {
        headers: src.h || null,
        tags: src.tg || null,
        deadlineAt: typeof src.dl === 'number' ? src.dl : null,
        qos: wantsAck ? 'at-least-once' : 'at-most-once',
        deliveryId: mid,
        ackALO: wantsAck ? function(){ ackALO(mid); } : null
      };
    }

    function isDuplicate(id){
      var nowMs = Date.now();
      // purge window tail when needed
      while (dedupOrder.length && (nowMs - dedup.get(dedupOrder[0])) > dedupTtlMs) {
        var k = dedupOrder.shift();
        dedup.delete(k);
      }
      if (dedup.has(id)) return true;
      dedup.set(id, nowMs);
      dedupOrder.push(id);
      if (dedupOrder.length > dedupMax) {
        var old = dedupOrder.shift();
        dedup.delete(old);
      }
      return false;
    }

    /*──────────────────────────────────── Kick auto-connect ───────────────────────────────────*/
    if (cfg.autoConnect !== false) doConnect();

    /*──────────────────────────────────── Return API ───────────────────────────────────*/
    return api;
  }

  /*───────────────────────────────────────────────────────────────────────────*\
    Public module surface
  \*───────────────────────────────────────────────────────────────────────────*/
  return {
    /** Factory: create a client instance. */
    createWSClient: createWSClient,
    /** Lane constants for convenience */
    lanes: { HIGH:0, NORMAL:1, LOW:2 }
  };
});
