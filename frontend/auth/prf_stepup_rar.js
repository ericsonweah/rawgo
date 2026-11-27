'use strict';

/**
 * @rawgo/frontend/auth/prf-stepup-rar (v1.13.0)
 *
 * Zero-dependency WebCrypto WebAuthn Level 3 `prf` Envelope Vault Key Hierarchy,
 * RFC 8785 JCS Canonical RFC 9396 Rich Authorization Requests (`RAR`) SHA-256 Digesting,
 * and RFC 9470 OAuth 2.0 Step-Up `WWW-Authenticate` Challenge Parsing.
 *
 * Wire-compatible bit-for-bit with `github.com/ericsonweah/rawgo/primitives/auth` `v0.14.0`.
 */

export const PRF_VAULT_ENVELOPE_VERSION = 'prf-vault-v1';
export const RAR_TYPE_FX_SETTLEMENT = 'urn:rawgo:fx:settlement';
export const RFC9470_INSUFFICIENT_AUTH_ERROR = 'insufficient_user_authentication';

const PRF_VAULT_SALT_DOMAIN = 'rawgo-webauthn-prf-vault-salt-v1\x00';
const PRF_VAULT_COMMIT_DOMAIN = 'rawgo-prf-commit-v1\x00';
const PRF_GCM_NONCE_BYTES = 12;
const PRF_GCM_TAG_BYTES = 16;
const PRF_MIN_DEK_BYTES = 16;
const PRF_MAX_DEK_BYTES = 512;

const MAX_RAR_ITEMS = 32;
const MAX_RAR_BYTES = 16 * 1024;
const MAX_RAR_DEPTH = 16;
const MAX_RAR_KEYS = 128;
const FORBIDDEN_RAR_KEYS = new Set(['__proto__', 'constructor', 'prototype']);
const OPTIONAL_RAR_ARRAY_FIELDS = new Set(['locations', 'actions', 'datatypes', 'privileges']);

const utf8Encoder = new TextEncoder();
const utf8Decoder = new TextDecoder('utf-8', { fatal: true });

function resolveWebCrypto(customCrypto) {
  const c = customCrypto || globalThis.crypto;
  if (!c || !c.subtle || typeof c.getRandomValues !== 'function') {
    throw new Error('WebCrypto API (crypto.subtle + crypto.getRandomValues) is required');
  }
  return c;
}

function toUint8Array(input, label) {
  if (input instanceof Uint8Array) {
    return new Uint8Array(input.buffer, input.byteOffset, input.byteLength);
  }
  if (input instanceof ArrayBuffer) {
    return new Uint8Array(input);
  }
  if (ArrayBuffer.isView(input)) {
    return new Uint8Array(input.buffer, input.byteOffset, input.byteLength);
  }
  throw new TypeError(`${label} must be a Uint8Array or ArrayBuffer`);
}

function isAllZeroBytes(bytes) {
  let acc = 0;
  for (let i = 0; i < bytes.byteLength; i++) {
    acc |= bytes[i];
  }
  return acc === 0;
}

function bytesToBase64Url(bytes) {
  const u8 = toUint8Array(bytes, 'bytes');
  let binary = '';
  const chunkSize = 0x8000;
  for (let i = 0; i < u8.length; i += chunkSize) {
    binary += String.fromCharCode(...u8.subarray(i, i + chunkSize));
  }
  return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '');
}

function base64UrlToBytes(str, label = 'base64url') {
  if (typeof str !== 'string' || str.length === 0 || !/^[A-Za-z0-9_-]+$/.test(str) || str.length % 4 === 1) {
    throw new Error(`Invalid ${label} encoding`);
  }
  const padded = str.replace(/-/g, '+').replace(/_/g, '/') + '='.repeat((4 - (str.length % 4)) % 4);
  const binary = atob(padded);
  const out = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) {
    out[i] = binary.charCodeAt(i);
  }
  return out;
}

function hasControlChars(str) {
  for (let i = 0; i < str.length; i++) {
    const code = str.charCodeAt(i);
    if (code <= 0x1f || (code >= 0x7f && code <= 0x9f)) {
      return true;
    }
  }
  return false;
}

function normalizePRFIdentifier(raw, { lower = false, stripBase64Pad = false, label = 'identifier' } = {}) {
  let str;
  if (raw instanceof Uint8Array || raw instanceof ArrayBuffer || ArrayBuffer.isView(raw)) {
    str = bytesToBase64Url(toUint8Array(raw, label));
  } else if (typeof raw === 'string') {
    str = raw.trim();
  } else {
    throw new TypeError(`${label} must be a non-empty string or byte array`);
  }
  if (stripBase64Pad) {
    str = str.replace(/=+$/g, '');
  }
  if (lower) {
    str = str.toLowerCase();
  }
  if (!str || str.length > 512 || hasControlChars(str)) {
    throw new Error(`Invalid ${label}`);
  }
  return str;
}

