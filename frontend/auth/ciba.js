'use strict';

/**
 * OpenID Connect Client-Initiated Backchannel Authentication (CIBA Core 1.0)
 * Zero-dependency browser & server-side JS client for decoupled authentication
 * (kiosk/POS/call-center/high-value credit approval workflows).
 *
 * Supports:
 * - Backchannel authentication initiation (`POST /oauth/bc-authorize`)
 * - CIBA Grant (`urn:openid:params:oauth:grant-type:ciba`) polling with strict
 *   RFC/OIDC CIBA `authorization_pending` and `slow_down` (+5s) interval compliance
 * - `AbortSignal` cancellation & deadline enforcement
 * - Optional RFC 9449 `DPoPClient` integration so CIBA-issued tokens are sender-constrained
 * - Cryptographically random `client_notification_token` generation via WebCrypto
 */

export const CIBA_GRANT_TYPE = 'urn:openid:params:oauth:grant-type:ciba';

export const CIBADeliveryMode = Object.freeze({
  POLL: 'poll',
  PING: 'ping',
  PUSH: 'push',
});

export class CIBAError extends Error {
  /**
   * @param {string} code - OAuth2/CIBA error code (e.g. 'access_denied', 'expired_token', 'slow_down')
   * @param {string} [description]
   * @param {number} [status]
   */
  constructor(code, description = '', status = 400) {
    super(description ? `${code}: ${description}` : code);
    this.name = 'CIBAError';
    this.code = String(code || 'ciba_error');
    this.description = String(description || '');
    this.status = status;
  }
}

/**
 * Generates a high-entropy base64url `client_notification_token` (default 32 random bytes = 256 bits)
 * suitable for OpenID CIBA `ping` and `push` modes using native WebCrypto (`crypto.getRandomValues`).
 * @param {number} [byteLength=32]
 * @returns {string}
 */
export function generateCIBANotificationToken(byteLength = 32) {
  if (!Number.isInteger(byteLength) || byteLength < 16 || byteLength > 128) {
    throw new RangeError('byteLength must be an integer between 16 and 128');
  }
  const cryptoObj = globalThis.crypto;
  if (!cryptoObj || typeof cryptoObj.getRandomValues !== 'function') {
    throw new Error('WebCrypto getRandomValues is required to generate client_notification_token');
  }
  const bytes = new Uint8Array(byteLength);
  cryptoObj.getRandomValues(bytes);
  let binary = '';
  for (let i = 0; i < bytes.length; i++) {
    binary += String.fromCharCode(bytes[i]);
  }
  return globalThis.btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '');
}

function encodeFormBody(params) {
  const usp = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== null && v !== '') {
      usp.set(k, String(v));
    }
  }
  return usp.toString();
}

function defaultSleep(ms, signal) {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) {
      reject(signal.reason || new DOMException('Aborted', 'AbortError'));
      return;
    }
    const timer = setTimeout(() => {
      if (signal) {
        signal.removeEventListener('abort', onAbort);
      }
      resolve();
    }, ms);
    function onAbort() {
      clearTimeout(timer);
      reject(signal.reason || new DOMException('Aborted', 'AbortError'));
    }
    if (signal) {
      signal.addEventListener('abort', onAbort, { once: true });
    }
  });
}

