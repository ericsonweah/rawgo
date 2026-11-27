'use strict';

/**
 * @rawgo/frontend/auth/privacy-pass-dbsc (v1.14.0)
 *
 * Zero-dependency Browser/Node ESM implementation of:
 *  1. RFC 9380 `P256_XMD:SHA-256_SSWU_RO_` Hash-to-Curve & RFC 9497 `VOPRF(P-256, SHA-256)`
 *     client blinding, Chaum-Pedersen DLEQ proof verification (`pi = (c, s)`), and unblinding.
 *  2. RFC 9576 / RFC 9577 / RFC 9578 Type `0x0001` Unlinkable `PrivacyPassWallet`
 *     (`Authorization: PrivateToken token=...` auto-redemption & single-use stockpile).
 *  3. W3C Device-Bound Session Credentials (`DBSCClient`) signing `Sec-Session-Registration` &
 *     `Sec-Session-Challenge` (`typ: "dbsc+jwt"`) proofs with non-extractable WebCrypto
 *     `ECDSA P-256` (`ES256`) and `Ed25519` (`EdDSA`) keys.
 */

export const VOPRF_CONTEXT_P256_SHA256 = 'OPRFV1-\x01-P256-SHA256';
export const RFC9380_SUITE_P256_SSWU = 'P256_XMD:SHA-256_SSWU_RO_';
export const VOPRF_ELEMENT_BYTES = 33;
export const VOPRF_SCALAR_BYTES = 32;
export const VOPRF_PROOF_BYTES = 64;
export const VOPRF_OUTPUT_BYTES = 32;

export const PRIVACY_PASS_TOKEN_TYPE_VOPRF_P256 = 0x0001;
export const PRIVACY_PASS_AUTH_SCHEME = 'PrivateToken';
export const PRIVACY_PASS_TOKEN_INPUT_BYTES = 98;
export const PRIVACY_PASS_TOKEN_BYTES = 130;
export const PRIVACY_PASS_TOKEN_REQUEST_BYTES = 36;
export const PRIVACY_PASS_TOKEN_RESPONSE_BYTES = 97;

export const DBSC_JWT_TYP = 'dbsc+jwt';
export const DBSC_ALG_ES256 = 'ES256';
export const DBSC_ALG_EDDSA = 'EdDSA';
export const DBSC_HEADER_REGISTRATION = 'Sec-Session-Registration';
export const DBSC_HEADER_CHALLENGE = 'Sec-Session-Challenge';
export const DBSC_HEADER_RESPONSE = 'Sec-Session-Response';
export const DBSC_HEADER_SESSION_ID = 'Sec-Session-Id';

// NIST P-256 (secp256r1) curve & RFC 9380 §8.2 Simplified SWU constants
const P256_P = 0xffffffff00000001000000000000000000000000ffffffffffffffffffffffffn;
const P256_N = 0xffffffff00000000ffffffffffffffffbce6faada7179e84f3b9cac2fc632551n;
const P256_A = P256_P - 3n;
const P256_B = 0x5ac635d8aa3a93e7b3ebbd55769886bc651d06b0cc53b0f63bce3c3e27d2604bn;
const P256_GX = 0x6b17d1f2e12c4247f8bce6e563a440f277037d812deb33a0f4a13945d898c296n;
const P256_GY = 0x4fe342e2fe1a7f9b8ee7eb4a7c0f9e162bce33576b315ececbb6406837bf51f5n;
const P256_SSWU_Z = P256_P - 10n; // Z = -10 mod p
const P256_SQRT_EXP = (P256_P + 1n) >> 2n; // (p + 1) / 4 since p == 3 mod 4
const H2F_L = 48;

const textEncoder = new TextEncoder();
const textDecoder = new TextDecoder();

function getCrypto(override) {
  const c = override || globalThis.crypto;
  if (!c || !c.subtle || typeof c.getRandomValues !== 'function') {
    throw new Error('WebCrypto API (crypto.subtle + crypto.getRandomValues) is required');
  }
  return c;
}

function toUint8Array(input) {
  if (input instanceof Uint8Array) return input;
  if (typeof input === 'string') return textEncoder.encode(input);
  if (ArrayBuffer.isView(input)) {
    return new Uint8Array(input.buffer, input.byteOffset, input.byteLength);
  }
  if (input instanceof ArrayBuffer) return new Uint8Array(input);
  throw new TypeError('Expected Uint8Array, ArrayBuffer, or string');
}

function concatBytes(...chunks) {
  let total = 0;
  for (const c of chunks) total += c.byteLength;
  const out = new Uint8Array(total);
  let off = 0;
  for (const c of chunks) {
    out.set(c, off);
    off += c.byteLength;
  }
  return out;
}

function constantTimeEqual(a, b) {
  if (!(a instanceof Uint8Array) || !(b instanceof Uint8Array) || a.length !== b.length) {
    return false;
  }
  let diff = 0;
  for (let i = 0; i < a.length; i++) diff |= a[i] ^ b[i];
  return diff === 0;
}

function i2osp2Prefixed(bytes) {
  const u8 = toUint8Array(bytes);
  if (u8.length > 0xffff) throw new RangeError('Byte slice exceeds uint16 length prefix');
  const out = new Uint8Array(2 + u8.length);
  out[0] = (u8.length >>> 8) & 0xff;
  out[1] = u8.length & 0xff;
  out.set(u8, 2);
  return out;
}

function bytesToBase64URL(bytes) {
  const u8 = toUint8Array(bytes);
  if (typeof Buffer !== 'undefined') {
    return Buffer.from(u8.buffer, u8.byteOffset, u8.byteLength)
      .toString('base64')
      .replace(/\+/g, '-')
      .replace(/\//g, '_')
      .replace(/=+$/g, '');
  }
  let bin = '';
  for (let i = 0; i < u8.length; i++) bin += String.fromCharCode(u8[i]);
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '');
}