function normalizeEpoch(epoch) {
  if (epoch === undefined || epoch === null) {
    return 0n;
  }
  if (typeof epoch === 'bigint') {
    if (epoch < 0n || epoch > 0xffffffffffffffffn) {
      throw new RangeError('epoch must be an unsigned 64-bit integer');
    }
    return epoch;
  }
  if (typeof epoch !== 'number' || !Number.isSafeInteger(epoch) || epoch < 0) {
    throw new RangeError('epoch must be a non-negative safe integer or BigInt');
  }
  return BigInt(epoch);
}

function constantTimeStringEqual(a, b) {
  if (typeof a !== 'string' || typeof b !== 'string') return false;
  const ba = utf8Encoder.encode(a);
  const bb = utf8Encoder.encode(b);
  if (ba.byteLength !== bb.byteLength) return false;
  let diff = 0;
  for (let i = 0; i < ba.byteLength; i++) {
    diff |= ba[i] ^ bb[i];
  }
  return diff === 0;
}

function writeUint32BE(target, offset, value) {
  target[offset] = (value >>> 24) & 0xff;
  target[offset + 1] = (value >>> 16) & 0xff;
  target[offset + 2] = (value >>> 8) & 0xff;
  target[offset + 3] = value & 0xff;
}

function writeUint64BE(target, offset, bigVal) {
  const hi = Number((bigVal >> 32n) & 0xffffffffn);
  const lo = Number(bigVal & 0xffffffffn);
  writeUint32BE(target, offset, hi);
  writeUint32BE(target, offset + 4, lo);
}

async function computePRFVaultSalt(cryptoObj, rpId, credentialId, hasSecond, epochBig) {
  const prefixBytes = utf8Encoder.encode(PRF_VAULT_SALT_DOMAIN);
  const rpBytes = utf8Encoder.encode(rpId);
  const credBytes = utf8Encoder.encode(credentialId);

  const frame = new Uint8Array(
    prefixBytes.byteLength + 4 + rpBytes.byteLength + 4 + credBytes.byteLength + 1 + 8
  );
  let offset = 0;
  frame.set(prefixBytes, offset);
  offset += prefixBytes.byteLength;

  writeUint32BE(frame, offset, rpBytes.byteLength);
  offset += 4;
  frame.set(rpBytes, offset);
  offset += rpBytes.byteLength;

  writeUint32BE(frame, offset, credBytes.byteLength);
  offset += 4;
  frame.set(credBytes, offset);
  offset += credBytes.byteLength;

  frame[offset++] = hasSecond ? 1 : 0;
  writeUint64BE(frame, offset, epochBig);

  const digest = await cryptoObj.subtle.digest('SHA-256', frame);
  return new Uint8Array(digest);
}

function normalizeOptionalAADContext(additionalData) {
  if (additionalData === undefined || additionalData === null || additionalData === '') {
    return '';
  }
  if (typeof additionalData === 'string') {
    return bytesToBase64Url(utf8Encoder.encode(additionalData));
  }
  const bytes = toUint8Array(additionalData, 'additionalData');
  if (bytes.byteLength === 0) {
    return '';
  }
  return bytesToBase64Url(bytes);
}

function buildPRFCanonicalAADBytes(rpId, credentialId, vaultId, epochStr, keySetId, aadContextB64) {
  const base = `rawgo-prf-dek-wrap-v1|rp=${rpId}|cred=${credentialId}|vault=${vaultId}|epoch=${epochStr}|ks=${keySetId}`;
  const full = aadContextB64 ? `${base}|ctx=${aadContextB64}` : base;
  return utf8Encoder.encode(full);
}

function buildPRFCommitmentFrame(aadBytes, nonceBytes, ciphertextBytes) {
  const prefixBytes = utf8Encoder.encode(PRF_VAULT_COMMIT_DOMAIN);
  const total =
    prefixBytes.byteLength +
    4 + aadBytes.byteLength +
    4 + nonceBytes.byteLength +
    4 + ciphertextBytes.byteLength;
  const frame = new Uint8Array(total);
  let offset = 0;

  frame.set(prefixBytes, offset);
  offset += prefixBytes.byteLength;

  writeUint32BE(frame, offset, aadBytes.byteLength);
  offset += 4;
  frame.set(aadBytes, offset);
  offset += aadBytes.byteLength;

  writeUint32BE(frame, offset, nonceBytes.byteLength);
  offset += 4;
  frame.set(nonceBytes, offset);
  offset += nonceBytes.byteLength;

  writeUint32BE(frame, offset, ciphertextBytes.byteLength);
  offset += 4;
  frame.set(ciphertextBytes, offset);

  return frame;
}

