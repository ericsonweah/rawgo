'use strict';

/**
 * Zero-dependency WebAuthn Passkeys & OAuth2 SSO browser companion (@rawgo/frontend/auth).
 * Implements W3C WebAuthn Level 3 JSON ceremonies, Conditional Mediation autofill coordination,
 * getClientCapabilities() feature gating, and WebAuthn Signal API synchronization.
 */

export function bytesToBase64URL(bytes) {
  const u8 = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes || []);
  let binary = '';
  for (let i = 0; i < u8.length; i++) {
    binary += String.fromCharCode(u8[i]);
  }
  const b64 = typeof btoa === 'function'
    ? btoa(binary)
    : Buffer.from(u8).toString('base64');
  return b64.replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '');
}

export function base64URLToBytes(str) {
  const clean = String(str || '').trim().replace(/-/g, '+').replace(/_/g, '/');
  const pad = clean.length % 4 === 0 ? '' : '='.repeat(4 - (clean.length % 4));
  const padded = clean + pad;
  if (typeof atob === 'function') {
    const bin = atob(padded);
    const out = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) {
      out[i] = bin.charCodeAt(i);
    }
    return out;
  }
  return new Uint8Array(Buffer.from(padded, 'base64'));
}

function decodePRFExtensionInputs(extensions) {
  if (!extensions || typeof extensions !== 'object' || !extensions.prf) {
    return;
  }
  const prf = extensions.prf;
  const toBytes = (v) => (typeof v === 'string' ? base64URLToBytes(v) : v);
  if (prf.eval && typeof prf.eval === 'object') {
    if (prf.eval.first !== undefined) prf.eval.first = toBytes(prf.eval.first);
    if (prf.eval.second !== undefined) prf.eval.second = toBytes(prf.eval.second);
  }
  if (prf.evalByCredential && typeof prf.evalByCredential === 'object') {
    for (const [credId, vals] of Object.entries(prf.evalByCredential)) {
      if (vals && typeof vals === 'object') {
        const entry = { ...vals };
        if (entry.first !== undefined) entry.first = toBytes(entry.first);
        if (entry.second !== undefined) entry.second = toBytes(entry.second);
        prf.evalByCredential[credId] = entry;
      }
    }
  }
}

export function parseCreationOptions(optionsJSON) {
  if (
    typeof globalThis.PublicKeyCredential !== 'undefined' &&
    typeof globalThis.PublicKeyCredential.parseCreationOptionsFromJSON === 'function'
  ) {
    return globalThis.PublicKeyCredential.parseCreationOptionsFromJSON(optionsJSON);
  }
  const opts = structuredClone(optionsJSON);
  opts.challenge = base64URLToBytes(opts.challenge);
  if (opts.user && typeof opts.user.id === 'string') {
    opts.user.id = base64URLToBytes(opts.user.id);
  }
  if (Array.isArray(opts.excludeCredentials)) {
    opts.excludeCredentials = opts.excludeCredentials.map((desc) => ({
      ...desc,
      id: base64URLToBytes(desc.id),
    }));
  }
  decodePRFExtensionInputs(opts.extensions);
  return opts;
}

export function parseRequestOptions(optionsJSON) {
  if (
    typeof globalThis.PublicKeyCredential !== 'undefined' &&
    typeof globalThis.PublicKeyCredential.parseRequestOptionsFromJSON === 'function'
  ) {
    return globalThis.PublicKeyCredential.parseRequestOptionsFromJSON(optionsJSON);
  }
  const opts = structuredClone(optionsJSON);
  opts.challenge = base64URLToBytes(opts.challenge);
  if (Array.isArray(opts.allowCredentials)) {
    opts.allowCredentials = opts.allowCredentials.map((desc) => ({
      ...desc,
      id: base64URLToBytes(desc.id),
    }));
  }
  decodePRFExtensionInputs(opts.extensions);
  return opts;
}

