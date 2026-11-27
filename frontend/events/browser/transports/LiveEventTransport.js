"use strict";

import { EventTransport } from "../../universal/transport/EventTransport.js";
import { EventDeliveryResult, EventDeliveryState } from "../../universal/delivery/EventDelivery.js";

export class LiveEventTransport extends EventTransport {
    constructor(runtime = null, options = {}) {
        super(options.id || "live", {
            ...options,
            capabilities: {
                remote: true,
                ordered: true,
                orderedByPartition: true,
                acknowledged: true,
                durable: false,
                fanout: true,
                requestReply: true,
                browser: true,
                maxPacketBytes: Number(options.maxPacketBytes) || 512 * 1024,
                ...(options.capabilities || {}),
            },
        });
        this.runtime =
            runtime ||
            globalThis.RawGoLive ||
            globalThis.rawgoLive ||
            globalThis.RawGo?.live ||
            globalThis.RawNodeLive ||
            globalThis.rawnodeLive ||
            globalThis.RawNode?.live ||
            null;
        this.eventName = options.eventName || "rawnode:event";
        this.receivers = new Set();
    }
    async start() {
        if (this.state === "started") return this;
        if (!this.runtime)
            throw this._error(
                Object.assign(new Error("RawNode Live runtime is unavailable."), {
                    code: "EVENT_LIVE_RUNTIME_UNAVAILABLE",
                })
            );
        await super.start();
        const lifecycle = this.runtime.Browser?.lifecycle || this.runtime.browser?.lifecycle || this.runtime.lifecycle;
        if (lifecycle?.on) this._off = lifecycle.on(this.eventName, (payload) => this._receive(payload));
        const socket = this.runtime.socket || this.runtime.client || this.runtime.transport;
        if (!this._off && socket?.on) {
            socket.on(this.eventName, (this._receiveBound ||= (payload) => this._receive(payload)));
            this._off = () => socket.off?.(this.eventName, this._receiveBound);
        }
        return this;
    }
    subscribe(receiver) {
        this.receivers.add(receiver);
        return () => this.receivers.delete(receiver);
    }
    _receive(payload) {
        const envelope = payload?.envelope || payload;
        if (!envelope?.name) return;
        this.stats.received++;
        for (const receiver of this.receivers)
            Promise.resolve(receiver(envelope, { transport: this, remote: true, runtime: this.runtime })).catch(
                (error) => this._error(error)
            );
    }
    async publish(envelope, options = {}) {
        await this.start();
        try {
            let value;
            let acknowledged = false;
            const socket = this.runtime.socket || this.runtime.client || this.runtime.transport;
            if (options.requireAcknowledgement && socket?.emitWithAck) {
                value = await socket.emitWithAck(this.eventName, envelope, options);
                acknowledged = true;
            } else if (socket?.emit) value = socket.emit(this.eventName, envelope);
            else if (typeof this.runtime.dispatchSignal === "function")
                value = await this.runtime.dispatchSignal(this.eventName, envelope, options);
            else if (typeof this.runtime._send === "function")
                value = this.runtime._send(["dispatch_signal", { signal: this.eventName, payload: envelope }]);
            else if (typeof this.runtime.call === "function")
                value = await this.runtime.call(
                    options.component || "events",
                    options.action || "publish",
                    [this.eventName, envelope],
                    options
                );
            else
                return EventDeliveryResult.rejected({
                    transport: this.id,
                    eventId: envelope.id,
                    code: "EVENT_LIVE_PUBLISH_UNSUPPORTED",
                    reason: "publish-unsupported",
                });
            if (value === false)
                return EventDeliveryResult.rejected({
                    transport: this.id,
                    eventId: envelope.id,
                    code: "EVENT_LIVE_NOT_ADMITTED",
                    reason: "live-rejected",
                    retryable: true,
                });
            this.stats.published++;
            return EventDeliveryResult.accepted({
                transport: this.id,
                eventId: envelope.id,
                state: acknowledged ? EventDeliveryState.ACKNOWLEDGED : EventDeliveryState.SENT,
                acknowledged,
                value,
            });
        } catch (error) {
            this._error(error);
            return EventDeliveryResult.rejected({
                transport: this.id,
                eventId: envelope.id,
                code: error.code || "EVENT_LIVE_PUBLISH_FAILED",
                reason: error.message,
                retryable: true,
                error,
            });
        }
    }
    async close() {
        try {
            this._off?.();
        } catch {}
        this._off = null;
        this.receivers.clear();
        return super.close();
    }
}
export default LiveEventTransport;