/**
 * Derives domain-separated AES-GCM-256 Key-Encryption Key (`kek`) and HMAC-SHA-256
 * key-commitment key (`commitmentKey`) from WebAuthn Level 3 `prf` extension output(s)
 * via WebCrypto `HKDF-SHA-256`, matching Go `DeriveWebAuthnPRFVaultKeySet` bit-for-bit.
 *
 * @param {Uint8Array | ArrayBuffer | { first: Uint8Array | ArrayBuffer, second?: Uint8Array | ArrayBuffer }} prfOutputBytes
 * @param {object} options
 * @param {string} options.rpId
 * @param {string | Uint8Array | ArrayBuffer} options.credentialId
 * @param {number | bigint} [options.epoch=0]
 * @param {Uint8Array | ArrayBuffer | null} [options.prfSecondOutputBytes=null]
 * @param {boolean} [options.extractable=false]
 * @param {Crypto} [options.crypto]
 */
export async function derivePRFVaultKeys(prfOutputBytes, options = {}) {
  const cryptoObj = resolveWebCrypto(options?.crypto);
  if (!options || typeof options !== 'object') {
    throw new TypeError('derivePRFVaultKeys requires { rpId, credentialId, epoch } options');
  }

  let firstRaw = prfOutputBytes;
  let secondRaw = options.prfSecondOutputBytes ?? null;
  if (
    prfOutputBytes &&
    typeof prfOutputBytes === 'object' &&
    !(prfOutputBytes instanceof Uint8Array) &&
    !(prfOutputBytes instanceof ArrayBuffer) &&
    !ArrayBuffer.isView(prfOutputBytes) &&
    'first' in prfOutputBytes
  ) {
    firstRaw = prfOutputBytes.first;
    if (secondRaw === null && prfOutputBytes.second !== undefined) {
      secondRaw = prfOutputBytes.second;
    }
  }

  const firstBytes = toUint8Array(firstRaw, 'prfOutputBytes');
  if (firstBytes.byteLength !== 32 || isAllZeroBytes(firstBytes)) {
    throw new Error('prfOutputBytes must be 32 non-zero bytes');
  }

  let secondBytes = null;
  if (secondRaw !== null && secondRaw !== undefined) {
    const candidate = toUint8Array(secondRaw, 'prfSecondOutputBytes');
    if (candidate.byteLength > 0) {
      if (candidate.byteLength !== 32 || isAllZeroBytes(candidate)) {
        throw new Error('prfSecondOutputBytes must be empty or 32 non-zero bytes');
      }
      secondBytes = candidate;
    }
  }

  const rpId = normalizePRFIdentifier(options.rpId, { lower: true, label: 'rpId' });
  const credentialId = normalizePRFIdentifier(options.credentialId, {
    lower: false,
    stripBase64Pad: true,
    label: 'credentialId',
  });
  const epochBig = normalizeEpoch(options.epoch ?? 0);
  const epochStr = epochBig.toString(10);
  const hasSecondOutput = secondBytes !== null;
  const extractable = Boolean(options.extractable);

  const ikm = new Uint8Array(hasSecondOutput ? 64 : 32);
  ikm.set(firstBytes, 0);
  if (secondBytes) {
    ikm.set(secondBytes, 32);
  }

  try {
    const salt = await computePRFVaultSalt(cryptoObj, rpId, credentialId, hasSecondOutput, epochBig);
    const hkdfMasterKey = await cryptoObj.subtle.importKey(
      'raw',
      ikm,
      'HKDF',
      false,
      ['deriveKey', 'deriveBits']
    );

    const kekInfo = utf8Encoder.encode(
      `rawgo-webauthn-prf-vault-v1|kek|rp=${rpId}|cred=${credentialId}|epoch=${epochStr}`
    );
    const commitInfo = utf8Encoder.encode(
      `rawgo-webauthn-prf-vault-v1|commit-hmac|rp=${rpId}|cred=${credentialId}|epoch=${epochStr}`
    );
    const idInfo = utf8Encoder.encode(
      `rawgo-webauthn-prf-vault-v1|keyset-id|rp=${rpId}|cred=${credentialId}|epoch=${epochStr}`
    );

    const [kek, commitmentKey, idBits] = await Promise.all([
      cryptoObj.subtle.deriveKey(
        { name: 'HKDF', hash: 'SHA-256', salt, info: kekInfo },
        hkdfMasterKey,
        { name: 'AES-GCM', length: 256 },
        extractable,
        ['encrypt', 'decrypt']
      ),
      cryptoObj.subtle.deriveKey(
        { name: 'HKDF', hash: 'SHA-256', salt, info: commitInfo },
        hkdfMasterKey,
        { name: 'HMAC', hash: 'SHA-256', length: 256 },
        extractable,
        ['sign', 'verify']
      ),
      cryptoObj.subtle.deriveBits(
        { name: 'HKDF', hash: 'SHA-256', salt, info: idInfo },
        hkdfMasterKey,
        128
      ),
    ]);

    const keySetId = bytesToBase64Url(new Uint8Array(idBits));
    const epochNumber = epochBig <= BigInt(Number.MAX_SAFE_INTEGER) ? Number(epochBig) : epochStr;

    return Object.freeze({
      keySetId,
      rpId,
      credentialId,
      epoch: epochNumber,
      epochBigInt: epochBig,
      hasSecondOutput,
      kek,
      commitmentKey,
    });
  } finally {
    ikm.fill(0);
  }
}