export function serializePublicKeyCredential(credential) {
  if (credential && typeof credential.toJSON === 'function') {
    return credential.toJSON();
  }
  const resp = credential.response || {};
  const payload = {
    id: credential.id,
    rawId: bytesToBase64URL(credential.rawId),
    type: credential.type || 'public-key',
    authenticatorAttachment: credential.authenticatorAttachment || undefined,
    response: {
      clientDataJSON: bytesToBase64URL(resp.clientDataJSON),
    },
  };
  if (resp.attestationObject) {
    payload.response.attestationObject = bytesToBase64URL(resp.attestationObject);
    if (typeof resp.getTransports === 'function') {
      payload.response.transports = resp.getTransports();
    }
  }
  if (resp.authenticatorData) {
    payload.response.authenticatorData = bytesToBase64URL(resp.authenticatorData);
    payload.response.signature = bytesToBase64URL(resp.signature);
    if (resp.userHandle && resp.userHandle.byteLength > 0) {
      payload.response.userHandle = bytesToBase64URL(resp.userHandle);
    }
  }
  const extRaw = typeof credential.getClientExtensionResults === 'function'
    ? credential.getClientExtensionResults()
    : credential.clientExtensionResults;
  if (extRaw && typeof extRaw === 'object' && Object.keys(extRaw).length > 0) {
    const extJSON = {};
    for (const [k, v] of Object.entries(extRaw)) {
      if (k === 'prf' && v && typeof v === 'object') {
        const prfOut = {};
        if (typeof v.enabled === 'boolean') prfOut.enabled = v.enabled;
        if (v.results && typeof v.results === 'object') {
          prfOut.results = {};
          if (v.results.first !== undefined) {
            prfOut.results.first = typeof v.results.first === 'string'
              ? v.results.first
              : bytesToBase64URL(v.results.first);
          }
          if (v.results.second !== undefined) {
            prfOut.results.second = typeof v.results.second === 'string'
              ? v.results.second
              : bytesToBase64URL(v.results.second);
          }
        }
        extJSON.prf = prfOut;
      } else {
        extJSON[k] = v;
      }
    }
    payload.clientExtensionResults = extJSON;
  }
  return payload;
}

export async function detectPasskeyCapabilities(pkc = globalThis.PublicKeyCredential) {
  if (!pkc) {
    return {
      supported: false,
      conditionalGet: false,
      passkeyPlatformAuthenticator: false,
      hybridTransport: false,
      signalUnknownCredential: false,
      signalAllAcceptedCredentials: false,
      signalCurrentUserDetails: false,
    };
  }
  let caps = {};
  if (typeof pkc.getClientCapabilities === 'function') {
    try {
      caps = (await pkc.getClientCapabilities()) || {};
    } catch {
      caps = {};
    }
  } else {
    const [uvpa, cond] = await Promise.all([
      typeof pkc.isUserVerifyingPlatformAuthenticatorAvailable === 'function'
        ? pkc.isUserVerifyingPlatformAuthenticatorAvailable().catch(() => false)
        : false,
      typeof pkc.isConditionalMediationAvailable === 'function'
        ? pkc.isConditionalMediationAvailable().catch(() => false)
        : false,
    ]);
    caps = {
      passkeyPlatformAuthenticator: Boolean(uvpa),
      conditionalGet: Boolean(cond),
    };
  }

  return {
    supported: true,
    conditionalGet: Boolean(caps.conditionalGet),
    passkeyPlatformAuthenticator: Boolean(
      caps.passkeyPlatformAuthenticator ?? caps.userVerifyingPlatformAuthenticator
    ),
    hybridTransport: Boolean(caps.hybridTransport),
    signalUnknownCredential: typeof pkc.signalUnknownCredential === 'function',
    signalAllAcceptedCredentials: typeof pkc.signalAllAcceptedCredentials === 'function',
    signalCurrentUserDetails: typeof pkc.signalCurrentUserDetails === 'function',
  };
}

export async function signalUnknownPasskey({ rpId, credentialId }, pkc = globalThis.PublicKeyCredential) {
  if (pkc && typeof pkc.signalUnknownCredential === 'function' && rpId && credentialId) {
    await pkc.signalUnknownCredential({
      rpId: String(rpId),
      credentialId: String(credentialId),
    });
    return true;
  }
  return false;
}

export async function signalAcceptedPasskeys(
  { rpId, userId, allAcceptedCredentialIds },
  pkc = globalThis.PublicKeyCredential
) {
  if (pkc && typeof pkc.signalAllAcceptedCredentials === 'function' && rpId && userId) {
    await pkc.signalAllAcceptedCredentials({
      rpId: String(rpId),
      userId: String(userId),
      allAcceptedCredentialIds: Array.isArray(allAcceptedCredentialIds)
        ? allAcceptedCredentialIds.map((id) => String(id))
        : [],
    });
    return true;
  }
  return false;
}

export async function signalUserDetailsUpdated(
  { rpId, userId, name, displayName },
  pkc = globalThis.PublicKeyCredential
) {
  if (pkc && typeof pkc.signalCurrentUserDetails === 'function' && rpId && userId) {
    await pkc.signalCurrentUserDetails({
      rpId: String(rpId),
      userId: String(userId),
      name: String(name || ''),
      displayName: String(displayName || name || ''),
    });
    return true;
  }
  return false;
}