function base64URLToBytes(str) {
  const cleaned = String(str || '').trim().replace(/=+$/g, '');
  if (!cleaned || /\s/.test(cleaned)) {
    throw new Error('Invalid base64url string');
  }
  const b64 = cleaned.replace(/-/g, '+').replace(/_/g, '/');
  if (!/^[A-Za-z0-9+/]+$/.test(b64) || b64.length % 4 === 1) {
    throw new Error('Malformed base64url alphabet or length');
  }
  const pad = b64.length % 4 === 0 ? '' : '='.repeat(4 - (b64.length % 4));
  if (typeof Buffer !== 'undefined') {
    const buf = Buffer.from(b64 + pad, 'base64');
    return new Uint8Array(buf.buffer, buf.byteOffset, buf.byteLength).slice();
  }
  const bin = atob(b64 + pad);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

async function sha256(bytes, cryptoObj) {
  const c = getCrypto(cryptoObj);
  return new Uint8Array(await c.subtle.digest('SHA-256', toUint8Array(bytes)));
}

// ============================================================================
// NIST P-256 Modular, Jacobian Curve & SEC 1 Compressed Point Arithmetic
// ============================================================================

function mod(a, m) {
  const r = a % m;
  return r >= 0n ? r : r + m;
}

function modP(a) {
  return mod(a, P256_P);
}

function modPow(base, exp, modulus) {
  let result = 1n;
  let b = mod(base, modulus);
  let e = exp;
  while (e > 0n) {
    if ((e & 1n) === 1n) result = (result * b) % modulus;
    b = (b * b) % modulus;
    e >>= 1n;
  }
  return result;
}

function modInv(a, modulus) {
  let t = 0n;
  let newT = 1n;
  let r = modulus;
  let newR = mod(a, modulus);
  if (newR === 0n) throw new Error('Non-invertible modular element');
  while (newR !== 0n) {
    const q = r / newR;
    [t, newT] = [newT, t - q * newT];
    [r, newR] = [newR, r - q * newR];
  }
  if (r > 1n) throw new Error('Element is not coprime to modulus');
  return t < 0n ? t + modulus : t;
}

const P256_NEG_B_OVER_A = modP((P256_P - P256_B) * modInv(P256_A, P256_P));
const P256_B_OVER_ZA = modP(P256_B * modInv(modP(P256_SSWU_Z * P256_A), P256_P));

function os2ip(bytes) {
  let acc = 0n;
  for (let i = 0; i < bytes.length; i++) {
    acc = (acc << 8n) | BigInt(bytes[i]);
  }
  return acc;
}

function i2osp32(val) {
  if (val < 0n || val >= (1n << 256n)) throw new RangeError('Scalar/coordinate out of 32-byte range');
  const out = new Uint8Array(32);
  let v = val;
  for (let i = 31; i >= 0; i--) {
    out[i] = Number(v & 0xffn);
    v >>= 8n;
  }
  return out;
}

const JAC_INF = Object.freeze({ x: 0n, y: 1n, z: 0n, inf: true });
const JAC_GEN = Object.freeze({ x: P256_GX, y: P256_GY, z: 1n, inf: false });

function p256Double(pt) {
  if (pt.inf || pt.y === 0n) return JAC_INF;
  const delta = modP(pt.z * pt.z);
  const gamma = modP(pt.y * pt.y);
  const beta = modP(pt.x * gamma);
  const alpha = modP(3n * modP(pt.x - delta) * modP(pt.x + delta));
  const x3 = modP(alpha * alpha - 8n * beta);
  const yPlusZ = modP(pt.y + pt.z);
  const z3 = modP(yPlusZ * yPlusZ - gamma - delta);
  const y3 = modP(alpha * modP(4n * beta - x3) - 8n * modP(gamma * gamma));
  return { x: x3, y: y3, z: z3, inf: false };
}

function p256Add(p1, p2) {
  if (p1.inf) return p2;
  if (p2.inf) return p1;
  const z1z1 = modP(p1.z * p1.z);
  const z2z2 = modP(p2.z * p2.z);
  const u1 = modP(p1.x * z2z2);
  const u2 = modP(p2.x * z1z1);
  const s1 = modP(p1.y * modP(p2.z * z2z2));
  const s2 = modP(p2.y * modP(p1.z * z1z1));
  const h = modP(u2 - u1);
  const r = modP(s2 - s1);
  if (h === 0n) {
    return r === 0n ? p256Double(p1) : JAC_INF;
  }
  const hh = modP(h * h);
  const hhh = modP(h * hh);
  const v = modP(u1 * hh);
  const x3 = modP(r * r - hhh - 2n * v);
  const y3 = modP(r * modP(v - x3) - modP(s1 * hhh));
  const z3 = modP(modP(p1.z * p2.z) * h);
  return { x: x3, y: y3, z: z3, inf: false };
}

function p256ScalarMult(pt, scalar) {
  const k = mod(scalar, P256_N);
  if (k === 0n || pt.inf) return JAC_INF;
  let acc = JAC_INF;
  let addend = pt;
  let rem = k;
  while (rem > 0n) {
    if ((rem & 1n) === 1n) acc = p256Add(acc, addend);
    addend = p256Double(addend);
    rem >>= 1n;
  }
  return acc;
}

function p256IsOnCurveAffine(x, y) {
  if (x < 0n || x >= P256_P || y < 0n || y >= P256_P) return false;
  const lhs = modP(y * y);
  const rhs = modP(modP(modP(x * x) * x) + modP(P256_A * x) + P256_B);
  return lhs === rhs;
}

export function serializeP256Compressed(pt) {
  if (!pt || pt.inf || pt.z === 0n) {
    throw new Error('Cannot serialize point at infinity');
  }
  const zInv = modInv(pt.z, P256_P);
  const zInv2 = modP(zInv * zInv);
  const zInv3 = modP(zInv2 * zInv);
  const ax = modP(pt.x * zInv2);
  const ay = modP(pt.y * zInv3);
  if (!p256IsOnCurveAffine(ax, ay)) {
    throw new Error('Computed point is not on NIST P-256');
  }
  const out = new Uint8Array(VOPRF_ELEMENT_BYTES);
  out[0] = (ay & 1n) === 0n ? 0x02 : 0x03;
  out.set(i2osp32(ax), 1);
  return out;
}

export function deserializeP256Compressed(bytes) {
  const buf = toUint8Array(bytes);
  if (buf.length !== VOPRF_ELEMENT_BYTES || (buf[0] !== 0x02 && buf[0] !== 0x03)) {
    throw new Error('Invalid SEC 1 compressed NIST P-256 point');
  }
  const x = os2ip(buf.subarray(1, 33));
  if (x >= P256_P) throw new Error('P-256 x coordinate out of field range');
  const rhs = modP(modP(modP(x * x) * x) + modP(P256_A * x) + P256_B);
  let y = modPow(rhs, P256_SQRT_EXP, P256_P);
  if (modP(y * y) !== rhs) {
    throw new Error('Point x coordinate does not lie on NIST P-256');
  }
  const wantOdd = BigInt(buf[0] & 1);
  if (y === 0n && wantOdd === 1n) {
    throw new Error('Invalid odd zero y coordinate');
  }
  if ((y & 1n) !== wantOdd) {
    y = P256_P - y;
  }
  if (!p256IsOnCurveAffine(x, y)) {
    throw new Error('Deserialized point failed curve equation check');
  }
  return { x, y, z: 1n, inf: false };
}

// ============================================================================
// 1. RFC 9380 `P256_XMD:SHA-256_SSWU_RO_` & RFC 9497 `VOPRF(P-256, SHA-256)`
// ============================================================================

async function expandMessageXMDSHA256(msgBytes, dst, lenInBytes, cryptoObj) {
  if (lenInBytes <= 0 || lenInBytes > 255 * 32) {
    throw new RangeError('expand_message_xmd length out of bounds');
  }
  let dstBytes = typeof dst === 'string' ? textEncoder.encode(dst) : toUint8Array(dst);
  if (dstBytes.length > 255) {
    dstBytes = await sha256(concatBytes(textEncoder.encode('H2C-OVERSIZE-DST-'), dstBytes), cryptoObj);
  }
  const dstPrime = concatBytes(dstBytes, new Uint8Array([dstBytes.length]));
  const zPad = new Uint8Array(64);
  const libStr = new Uint8Array([(lenInBytes >>> 8) & 0xff, lenInBytes & 0xff]);
  const msgPrime = concatBytes(zPad, toUint8Array(msgBytes), libStr, new Uint8Array([0]), dstPrime);

  const b0 = await sha256(msgPrime, cryptoObj);
  let bi = await sha256(concatBytes(b0, new Uint8Array([1]), dstPrime), cryptoObj);

  const ell = Math.ceil(lenInBytes / 32);
  const blocks = [bi];
  for (let i = 2; i <= ell; i++) {
    const xored = new Uint8Array(32);
    for (let j = 0; j < 32; j++) xored[j] = b0[j] ^ bi[j];
    bi = await sha256(concatBytes(xored, new Uint8Array([i]), dstPrime), cryptoObj);
    blocks.push(bi);
  }
  return concatBytes(...blocks).subarray(0, lenInBytes);
}

function mapToCurveSimpleSWUP256(u) {
  const uMod = modP(u);
  const u2 = modP(uMod * uMod);
  const t1 = modP(P256_SSWU_Z * u2);
  const t2 = modP(t1 * t1);
  const denom = modP(t1 + t2);

  let x1;
  if (denom === 0n) {
    x1 = P256_B_OVER_ZA;
  } else {
    const tv1 = modInv(denom, P256_P);
    x1 = modP(P256_NEG_B_OVER_A * modP(1n + tv1));
  }

  const evalG = (x) => modP(modP(modP(x * x) * x) + modP(P256_A * x) + P256_B);
  const gx1 = evalG(x1);
  const candY1 = modPow(gx1, P256_SQRT_EXP, P256_P);

  let xOut;
  let yOut;
  if (modP(candY1 * candY1) === gx1) {
    xOut = x1;
    yOut = candY1;
  } else {
    const x2 = modP(t1 * x1);
    const gx2 = evalG(x2);
    xOut = x2;
    yOut = modPow(gx2, P256_SQRT_EXP, P256_P);
  }

  if ((uMod & 1n) !== (yOut & 1n) && yOut !== 0n) {
    yOut = P256_P - yOut;
  }
  return { x: xOut, y: yOut, z: 1n, inf: false };
}

async function hashToCurveP256Jac(msgBytes, dst, cryptoObj) {
  if (!dst) throw new Error('RFC 9380 DST is required');
  const uniform = await expandMessageXMDSHA256(msgBytes, dst, 2 * H2F_L, cryptoObj);
  const u0 = modP(os2ip(uniform.subarray(0, H2F_L)));
  const u1 = modP(os2ip(uniform.subarray(H2F_L, 2 * H2F_L)));
  const r = p256Add(mapToCurveSimpleSWUP256(u0), mapToCurveSimpleSWUP256(u1));
  if (r.inf) throw new Error('Hash-to-curve produced identity element');
  return r;
}

/**
 * Hashes `msg` onto NIST P-256 via RFC 9380 §8.2 `P256_XMD:SHA-256_SSWU_RO_` and returns
 * the 33-byte SEC 1 compressed curve element (bit-for-bit identical to Go `HashToCurveP256SSWU`).
 */
export async function hashToCurveP256SSWU(msg, dst, options = {}) {
  const pt = await hashToCurveP256Jac(toUint8Array(msg), dst, options.crypto);
  return serializeP256Compressed(pt);
}

async function voprfHashToScalar(msgBytes, dst, cryptoObj) {
  const uniform = await expandMessageXMDSHA256(msgBytes, dst, H2F_L, cryptoObj);
  return mod(os2ip(uniform), P256_N);
}

function sampleRandomP256Scalar(cryptoObj) {
  const c = getCrypto(cryptoObj);
  const buf = new Uint8Array(32);
  for (let i = 0; i < 256; i++) {
    c.getRandomValues(buf);
    const k = os2ip(buf);
    if (k > 0n && k < P256_N) return buf;
  }
  throw new Error('Failed to sample valid P-256 scalar');
}

function parseNonZeroScalar32(rawBytes) {
  const b = toUint8Array(rawBytes);
  if (b.length !== VOPRF_SCALAR_BYTES) throw new Error('Expected 32-byte P-256 scalar');
  const k = os2ip(b);
  if (k <= 0n || k >= P256_N) throw new Error('P-256 scalar out of [1, n-1] range');
  return { k, bytes: b.slice() };
}

/**
 * Blinds `input` via RFC 9497 §3.3.2 (`M = r * HashToGroup(input)`).
 */
export async function voprfBlind(input, options = {}) {
  const inputBytes = toUint8Array(input);
  if (inputBytes.length > 0xffff) throw new RangeError('VOPRF input exceeds 65535 bytes');
  const rawR = options.blindScalar
    ? parseNonZeroScalar32(options.blindScalar).bytes
    : sampleRandomP256Scalar(options.crypto);
  const r = os2ip(rawR);

  const hPt = await hashToCurveP256Jac(
    inputBytes,
    `HashToGroup-${VOPRF_CONTEXT_P256_SHA256}`,
    options.crypto,
  );
  const blindedElement = serializeP256Compressed(p256ScalarMult(hPt, r));
  return {
    blindScalar: rawR,
    blindedElement,
    zeroize() {
      rawR.fill(0);
    },
  };
}

/**
 * Verifies an RFC 9497 §2.2.2 Chaum-Pedersen DLEQ proof `pi = (c, s)` (`64B`) over `(G, Y, M, Z)`.
 */
export async function verifyVOPRFDLEQProof({
  issuerPublicKey,
  blindedElement,
  evaluatedElement,
  proof,
  crypto: cryptoOverride,
}) {
  const pkBytes = toUint8Array(issuerPublicKey);
  const mBytes = toUint8Array(blindedElement);
  const zBytes = toUint8Array(evaluatedElement);
  const proofBytes = toUint8Array(proof);
  if (proofBytes.length !== VOPRF_PROOF_BYTES) {
    throw new Error('Invalid VOPRF DLEQ proof length (expected 64 bytes)');
  }

  const yPt = deserializeP256Compressed(pkBytes);
  const mPt = deserializeP256Compressed(mBytes);
  const zPt = deserializeP256Compressed(zBytes);

  const cScalar = os2ip(proofBytes.subarray(0, 32));
  const sScalar = os2ip(proofBytes.subarray(32, 64));
  if (cScalar >= P256_N || sScalar >= P256_N) {
    throw new Error('VOPRF DLEQ scalar out of P-256 group order bounds');
  }

  const seedDST = textEncoder.encode(`Seed-${VOPRF_CONTEXT_P256_SHA256}`);
  const seed = await sha256(concatBytes(i2osp2Prefixed(pkBytes), i2osp2Prefixed(seedDST)), cryptoOverride);
  const compInput = concatBytes(
    i2osp2Prefixed(seed),
    new Uint8Array([0, 0]),
    i2osp2Prefixed(mBytes),
    i2osp2Prefixed(zBytes),
  );
  const d0 = await voprfHashToScalar(compInput, `Composite-${VOPRF_CONTEXT_P256_SHA256}`, cryptoOverride);
  if (d0 === 0n) throw new Error('Degenerate VOPRF composite scalar');

  const mComp = p256ScalarMult(mPt, d0);
  const zComp = p256ScalarMult(zPt, d0);
  const a0 = serializeP256Compressed(mComp);
  const a1 = serializeP256Compressed(zComp);

  const t2 = p256Add(p256ScalarMult(JAC_GEN, sScalar), p256ScalarMult(yPt, cScalar));
  const t3 = p256Add(p256ScalarMult(mComp, sScalar), p256ScalarMult(zComp, cScalar));
  const a2 = serializeP256Compressed(t2);
  const a3 = serializeP256Compressed(t3);

  const chalInput = concatBytes(
    i2osp2Prefixed(pkBytes),
    i2osp2Prefixed(a0),
    i2osp2Prefixed(a1),
    i2osp2Prefixed(a2),
    i2osp2Prefixed(a3),
    textEncoder.encode('Challenge'),
  );
  const expectedC = await voprfHashToScalar(chalInput, `Challenge-${VOPRF_CONTEXT_P256_SHA256}`, cryptoOverride);
  const expectedCBytes = i2osp32(expectedC);
  if (!constantTimeEqual(proofBytes.subarray(0, 32), expectedCBytes)) {
    throw new Error('RFC 9497 Chaum-Pedersen DLEQ proof verification failed');
  }
  return true;
}

/**
 * Verifies the issuer's DLEQ proof, unblinds `N = r^-1 * Z`, and computes the 32-byte RFC 9497 `Finalize` digest.
 */
export async function voprfFinalize({
  input,
  blindScalar,
  blindedElement,
  evaluatedElement,
  proof,
  issuerPublicKey,
  crypto: cryptoOverride,
}) {
  const inputBytes = toUint8Array(input);
  const { k: rScalar } = parseNonZeroScalar32(blindScalar);
  await verifyVOPRFDLEQProof({
    issuerPublicKey,
    blindedElement,
    evaluatedElement,
    proof,
    crypto: cryptoOverride,
  });

  const zPt = deserializeP256Compressed(evaluatedElement);
  const rInv = modInv(rScalar, P256_N);
  const unblinded = serializeP256Compressed(p256ScalarMult(zPt, rInv));
  const finalizeInput = concatBytes(
    i2osp2Prefixed(inputBytes),
    i2osp2Prefixed(unblinded),
    textEncoder.encode('Finalize'),
  );
  return sha256(finalizeInput, cryptoOverride);
}

// ============================================================================
// 2. RFC 9576 / RFC 9577 / RFC 9578 Unlinkable PrivacyPassWallet
// ============================================================================

export function encodePrivacyPassChallenge({
  tokenType = PRIVACY_PASS_TOKEN_TYPE_VOPRF_P256,
  issuerName,
  redemptionContext = new Uint8Array(0),
  originInfo = '',
}) {
  const issBytes = textEncoder.encode(String(issuerName || '').trim());
  const origBytes = textEncoder.encode(String(originInfo || '').trim());
  const ctxBytes = toUint8Array(redemptionContext);
  if (!issBytes.length || (ctxBytes.length !== 0 && ctxBytes.length !== 32)) {
    throw new Error('Invalid Privacy Pass TokenChallenge parameters');
  }
  return concatBytes(
    new Uint8Array([(tokenType >>> 8) & 0xff, tokenType & 0xff]),
    i2osp2Prefixed(issBytes),
    new Uint8Array([ctxBytes.length]),
    ctxBytes,
    i2osp2Prefixed(origBytes),
  );
}

export function parsePrivacyPassChallenge(rawChallengeBytes) {
  const raw = toUint8Array(rawChallengeBytes);
  if (raw.length < 7) throw new Error('Truncated Privacy Pass TokenChallenge');
  const tokenType = (raw[0] << 8) | raw[1];
  const issLen = (raw[2] << 8) | raw[3];
  let pos = 4;
  if (issLen === 0 || pos + issLen + 1 > raw.length) {
    throw new Error('Malformed issuer_name in TokenChallenge');
  }
  const issuerName = textDecoder.decode(raw.subarray(pos, pos + issLen));
  pos += issLen;
  const ctxLen = raw[pos++];
  if ((ctxLen !== 0 && ctxLen !== 32) || pos + ctxLen + 2 > raw.length) {
    throw new Error('Malformed redemption_context in TokenChallenge');
  }
  const redemptionContext = raw.slice(pos, pos + ctxLen);
  pos += ctxLen;
  const origLen = (raw[pos] << 8) | raw[pos + 1];
  pos += 2;
  if (pos + origLen !== raw.length) {
    throw new Error('Malformed origin_info length in TokenChallenge');
  }
  const originInfo = textDecoder.decode(raw.subarray(pos, pos + origLen));
  return { tokenType, issuerName, redemptionContext, originInfo };
}

export function parsePrivateTokenWWWAuthenticate(headerValue) {
  const raw = String(headerValue || '').trim();
  if (!raw || /[\r\n\0]/.test(raw)) return null;
  const match = raw.match(/PrivateToken\s+(.+)$/i);
  if (!match) return null;

  const params = {};
  const paramRegex = /([a-zA-Z0-9_-]+)\s*=\s*(?:"([^"]*)"|([^\s,]+))/g;
  let m;
  while ((m = paramRegex.exec(match[1])) !== null) {
    params[m[1].toLowerCase()] = m[2] !== undefined ? m[2] : m[3];
  }
  if (!params.challenge || !params['token-key']) return null;

  const challengeBytes = base64URLToBytes(params.challenge);
  const issuerPublicKey = base64URLToBytes(params['token-key']);
  const challenge = parsePrivacyPassChallenge(challengeBytes);
  return {
    scheme: PRIVACY_PASS_AUTH_SCHEME,
    challengeB64: params.challenge,
    tokenKeyB64: params['token-key'],
    challengeBytes,
    issuerPublicKey,
    challenge,
  };
}