/**
 * Wraps a per-vault Data Encryption Key (`dekBytes`) with AES-256-GCM + authenticated AAD
 * and an HMAC-SHA-256 key-commitment tag.
 *
 * @param {Awaited<ReturnType<typeof derivePRFVaultKeys>>} vaultKeys
 * @param {Uint8Array | ArrayBuffer} dekBytes
 * @param {object} [options]
 * @param {string} [options.vaultId='default']
 * @param {Uint8Array | ArrayBuffer | string | null} [options.additionalData=null]
 * @param {Uint8Array | ArrayBuffer | null} [options.nonce=null]
 * @param {Crypto} [options.crypto]
 */
export async function wrapVaultDEKWithPRF(vaultKeys, dekBytes, options = {}) {
  const cryptoObj = resolveWebCrypto(options?.crypto);
  if (!vaultKeys || typeof vaultKeys !== 'object' || !vaultKeys.kek || !vaultKeys.commitmentKey) {
    throw new TypeError('wrapVaultDEKWithPRF requires a valid vaultKeys descriptor from derivePRFVaultKeys');
  }

  const dek = toUint8Array(dekBytes, 'dekBytes');
  if (dek.byteLength < PRF_MIN_DEK_BYTES || dek.byteLength > PRF_MAX_DEK_BYTES || isAllZeroBytes(dek)) {
    throw new RangeError(`dekBytes must be ${PRF_MIN_DEK_BYTES}..${PRF_MAX_DEK_BYTES} non-zero bytes`);
  }

  const vaultId = normalizePRFIdentifier(options.vaultId ?? 'default', { label: 'vaultId' });
  const epochBig = normalizeEpoch(vaultKeys.epochBigInt ?? vaultKeys.epoch ?? 0);
  const epochStr = epochBig.toString(10);
  const aadContextB64 = normalizeOptionalAADContext(options.additionalData);

  let nonce;
  if (options.nonce !== undefined && options.nonce !== null) {
    nonce = toUint8Array(options.nonce, 'nonce');
    if (nonce.byteLength !== PRF_GCM_NONCE_BYTES) {
      throw new RangeError(`AES-GCM nonce must be ${PRF_GCM_NONCE_BYTES} bytes`);
    }
  } else {
    nonce = new Uint8Array(PRF_GCM_NONCE_BYTES);
    cryptoObj.getRandomValues(nonce);
  }

  const aadBytes = buildPRFCanonicalAADBytes(
    vaultKeys.rpId,
    vaultKeys.credentialId,
    vaultId,
    epochStr,
    vaultKeys.keySetId,
    aadContextB64
  );

  const encryptedBuf = await cryptoObj.subtle.encrypt(
    {
      name: 'AES-GCM',
      iv: nonce,
      additionalData: aadBytes,
      tagLength: 128,
    },
    vaultKeys.kek,
    dek
  );
  const ciphertext = new Uint8Array(encryptedBuf);

  const commitFrame = buildPRFCommitmentFrame(aadBytes, nonce, ciphertext);
  const commitBuf = await cryptoObj.subtle.sign('HMAC', vaultKeys.commitmentKey, commitFrame);
  const commitment = new Uint8Array(commitBuf);

  const envelope = {
    v: PRF_VAULT_ENVELOPE_VERSION,
    vault_id: vaultId,
    rp_id: vaultKeys.rpId,
    credential_id: vaultKeys.credentialId,
    epoch: epochBig <= BigInt(Number.MAX_SAFE_INTEGER) ? Number(epochBig) : epochStr,
    keyset_id: vaultKeys.keySetId,
    nonce: bytesToBase64Url(nonce),
    ciphertext: bytesToBase64Url(ciphertext),
    commitment: bytesToBase64Url(commitment),
  };
  if (aadContextB64) {
    envelope.aad_context = aadContextB64;
  }
  return envelope;
}