export class PasskeyClient {
  constructor(options = {}) {
    this.basePath = String(options.basePath || '/auth').replace(/\/+$/, '');
    this.fetchImpl = options.fetch || globalThis.fetch?.bind(globalThis);
    this.credentialsContainer = options.credentials || globalThis.navigator?.credentials;
    this.publicKeyCredential = options.PublicKeyCredential || globalThis.PublicKeyCredential;
    this._conditionalAbort = null;
    this._conditionalCallbacks = null;
  }

  abortConditionalLogin() {
    if (this._conditionalAbort) {
      this._conditionalAbort.abort();
      this._conditionalAbort = null;
    }
  }

  async registerPasskey({ promotion = false, label = '', userVerification = '' } = {}) {
    const optRes = await this.fetchImpl(`${this.basePath}/passkeys/register/options`, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
      body: JSON.stringify({
        promotion: Boolean(promotion),
        label: String(label || ''),
        user_verification: String(userVerification || ''),
      }),
    });
    const optBody = await optRes.json();
    if (!optRes.ok) {
      throw new Error(optBody?.error || `Passkey options failed (${optRes.status})`);
    }

    const publicKey = parseCreationOptions(optBody);
    let credential;
    try {
      credential = await this.credentialsContainer.create({ publicKey });
    } catch (ceremonyErr) {
      if (ceremonyErr?.name === 'InvalidStateError') {
        const dupErr = new Error('A passkey already exists on this authenticator for your account.');
        dupErr.code = 'PASSKEY_ALREADY_EXISTS';
        dupErr.cause = ceremonyErr;
        throw dupErr;
      }
      if (ceremonyErr?.name === 'NotAllowedError' || ceremonyErr?.name === 'AbortError') {
        const cancelErr = new Error('Passkey creation was cancelled or dismissed.');
        cancelErr.code = 'PASSKEY_CANCELLED';
        cancelErr.cancelled = true;
        cancelErr.cause = ceremonyErr;
        throw cancelErr;
      }
      throw ceremonyErr;
    }

    const serialized = serializePublicKeyCredential(credential);
    if (label) {
      serialized.label = String(label);
    }

