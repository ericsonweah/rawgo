
"use strict";

// resources/assets/js/reactive/libs/rawnode-websocket-client.js

/* RawSocket v1.2.0 (Frontend Optimized + Scheduler) */
function createRawSocketFactory() {

    /* ------------------------------------------------------------- *
     * Cooperative Scheduler (Lanes)                                 *
     * ------------------------------------------------------------- */
    var HAS_RIC = typeof requestIdleCallback === "function";
    var HAS_RAF = typeof requestAnimationFrame === "function";
    var pNow = typeof performance !== "undefined" && performance.now ? () => performance.now() : () => Date.now();

    var SCHED = {
        queues: [[], [], []], // 0:High, 1:Normal, 2:Low
        scheduled: false,
        policy: { mode: "microtask", sliceMs: 7 }
    };

    function schedule(fn, lane) {
        var L = lane === 'high' ? 0 : lane === 'low' ? 2 : 1;
        SCHED.queues[L].push(fn);
        if (!SCHED.scheduled) {
            SCHED.scheduled = true;
            if (SCHED.policy.mode === 'raf' && HAS_RAF) requestAnimationFrame(flushSlice);
            else if (SCHED.policy.mode === 'idle' && HAS_RIC) requestIdleCallback(flushSlice, { timeout: 50 });
            else Promise.resolve().then(flushSlice);
        }
    }

    function flushSlice(deadline) {
        var start = pNow();
        var budget = (deadline && deadline.timeRemaining) ? deadline.timeRemaining() : SCHED.policy.sliceMs;
        var end = start + budget;

        // Drain High (unbounded), then Normal/Low (budgeted)
        // Simple round-robin with budget check
        outer: while (true) {
            for (var i = 0; i < 3; i++) {
                if (SCHED.queues[i].length) {
                    var task = SCHED.queues[i].shift();
                    try { task(); } catch (e) { console.error(e); }
                    if (i > 0 && pNow() >= end) break outer; 
                }
            }
            if (!SCHED.queues[0].length && !SCHED.queues[1].length && !SCHED.queues[2].length) break;
        }

        SCHED.scheduled = (SCHED.queues[0].length || SCHED.queues[1].length || SCHED.queues[2].length);
        if (SCHED.scheduled) {
            Promise.resolve().then(flushSlice);
        }
    }

    /* ------------------------------------------------------------- *
     * Small utilities                                               *
     * ------------------------------------------------------------- */


    var now = function () {
        return Date.now ? Date.now() : new Date().getTime();
    };

    function delay(ms, signal) {
        return new Promise(function (resolve, reject) {
            var id = setTimeout(resolve, ms);
            if (signal && typeof signal.addEventListener === "function") {
                signal.addEventListener(
                    "abort",
                    function () {
                        clearTimeout(id);
                        reject(new Error("aborted"));
                    },
                    { once: true }
                );
            }
        });
    }

    function toArray(x) {
        return Array.isArray(x) ? x : x != null ? [x] : [];
    }

    function pickWS() {
        if (typeof WebSocket !== "undefined") return WebSocket;
        try {
            return require("ws");
        } catch (_) {
            /* optional in Node */
        }
        throw new Error("No WebSocket implementation found");
    }

    function buildURL(base, params) {
        // Robust URL builder that works in browsers and Node
        try {
            var u = new URL(base, typeof window !== "undefined" && window.location ? window.location.href : "http://localhost");
            if (params) {
                for (var k in params) {
                    if (Object.prototype.hasOwnProperty.call(params, k) && params[k] != null) {
                        u.searchParams.set(k, String(params[k]));
                    }
                }
            }
            return u.toString().replace(/^http(s?):/, "ws$1:"); // tolerate http -> ws
        } catch (_) {
            // Fallback: append query manually
            var q = [];
            if (params)
                for (var key in params) {
                    if (Object.prototype.hasOwnProperty.call(params, key) && params[key] != null) {
                        q.push(encodeURIComponent(key) + "=" + encodeURIComponent(String(params[key])));
                    }
                }
            if (q.length === 0) return base;
            return base + (base.indexOf("?") === -1 ? "?" : "&") + q.join("&");
        }
    }

    /* ------------------------------------------------------------- *
     * RawSocket                                                     *
     * ------------------------------------------------------------- */

    /**
     * @param {string} url ws://host[:port]/namespace
     * @param {{
     *   reconnection?: boolean,
     *   attempts?: number,
     *   backoffBase?: number,
     *   backoffMax?: number,
     *   protocols?: string|string[],
     *   sid?: string,
     *   params?: Record<string, string|number|boolean>,
     *   maxQueue?: number,
     *   queueDropNew?: boolean,
     *   ackTimeoutMs?: number,
     *   shape?: 'verbose'|'compact',
     *   autoConnect?: boolean,
     *   autoAckALO?: boolean,
     *   log?: boolean
     * }} [opts]
     */
    function RawSocket(url, opts) {
        opts = opts || {};
        this.urlBase = url;
        this.opts = {
            reconnection: opts.reconnection !== false,
            attempts: typeof opts.attempts === "number" ? opts.attempts : Infinity,
            backoffBase: typeof opts.backoffBase === "number" ? opts.backoffBase : 500,
            backoffMax: typeof opts.backoffMax === "number" ? opts.backoffMax : 20000,
            protocols: opts.protocols, // e.g. 'json.v1' or ['json.v1']
            sid: opts.sid, // for stickiness: ?sid=...
            params: opts.params || null, // extra query params
            maxQueue: typeof opts.maxQueue === "number" ? opts.maxQueue : 512,
            queueDropNew: !!opts.queueDropNew, // when full: drop new instead of old
            ackTimeoutMs: typeof opts.ackTimeoutMs === "number" ? opts.ackTimeoutMs : 10000,
            shape: opts.shape === "compact" ? "compact" : "verbose", // default matches server {event,data}
            autoConnect: opts.autoConnect !== false,
            autoAckALO: opts.autoAckALO !== false, // default true: auto-ack ALO deliveries
            log: !!opts.log,
        };

        this._WS = pickWS();
        this._ws = null;
        this._listeners = new Map(); // event -> Set<fn>
        this._any = new Set(); // Set<fn(event, ...args)>
        this._chan = new Map(); // name -> Map<event, Set<fn>>

        this._queue = []; // offline queue of strings / ArrayBuffers
        this._attempt = 0;
        this._abortCtrl = null;

        this._ackSeq = 1;
        this._acks = new Map(); // id -> { cb, timer }

        this._status = "idle"; // 'idle'|'connecting'|'open'|'closing'|'closed'
        this._selectedProto = null;

        if (this.opts.autoConnect) this.connect();
    }

    /* ------------------------------- public events API ------------------------------- */

    RawSocket.prototype.on = function (ev, fn) {
        var set = this._listeners.get(ev);
        if (!set) {
            set = new Set();
            this._listeners.set(ev, set);
        }
        set.add(fn);
        return this;
    };
    RawSocket.prototype.off = function (ev, fn) {
        var set = this._listeners.get(ev);
        if (set) set.delete(fn);
        return this;
    };
    RawSocket.prototype.once = function (ev, fn) {
        var self = this;
        function wrap() {
            try {
                fn.apply(null, arguments);
            } finally {
                self.off(ev, wrap);
            }
        }
        return this.on(ev, wrap);
    };
    RawSocket.prototype.onAny = function (fn) {
        this._any.add(fn);
        return this;
    };
    RawSocket.prototype.offAny = function (fn) {
        this._any.delete(fn);
        return this;
    };

    /* ------------------------------- channel helpers --------------------------------
     * Matches your server’s envelope { chan, event, data }
     * -------------------------------------------------------------------------------- */
    RawSocket.prototype.channel = function (name) {
        var self = this;
        name = String(name);
        return {
            emit: function (event, data) {
                self._sendJSON({ chan: name, event: String(event), data: data });
                return this;
            },
            on: function (event, fn) {
                var m = self._chan.get(name);
                if (!m) {
                    m = new Map();
                    self._chan.set(name, m);
                }
                var set = m.get(event);
                if (!set) {
                    set = new Set();
                    m.set(event, set);
                }
                set.add(fn);
                return this;
            },
            once: function (event, fn) {
                var that = this;
                function wrap() {
                    try {
                        fn.apply(null, arguments);
                    } finally {
                        that.off(event, wrap);
                    }
                }
                return this.on(event, wrap);
            },
            off: function (event, fn) {
                var m = self._chan.get(name);
                if (!m) return this;
                var set = m.get(event);
                if (set) set.delete(fn);
                return this;
            },
        };
    };

    /* --------------------- channel convenience (server channel:*) -------------------- */
    RawSocket.prototype.subscribeChannel = function (name, params) {
        return this.emitAck("channel:subscribe", { name: String(name), params: params }, this.opts.ackTimeoutMs);
    };
    RawSocket.prototype.leaveChannel = function (name, reason) {
        return this.emitAck("channel:unsubscribe", { name: String(name), reason: reason || "client" }, this.opts.ackTimeoutMs);
    };
    RawSocket.prototype.emitChannel = function (name, event, data) {
        return this.emitAck("channel:emit", { name: String(name), event: String(event), data: data }, this.opts.ackTimeoutMs);
    };
    RawSocket.prototype.channelPresence = function (name, detail) {
        return this.emitAck("channel:presence", { name: String(name), detail: !!detail }, this.opts.ackTimeoutMs);
    };
    RawSocket.prototype.channelReplay = function (name, opts) {
        return this.emitAck("channel:replay", { name: String(name), opts: opts || {} }, this.opts.ackTimeoutMs);
    };

    /* ------------------------------- room convenience --------------------------------
     * Your server listens to 'room:join' / 'room:leave'. These are just helpers.
     * -------------------------------------------------------------------------------- */
    RawSocket.prototype.join = function (room) {
        this.emit("room:join", String(room));
        return this;
    };
    RawSocket.prototype.leave = function (room) {
        this.emit("room:leave", String(room));
        return this;
    };

    /* ----------------------------------- emit API ----------------------------------- */

    /**
     * Emit an event.
     * - If last arg is a function, it is treated as an ACK callback with timeout.
     * - Uses {event, data} by default (compatible with your server).
     */
    RawSocket.prototype.emit = function (event /*, data..., [ack?] */) {
        var args = Array.prototype.slice.call(arguments, 1);
        var ack = null;
        if (args.length && typeof args[args.length - 1] === "function") {
            ack = args.pop();
        }
        var payload = args.length <= 1 ? args[0] : args;

        if (ack) {
            var id = ++this._ackSeq;
            this._acks.set(id, {
                cb: ack,
                timer: this._startAckTimer(id),
            });
            if (this.opts.shape === "compact") {
                this._sendJSON({ t: "e", n: String(event), d: payload, id: id });
            } else {
                this._sendJSON({ event: String(event), data: payload, id: id });
            }
        } else {
            if (this.opts.shape === "compact") {
                this._sendJSON({ t: "e", n: String(event), d: payload });
            } else {
                this._sendJSON({ event: String(event), data: payload });
            }
        }
        return this;
    };

    /**
     * Promise-based request/ack (friendly sugar).
     * Resolves with server ack payload or rejects on timeout.
     */
    RawSocket.prototype.emitAck = function (event, data, timeoutMs) {
        var self = this;
        return new Promise(function (resolve, reject) {
            var to = typeof timeoutMs === "number" ? timeoutMs : self.opts.ackTimeoutMs;
            var timer = setTimeout(function () {
                reject(new Error("ack timeout"));
            }, to);
            self.emit(event, data, function (res) {
                clearTimeout(timer);
                resolve(res);
            });
        });
    };

    /* -------------------------------- connection API -------------------------------- */

    RawSocket.prototype.connect = function () {
        if (this._status === "open" || this._status === "connecting") return this;
        var params = Object.assign({}, this.opts.params || {});
        if (this.opts.sid != null) params.sid = this.opts.sid;

        var url = buildURL(this.urlBase, params);
        var protos = this.opts.protocols ? toArray(this.opts.protocols) : undefined;

        this._status = "connecting";
        this._selectedProto = null;

        var WS = this._WS;
        try {
            this._ws = protos ? new WS(url, protos) : new WS(url);
        } catch (err) {
            this._log("connect error constructing WebSocket", err);
            this._scheduleReconnect();
            return this;
        }

        var self = this;
        this._ws.addEventListener &&
            this._ws.addEventListener(
                "open",
                function () {
                    self._onOpen();
                },
                { once: true }
            );
        this._ws.addEventListener &&
            this._ws.addEventListener("close", function (e) {
                self._onClose(e);
            });
        this._ws.addEventListener &&
            this._ws.addEventListener("message", function (e) {
                self._onMessage(e);
            });
        this._ws.addEventListener &&
            this._ws.addEventListener("error", function () {
                /* swallow */
            });

        // Node ws doesn’t have addEventListener
        if (!this._ws.addEventListener && this._ws.on) {
            this._ws.on("open", function () {
                self._onOpen();
            });
            this._ws.on("close", function (code, reason) {
                self._onClose({ code: code, reason: reason });
            });
            this._ws.on("message", function (data) {
                self._onMessage({ data: data });
            });
            this._ws.on("error", function () {
                /* swallow */
            });
        }

        return this;
    };

    RawSocket.prototype.close = function (code, reason) {
        this.opts.reconnection = false;
        this._status = "closing";
        try {
            if (this._ws) this._ws.close(code || 1000, reason || "client");
        } catch (_) {}
        if (this._abortCtrl) {
            try {
                this._abortCtrl.abort();
            } catch (_) {}
            this._abortCtrl = null;
        }
        return this;
    };

    RawSocket.prototype.reconnectNow = function () {
        if (this._ws && this._ws.readyState === 1 /* OPEN */) return this;
        this._attempt = 0;
        return this.connect();
    };

    RawSocket.prototype.status = function () {
        return this._status;
    };
    RawSocket.prototype.protocol = function () {
        return this._selectedProto;
    };

    /* ----------------------------------- internals ---------------------------------- */

    RawSocket.prototype._log = function () {
        if (!this.opts.log) return;
        try {
            console.log.apply(console, ["[RawSocket]"].concat([].slice.call(arguments)));
        } catch (_) {}
    };

    RawSocket.prototype._fire = function (event) {
        var args = Array.prototype.slice.call(arguments, 1);
        var set = this._listeners.get(event);
        if (set)
            set.forEach(function (fn) {
                try {
                    fn.apply(null, args);
                } catch (_) {}
            });
        this._any.forEach(function (fn) {
            try {
                fn.apply(null, [event].concat(args));
            } catch (_) {}
        });
    };

    RawSocket.prototype._onOpen = function () {
        this._status = "open";
        try {
            this._selectedProto = this._ws.protocol || null;
        } catch (_) {
            this._selectedProto = null;
        }
        this._attempt = 0;
        this._fire("connect");

        // flush queue
        while (this._queue.length && this._ws && this._ws.readyState === 1) {
            var item = this._queue.shift();
            try {
                this._ws.send(item);
            } catch (e) {
                this._log("flush send error", e);
                break;
            }
        }
    };

    RawSocket.prototype._onClose = function (e) {
        this._status = "closed";
        this._fire("disconnect", e);
        if (this.opts.reconnection !== false) this._scheduleReconnect();
    };

    RawSocket.prototype._scheduleReconnect = function () {
        if (this.opts.reconnection === false) return;
        if (++this._attempt > this.opts.attempts) {
            this._fire("reconnect_failed");
            return;
        }

        var base = this.opts.backoffBase;
        var max = this.opts.backoffMax;
        var ms = Math.min(max, base * Math.pow(2, this._attempt - 1)) + Math.floor(Math.random() * 500);

        var self = this;
        var ctrl = typeof AbortController !== "undefined" ? new AbortController() : null;
        this._abortCtrl = ctrl;

        this._fire("reconnect_attempt", { attempt: this._attempt, delay: ms });

        delay(ms, ctrl ? ctrl.signal : null)
            .then(function () {
                self._abortCtrl = null;
                self.connect();
            })
            .catch(function () {
                /* aborted */
            });
    };

    RawSocket.prototype._sendJSON = function (obj) {
        var str = null;
        try {
            str = JSON.stringify(obj);
        } catch (_) {
            return;
        }
        this._sendRaw(str);
    };

    RawSocket.prototype._sendRaw = function (data) {
        var ws = this._ws;
        if (ws && ws.readyState === 1 /* OPEN */) {
            try {
                ws.send(data);
                return true;
            } catch (e) {
                /* fall through */
            }
        }
        // queue offline
        if (this._queue.length >= this.opts.maxQueue) {
            if (this.opts.queueDropNew) return false; // drop newest
            this._queue.shift(); // drop oldest
        }
        this._queue.push(data);
        return false;
    };

    RawSocket.prototype._startAckTimer = function (id) {
        var self = this;
        return setTimeout(function () {
            var rec = self._acks.get(id);
            if (!rec) return;
            self._acks.delete(id);
            try {
                rec.cb(new Error("ack timeout"));
            } catch (_) {}
        }, this.opts.ackTimeoutMs);
    };

    RawSocket.prototype._dispatchChannel = function (msg) {
        // msg: { chan, event, data }
        var name = msg.chan,
            ev = msg.event;
        var m = this._chan.get(name);
        if (!m) return false;
        var set = m.get(ev);
        if (!set || set.size === 0) return false;
        var d = msg.data;
        set.forEach(function (fn) {
            try {
                fn(d);
            } catch (_) {}
        });
        return true;
    };

    RawSocket.prototype._ackSys = function (id) {
        // convenience: send system ack event { t:'e', n:'@@sys/ack', d:{ id } }
        this._sendJSON({ t: "e", n: "@@sys/ack", d: { id: String(id) } });
    };


    /* ------------------------------------------------------------- *
     * High-Level Client (QoS + Offline + Lanes)                     *
     * ------------------------------------------------------------- */
    function createWSClient(userOpts) {
        var opts = userOpts || {};
        var RS = new RawSocket(opts.url, opts);
        
        // QoS State
        var offlineQ = []; 
        var inflight = new Map();
        var laneMap = Object.assign({ default: 'normal' }, opts.lanes || {});

        // Helper: Classify Backpressure
        function getBackpressure() {
            var ws = RS._ws;
            if (!ws) return 'ok';
            var amt = ws.bufferedAmount || 0;
            return amt > 1024 * 1024 ? 'hot' : amt > 256 * 1024 ? 'warm' : 'ok';
        }

        // Helper: Send Loop
        function flushQueue() {
            if (getBackpressure() === 'hot') {
                schedule(flushQueue, 'low');
                return;
            }
            while (offlineQ.length && RS._status === 'open') {
                var job = offlineQ.shift();
                RS._sendRaw(job.payload);
            }
        }

        // Facade: Emit with QoS (At-Least-Once)
        RS.emitALO = function(event, data, meta) {
            var id = ++RS._ackSeq;
            var payload = JSON.stringify({ t: 'e', n: event, d: data, id: id });
            
            return new Promise(function(resolve, reject) {
                // 1. Track
                inflight.set(id, { resolve: resolve, reject: reject, ts: Date.now() });
                
                // 2. Schedule Send
                var lane = (meta && meta.lane) || laneMap.default;
                schedule(function() {
                    if (RS._status === 'open') RS._sendRaw(payload);
                    else offlineQ.push({ payload: payload, lane: 'high' }); // ALO is high priority
                }, lane);

                // 3. Timeout / Retry Logic would go here (simplified for inline)
                setTimeout(function() {
                    if (inflight.has(id)) {
                        inflight.delete(id);
                        reject(new Error("Ack timeout"));
                    }
                }, (opts.qos && opts.qos.ackTimeoutMs) || 1500);
            });
        };

        // Hook into connection to flush offline queue
        RS.on('connect', function() {
            schedule(flushQueue, 'high');
        });

        // Hook into ACKs to resolve promises
        var _origOnMsg = RS._onMessage.bind(RS);
        RS._onMessage = function(e) {
            var d = e && e.data;
            if (typeof d === 'string' && d.indexOf('"t":"a"') > -1) {
                try {
                    var pkt = JSON.parse(d);
                    if (pkt.t === 'a' && pkt.id) {
                        var req = inflight.get(pkt.id);
                        if (req) {
                            inflight.delete(pkt.id);
                            req.resolve(pkt.d);
                            return; // Handled
                        }
                    }
                } catch(_) {}
            }
            _origOnMsg(e);
        };

        return RS;
    }

    RawSocket.prototype._onMessage = function (e) {
        var data = e && e.data != null ? e.data : e;
        var obj;
        if (typeof data === "string") {
            try {
                obj = JSON.parse(data);
            } catch (_) {
                this._fire("message", data);
                return;
            }
        } else if (data && typeof Buffer !== "undefined" && Buffer.isBuffer && Buffer.isBuffer(data)) {
            // Node 'ws' binary → leave to user
            this._fire("binary", data);
            return;
        } else if (data && (data.byteLength != null || data.size != null)) {
            // ArrayBuffer / Blob
            this._fire("binary", data);
            return;
        } else if (typeof data === "object") {
            obj = data; // already parsed upstream
        } else {
            this._fire("message", data);
            return;
        }

        // 1) Channel envelope (server-side expects this shape)
        if (obj && typeof obj.chan === "string" && typeof obj.event === "string") {
            if (this._dispatchChannel(obj)) return;
        }

        // 2) ACK packet (compact)
        if (obj && obj.t === "a" && typeof obj.id === "number") {
            var rec = this._acks.get(obj.id);
            if (rec) {
                this._acks.delete(obj.id);
                clearTimeout(rec.timer);
                try {
                    rec.cb(obj.d);
                } catch (_) {}
            }
            return;
        }

        // Build meta (used by both compact/verbose event cases)
        var self = this;
        function buildMeta(src) {
            var mid = typeof src.mid === "string" ? src.mid : null; // delivery id for ALO
            var wantsAck = !!src.ack && mid != null;
            var meta = {
                headers: src.h || null,
                tags: src.tg || null,
                deadlineAt: typeof src.dl === "number" ? src.dl : null,
                qos: wantsAck ? "at-least-once" : "at-most-once",
                deliveryId: mid,
                ackALO: wantsAck
                    ? function () {
                          self._ackSys(mid);
                      }
                    : null,
            };
            return meta;
        }

        // 3) Event packet - compact form { t:'e', n:'name', d:payload, id?, ack?, mid?, h?, tg?, dl? }
        if (obj && obj.t === "e" && typeof obj.n === "string") {
            var replyCompact = null;
            if (obj.id != null) {
                replyCompact = function () {
                    var args = Array.prototype.slice.call(arguments);
                    var payload = args.length <= 1 ? args[0] : args;
                    // reply to request/ack
                    self._sendJSON({ t: "a", id: obj.id, d: payload });
                };
            }
            var metaC = buildMeta(obj);
            this._fire(obj.n, obj.d, replyCompact, metaC);

            // Optional auto-ack for ALO deliveries (after handlers ran)
            if (this.opts.autoAckALO !== false && metaC.ackALO) {
                try {
                    // microtask-ish defer to let user call meta.ackALO() first if desired
                    setTimeout(function () {
                        metaC.ackALO && metaC.ackALO();
                    }, 0);
                } catch (_) {}
            }
            return;
        }

        // 4) Event packet - verbose form { event:'name', data:..., id?, ack?, mid?, h?, tg?, dl? }
        if (obj && typeof obj.event === "string") {
            var replyVerbose = null;
            if (obj.id != null) {
                replyVerbose = function () {
                    var args2 = Array.prototype.slice.call(arguments);
                    var payload2 = args2.length <= 1 ? args2[0] : args2;
                    self._sendJSON({ t: "a", id: obj.id, d: payload2 });
                };
            }
            var metaV = buildMeta(obj);
            this._fire(obj.event, obj.data, replyVerbose, metaV);

            if (this.opts.autoAckALO !== false && metaV.ackALO) {
                try {
                    setTimeout(function () {
                        metaV.ackALO && metaV.ackALO();
                    }, 0);
                } catch (_) {}
            }
            return;
        }

        // 5) Fallback to raw
        this._fire("message", data);
    };

return {
        RawSocket: RawSocket,
        createWSClient: createWSClient,
        scheduler: SCHED // Expose for debugging
    };
}

const RawSocket = createRawSocketFactory();
export default RawSocket;