function decodeEnvelopeBytesField(field, label) {
  if (field instanceof Uint8Array || field instanceof ArrayBuffer || ArrayBuffer.isView(field)) {
    return toUint8Array(field, label);
  }
  if (typeof field === 'string') {
    return base64UrlToBytes(field, label);
  }
  throw new Error(`Invalid envelope ${label}`);
}

/**
 * Verifies the HMAC-SHA-256 key commitment, metadata bindings, and AES-256-GCM authentication tag
 * of a PRF-wrapped envelope before returning the unwrapped per-vault DEK `Uint8Array`.
 *
 * @param {Awaited<ReturnType<typeof derivePRFVaultKeys>>} vaultKeys
 * @param {object} envelope
 * @param {object} [options]
 * @param {string | null} [options.vaultId=null]
 * @param {Uint8Array | ArrayBuffer | string | null} [options.additionalData=null]
 * @param {Crypto} [options.crypto]
 */
export async function unwrapVaultDEKWithPRF(vaultKeys, envelope, options = {}) {
  const cryptoObj = resolveWebCrypto(options?.crypto);
  if (!vaultKeys || typeof vaultKeys !== 'object' || !vaultKeys.kek || !vaultKeys.commitmentKey) {
    throw new TypeError('unwrapVaultDEKWithPRF requires a valid vaultKeys descriptor');
  }
  if (!envelope || typeof envelope !== 'object' || envelope.v !== PRF_VAULT_ENVELOPE_VERSION) {
    throw new Error('Invalid or unsupported PRF vault envelope version');
  }

  const expectedVaultId = options.vaultId !== undefined && options.vaultId !== null
    ? normalizePRFIdentifier(options.vaultId, { label: 'vaultId' })
    : normalizePRFIdentifier(envelope.vault_id, { label: 'envelope.vault_id' });

  const envEpochBig = normalizeEpoch(envelope.epoch);
  const keyEpochBig = normalizeEpoch(vaultKeys.epochBigInt ?? vaultKeys.epoch ?? 0);

  if (
    envEpochBig !== keyEpochBig ||
    !constantTimeStringEqual(String(envelope.vault_id || ''), expectedVaultId) ||
    !constantTimeStringEqual(String(envelope.rp_id || ''), vaultKeys.rpId) ||
    !constantTimeStringEqual(String(envelope.credential_id || ''), vaultKeys.credentialId) ||
    !constantTimeStringEqual(String(envelope.keyset_id || ''), vaultKeys.keySetId)
  ) {
    throw new Error('PRF vault envelope metadata mismatch');
  }

  const callerAADContext = normalizeOptionalAADContext(options.additionalData);
  const envAADContext = typeof envelope.aad_context === 'string' ? envelope.aad_context : '';
  if (options.additionalData !== undefined && options.additionalData !== null) {
    if (!constantTimeStringEqual(envAADContext, callerAADContext)) {
      throw new Error('PRF vault envelope AAD context mismatch');
    }
  } else if (envAADContext !== '') {
    // Caller omitted additionalData when envelope bound explicit additionalData -> fail closed!
    throw new Error('PRF vault envelope requires matching additionalData context');
  }

  const nonce = decodeEnvelopeBytesField(envelope.nonce, 'nonce');
  const ciphertext = decodeEnvelopeBytesField(envelope.ciphertext, 'ciphertext');
  const commitment = decodeEnvelopeBytesField(envelope.commitment, 'commitment');

  if (
    nonce.byteLength !== PRF_GCM_NONCE_BYTES ||
    ciphertext.byteLength < PRF_MIN_DEK_BYTES + PRF_GCM_TAG_BYTES ||
    commitment.byteLength !== 32
  ) {
    throw new Error('Invalid PRF vault envelope binary field lengths');
  }

  const aadBytes = buildPRFCanonicalAADBytes(
    vaultKeys.rpId,
    vaultKeys.credentialId,
    expectedVaultId,
    keyEpochBig.toString(10),
    vaultKeys.keySetId,
    envAADContext
  );

  const commitFrame = buildPRFCommitmentFrame(aadBytes, nonce, ciphertext);
  const commitValid = await cryptoObj.subtle.verify('HMAC', vaultKeys.commitmentKey, commitment, commitFrame);
  if (!commitValid) {
    throw new Error('PRF vault envelope key-commitment verification failed');
  }

  let plaintextBuf;
  try {
    plaintextBuf = await cryptoObj.subtle.decrypt(
      {
        name: 'AES-GCM',
        iv: nonce,
        additionalData: aadBytes,
        tagLength: 128,
      },
      vaultKeys.kek,
      ciphertext
    );
  } catch {
    throw new Error('PRF vault envelope AES-GCM authentication failed');
  }

  return new Uint8Array(plaintextBuf);
}

