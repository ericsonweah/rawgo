'use strict';

/**
 * @rawgo/frontend/crypto/mls-treekem-ratchet (v1.15.0)
 *
 * Pure zero-dependency Vanilla ES2022+ & WebCrypto (`globalThis.crypto.subtle`) implementation of:
 *   1. RFC 9420 Appendix C Left-Balanced Binary Ratchet Tree Geometry
 *      (`treeKEMNodeWidth`, `treeKEMLevel`, `treeKEMRoot`, `treeKEMLeft`, `treeKEMRight`,
 *      `treeKEMParent`, `treeKEMSibling`, `treeKEMDirectPath`, `treeKEMCopath`, `treeKEMResolution`)
 *   2. RFC 9420 §7.4 & §8 MLS `TreeKEM` Path-Secret Ratchet & Epoch Key Schedule
 *      (`hkdfExtractSHA256`, `hkdfExpandSHA256`, `mlsExpandWithLabel`, `mlsDeriveSecret`,
 *      `deriveTreeKEMPathSecrets`, `deriveMLSEpochSecrets`)
 *   3. Forward-Secret `DoubleRatchetClient` (`ECDH` P-256 + `HKDF` SHA-256 + `AES-GCM` 256-bit)
 *      with bounded out-of-order skipped-key ring, header-bound AAD authentication, atomic rollback
 *      on tampered ciphertexts, and immediate key zeroization for forward & post-compromise security.
 */

const SHA256_BYTES = 32;
const AES256_KEY_BYTES = 32;
const AES_GCM_IV_BYTES = 12;
const P256_RAW_PUBKEY_BYTES = 65;

const DEFAULT_MAX_SKIP_PER_CHAIN = 256;
const DEFAULT_MAX_SKIPPED_RING_KEYS = 512;
const DEFAULT_DR_ROOT_INFO = 'RawGo-DoubleRatchet-Root-v1';
const DEFAULT_DR_MSG_INFO = 'RawGo-DoubleRatchet-MsgAEAD-v1';

const utf8Encoder = new TextEncoder();
const utf8Decoder = new TextDecoder('utf-8', { fatal: true });

function resolveCrypto(cryptoOverride) {
  const c = cryptoOverride || globalThis.crypto;
  if (!c || !c.subtle || typeof c.getRandomValues !== 'function') {
    throw new Error('WebCrypto API (globalThis.crypto.subtle + getRandomValues) is required');
  }
  return c;
}

function toUint8Array(input) {
  if (input instanceof Uint8Array) return input;
  if (input instanceof ArrayBuffer) return new Uint8Array(input);
  if (ArrayBuffer.isView(input)) {
    return new Uint8Array(input.buffer, input.byteOffset, input.byteLength);
  }
  if (typeof input === 'string') return utf8Encoder.encode(input);
  throw new TypeError('Expected Uint8Array, ArrayBuffer, or string');
}

function concatBytes(...chunks) {
  let total = 0;
  for (const c of chunks) total += c.byteLength;
  const out = new Uint8Array(total);
  let offset = 0;
  for (const c of chunks) {
    out.set(c, offset);
    offset += c.byteLength;
  }
  return out;
}

function bytesToHex(u8) {
  let out = '';
  for (let i = 0; i < u8.byteLength; i++) {
    out += u8[i].toString(16).padStart(2, '0');
  }
  return out;
}

function bytesToBase64URL(bytes) {
  const u8 = toUint8Array(bytes);
  let bin = '';
  for (let i = 0; i < u8.byteLength; i++) {
    bin += String.fromCharCode(u8[i]);
  }
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '');
}

