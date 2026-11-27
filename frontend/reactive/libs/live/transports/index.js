
'use strict';

// resources/assets/js/reactive/libs/live/transports/index.js
/**
 * Live Transport Registry
 * Allows registering different transport mechanisms for live features.
 */

export const Transports = {
    live: null,
    http: null,
};

export function registerLiveTransport(socket) {
    Transports.live = socket;
}

export function registerHttpClient(client) {
    Transports.http = client;
}