export class CIBAClient {
  /**
   * @param {object} options
   * @param {string} options.backchannelEndpoint - e.g. 'https://auth.example/oauth/bc-authorize'
   * @param {string} options.tokenEndpoint - e.g. 'https://auth.example/oauth/token'
   * @param {string} options.clientId
   * @param {string} [options.clientSecret] - Optional Basic/form secret when used from confidential backend JS
   * @param {object} [options.dpopClient] - Optional `DPoPClient` instance to sender-constrain tokens
   * @param {typeof fetch} [options.fetchImpl]
   * @param {(ms: number, signal?: AbortSignal) => Promise<void>} [options.sleepImpl]
   */
  constructor(options = {}) {
    const {
      backchannelEndpoint,
      tokenEndpoint,
      clientId,
      clientSecret = '',
      dpopClient = null,
      fetchImpl = globalThis.fetch,
      sleepImpl = defaultSleep,
    } = options;

    if (!backchannelEndpoint || typeof backchannelEndpoint !== 'string') {
      throw new TypeError('CIBAClient requires a non-empty backchannelEndpoint string');
    }
    if (!tokenEndpoint || typeof tokenEndpoint !== 'string') {
      throw new TypeError('CIBAClient requires a non-empty tokenEndpoint string');
    }
    if (!clientId || typeof clientId !== 'string') {
      throw new TypeError('CIBAClient requires a non-empty clientId string');
    }
    if (typeof fetchImpl !== 'function') {
      throw new TypeError('CIBAClient requires a valid fetch implementation');
    }

    this.backchannelEndpoint = backchannelEndpoint;
    this.tokenEndpoint = tokenEndpoint;
    this.clientId = clientId;
    this.clientSecret = clientSecret;
    this.dpopClient = dpopClient;
    this.fetchImpl = fetchImpl;
    this.sleepImpl = sleepImpl;
  }

