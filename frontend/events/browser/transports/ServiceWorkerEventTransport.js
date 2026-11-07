"use strict";

import { EventTransport } from "../../universal/transport/EventTransport.js";
import { EventDeliveryResult, EventDeliveryState } from "../../universal/delivery/EventDelivery.js";
import { byteLength, randomId } from "../../universal/support/safe.js";

export class ServiceWorkerEventTransport extends EventTransport {
    constructor(options = {}) {
        super(options.id || "service-worker", {
            ...options,
            capabilities: {
                remote: true,
                ordered: true,
                acknowledged: false,
                durable: false,
                fanout: true,
                binary: true,
                requestReply: true,
                browser: true,
                maxPacketBytes: Number(options.maxPacketBytes) || 8 * 1024 * 1024,
                ...(options.capabilities || {}),
            },
        });
        this.container = options.container || globalThis.navigator?.serviceWorker || null;
        this.worker = options.worker || null;
        this.originId = options.originId || randomId("sw");
        this.receivers = new Set();
    }
    async start() {
        if (this.state === "started") return this;
        if (!this.container && !globalThis.clients)
            throw this._error(
                Object.assign(new Error("Service Worker messaging is unavailable."), {
                    code: "EVENT_SERVICE_WORKER_UNAVAILABLE",
                })
            );
        await super.start();
        this._listener ||= (event) => {
            const message = event.data;
            if (!message?.__rawnodeEventFabric || message.originId === this.originId) return;
            this.stats.received++;
            for (const receiver of this.receivers)
                Promise.resolve(
                    receiver(message.envelope, { transport: this, remote: true, nativeEvent: event })
                ).catch((error) => this._error(error));
        };
        this.container?.addEventListener?.("message", this._listener);
        globalThis.addEventListener?.("message", this._listener);
        return this;
    }
    subscribe(receiver) {
        this.receivers.add(receiver);
        return () => this.receivers.delete(receiver);
    }
    async publish(envelope) {
        await this.start();
        const bytes = envelope.byteLength?.() || byteLength(envelope);
        if (this.capabilities().maxPacketBytes > 0 && bytes > this.capabilities().maxPacketBytes)
            return EventDeliveryResult.rejected({
                transport: this.id,
                eventId: envelope.id,
                code: "EVENT_TRANSPORT_PACKET_TOO_LARGE",
                reason: "packet-too-large",
            });
        const message = { __rawnodeEventFabric: true, originId: this.originId, envelope };
        const target = this.worker || this.container?.controller || globalThis.registration?.active;
        if (target?.postMessage) target.postMessage(message);
        else if (globalThis.clients?.matchAll) {
            const clients = await globalThis.clients.matchAll({ type: "window", includeUncontrolled: true });
            for (const client of clients) client.postMessage(message);
        } else
            return EventDeliveryResult.rejected({
                transport: this.id,
                eventId: envelope.id,
                code: "EVENT_SERVICE_WORKER_TARGET_UNAVAILABLE",
                reason: "target-unavailable",
                retryable: true,
            });
        this.stats.published++;
        this.stats.bytesOut += bytes;
        return EventDeliveryResult.accepted({
            transport: this.id,
            eventId: envelope.id,
            state: EventDeliveryState.SENT,
        });
    }
    async close() {
        this.container?.removeEventListener?.("message", this._listener);
        globalThis.removeEventListener?.("message", this._listener);
        this.receivers.clear();
        return super.close();
    }
}
export default ServiceWorkerEventTransport;