// ============================================================================
// RFC 8785 (JCS) Canonical RFC 9396 RAR Serialization & SHA-256 Digest
// ============================================================================

function compareUTF16CodeUnits(a, b) {
  if (a === b) return 0;
  return a < b ? -1 : 1;
}

function validateCleanRARString(str, maxLen = MAX_RAR_BYTES) {
  if (typeof str !== 'string' || str.length > maxLen || str.includes('\x00')) {
    throw new Error('Invalid RAR string value');
  }
  // Ensure well-formed UTF-16 without lone surrogates (ES2024 isWellFormed when available)
  if (typeof str.isWellFormed === 'function' && !str.isWellFormed()) {
    throw new Error('RAR string contains unpaired UTF-16 surrogate');
  }
}

function serializeJCSString(str) {
  validateCleanRARString(str);
  return JSON.stringify(str);
}

function serializeJCSValue(val, depth) {
  if (depth > MAX_RAR_DEPTH) {
    throw new Error('RAR authorization_details exceeds maximum nesting depth');
  }
  if (val === null) {
    return 'null';
  }
  const t = typeof val;
  if (t === 'boolean') {
    return val ? 'true' : 'false';
  }
  if (t === 'string') {
    return serializeJCSString(val);
  }
  if (t === 'bigint') {
    return val.toString(10);
  }
  if (t === 'number') {
    if (!Number.isFinite(val)) {
      throw new Error('Non-finite number is forbidden in RAR authorization_details');
    }
    if (Object.is(val, -0) || val === 0) {
      return '0';
    }
    // Native ECMAScript Number.prototype.toString(10) IS the normative RFC 8785 §3.2.2.3 formatter!
    return Number(val).toString(10);
  }
  if (Array.isArray(val)) {
    if (val.length > MAX_RAR_KEYS) {
      throw new Error('RAR array exceeds maximum item count');
    }
    const parts = new Array(val.length);
    for (let i = 0; i < val.length; i++) {
      if (val[i] === undefined || typeof val[i] === 'function' || typeof val[i] === 'symbol') {
        throw new Error('Unsupported value inside RAR array');
      }
      parts[i] = serializeJCSValue(val[i], depth + 1);
    }
    return `[${parts.join(',')}]`;
  }
  if (t === 'object') {
    const proto = Object.getPrototypeOf(val);
    if (proto !== Object.prototype && proto !== null) {
      throw new Error('RAR object values must be plain JSON objects');
    }
    const rawKeys = Object.keys(val);
    if (rawKeys.length > MAX_RAR_KEYS) {
      throw new Error('RAR object exceeds maximum property count');
    }
    const filteredKeys = [];
    for (const key of rawKeys) {
      if (!key || key.length > 128 || FORBIDDEN_RAR_KEYS.has(key) || hasControlChars(key)) {
        throw new Error(`Forbidden or invalid RAR object key "${key}"`);
      }
      const propVal = val[key];
      if (propVal === undefined) continue;
      filteredKeys.push(key);
    }
    filteredKeys.sort(compareUTF16CodeUnits);
    const props = new Array(filteredKeys.length);
    for (let i = 0; i < filteredKeys.length; i++) {
      const k = filteredKeys[i];
      props[i] = `${serializeJCSString(k)}:${serializeJCSValue(val[k], depth + 1)}`;
    }
    return `{${props.join(',')}}`;
  }
  throw new Error(`Unsupported RAR value type "${t}"`);
}

function normalizeSingleRARDetail(item) {
  if (!item || typeof item !== 'object' || Array.isArray(item)) {
    throw new Error('Each authorization_details entry must be a plain object');
  }
  const proto = Object.getPrototypeOf(item);
  if (proto !== Object.prototype && proto !== null) {
    throw new Error('Each authorization_details entry must be a plain object');
  }
  const rawType = item.type;
  if (typeof rawType !== 'string' || rawType.trim() === '' || rawType.trim() !== rawType || rawType.length > 256 || hasControlChars(rawType)) {
    throw new Error('Each authorization_details entry requires a clean non-empty type');
  }

  const flat = Object.create(null);
  // Support Go-style `{ type, fields: { ... } }` as well as flat RFC 9396 JSON objects
  if (item.fields && typeof item.fields === 'object' && !Array.isArray(item.fields)) {
    for (const [fk, fv] of Object.entries(item.fields)) {
      if (FORBIDDEN_RAR_KEYS.has(fk)) {
        throw new Error(`Forbidden RAR key "${fk}"`);
      }
      if (fv !== undefined) {
        flat[fk] = fv;
      }
    }
  }

  for (const key of Object.keys(item)) {
    if (key === 'fields') continue;
    if (FORBIDDEN_RAR_KEYS.has(key)) {
      throw new Error(`Forbidden RAR key "${key}"`);
    }
    const v = item[key];
    if (v === undefined) continue;
    if (OPTIONAL_RAR_ARRAY_FIELDS.has(key)) {
      if (!Array.isArray(v)) {
        throw new Error(`RAR standard field "${key}" must be an array of strings`);
      }
      if (v.length === 0) {
        continue;
      }
      for (const s of v) {
        if (typeof s !== 'string' || !s || s.trim() !== s || s.length > 512 || hasControlChars(s)) {
          throw new Error(`Invalid item inside RAR "${key}" array`);
        }
      }
      flat[key] = v;
      continue;
    }
    if (key === 'identifier') {
      if (typeof v !== 'string' || hasControlChars(v) || v.length > 512) {
        throw new Error('Invalid RAR identifier');
      }
      if (v === '') {
        continue;
      }
      flat.identifier = v;
      continue;
    }
    flat[key] = v;
  }
  flat.type = rawType;
  return flat;
}