function base64URLToBytes(b64u) {
  if (typeof b64u !== 'string' || b64u.length === 0) {
    throw new TypeError('Expected non-empty base64url string');
  }
  const clean = b64u.trim().replace(/=+$/g, '');
  if (!/^[A-Za-z0-9_-]+$/.test(clean) || clean.length % 4 === 1) {
    throw new Error('Malformed base64url string');
  }
  const b64 = clean.replace(/-/g, '+').replace(/_/g, '/');
  const padded = b64 + '='.repeat((4 - (b64.length % 4)) % 4);
  const bin = atob(padded);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

function constantTimeEqualBytes(a, b) {
  if (!(a instanceof Uint8Array) || !(b instanceof Uint8Array)) return false;
  if (a.byteLength !== b.byteLength) return false;
  let diff = 0;
  for (let i = 0; i < a.byteLength; i++) diff |= a[i] ^ b[i];
  return diff === 0;
}

function zeroizeBytes(buf) {
  if (buf instanceof Uint8Array) {
    buf.fill(0);
  }
}

// ============================================================================
// 1. RFC 9420 Appendix C Left-Balanced Binary Tree Indexing Math
// ============================================================================

function assertPositiveLeafCount(leafCount) {
  if (!Number.isInteger(leafCount) || leafCount < 1 || leafCount > 0x20000000) {
    throw new RangeError(`Invalid TreeKEM leafCount: ${leafCount}`);
  }
}

function assertValidNodeIndex(nodeIndex, leafCount) {
  const width = treeKEMNodeWidth(leafCount);
  if (!Number.isInteger(nodeIndex) || nodeIndex < 0 || nodeIndex >= width) {
    throw new RangeError(`Node index ${nodeIndex} out of bounds for width ${width} (leafCount=${leafCount})`);
  }
}

/**
 * Converts a 0-based group member `leafIndex` into its in-order array `nodeIndex` (`2 * leafIndex`).
 *
 * @param {number} leafIndex
 * @returns {number}
 */
export function leafToNodeIndex(leafIndex) {
  if (!Number.isInteger(leafIndex) || leafIndex < 0) {
    throw new RangeError(`Invalid leafIndex: ${leafIndex}`);
  }
  return 2 * leafIndex;
}

/**
 * Converts an even leaf `nodeIndex` back to its 0-based `leafIndex`.
 *
 * @param {number} nodeIndex
 * @returns {number}
 */
export function nodeToLeafIndex(nodeIndex) {
  if (!Number.isInteger(nodeIndex) || nodeIndex < 0 || (nodeIndex & 1) !== 0) {
    throw new RangeError(`Node ${nodeIndex} is not a leaf node`);
  }
  return nodeIndex >>> 1;
}

/**
 * Returns the array width `W = 2*(N - 1) + 1` of a left-balanced binary tree with `leafCount` leaves (RFC 9420 Appendix C).
 *
 * @param {number} leafCount
 * @returns {number}
 */
export function treeKEMNodeWidth(leafCount) {
  if (leafCount === 0) return 0;
  assertPositiveLeafCount(leafCount);
  return 2 * (leafCount - 1) + 1;
}

/**
 * Returns the level of `nodeIndex` (number of trailing `1` bits in `nodeIndex`; `0` for leaves).
 *
 * @param {number} nodeIndex
 * @returns {number}
 */
export function treeKEMLevel(nodeIndex) {
  if (!Number.isInteger(nodeIndex) || nodeIndex < 0) {
    throw new RangeError(`Invalid nodeIndex: ${nodeIndex}`);
  }
  if ((nodeIndex & 1) === 0) return 0;
  let k = 0;
  let x = nodeIndex;
  while (((x >>> k) & 1) === 1) {
    k++;
  }
  return k;
}

function log2Floor(x) {
  if (x <= 0) return 0;
  return 31 - Math.clz32(x);
}

/**
 * Returns the root node index of a left-balanced binary tree on `leafCount` leaves (RFC 9420 Appendix C).
 *
 * @param {number} leafCount
 * @returns {number}
 */
export function treeKEMRoot(leafCount) {
  assertPositiveLeafCount(leafCount);
  const w = treeKEMNodeWidth(leafCount);
  return (1 << log2Floor(w)) - 1;
}

/**
 * Returns the left child of an internal parent node `nodeIndex` (RFC 9420 Appendix C).
 *
 * @param {number} nodeIndex
 * @returns {number}
 */
export function treeKEMLeft(nodeIndex) {
  const k = treeKEMLevel(nodeIndex);
  if (k === 0) {
    throw new RangeError(`Leaf node ${nodeIndex} has no left child`);
  }
  return nodeIndex ^ (0x01 << (k - 1));
}

/**
 * Returns the right child of an internal parent node `nodeIndex` in a left-balanced tree on `leafCount` leaves (RFC 9420 Appendix C).
 *
 * @param {number} nodeIndex
 * @param {number} leafCount
 * @returns {number}
 */
export function treeKEMRight(nodeIndex, leafCount) {
  assertValidNodeIndex(nodeIndex, leafCount);
  const k = treeKEMLevel(nodeIndex);
  if (k === 0) {
    throw new RangeError(`Leaf node ${nodeIndex} has no right child`);
  }
  const w = treeKEMNodeWidth(leafCount);
  let r = nodeIndex ^ (0x03 << (k - 1));
  while (r >= w) {
    r = treeKEMLeft(r);
  }
  return r;
}

function parentStep(x) {
  const k = treeKEMLevel(x);
  const b = (x >>> (k + 1)) & 0x01;
  return (x | (1 << k)) ^ (b << (k + 1));
}

/**
 * Returns the immediate parent node index of `nodeIndex` in a left-balanced binary tree on `leafCount` leaves (RFC 9420 Appendix C).
 *
 * @param {number} nodeIndex
 * @param {number} leafCount
 * @returns {number}
 */
export function treeKEMParent(nodeIndex, leafCount) {
  assertValidNodeIndex(nodeIndex, leafCount);
  const root = treeKEMRoot(leafCount);
  if (nodeIndex === root) {
    throw new RangeError(`Root node ${nodeIndex} has no parent`);
  }
  const w = treeKEMNodeWidth(leafCount);
  let p = parentStep(nodeIndex);
  while (p >= w) {
    p = parentStep(p);
  }
  return p;
}

/**
 * Returns the sibling node index of `nodeIndex` in a left-balanced binary tree on `leafCount` leaves (RFC 9420 Appendix C).
 *
 * @param {number} nodeIndex
 * @param {number} leafCount
 * @returns {number}
 */
export function treeKEMSibling(nodeIndex, leafCount) {
  const p = treeKEMParent(nodeIndex, leafCount);
  if (nodeIndex < p) {
    return treeKEMRight(p, leafCount);
  }
  return treeKEMLeft(p);
}

function resolveStartNode(leafOrNodeIndex, leafCount, options) {
  assertPositiveLeafCount(leafCount);
  if (options && options.isNodeIndex) {
    assertValidNodeIndex(leafOrNodeIndex, leafCount);
    return leafOrNodeIndex;
  }
  if (!Number.isInteger(leafOrNodeIndex) || leafOrNodeIndex < 0 || leafOrNodeIndex >= leafCount) {
    throw new RangeError(`Leaf index ${leafOrNodeIndex} out of range [0, ${leafCount - 1}]`);
  }
  return leafToNodeIndex(leafOrNodeIndex);
}

/**
 * Computes the RFC 9420 Appendix C `direct_path` (ordered from immediate parent up to root)
 * for `leafIndex` (`0 .. leafCount - 1`, or raw `nodeIndex` when `options.isNodeIndex === true`).
 *
 * @param {number} leafIndex
 * @param {number} leafCount
 * @param {{ isNodeIndex?: boolean }} [options]
 * @returns {number[]}
 */
export function treeKEMDirectPath(leafIndex, leafCount, options = {}) {
  let x = resolveStartNode(leafIndex, leafCount, options);
  const r = treeKEMRoot(leafCount);
  if (x === r) return [];
  const path = [];
  while (x !== r) {
    x = treeKEMParent(x, leafCount);
    path.push(x);
  }
  return path;
}

/**
 * Computes the RFC 9420 Appendix C `copath` (siblings along the path from leaf to root)
 * for `leafIndex` (`0 .. leafCount - 1`, or raw `nodeIndex` when `options.isNodeIndex === true`).
 *
 * @param {number} leafIndex
 * @param {number} leafCount
 * @param {{ isNodeIndex?: boolean }} [options]
 * @returns {number[]}
 */
export function treeKEMCopath(leafIndex, leafCount, options = {}) {
  const x = resolveStartNode(leafIndex, leafCount, options);
  const r = treeKEMRoot(leafCount);
  if (x === r) return [];
  const direct = treeKEMDirectPath(leafIndex, leafCount, options);
  const chain = [x, ...direct.slice(0, -1)];
  return chain.map((node) => treeKEMSibling(node, leafCount));
}

/**
 * Computes the RFC 9420 §4.1.2 `resolution` of `nodeIndex` given a set/array of blanked node indices.
 *
 * @param {number} nodeIndex
 * @param {number} leafCount
 * @param {Set<number>|number[]} [blankedNodes]
 * @returns {number[]}
 */
export function treeKEMResolution(nodeIndex, leafCount, blankedNodes = new Set()) {
  assertValidNodeIndex(nodeIndex, leafCount);
  const blankSet = blankedNodes instanceof Set ? blankedNodes : new Set(blankedNodes);
  const out = [];
  function collect(x) {
    if (!blankSet.has(x)) {
      out.push(x);
      return;
    }
    if (treeKEMLevel(x) === 0) {
      return;
    }
    collect(treeKEMLeft(x));
    collect(treeKEMRight(x, leafCount));
  }
  collect(nodeIndex);
  return out;
}

// ============================================================================
// 2. RFC 9420 §7.4 & §8 MLS TreeKEM Path Secrets & Epoch Key Schedule
// ============================================================================

async function hmacSHA256(keyBytes, dataBytes, c) {
  const rawKey = keyBytes.byteLength === 0 ? new Uint8Array(SHA256_BYTES) : keyBytes;
  const cryptoKey = await c.subtle.importKey(
    'raw',
    rawKey,
    { name: 'HMAC', hash: 'SHA-256' },
    false,
    ['sign'],
  );
  return new Uint8Array(await c.subtle.sign('HMAC', cryptoKey, dataBytes));
}

/**
 * RFC 5869 `HKDF-Extract(salt, IKM)` over WebCrypto `HMAC-SHA-256`.
 *
 * @param {Uint8Array|null|undefined} salt
 * @param {Uint8Array} ikm
 * @param {{ crypto?: Crypto }} [options]
 * @returns {Promise<Uint8Array>}
 */
export async function hkdfExtractSHA256(salt, ikm, options = {}) {
  const c = resolveCrypto(options.crypto);
  const saltBytes = salt && salt.byteLength > 0 ? toUint8Array(salt) : new Uint8Array(SHA256_BYTES);
  return hmacSHA256(saltBytes, toUint8Array(ikm), c);
}

/**
 * RFC 5869 `HKDF-Expand(PRK, info, L)` over WebCrypto `HMAC-SHA-256`.
 *
 * @param {Uint8Array} prk
 * @param {Uint8Array|string} info
 * @param {number} length
 * @param {{ crypto?: Crypto }} [options]
 * @returns {Promise<Uint8Array>}
 */
export async function hkdfExpandSHA256(prk, info, length, options = {}) {
  const c = resolveCrypto(options.crypto);
  const prkBytes = toUint8Array(prk);
  if (prkBytes.byteLength < SHA256_BYTES) {
    throw new RangeError('HKDF-Expand PRK must be at least 32 bytes for SHA-256');
  }
  if (!Number.isInteger(length) || length < 0 || length > 255 * SHA256_BYTES) {
    throw new RangeError(`Invalid HKDF-Expand output length: ${length}`);
  }
  if (length === 0) return new Uint8Array(0);

  const infoBytes = toUint8Array(info);
  const blocks = Math.ceil(length / SHA256_BYTES);
  const okm = new Uint8Array(blocks * SHA256_BYTES);
  let prev = new Uint8Array(0);
  for (let i = 1; i <= blocks; i++) {
    prev = await hmacSHA256(prkBytes, concatBytes(prev, infoBytes, new Uint8Array([i])), c);
    okm.set(prev, (i - 1) * SHA256_BYTES);
  }
  return okm.slice(0, length);
}

function encodeMLSVarInt(n) {
  if (!Number.isInteger(n) || n < 0 || n > 0x3fffffff) {
    throw new RangeError(`MLS varint out of range: ${n}`);
  }
  if (n < 64) return new Uint8Array([n]);
  if (n < 16384) return new Uint8Array([0x40 | ((n >>> 8) & 0x3f), n & 0xff]);
  const out = new Uint8Array(4);
  new DataView(out.buffer).setUint32(0, (0x80000000 | n) >>> 0, false);
  return out;
}

function encodeMLSKDFLabel(length, labelStr, contextBytes) {
  if (!Number.isInteger(length) || length < 0 || length > 0xffff) {
    throw new RangeError(`Invalid MLS KDFLabel length: ${length}`);
  }
  const fullLabel = utf8Encoder.encode(`MLS 1.0 ${labelStr}`);
  const lenPrefix = new Uint8Array([(length >>> 8) & 0xff, length & 0xff]);
  return concatBytes(
    lenPrefix,
    encodeMLSVarInt(fullLabel.byteLength),
    fullLabel,
    encodeMLSVarInt(contextBytes.byteLength),
    contextBytes,
  );
}

/**
 * RFC 9420 §8 `ExpandWithLabel(Secret, Label, Context, Length)` using SHA-256.
 *
 * @param {Uint8Array} secret
 * @param {string} label
 * @param {Uint8Array|string} [context]
 * @param {number} [length]
 * @param {{ crypto?: Crypto }} [options]
 * @returns {Promise<Uint8Array>}
 */
export async function mlsExpandWithLabel(secret, label, context = new Uint8Array(0), length = SHA256_BYTES, options = {}) {
  const ctxBytes = toUint8Array(context);
  const kdfLabel = encodeMLSKDFLabel(length, label, ctxBytes);
  return hkdfExpandSHA256(toUint8Array(secret), kdfLabel, length, options);
}

/**
 * RFC 9420 §8 `DeriveSecret(Secret, Label)` (`ExpandWithLabel(Secret, Label, "", KDF.Nh)`).
 *
 * @param {Uint8Array} secret
 * @param {string} label
 * @param {{ crypto?: Crypto }} [options]
 * @returns {Promise<Uint8Array>}
 */
export async function mlsDeriveSecret(secret, label, options = {}) {
  return mlsExpandWithLabel(secret, label, new Uint8Array(0), SHA256_BYTES, options);
}

function serializeMLSGroupContext(groupContext) {
  if (!groupContext) return new Uint8Array(0);
  if (groupContext instanceof Uint8Array || groupContext instanceof ArrayBuffer || ArrayBuffer.isView(groupContext)) {
    return toUint8Array(groupContext);
  }
  if (typeof groupContext === 'string') return utf8Encoder.encode(groupContext);
  if (typeof groupContext === 'object') {
    // Deterministic RFC 9420 §8.1 GroupContext serialization:
    // version (uint16 = 1), cipher_suite (uint16 = 0x0002), group_id<V>, epoch (uint64), tree_hash<V>, confirmed_transcript_hash<V>.
    const groupId = groupContext.groupId ? toUint8Array(groupContext.groupId) : new Uint8Array(0);
    const epochBig = BigInt(groupContext.epoch ?? 0);
    const treeHash = groupContext.treeHash ? toUint8Array(groupContext.treeHash) : new Uint8Array(SHA256_BYTES);
    const transcriptHash = groupContext.confirmedTranscriptHash
      ? toUint8Array(groupContext.confirmedTranscriptHash)
      : new Uint8Array(SHA256_BYTES);

    const epochBytes = new Uint8Array(8);
    new DataView(epochBytes.buffer).setBigUint64(0, epochBig, false);

    return concatBytes(
      new Uint8Array([0x00, 0x01, 0x00, 0x02]),
      encodeMLSVarInt(groupId.byteLength),
      groupId,
      epochBytes,
      encodeMLSVarInt(treeHash.byteLength),
      treeHash,
      encodeMLSVarInt(transcriptHash.byteLength),
      transcriptHash,
    );
  }
  throw new TypeError('Unsupported groupContext input');
}

/**
 * Derives the full RFC 9420 §7.4 `TreeKEM` path secrets (`path_secret[0..k-1]`), per-node secrets,
 * and resulting root `commitSecret` (`DeriveSecret(path_secret[k-1], "path")`).
 *
 * @param {Uint8Array} leafPathSecret
 * @param {number} pathLength
 * @param {{ crypto?: Crypto }} [options]
 */
export async function deriveTreeKEMPathSecrets(leafPathSecret, pathLength, options = {}) {
  const seed = toUint8Array(leafPathSecret);
  if (seed.byteLength !== SHA256_BYTES) {
    throw new RangeError('TreeKEM leafPathSecret must be 32 bytes');
  }
  if (!Number.isInteger(pathLength) || pathLength < 0 || pathLength > 64) {
    throw new RangeError(`Invalid TreeKEM pathLength: ${pathLength}`);
  }
  if (pathLength === 0) {
    const commitSecret = await mlsDeriveSecret(seed, 'path', options);
    return { pathSecrets: [], nodeSecrets: [], commitSecret };
  }
  const pathSecrets = [seed.slice()];
  for (let i = 1; i < pathLength; i++) {
    pathSecrets.push(await mlsDeriveSecret(pathSecrets[i - 1], 'path', options));
  }
  const nodeSecrets = [];
  for (let i = 0; i < pathLength; i++) {
    nodeSecrets.push(await mlsDeriveSecret(pathSecrets[i], 'node', options));
  }
  const commitSecret = await mlsDeriveSecret(pathSecrets[pathLength - 1], 'path', options);
  return { pathSecrets, nodeSecrets, commitSecret };
}

/**
 * Derives the complete RFC 9420 §8 (Figure 21 / Table 4) MLS Epoch Key Schedule from
 * `(initSecret, commitSecret, groupContext, pskSecret)`.
 *
 * @param {{
 *   initSecret?: Uint8Array,
 *   commitSecret?: Uint8Array,
 *   groupContext?: Uint8Array|string|object,
 *   pskSecret?: Uint8Array,
 *   crypto?: Crypto,
 * }} params
 */
export async function deriveMLSEpochSecrets(params = {}) {
  const opts = { crypto: params.crypto };
  const initSecret = params.initSecret ? toUint8Array(params.initSecret) : new Uint8Array(SHA256_BYTES);
  const commitSecret = params.commitSecret ? toUint8Array(params.commitSecret) : new Uint8Array(SHA256_BYTES);
  const pskSecret = params.pskSecret ? toUint8Array(params.pskSecret) : new Uint8Array(SHA256_BYTES);
  if (initSecret.byteLength !== SHA256_BYTES || commitSecret.byteLength !== SHA256_BYTES || pskSecret.byteLength !== SHA256_BYTES) {
    throw new RangeError('MLS initSecret, commitSecret, and pskSecret must each be 32 bytes');
  }

  const ctxBytes = serializeMLSGroupContext(params.groupContext);

  // 1. Extract(init_secret, commit_secret) -> ExpandWithLabel(..., "joiner", GroupContext, Nh)
  const extractedJoiner = await hkdfExtractSHA256(initSecret, commitSecret, opts);
  const joinerSecret = await mlsExpandWithLabel(extractedJoiner, 'joiner', ctxBytes, SHA256_BYTES, opts);

  // 2. Extract(joiner_secret, psk_secret) -> welcome_secret & epoch_secret
  const memberSecret = await hkdfExtractSHA256(joinerSecret, pskSecret, opts);
  const welcomeSecret = await mlsDeriveSecret(memberSecret, 'welcome', opts);
  const epochSecret = await mlsExpandWithLabel(memberSecret, 'epoch', ctxBytes, SHA256_BYTES, opts);

  // 3. Derive all RFC 9420 §8 Table 4 epoch branch secrets in parallel.
  const [
    senderDataSecret,
    encryptionSecret,
    exporterSecret,
    externalSecret,
    confirmationKey,
    membershipKey,
    resumptionPsk,
    epochAuthenticator,
    nextInitSecret,
  ] = await Promise.all([
    mlsDeriveSecret(epochSecret, 'sender data', opts),
    mlsDeriveSecret(epochSecret, 'encryption', opts),
    mlsDeriveSecret(epochSecret, 'exporter', opts),
    mlsDeriveSecret(epochSecret, 'external', opts),
    mlsDeriveSecret(epochSecret, 'confirm', opts),
    mlsDeriveSecret(epochSecret, 'membership', opts),
    mlsDeriveSecret(epochSecret, 'resumption', opts),
    mlsDeriveSecret(epochSecret, 'authentication', opts),
    mlsDeriveSecret(epochSecret, 'init', opts),
  ]);

  zeroizeBytes(extractedJoiner);
  zeroizeBytes(memberSecret);

  return {
    joinerSecret,
    welcomeSecret,
    epochSecret,
    senderDataSecret,
    encryptionSecret,
    exporterSecret,
    externalSecret,
    confirmationKey,
    membershipKey,
    resumptionPsk,
    epochAuthenticator,
    initSecret: nextInitSecret,
    nextInitSecret,
  };
}

// ============================================================================
// 3. Forward-Secret `DoubleRatchetClient` (ECDH P-256 + HKDF-SHA256 + AES-256-GCM)
// ============================================================================

async function generateRatchetECDHKeyPair(c) {
  const kp = await c.subtle.generateKey({ name: 'ECDH', namedCurve: 'P-256' }, false, ['deriveBits']);
  const publicKeyRaw = new Uint8Array(await c.subtle.exportKey('raw', kp.publicKey));
  return {
    privateKey: kp.privateKey,
    publicKey: kp.publicKey,
    publicKeyRaw,
  };
}

async function importRemoteRatchetPublicKey(pubInput, c) {
  let raw;
  if (pubInput instanceof Uint8Array) {
    raw = pubInput.slice();
  } else if (typeof pubInput === 'string') {
    raw = base64URLToBytes(pubInput);
  } else if (pubInput && typeof pubInput === 'object' && pubInput.publicKeyRaw instanceof Uint8Array) {
    raw = pubInput.publicKeyRaw.slice();
  } else if (pubInput && typeof pubInput === 'object' && pubInput.type === 'public') {
    raw = new Uint8Array(await c.subtle.exportKey('raw', pubInput));
  } else {
    throw new TypeError('Unsupported remote ECDH P-256 ratchet public key');
  }
  if (raw.byteLength !== P256_RAW_PUBKEY_BYTES || raw[0] !== 0x04) {
    throw new Error('Remote ECDH P-256 public key must be 65-byte uncompressed SEC1 format');
  }
  const cryptoKey = await c.subtle.importKey('raw', raw, { name: 'ECDH', namedCurve: 'P-256' }, true, []);
  return { cryptoKey, raw };
}

async function computeECDHSharedBytes(privateKey, remotePubCryptoKey, c) {
  const bits = await c.subtle.deriveBits(
    { name: 'ECDH', public: remotePubCryptoKey },
    privateKey,
    256,
  );
  return new Uint8Array(bits);
}

async function kdfRootKey(rk, dhOut, infoBytes, c) {
  const prk = await hkdfExtractSHA256(rk, dhOut, { crypto: c });
  const okm = await hkdfExpandSHA256(prk, infoBytes, 64, { crypto: c });
  zeroizeBytes(prk);
  return {
    nextRootKey: okm.slice(0, 32),
    chainKey: okm.slice(32, 64),
  };
}

async function kdfChainKey(ck, c) {
  const messageKey = await hmacSHA256(ck, new Uint8Array([0x01]), c);
  const nextChainKey = await hmacSHA256(ck, new Uint8Array([0x02]), c);
  return { nextChainKey, messageKey };
}

function buildCanonicalRatchetAAD(header, associatedData) {
  const dhBytes = base64URLToBytes(header.dh);
  const aadBytes = associatedData ? toUint8Array(associatedData) : new Uint8Array(0);
  const meta = new Uint8Array(8);
  const dv = new DataView(meta.buffer);
  dv.setUint32(0, header.pn >>> 0, false);
  dv.setUint32(4, header.n >>> 0, false);
  return concatBytes(
    utf8Encoder.encode('RawGo-DR-v1:'),
    dhBytes,
    meta,
    aadBytes,
  );
}

async function deriveAEADKeyAndIV(messageKey, c) {
  const prk = await hkdfExtractSHA256(new Uint8Array(SHA256_BYTES), messageKey, { crypto: c });
  const material = await hkdfExpandSHA256(prk, utf8Encoder.encode(DEFAULT_DR_MSG_INFO), AES256_KEY_BYTES + AES_GCM_IV_BYTES, {
    crypto: c,
  });
  zeroizeBytes(prk);
  const rawKey = material.subarray(0, AES256_KEY_BYTES);
  const iv = material.slice(AES256_KEY_BYTES, AES256_KEY_BYTES + AES_GCM_IV_BYTES);
  const aesKey = await c.subtle.importKey('raw', rawKey, { name: 'AES-GCM' }, false, ['encrypt', 'decrypt']);
  zeroizeBytes(material);
  return { aesKey, iv };
}

/**
 * Signal-inspired Double Ratchet client using WebCrypto `ECDH` P-256, `HKDF`/`HMAC` SHA-256,
 * and `AES-256-GCM` authenticated encryption with a bounded out-of-order skipped-key ring.
 */
export class DoubleRatchetClient {
  constructor(internalState) {
    this._crypto = internalState.crypto;
    this._rootInfo = internalState.rootInfo;
    this._maxSkip = internalState.maxSkip;
    this._maxSkippedKeys = internalState.maxSkippedKeys;
    this._dhs = internalState.dhs;
    this._dhr = internalState.dhr; // { cryptoKey, raw } | null
    this._rk = internalState.rk; // Uint8Array(32)
    this._cks = internalState.cks; // Uint8Array(32) | null
    this._ckr = internalState.ckr; // Uint8Array(32) | null
    this._ns = internalState.ns;
    this._nr = internalState.nr;
    this._pn = internalState.pn;
    this._skippedKeys = new Map(); // Map<string, Uint8Array(32)>
  }

  /**
   * Generates a non-extractable WebCrypto `ECDH` P-256 ratchet keypair with exported 65-byte raw public key.
   *
   * @param {{ crypto?: Crypto }} [options]
   */
  static async generateRatchetKeyPair(options = {}) {
    const c = resolveCrypto(options.crypto);
    return generateRatchetECDHKeyPair(c);
  }

  /**
   * Initializes the initiator (Alice) side of a Double Ratchet session given a 32-byte `sharedSecret`
   * and the responder's initial ratchet public key (`remoteRatchetPublicKey`).
   *
   * @param {{
   *   sharedSecret: Uint8Array,
   *   remoteRatchetPublicKey: Uint8Array|string|CryptoKey|object,
   *   maxSkip?: number,
   *   maxSkippedKeys?: number,
   *   info?: string,
   *   crypto?: Crypto,
   * }} options
   */
  static async initInitiator(options) {
    if (!options || typeof options !== 'object') {
      throw new TypeError('DoubleRatchetClient.initInitiator options are required');
    }
    const c = resolveCrypto(options.crypto);
    const sk = toUint8Array(options.sharedSecret);
    if (sk.byteLength !== SHA256_BYTES) {
      throw new RangeError('DoubleRatchetClient sharedSecret must be 32 bytes');
    }
    const rootInfo = utf8Encoder.encode(options.info || DEFAULT_DR_ROOT_INFO);
    const dhs = await generateRatchetECDHKeyPair(c);
    const dhr = await importRemoteRatchetPublicKey(options.remoteRatchetPublicKey, c);
    const dhOut = await computeECDHSharedBytes(dhs.privateKey, dhr.cryptoKey, c);
    const { nextRootKey, chainKey } = await kdfRootKey(sk, dhOut, rootInfo, c);
    zeroizeBytes(dhOut);

    return new DoubleRatchetClient({
      crypto: c,
      rootInfo,
      maxSkip: options.maxSkip ?? DEFAULT_MAX_SKIP_PER_CHAIN,
      maxSkippedKeys: options.maxSkippedKeys ?? DEFAULT_MAX_SKIPPED_RING_KEYS,
      dhs,
      dhr,
      rk: nextRootKey,
      cks: chainKey,
      ckr: null,
      ns: 0,
      nr: 0,
      pn: 0,
    });
  }

  /**
   * Initializes the responder (Bob) side of a Double Ratchet session given a 32-byte `sharedSecret`
   * and `localRatchetKeyPair` (generated via `DoubleRatchetClient.generateRatchetKeyPair()`).
   *
   * @param {{
   *   sharedSecret: Uint8Array,
   *   localRatchetKeyPair: { privateKey: CryptoKey, publicKey: CryptoKey, publicKeyRaw: Uint8Array },
   *   maxSkip?: number,
   *   maxSkippedKeys?: number,
   *   info?: string,
   *   crypto?: Crypto,
   * }} options
   */
  static async initResponder(options) {
    if (!options || typeof options !== 'object') {
      throw new TypeError('DoubleRatchetClient.initResponder options are required');
    }
    const c = resolveCrypto(options.crypto);
    const sk = toUint8Array(options.sharedSecret);
    if (sk.byteLength !== SHA256_BYTES) {
      throw new RangeError('DoubleRatchetClient sharedSecret must be 32 bytes');
    }
    const dhs = options.localRatchetKeyPair;
    if (!dhs || !dhs.privateKey || !(dhs.publicKeyRaw instanceof Uint8Array)) {
      throw new TypeError('Valid localRatchetKeyPair is required for responder');
    }
    return new DoubleRatchetClient({
      crypto: c,
      rootInfo: utf8Encoder.encode(options.info || DEFAULT_DR_ROOT_INFO),
      maxSkip: options.maxSkip ?? DEFAULT_MAX_SKIP_PER_CHAIN,
      maxSkippedKeys: options.maxSkippedKeys ?? DEFAULT_MAX_SKIPPED_RING_KEYS,
      dhs,
      dhr: null,
      rk: sk.slice(),
      cks: null,
      ckr: null,
      ns: 0,
      nr: 0,
      pn: 0,
    });
  }

  /**
   * Convenience helper creating a paired `{ alice, bob }` Double Ratchet session from `sharedSecret`.
   *
   * @param {Uint8Array} sharedSecret
   * @param {{ maxSkip?: number, maxSkippedKeys?: number, info?: string, crypto?: Crypto }} [options]
   */
  static async createSessionPair(sharedSecret, options = {}) {
    const bobKP = await DoubleRatchetClient.generateRatchetKeyPair(options);
    const bob = await DoubleRatchetClient.initResponder({
      ...options,
      sharedSecret,
      localRatchetKeyPair: bobKP,
    });
    const alice = await DoubleRatchetClient.initInitiator({
      ...options,
      sharedSecret,
      remoteRatchetPublicKey: bobKP.publicKeyRaw,
    });
    return { alice, bob };
  }

  get skippedKeyCount() {
    return this._skippedKeys.size;
  }

  get localRatchetPublicKeyBase64URL() {
    return bytesToBase64URL(this._dhs.publicKeyRaw);
  }

  /**
   * Encrypts `plaintext` using a single-use forward-secret symmetric ratchet message key (`AES-256-GCM`),
   * binding the ratchet header (`dh`, `pn`, `n`) and optional `associatedData` into GCM AAD.
   *
   * @param {Uint8Array|string} plaintext
   * @param {Uint8Array|string} [associatedData]
   * @returns {Promise<{ header: { dh: string, pn: number, n: number }, ciphertext: Uint8Array }>}
   */
  async encrypt(plaintext, associatedData = new Uint8Array(0)) {
    if (!this._cks) {
      if (!this._dhr) {
        throw new Error('Responder cannot send before receiving the initial ratchet message');
      }
      // Initialize sending chain via DH ratchet step if responder sends first reply before symmetric step.
      this._pn = this._ns;
      this._ns = 0;
      this._dhs = await generateRatchetECDHKeyPair(this._crypto);
      const dhOut = await computeECDHSharedBytes(this._dhs.privateKey, this._dhr.cryptoKey, this._crypto);
      const { nextRootKey, chainKey } = await kdfRootKey(this._rk, dhOut, this._rootInfo, this._crypto);
      zeroizeBytes(dhOut);
      zeroizeBytes(this._rk);
      this._rk = nextRootKey;
      this._cks = chainKey;
    }

    const ptBytes = toUint8Array(plaintext);
    const { nextChainKey, messageKey } = await kdfChainKey(this._cks, this._crypto);
    // Immediately erase previous sending chain key for forward secrecy!
    zeroizeBytes(this._cks);
    this._cks = nextChainKey;

    const header = {
      dh: bytesToBase64URL(this._dhs.publicKeyRaw),
      pn: this._pn,
      n: this._ns,
    };
    this._ns++;

    const aad = buildCanonicalRatchetAAD(header, associatedData);
    const { aesKey, iv } = await deriveAEADKeyAndIV(messageKey, this._crypto);
    zeroizeBytes(messageKey);

    const ciphertext = new Uint8Array(
      await this._crypto.subtle.encrypt({ name: 'AES-GCM', iv, additionalData: aad }, aesKey, ptBytes),
    );
    return { header, ciphertext };
  }

  /**
   * Decrypts and authenticates an incoming `{ header, ciphertext }` message, transparently handling
   * out-of-order delivery via the bounded skipped-key ring while preserving atomic state rollback on tamper.
   *
   * @param {{ header: { dh: string, pn: number, n: number }, ciphertext: Uint8Array|string }} envelope
   * @param {Uint8Array|string} [associatedData]
   * @returns {Promise<Uint8Array>}
   */
  async decrypt(envelope, associatedData = new Uint8Array(0)) {
    if (!envelope || !envelope.header || typeof envelope.header !== 'object') {
      throw new TypeError('Malformed Double Ratchet envelope');
    }
    const { header } = envelope;
    if (
      typeof header.dh !== 'string'
      || !Number.isInteger(header.pn)
      || header.pn < 0
      || !Number.isInteger(header.n)
      || header.n < 0
    ) {
      throw new Error('Malformed Double Ratchet message header');
    }
    const ctBytes = envelope.ciphertext instanceof Uint8Array
      ? envelope.ciphertext
      : base64URLToBytes(String(envelope.ciphertext));
    if (ctBytes.byteLength < 16) {
      throw new Error('Double Ratchet ciphertext shorter than AES-GCM tag');
    }

    const headerDH = await importRemoteRatchetPublicKey(header.dh, this._crypto);
    const aad = buildCanonicalRatchetAAD(header, associatedData);
    const skipLookupKey = `${bytesToHex(headerDH.raw)}:${header.n}`;

    // 1. Check out-of-order skipped-key ring first!
    if (this._skippedKeys.has(skipLookupKey)) {
      const mk = this._skippedKeys.get(skipLookupKey);
      const plaintext = await this._decryptWithMessageKey(mk, ctBytes, aad);
      // Consume & zeroize only AFTER AES-256-GCM authentication succeeds!
      this._skippedKeys.delete(skipLookupKey);
      zeroizeBytes(mk);
      return plaintext;
    }

    // 2. Stage state transitions on clones so unauthenticated garbage never corrupts the ratchet!
    let stagedDHS = this._dhs;
    let stagedDHR = this._dhr;
    let stagedRK = this._rk.slice();
    let stagedCKS = this._cks ? this._cks.slice() : null;
    let stagedCKR = this._ckr ? this._ckr.slice() : null;
    let stagedNS = this._ns;
    let stagedNR = this._nr;
    let stagedPN = this._pn;
    const newlySkipped = [];

    const stageSkipUntil = async (targetN) => {
      if (targetN < stagedNR) {
        throw new Error('Replayed or already-consumed Double Ratchet message number');
      }
      if (!stagedCKR) {
        if (targetN > 0) {
          throw new Error('Cannot skip receiving chain keys before receiving chain is initialized');
        }
        return;
      }
      if (targetN - stagedNR > this._maxSkip) {
        throw new RangeError(`Skipped message gap (${targetN - stagedNR}) exceeds maxSkip (${this._maxSkip})`);
      }
      while (stagedNR < targetN) {
        const { nextChainKey, messageKey } = await kdfChainKey(stagedCKR, this._crypto);
        zeroizeBytes(stagedCKR);
        stagedCKR = nextChainKey;
        newlySkipped.push({
          key: `${bytesToHex(stagedDHR.raw)}:${stagedNR}`,
          mk: messageKey,
        });
        stagedNR++;
      }
    };

    try {
      const isNewRatchetKey = !stagedDHR || !constantTimeEqualBytes(headerDH.raw, stagedDHR.raw);
      if (isNewRatchetKey) {
        if (stagedCKR) {
          await stageSkipUntil(header.pn);
        }
        stagedPN = stagedNS;
        stagedNS = 0;
        stagedNR = 0;
        stagedDHR = headerDH;

        const dhRecv = await computeECDHSharedBytes(stagedDHS.privateKey, stagedDHR.cryptoKey, this._crypto);
        const stepRecv = await kdfRootKey(stagedRK, dhRecv, this._rootInfo, this._crypto);
        zeroizeBytes(dhRecv);
        zeroizeBytes(stagedRK);
        stagedRK = stepRecv.nextRootKey;
        if (stagedCKR) zeroizeBytes(stagedCKR);
        stagedCKR = stepRecv.chainKey;

        stagedDHS = await generateRatchetECDHKeyPair(this._crypto);
        const dhSend = await computeECDHSharedBytes(stagedDHS.privateKey, stagedDHR.cryptoKey, this._crypto);
        const stepSend = await kdfRootKey(stagedRK, dhSend, this._rootInfo, this._crypto);
        zeroizeBytes(dhSend);
        zeroizeBytes(stagedRK);
        stagedRK = stepSend.nextRootKey;
        if (stagedCKS) zeroizeBytes(stagedCKS);
        stagedCKS = stepSend.chainKey;
      }

      await stageSkipUntil(header.n);
      if (!stagedCKR) {
        throw new Error('Receiving chain key unavailable');
      }
      const { nextChainKey, messageKey } = await kdfChainKey(stagedCKR, this._crypto);
      zeroizeBytes(stagedCKR);
      stagedCKR = nextChainKey;
      stagedNR++;

      let plaintext;
      try {
        plaintext = await this._decryptWithMessageKey(messageKey, ctBytes, aad);
      } finally {
        zeroizeBytes(messageKey);
      }

      // Commit verified state & zeroize superseded keys!
      zeroizeBytes(this._rk);
      if (this._cks) zeroizeBytes(this._cks);
      if (this._ckr) zeroizeBytes(this._ckr);

      this._dhs = stagedDHS;
      this._dhr = stagedDHR;
      this._rk = stagedRK;
      this._cks = stagedCKS;
      this._ckr = stagedCKR;
      this._ns = stagedNS;
      this._nr = stagedNR;
      this._pn = stagedPN;

      for (const item of newlySkipped) {
        this._storeSkippedKey(item.key, item.mk);
      }

      return plaintext;
    } catch (err) {
      zeroizeBytes(stagedRK);
      if (stagedCKS) zeroizeBytes(stagedCKS);
      if (stagedCKR) zeroizeBytes(stagedCKR);
      for (const item of newlySkipped) zeroizeBytes(item.mk);
      throw err;
    }
  }

  /**
   * Convenience wrapper decoding decrypted bytes as UTF-8 text.
   *
   * @param {{ header: { dh: string, pn: number, n: number }, ciphertext: Uint8Array|string }} envelope
   * @param {Uint8Array|string} [associatedData]
   * @returns {Promise<string>}
   */
  async decryptText(envelope, associatedData = new Uint8Array(0)) {
    const bytes = await this.decrypt(envelope, associatedData);
    return utf8Decoder.decode(bytes);
  }

  _storeSkippedKey(lookupKey, mkBytes) {
    if (this._skippedKeys.has(lookupKey)) {
      zeroizeBytes(this._skippedKeys.get(lookupKey));
      this._skippedKeys.delete(lookupKey);
    }
    while (this._skippedKeys.size >= this._maxSkippedKeys) {
      const oldestKey = this._skippedKeys.keys().next().value;
      if (oldestKey === undefined) break;
      zeroizeBytes(this._skippedKeys.get(oldestKey));
      this._skippedKeys.delete(oldestKey);
    }
    this._skippedKeys.set(lookupKey, mkBytes);
  }

  async _decryptWithMessageKey(messageKey, ctBytes, aad) {
    const { aesKey, iv } = await deriveAEADKeyAndIV(messageKey, this._crypto);
    const pt = await this._crypto.subtle.decrypt(
      { name: 'AES-GCM', iv, additionalData: aad },
      aesKey,
      ctBytes,
    );
    return new Uint8Array(pt);
  }

  /**
   * Zeroizes all symmetric key material (`RK`, `CKs`, `CKr`, and all skipped message keys) in memory.
   */
  zeroize() {
    zeroizeBytes(this._rk);
    if (this._cks) zeroizeBytes(this._cks);
    if (this._ckr) zeroizeBytes(this._ckr);
    for (const mk of this._skippedKeys.values()) {
      zeroizeBytes(mk);
    }
    this._skippedKeys.clear();
    this._cks = null;
    this._ckr = null;
  }
}