    const verifyRes = await this.fetchImpl(`${this.basePath}/passkeys/register/verify`, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
      body: JSON.stringify(serialized),
    });
    const verifyBody = await verifyRes.json();
    if (!verifyRes.ok) {
      throw new Error(verifyBody?.error || `Passkey verification failed (${verifyRes.status})`);
    }

    if (verifyBody.rp_id && verifyBody.user_id && Array.isArray(verifyBody.accepted_credential_ids)) {
      await signalAcceptedPasskeys(
        {
          rpId: verifyBody.rp_id,
          userId: verifyBody.user_id,
          allAcceptedCredentialIds: verifyBody.accepted_credential_ids,
        },
        this.publicKeyCredential
      );
    }
    return verifyBody;
  }

  async startConditionalLogin({ tenantId = '', onSuccess, onError } = {}) {
    const caps = await detectPasskeyCapabilities(this.publicKeyCredential);
    if (!caps.conditionalGet || !this.credentialsContainer) {
      return false;
    }
    this.abortConditionalLogin();
    this._conditionalCallbacks = { tenantId, onSuccess, onError };

    const abortController = new AbortController();
    this._conditionalAbort = abortController;

    const optRes = await this.fetchImpl(`${this.basePath}/passkeys/login/options`, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
      body: JSON.stringify({ tenant_id: tenantId }),
    });
    if (!optRes.ok) {
      return false;
    }
    const optBody = await optRes.json();
    const publicKey = parseRequestOptions(optBody);

    // Run conditional mediation asynchronously until user selects an autofill passkey or aborts.
    (async () => {
      let assertion;
      try {
        assertion = await this.credentialsContainer.get({
          publicKey,
          mediation: 'conditional',
          signal: abortController.signal,
        });
      } catch (err) {
        if (err?.name === 'AbortError' || err?.name === 'NotAllowedError') {
          return;
        }
        if (typeof onError === 'function') onError(err);
        return;
      }
      try {
        const result = await this._verifyAssertion(assertion);
        if (typeof onSuccess === 'function') onSuccess(result);
      } catch (verifyErr) {
        if (typeof onError === 'function') onError(verifyErr);
      }
    })();

    return true;
  }

  async signInWithPasskey({ tenantId = '', rememberMe = false } = {}) {
    const hadConditional = Boolean(this._conditionalAbort);
    const savedCallbacks = this._conditionalCallbacks;
    this.abortConditionalLogin();

    const optRes = await this.fetchImpl(`${this.basePath}/passkeys/login/options`, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
      body: JSON.stringify({ tenant_id: tenantId }),
    });
    const optBody = await optRes.json();
    if (!optRes.ok) {
      throw new Error(optBody?.error || `Passkey login options failed (${optRes.status})`);
    }

    const publicKey = parseRequestOptions(optBody);
    let assertion;
    try {
      assertion = await this.credentialsContainer.get({ publicKey });
    } catch (ceremonyErr) {
      if (
        hadConditional &&
        savedCallbacks &&
        (ceremonyErr?.name === 'NotAllowedError' || ceremonyErr?.name === 'AbortError')
      ) {
        // Re-arm conditional autofill so form autofill continues working after modal dismissal.
        void this.startConditionalLogin(savedCallbacks);
      }
      if (ceremonyErr?.name === 'NotAllowedError' || ceremonyErr?.name === 'AbortError') {
        const cancelErr = new Error('Passkey sign-in was cancelled.');
        cancelErr.code = 'PASSKEY_CANCELLED';
        cancelErr.cancelled = true;
        cancelErr.cause = ceremonyErr;
        throw cancelErr;
      }
      throw ceremonyErr;
    }

    return this._verifyAssertion(assertion, { rememberMe });
  }

  async _verifyAssertion(assertion, { rememberMe = false } = {}) {
    const serialized = serializePublicKeyCredential(assertion);
    const qs = rememberMe ? '?remember_me=true' : '';
    const verifyRes = await this.fetchImpl(`${this.basePath}/passkeys/login/verify${qs}`, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
      body: JSON.stringify(serialized),
    });
    const verifyBody = await verifyRes.json();

    if (verifyRes.status === 404) {
      await signalUnknownPasskey(
        {
          rpId: verifyBody?.rp_id,
          credentialId: verifyBody?.unknown_credential_id || serialized.id,
        },
        this.publicKeyCredential
      );
      const unkErr = new Error(verifyBody?.error || 'Passkey is no longer recognized by this application.');
      unkErr.code = 'PASSKEY_UNKNOWN_CREDENTIAL';
      throw unkErr;
    }

    if (!verifyRes.ok) {
      throw new Error(verifyBody?.error || `Passkey sign-in failed (${verifyRes.status})`);
    }
    return verifyBody;
  }

  async listAndSyncPasskeys() {
    const res = await this.fetchImpl(`${this.basePath}/passkeys`, {
      method: 'GET',
      credentials: 'same-origin',
      headers: { Accept: 'application/json' },
    });
    const body = await res.json();
    if (!res.ok) {
      throw new Error(body?.error || `Failed to load passkeys (${res.status})`);
    }
    if (body.rp_id && body.user_id && Array.isArray(body.accepted_credential_ids)) {
      await signalAcceptedPasskeys(
        {
          rpId: body.rp_id,
          userId: body.user_id,
          allAcceptedCredentialIds: body.accepted_credential_ids,
        },
        this.publicKeyCredential
      );
    }
    return body;
  }

  async renamePasskey(credentialId, label) {
    const res = await this.fetchImpl(
      `${this.basePath}/passkeys/${encodeURIComponent(credentialId)}`,
      {
        method: 'PATCH',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
        body: JSON.stringify({ label: String(label || '') }),
      }
    );
    const body = await res.json();
    if (!res.ok) {
      throw new Error(body?.error || `Failed to rename passkey (${res.status})`);
    }
    return body.passkey;
  }

  async deletePasskey(credentialId) {
    const res = await this.fetchImpl(
      `${this.basePath}/passkeys/${encodeURIComponent(credentialId)}`,
      {
        method: 'DELETE',
        credentials: 'same-origin',
        headers: { Accept: 'application/json' },
      }
    );
    const body = await res.json();
    if (!res.ok) {
      throw new Error(body?.error || `Failed to delete passkey (${res.status})`);
    }
    if (body.rp_id && body.user_id && Array.isArray(body.accepted_credential_ids)) {
      await signalAcceptedPasskeys(
        {
          rpId: body.rp_id,
          userId: body.user_id,
          allAcceptedCredentialIds: body.accepted_credential_ids,
        },
        this.publicKeyCredential
      );
    }
    return body;
  }
}