/**
 * Canonicalizes RFC 9396 `authorization_details` into an RFC 8785 (JCS) deterministic JSON string,
 * matching Go `auth.CanonicalizeRARAuthorizationDetails` bit-for-bit.
 *
 * @param {Array<Record<string, any>> | string} details
 * @returns {string}
 */
export function canonicalizeRARAuthorizationDetails(details) {
  let parsed = details;
  if (typeof details === 'string') {
    if (!details.trim() || details.length > MAX_RAR_BYTES) {
      throw new Error('Invalid or oversized RAR JSON string');
    }
    parsed = JSON.parse(details);
  }
  if (!Array.isArray(parsed) || parsed.length === 0 || parsed.length > MAX_RAR_ITEMS) {
    throw new Error(`authorization_details must be a non-empty array of 1..${MAX_RAR_ITEMS} objects`);
  }
  const normalized = parsed.map(normalizeSingleRARDetail);
  const canonical = serializeJCSValue(normalized, 0);
  const utf8Bytes = utf8Encoder.encode(canonical);
  if (utf8Bytes.byteLength > MAX_RAR_BYTES) {
    throw new Error('Canonical RAR authorization_details exceeds 16 KiB limit');
  }
  // Verify valid UTF-8 round-trip
  utf8Decoder.decode(utf8Bytes);
  return canonical;
}

/**
 * Computes the unpadded Base64URL SHA-256 digest of RFC 8785 canonicalized `authorization_details`,
 * matching Go `auth.ComputeRARDigestBase64URL` (`rar_sha256` / `rar_hash`) bit-for-bit.
 *
 * @param {Array<Record<string, any>> | string} details
 * @param {{ crypto?: Crypto }} [options]
 * @returns {Promise<string>}
 */
export async function computeRARDigestBase64Url(details, options = {}) {
  const cryptoObj = resolveWebCrypto(options?.crypto);
  const canonical = canonicalizeRARAuthorizationDetails(details);
  const digestBuf = await cryptoObj.subtle.digest('SHA-256', utf8Encoder.encode(canonical));
  return bytesToBase64Url(new Uint8Array(digestBuf));
}

// ============================================================================
// RFC 9470 Step-Up Authentication `WWW-Authenticate` Challenge Parser
// ============================================================================

function parseAuthParamsSegment(paramStr) {
  const params = Object.create(null);
  let i = 0;
  const n = paramStr.length;
  while (i < n) {
    while (i < n && (paramStr[i] === ' ' || paramStr[i] === '\t' || paramStr[i] === ',')) i++;
    if (i >= n) break;

    const keyStart = i;
    while (i < n && paramStr[i] !== '=' && paramStr[i] !== ',' && paramStr[i] !== ' ' && paramStr[i] !== '\t') {
      i++;
    }
    const key = paramStr.slice(keyStart, i).trim().toLowerCase();
    while (i < n && (paramStr[i] === ' ' || paramStr[i] === '\t')) i++;
    if (i >= n || paramStr[i] !== '=') {
      while (i < n && paramStr[i] !== ',') i++;
      continue;
    }
    i++; // '='
    while (i < n && (paramStr[i] === ' ' || paramStr[i] === '\t')) i++;
    if (i >= n) break;

    let value = '';
    if (paramStr[i] === '"') {
      i++;
      let closed = false;
      while (i < n) {
        if (paramStr[i] === '\\' && i + 1 < n) {
          i++;
          value += paramStr[i++];
          continue;
        }
        if (paramStr[i] === '"') {
          i++;
          closed = true;
          break;
        }
        value += paramStr[i++];
      }
      if (!closed) {
        return null;
      }
    } else {
      const valStart = i;
      while (i < n && paramStr[i] !== ',' && paramStr[i] !== ' ' && paramStr[i] !== '\t') {
        i++;
      }
      value = paramStr.slice(valStart, i);
    }

    if (key && !FORBIDDEN_RAR_KEYS.has(key)) {
      params[key] = value;
    }
    while (i < n && paramStr[i] !== ',') i++;
  }
  return params;
}