  #buildAuthHeaders(extraHeaders = {}) {
    const headers = {
      'Content-Type': 'application/x-www-form-urlencoded',
      Accept: 'application/json',
      ...extraHeaders,
    };
    if (this.clientSecret) {
      const raw = `${encodeURIComponent(this.clientId)}:${encodeURIComponent(this.clientSecret)}`;
      headers.Authorization = `Basic ${globalThis.btoa(raw)}`;
    }
    return headers;
  }

  /**
   * Initiates a CIBA backchannel authentication request (`POST /oauth/bc-authorize`).
   * Exactly one of `loginHint`, `idTokenHint`, or `loginHintToken` must be supplied.
   *
   * @param {object} params
   * @param {string} [params.scope='openid']
   * @param {string} [params.loginHint]
   * @param {string} [params.idTokenHint]
   * @param {string} [params.loginHintToken]
   * @param {string} [params.bindingMessage]
   * @param {string} [params.userCode]
   * @param {number} [params.requestedExpiry]
   * @param {string} [params.clientNotificationToken]
   * @param {Record<string, string>} [params.extraParams]
   * @param {AbortSignal} [params.signal]
   */
  async initiate({
    scope = 'openid',
    loginHint = '',
    idTokenHint = '',
    loginHintToken = '',
    bindingMessage = '',
    userCode = '',
    requestedExpiry,
    clientNotificationToken = '',
    extraParams = {},
    signal,
  } = {}) {
    const hintCount = [loginHint, idTokenHint, loginHintToken].filter((v) => Boolean(v && String(v).trim())).length;
    if (hintCount !== 1) {
      throw new CIBAError(
        'invalid_request',
        'CIBA requires exactly one of loginHint, idTokenHint, or loginHintToken',
        400,
      );
    }

    const form = {
      scope,
      login_hint: loginHint || undefined,
      id_token_hint: idTokenHint || undefined,
      login_hint_token: loginHintToken || undefined,
      binding_message: bindingMessage || undefined,
      user_code: userCode || undefined,
      requested_expiry: requestedExpiry !== undefined ? Number(requestedExpiry) : undefined,
      client_notification_token: clientNotificationToken || undefined,
      ...extraParams,
    };
    if (!this.clientSecret) {
      form.client_id = this.clientId;
    }

    const res = await this.fetchImpl(this.backchannelEndpoint, {
      method: 'POST',
      headers: this.#buildAuthHeaders(),
      body: encodeFormBody(form),
      signal,
    });
    const body = await res.json().catch(() => ({}));
    if (!res.ok || !body.auth_req_id) {
      throw new CIBAError(
        body.error || 'backchannel_request_failed',
        body.error_description || `HTTP ${res.status}`,
        res.status,
      );
    }
    return {
      authReqId: String(body.auth_req_id),
      expiresIn: Number(body.expires_in || 120),
      interval: Number(body.interval !== undefined ? body.interval : 5),
    };
  }

  /**
   * Executes a single CIBA token exchange attempt at `tokenEndpoint`.
   * If `this.dpopClient` is configured, attaches a fresh RFC 9449 `DPoP` proof (and handles `use_dpop_nonce` retry).
   */
  async exchangeOnce(authReqId, { signal } = {}) {
    if (!authReqId || typeof authReqId !== 'string') {
      throw new TypeError('authReqId must be a non-empty string');
    }
    const form = {
      grant_type: CIBA_GRANT_TYPE,
      auth_req_id: authReqId,
    };
    if (!this.clientSecret) {
      form.client_id = this.clientId;
    }
    const encodedBody = encodeFormBody(form);

    const doPost = async () => {
      const extra = {};
      if (this.dpopClient) {
        extra.DPoP = await this.dpopClient.createProof({ method: 'POST', url: this.tokenEndpoint });
      }
      return this.fetchImpl(this.tokenEndpoint, {
        method: 'POST',
        headers: this.#buildAuthHeaders(extra),
        body: encodedBody,
        signal,
      });
    };

    let res = await doPost();
    if (this.dpopClient && res.headers) {
      const nextNonce = res.headers.get('DPoP-Nonce') || res.headers.get('dpop-nonce');
      if (nextNonce && typeof this.dpopClient.setNonce === 'function') {
        this.dpopClient.setNonce(this.tokenEndpoint, nextNonce);
      }
    }
    let data = await res.json().catch(() => ({}));
    if (!res.ok && data.error === 'use_dpop_nonce' && this.dpopClient) {
      res = await doPost();
      const retryNonce = res.headers?.get('DPoP-Nonce') || res.headers?.get('dpop-nonce');
      if (retryNonce && typeof this.dpopClient.setNonce === 'function') {
        this.dpopClient.setNonce(this.tokenEndpoint, retryNonce);
      }
      data = await res.json().catch(() => ({}));
    }

    return { ok: res.ok, status: res.status, data };
  }

  /**
   * Polls `tokenEndpoint` for a `poll`-mode (or post-`ping`) `auth_req_id` until approved,
   * denied, expired, or aborted. Strictly honors OpenID CIBA Core §11:
   * - Waits `intervalSeconds` before polling
   * - Continues polling on `authorization_pending`
   * - Increases `intervalSeconds` by +5s on `slow_down`
   * - Rejects immediately with `CIBAError` on `access_denied`, `expired_token`, or fatal error
   *
   * @param {object} params
   * @param {string} params.authReqId
   * @param {number} [params.intervalSeconds=5]
   * @param {number} [params.expiresInSeconds=120]
   * @param {AbortSignal} [params.signal]
   * @param {(status: { attempt: number, code: string, intervalSeconds: number }) => void} [params.onPending]
   */
  async pollForTokens({
    authReqId,
    intervalSeconds = 5,
    expiresInSeconds = 120,
    signal,
    onPending,
  }) {
    let currentInterval = Math.max(0, Number(intervalSeconds));
    const deadlineMs = Date.now() + Math.max(1, Number(expiresInSeconds)) * 1000;
    let attempt = 0;

    while (Date.now() < deadlineMs) {
      if (currentInterval > 0) {
        await this.sleepImpl(currentInterval * 1000, signal);
      }
      if (Date.now() >= deadlineMs) {
        break;
      }
      attempt += 1;
      const { ok, status, data } = await this.exchangeOnce(authReqId, { signal });
      if (ok && data.access_token) {
        return data;
      }
      const errCode = String(data.error || 'token_error');
      if (errCode === 'authorization_pending') {
        if (typeof onPending === 'function') {
          onPending({ attempt, code: errCode, intervalSeconds: currentInterval });
        }
        continue;
      }
      if (errCode === 'slow_down') {
        currentInterval += 5;
        if (typeof onPending === 'function') {
          onPending({ attempt, code: errCode, intervalSeconds: currentInterval });
        }
        continue;
      }
      throw new CIBAError(errCode, data.error_description || '', status);
    }

    throw new CIBAError('expired_token', 'CIBA authentication request expired before approval', 400);
  }
}