export function formatPrivateTokenAuthorizationHeader(tokenOrBytes) {
  const encoded = typeof tokenOrBytes === 'string'
    ? tokenOrBytes.trim()
    : bytesToBase64URL(tokenOrBytes);
  if (!encoded || /[\s\r\n]/.test(encoded)) {
    throw new Error('Invalid PrivateToken encoding');
  }
  return `${PRIVACY_PASS_AUTH_SCHEME} token=${encoded}`;
}

export class PrivacyPassWallet {
  #crypto;
  #issueEndpoint;
  #fetchImpl;
  #tokensByScope = new Map();

  constructor({
    issueEndpoint = '',
    fetchImpl = globalThis.fetch,
    crypto: cryptoOverride,
  } = {}) {
    this.#crypto = getCrypto(cryptoOverride);
    this.#issueEndpoint = String(issueEndpoint || '');
    this.#fetchImpl = fetchImpl;
  }

  async prepareTokenRequest(challengeBytes, issuerPublicKey, options = {}) {
    const chalRaw = toUint8Array(challengeBytes);
    const pubKey = toUint8Array(issuerPublicKey);
    deserializeP256Compressed(pubKey);
    const parsedChal = parsePrivacyPassChallenge(chalRaw);
    if (parsedChal.tokenType !== PRIVACY_PASS_TOKEN_TYPE_VOPRF_P256) {
      throw new Error(`Unsupported Privacy Pass token_type 0x${parsedChal.tokenType.toString(16)}`);
    }

    const nonce = options.nonce
      ? toUint8Array(options.nonce).slice()
      : this.#crypto.getRandomValues(new Uint8Array(32));
    if (nonce.length !== 32) throw new Error('Privacy Pass client nonce must be 32 bytes');

    const challengeDigest = await sha256(chalRaw, this.#crypto);
    const tokenKeyId = await sha256(pubKey, this.#crypto);

    const tokenInput = concatBytes(
      new Uint8Array([0x00, 0x01]),
      nonce,
      challengeDigest,
      tokenKeyId,
    );
    const blind = await voprfBlind(tokenInput, {
      blindScalar: options.blindScalar,
      crypto: this.#crypto,
    });

    const tokenRequest = concatBytes(
      new Uint8Array([0x00, 0x01, tokenKeyId[31]]),
      blind.blindedElement,
    );

    return {
      state: {
        nonce,
        challengeDigest,
        tokenKeyId,
        issuerPublicKey: pubKey.slice(),
        tokenInput,
        blind,
      },
      tokenRequest,
    };
  }

  async finalizeTokenResponse(state, tokenResponseBytes) {
    const resp = toUint8Array(tokenResponseBytes);
    if (resp.length !== PRIVACY_PASS_TOKEN_RESPONSE_BYTES) {
      throw new Error(`Invalid TokenResponse size: expected ${PRIVACY_PASS_TOKEN_RESPONSE_BYTES}B, got ${resp.length}B`);
    }
    const evaluatedElement = resp.subarray(0, VOPRF_ELEMENT_BYTES);
    const proof = resp.subarray(VOPRF_ELEMENT_BYTES, PRIVACY_PASS_TOKEN_RESPONSE_BYTES);

    let authenticator;
    try {
      authenticator = await voprfFinalize({
        input: state.tokenInput,
        blindScalar: state.blind.blindScalar,
        blindedElement: state.blind.blindedElement,
        evaluatedElement,
        proof,
        issuerPublicKey: state.issuerPublicKey,
        crypto: this.#crypto,
      });
    } finally {
      state.blind.zeroize();
    }

    const rawBytes = concatBytes(state.tokenInput, authenticator);
    const encoded = bytesToBase64URL(rawBytes);
    return {
      tokenType: PRIVACY_PASS_TOKEN_TYPE_VOPRF_P256,
      nonce: state.nonce,
      challengeDigest: state.challengeDigest,
      tokenKeyId: state.tokenKeyId,
      authenticator,
      rawBytes,
      encoded,
      authorizationHeader: formatPrivateTokenAuthorizationHeader(encoded),
    };
  }

  storeToken(scopeKey, tokenObjOrEncoded) {
    const key = String(scopeKey || 'default');
    const encoded = typeof tokenObjOrEncoded === 'string'
      ? tokenObjOrEncoded
      : tokenObjOrEncoded?.encoded;
    if (!encoded) throw new Error('Cannot store empty Privacy Pass token');
    if (!this.#tokensByScope.has(key)) {
      this.#tokensByScope.set(key, []);
    }
    this.#tokensByScope.get(key).push(encoded);
  }

  remainingTokens(scopeKey = 'default') {
    return this.#tokensByScope.get(String(scopeKey))?.length || 0;
  }

  takeToken(scopeKey = 'default') {
    const queue = this.#tokensByScope.get(String(scopeKey));
    if (!queue || queue.length === 0) return null;
    // Atomic FIFO single-use consumption prevents accidental client double-spend.
    return queue.shift();
  }

  async mintToken({
    challengeBytes,
    issuerPublicKey,
    issueEndpoint = this.#issueEndpoint,
    fetchImpl = this.#fetchImpl,
    nonce,
    blindScalar,
    scopeKey = '',
  }) {
    if (!issueEndpoint || typeof fetchImpl !== 'function') {
      throw new Error('issueEndpoint and fetchImpl are required to mint a Privacy Pass token');
    }
    const { state, tokenRequest } = await this.prepareTokenRequest(challengeBytes, issuerPublicKey, {
      nonce,
      blindScalar,
    });
    const resp = await fetchImpl(issueEndpoint, {
      method: 'POST',
      headers: { 'Content-Type': 'application/private-token-request' },
      body: tokenRequest,
    });
    if (!resp.ok) {
      state.blind.zeroize();
      throw new Error(`Privacy Pass issuance failed with HTTP ${resp.status}`);
    }
    const respBytes = new Uint8Array(await resp.arrayBuffer());
    const finalized = await this.finalizeTokenResponse(state, respBytes);
    if (scopeKey) {
      this.storeToken(scopeKey, finalized.encoded);
    }
    return finalized;
  }

  async fetchWithPrivacyPass(url, {
    method = 'GET',
    headers = {},
    body,
    scopeKey = '',
    issueEndpoint = this.#issueEndpoint,
    fetchImpl = this.#fetchImpl,
  } = {}) {
    if (typeof fetchImpl !== 'function') {
      throw new Error('fetch implementation is required');
    }
    const resolvedScope = scopeKey || new URL(String(url)).origin;

    const preStocked = this.takeToken(resolvedScope);
    if (preStocked) {
      return fetchImpl(url, {
        method,
        headers: {
          ...headers,
          Authorization: formatPrivateTokenAuthorizationHeader(preStocked),
        },
        body,
      });
    }

    const initialResp = await fetchImpl(url, { method, headers: { ...headers }, body });
    if (initialResp.status !== 401) return initialResp;

    const wwwAuth = initialResp.headers?.get?.('WWW-Authenticate') || initialResp.headers?.get?.('www-authenticate') || '';
    const parsedChal = parsePrivateTokenWWWAuthenticate(wwwAuth);
    if (!parsedChal) return initialResp;

    let redeemed = this.takeToken(parsedChal.challenge.originInfo || resolvedScope);
    if (!redeemed) {
      const minted = await this.mintToken({
        challengeBytes: parsedChal.challengeBytes,
        issuerPublicKey: parsedChal.issuerPublicKey,
        issueEndpoint,
        fetchImpl,
      });
      redeemed = minted.encoded;
    }

    return fetchImpl(url, {
      method,
      headers: {
        ...headers,
        Authorization: formatPrivateTokenAuthorizationHeader(redeemed),
      },
      body,
    });
  }
}

// ============================================================================
// 3. W3C Device-Bound Session Credentials (`DBSCClient`)
// ============================================================================

export function parseSecSessionRegistration(headerValue) {
  const raw = String(headerValue || '').trim();
  if (!raw || /[\r\n\0]/.test(raw)) return null;
  const listMatch = raw.match(/^\(([^)]*)\)\s*(.*)$/);
  if (!listMatch) return null;

  const algorithms = listMatch[1]
    .trim()
    .split(/\s+/)
    .map((tok) => tok.replace(/^"|"$/g, ''))
    .filter(Boolean);
  if (algorithms.length === 0) return null;

  const params = {};
  const paramPart = listMatch[2] || '';
  const paramRe = /;\s*([a-z0-9_.*-]+)(?:\s*=\s*(?:"((?:\\.|[^"\\])*)"|([^\s;]+)))?/gi;
  let m;
  while ((m = paramRe.exec(paramPart)) !== null) {
    const key = m[1].toLowerCase();
    const val = m[2] !== undefined ? m[2].replace(/\\(["\\])/g, '$1') : (m[3] ?? true);
    params[key] = val;
  }
  if (!params.path || !params.challenge) return null;
  return {
    algorithms,
    path: String(params.path),
    challenge: String(params.challenge),
    authorization: params.authorization ? String(params.authorization) : '',
  };
}

export function parseSecSessionChallenge(headerValue) {
  const raw = String(headerValue || '').trim();
  if (!raw || /[\r\n\0]/.test(raw)) return null;
  const m = raw.match(/^"((?:\\.|[^"\\])*)"\s*(.*)$/);
  if (!m) return null;
  const challenge = m[1].replace(/\\(["\\])/g, '$1');
  if (!challenge) return null;

  let sessionId = '';
  const idMatch = (m[2] || '').match(/;\s*id\s*=\s*"((?:\\.|[^"\\])*)"/i);
  if (idMatch) {
    sessionId = idMatch[1].replace(/\\(["\\])/g, '$1');
  }
  return { challenge, sessionId };
}

async function computePublicJWKThumbprint(jwk, cryptoObj) {
  let canonical;
  if (jwk.kty === 'EC') {
    canonical = JSON.stringify({ crv: jwk.crv, kty: 'EC', x: jwk.x, y: jwk.y });
  } else if (jwk.kty === 'OKP') {
    canonical = JSON.stringify({ crv: jwk.crv, kty: 'OKP', x: jwk.x });
  } else {
    throw new Error(`Unsupported DBSC JWK kty "${jwk.kty}"`);
  }
  const sum = await sha256(textEncoder.encode(canonical), cryptoObj);
  return bytesToBase64URL(sum);
}

export class DBSCClient {
  #alg;
  #privateKey;
  #publicJWK;
  #jkt;
  #crypto;
  #sessions = new Map();

  constructor({ alg, privateKey, publicJWK, jkt, crypto: cryptoOverride }) {
    this.#alg = alg;
    this.#privateKey = privateKey;
    this.#publicJWK = Object.freeze({ ...publicJWK });
    this.#jkt = jkt;
    this.#crypto = getCrypto(cryptoOverride);
  }

  /**
   * Generates a hardware/WebCrypto device-bound keypair with `extractable: false` on the private key
   * so the secret signing key can NEVER be exported or exfiltrated along with stolen cookies!
   */
  static async generate({ alg = DBSC_ALG_ES256, crypto: cryptoOverride } = {}) {
    const c = getCrypto(cryptoOverride);
    let keyPair;
    let publicJWK;
    if (alg === DBSC_ALG_ES256) {
      keyPair = await c.subtle.generateKey(
        { name: 'ECDSA', namedCurve: 'P-256' },
        false, // NON-EXTRACTABLE private key!
        ['sign', 'verify'],
      );
      const exported = await c.subtle.exportKey('jwk', keyPair.publicKey);
      publicJWK = { kty: 'EC', crv: 'P-256', x: exported.x, y: exported.y };
    } else if (alg === DBSC_ALG_EDDSA) {
      keyPair = await c.subtle.generateKey(
        { name: 'Ed25519' },
        false, // NON-EXTRACTABLE private key!
        ['sign', 'verify'],
      );
      const exported = await c.subtle.exportKey('jwk', keyPair.publicKey);
      publicJWK = { kty: 'OKP', crv: 'Ed25519', x: exported.x };
    } else {
      throw new Error(`Unsupported DBSC algorithm "${alg}" (expected "ES256" or "EdDSA")`);
    }

    const jkt = await computePublicJWKThumbprint(publicJWK, c);
    return new DBSCClient({
      alg,
      privateKey: keyPair.privateKey,
      publicJWK,
      jkt,
      crypto: c,
    });
  }

  get alg() {
    return this.#alg;
  }

  get publicJWK() {
    return this.#publicJWK;
  }

  get jkt() {
    return this.#jkt;
  }

  get isPrivateKeyExtractable() {
    return Boolean(this.#privateKey?.extractable);
  }

  getSession(sessionId) {
    return this.#sessions.get(String(sessionId)) || null;
  }

  async #signDBSCJWT(header, claims) {
    const b64Hdr = bytesToBase64URL(textEncoder.encode(JSON.stringify(header)));
    const b64Claims = bytesToBase64URL(textEncoder.encode(JSON.stringify(claims)));
    const signingInput = textEncoder.encode(`${b64Hdr}.${b64Claims}`);

    const signAlg = this.#alg === DBSC_ALG_ES256
      ? { name: 'ECDSA', hash: 'SHA-256' }
      : { name: 'Ed25519' };
    const sigBuf = await this.#crypto.subtle.sign(signAlg, this.#privateKey, signingInput);
    return `${b64Hdr}.${b64Claims}.${bytesToBase64URL(new Uint8Array(sigBuf))}`;
  }

  async createRegistrationProof({ challenge, registrationUrl, authorization = '', iat }) {
    if (!challenge || !registrationUrl) {
      throw new Error('DBSC registration proof requires challenge and registrationUrl');
    }
    const header = {
      typ: DBSC_JWT_TYP,
      alg: this.#alg,
      jwk: { ...this.#publicJWK },
    };
    const claims = {
      jti: String(challenge),
      aud: String(registrationUrl),
      iat: typeof iat === 'number' ? iat : Math.floor(Date.now() / 1000),
    };
    if (authorization) {
      claims.authorization = String(authorization);
    }
    return this.#signDBSCJWT(header, claims);
  }

  async createRefreshProof({ sessionId, challenge, refreshUrl, iat }) {
    if (!challenge || !refreshUrl) {
      throw new Error('DBSC refresh proof requires challenge and refreshUrl');
    }
    const header = {
      typ: DBSC_JWT_TYP,
      alg: this.#alg,
    };
    const claims = {
      jti: String(challenge),
      aud: String(refreshUrl),
      iat: typeof iat === 'number' ? iat : Math.floor(Date.now() / 1000),
    };
    if (sessionId) {
      claims.sub = String(sessionId);
    }
    return this.#signDBSCJWT(header, claims);
  }

  async registerFromHeader(registrationHeader, {
    origin,
    fetchImpl = globalThis.fetch,
    headers = {},
  } = {}) {
    if (typeof fetchImpl !== 'function') throw new Error('fetch implementation is required');
    const parsed = typeof registrationHeader === 'string'
      ? parseSecSessionRegistration(registrationHeader)
      : registrationHeader;
    if (!parsed || !parsed.algorithms.includes(this.#alg)) {
      throw new Error(`Server Sec-Session-Registration does not advertise ${this.#alg}`);
    }
    const regURL = new URL(parsed.path, origin).href;
    const proof = await this.createRegistrationProof({
      challenge: parsed.challenge,
      registrationUrl: regURL,
      authorization: parsed.authorization,
    });
    const resp = await fetchImpl(regURL, {
      method: 'POST',
      credentials: 'include',
      headers: {
        ...headers,
        [DBSC_HEADER_RESPONSE]: proof,
      },
    });
    if (!resp.ok) {
      throw new Error(`DBSC session registration failed with HTTP ${resp.status}`);
    }
    const config = await resp.json();
    const sessionRecord = {
      sessionId: config.session_identifier,
      refreshUrl: new URL(config.refresh_url || '/auth/dbsc/refresh', regURL).href,
      scope: config.scope || {},
      credentials: config.credentials || [],
      setCookie: resp.headers?.get?.('set-cookie') || '',
    };
    if (sessionRecord.sessionId) {
      this.#sessions.set(sessionRecord.sessionId, sessionRecord);
    }
    return sessionRecord;
  }

  async refreshSession(sessionId, {
    challengeHeader = '',
    refreshUrl = '',
    fetchImpl = globalThis.fetch,
    headers = {},
  } = {}) {
    if (typeof fetchImpl !== 'function') throw new Error('fetch implementation is required');
    const known = this.#sessions.get(String(sessionId));
    const targetRefreshURL = refreshUrl || known?.refreshUrl;
    if (!targetRefreshURL) {
      throw new Error(`Unknown refreshUrl for DBSC session "${sessionId}"`);
    }

    let parsedChal = challengeHeader ? parseSecSessionChallenge(challengeHeader) : null;
    if (!parsedChal) {
      const preflight = await fetchImpl(targetRefreshURL, {
        method: 'POST',
        credentials: 'include',
        headers: {
          ...headers,
          [DBSC_HEADER_SESSION_ID]: String(sessionId),
        },
      });
      const hdr = preflight.headers?.get?.(DBSC_HEADER_CHALLENGE)
        || preflight.headers?.get?.('sec-session-challenge')
        || '';
      parsedChal = parseSecSessionChallenge(hdr);
      if (!parsedChal) {
        throw new Error('DBSC refresh endpoint did not return a valid Sec-Session-Challenge');
      }
    }

    const proof = await this.createRefreshProof({
      sessionId: parsedChal.sessionId || sessionId,
      challenge: parsedChal.challenge,
      refreshUrl: targetRefreshURL,
    });

    const refreshResp = await fetchImpl(targetRefreshURL, {
      method: 'POST',
      credentials: 'include',
      headers: {
        ...headers,
        [DBSC_HEADER_SESSION_ID]: String(parsedChal.sessionId || sessionId),
        [DBSC_HEADER_RESPONSE]: proof,
      },
    });
    if (!refreshResp.ok) {
      throw new Error(`DBSC session refresh rejected with HTTP ${refreshResp.status}`);
    }
    const newSetCookie = refreshResp.headers?.get?.('set-cookie') || '';
    if (known && newSetCookie) {
      known.setCookie = newSetCookie;
    }
    return {
      sessionId: String(parsedChal.sessionId || sessionId),
      response: refreshResp,
      setCookie: newSetCookie,
    };
  }

  async fetchWithDBSC(url, {
    method = 'GET',
    headers = {},
    body,
    sessionId = '',
    fetchImpl = globalThis.fetch,
  } = {}) {
    if (typeof fetchImpl !== 'function') throw new Error('fetch implementation is required');
    const resolvedSid = sessionId || (this.#sessions.size === 1 ? [...this.#sessions.keys()][0] : '');
    const reqHeaders = { ...headers };
    if (resolvedSid && !reqHeaders[DBSC_HEADER_SESSION_ID]) {
      reqHeaders[DBSC_HEADER_SESSION_ID] = resolvedSid;
    }

    let resp = await fetchImpl(url, { method, credentials: 'include', headers: reqHeaders, body });

    const regHdr = resp.headers?.get?.(DBSC_HEADER_REGISTRATION)
      || resp.headers?.get?.('sec-session-registration')
      || '';
    if (regHdr) {
      await this.registerFromHeader(regHdr, {
        origin: new URL(String(url)).origin,
        fetchImpl,
        headers,
      });
      return resp;
    }

    if (resp.status === 401 || resp.status === 403) {
      const chalHdr = resp.headers?.get?.(DBSC_HEADER_CHALLENGE)
        || resp.headers?.get?.('sec-session-challenge')
        || '';
      const parsed = chalHdr ? parseSecSessionChallenge(chalHdr) : null;
      const targetSid = parsed?.sessionId || resolvedSid;
      if (targetSid && this.#sessions.has(targetSid)) {
        const refreshed = await this.refreshSession(targetSid, {
          challengeHeader: chalHdr,
          fetchImpl,
          headers,
        });
        const retryHeaders = { ...reqHeaders };
        if (refreshed.setCookie && retryHeaders.Cookie) {
          retryHeaders.Cookie = refreshed.setCookie.split(';')[0];
        }
        resp = await fetchImpl(url, { method, credentials: 'include', headers: retryHeaders, body });
      }
    }
    return resp;
  }
}