function splitWWWAuthenticateChallenges(header) {
  // Split multiple challenges (e.g. `Basic realm="x", Bearer error="insufficient_user_authentication", ...`)
  // without splitting on commas between auth-params of the same challenge.
  const challenges = [];
  const schemeRegex = /(?:^|,\s*)([A-Za-z][A-Za-z0-9!#$&\-^_`|~]*)\s+(?=[A-Za-z0-9_-]+\s*=)/g;
  const matches = [];
  let inQuotes = false;
  for (let idx = 0; idx < header.length; idx++) {
    if (header[idx] === '\\' && inQuotes) {
      idx++;
      continue;
    }
    if (header[idx] === '"') {
      inQuotes = !inQuotes;
    }
  }
  if (inQuotes) {
    return [];
  }

  let match;
  while ((match = schemeRegex.exec(header)) !== null) {
    // Ensure match offset is outside quotes
    let quotesBefore = 0;
    for (let k = 0; k < match.index; k++) {
      if (header[k] === '\\') {
        k++;
        continue;
      }
      if (header[k] === '"') quotesBefore++;
    }
    if (quotesBefore % 2 === 0) {
      const tokenStart = match[0].startsWith(',') ? match.index + match[0].indexOf(match[1]) : match.index;
      matches.push({ scheme: match[1], tokenStart, paramsStart: schemeRegex.lastIndex });
    }
  }

  for (let m = 0; m < matches.length; m++) {
    const cur = matches[m];
    const end = m + 1 < matches.length
      ? header.lastIndexOf(',', matches[m + 1].tokenStart)
      : header.length;
    challenges.push({
      scheme: cur.scheme,
      paramStr: header.slice(cur.paramsStart, end).trim(),
    });
  }
  return challenges;
}

/**
 * Parses an HTTP `WWW-Authenticate` header for RFC 9470 Step-Up Authentication challenges,
 * extracting `insufficient_user_authentication`, `acr_values`, `max_age`, `scope`, and `error_description`.
 * Returns `null` when the header is missing, malformed, or not an RFC 9470 step-up challenge.
 *
 * @param {string | null | undefined} headerValue
 */
export function parseRFC9470WWWAuthenticate(headerValue) {
  if (typeof headerValue !== 'string') {
    return null;
  }
  const trimmed = headerValue.trim();
  if (!trimmed || trimmed.length > 8192 || /[\r\n\x00]/.test(trimmed)) {
    return null;
  }

  const challenges = splitWWWAuthenticateChallenges(trimmed);
  for (const ch of challenges) {
    if (!/^(Bearer|DPoP)$/i.test(ch.scheme)) {
      continue;
    }
    const params = parseAuthParamsSegment(ch.paramStr);
    if (!params || params.error !== RFC9470_INSUFFICIENT_AUTH_ERROR) {
      continue;
    }

    let maxAge = null;
    if (params.max_age !== undefined && String(params.max_age).trim() !== '') {
      const rawMaxAge = String(params.max_age).trim();
      if (!/^\d+$/.test(rawMaxAge)) {
        return null;
      }
      const parsedInt = Number.parseInt(rawMaxAge, 10);
      if (!Number.isSafeInteger(parsedInt) || parsedInt < 0) {
        return null;
      }
      maxAge = parsedInt;
    }

    const acrValues = params.acr_values
      ? String(params.acr_values).trim().split(/\s+/).filter(Boolean)
      : [];
    const scope = params.scope !== undefined && String(params.scope).trim() !== ''
      ? String(params.scope).trim()
      : null;
    const scopes = scope ? scope.split(/\s+/).filter(Boolean) : [];
    const realm = params.realm !== undefined && String(params.realm).trim() !== ''
      ? String(params.realm)
      : null;
    const errorDescription = params.error_description !== undefined && String(params.error_description) !== ''
      ? String(params.error_description)
      : null;

    return {
      scheme: ch.scheme,
      realm,
      error: RFC9470_INSUFFICIENT_AUTH_ERROR,
      isStepUpRequired: true,
      acrValues,
      acr_values: acrValues,
      maxAge,
      max_age: maxAge,
      scope,
      scopes,
      errorDescription,
      error_description: errorDescription,
    };
  }

  return null;
}
