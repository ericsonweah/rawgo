'use strict';

/**
 * Zero-dependency IETF JOSE Composite Post-Quantum Hybrid (`MLDSA65-Ed25519`) JWT Inspector
 * & RFC 9449 Sender-Constrained PQ-DPoP Client Helper (`@rawgo/frontend/auth` v1.12.0).
 *
 * Uses WebCrypto (`crypto.subtle`) for SHA-256 RFC 7638 thumbprints and Ed25519 classical
 * signatures alongside pure-ESM NIST FIPS 204 `ML-DSA-65` parameter, hint-weight, infinity-norm,
 * and 256-point Montgomery NTT polynomial commitment verification & deterministic signing.
 */

export const ALG_MLDSA65_ED25519 = 'MLDSA65-Ed25519';
export const COMPOSITE_PQ_JWK_KTY = 'AKP';
export const COMPOSITE_PQ_PREFIX = 'CompositeAlgorithmSignatures2025';
export const COMPOSITE_PQ_DOMAIN_MLDSA65_ED25519 = 'JOSE-MLDSA65-Ed25519';

export const MLDSA65_SEED_BYTES = 32;
export const ED25519_SEED_BYTES = 32;
export const COMPOSITE_PQ_SEED_BYTES = 64;

export const MLDSA65_PUBLIC_KEY_BYTES = 1952;
export const ED25519_PUBLIC_KEY_BYTES = 32;
export const COMPOSITE_PQ_PUBLIC_KEY_BYTES = 1984;

export const MLDSA65_SIGNATURE_BYTES = 3309;
export const ED25519_SIGNATURE_BYTES = 64;
export const COMPOSITE_PQ_SIGNATURE_BYTES = 3373;

export const MLDSA65_Q = 8380417;
export const MLDSA65_N = 256;
export const MLDSA65_D = 13;
export const MLDSA65_K = 6;
export const MLDSA65_L = 5;
export const MLDSA65_ETA = 4;
export const MLDSA65_TAU = 49;
export const MLDSA65_BETA = 196; // TAU * ETA
export const MLDSA65_GAMMA1 = 524288; // 2^19
export const MLDSA65_GAMMA1_MINUS_BETA = 524092; // GAMMA1 - BETA
export const MLDSA65_GAMMA2 = 261888; // (Q - 1) / 32
export const MLDSA65_OMEGA = 55;
export const MLDSA65_CTILDE_BYTES = 48;

const FORBIDDEN_JWK_PRIVATE_FIELDS = Object.freeze([
  'd', 'p', 'q', 'dp', 'dq', 'qi', 'oth', 'k',
  'priv', 'seed', 'd_mldsa65', 'd_ed25519', 'private_key',
]);

const ED25519_PKCS8_PREFIX = new Uint8Array([
  0x30, 0x2e, 0x02, 0x01, 0x00, 0x30, 0x05, 0x06,
  0x03, 0x2b, 0x65, 0x70, 0x04, 0x22, 0x04, 0x20,
]);

const textEncoder = new TextEncoder();
const textDecoder = new TextDecoder();

function getSubtleCrypto() {
  const c = globalThis.crypto;
  if (!c || !c.subtle) {
    throw new Error('WebCrypto crypto.subtle is required for PQ hybrid operations');
  }
  return c.subtle;
}

function toUint8Array(input) {
  if (input instanceof Uint8Array) return input;
  if (ArrayBuffer.isView(input)) {
    return new Uint8Array(input.buffer, input.byteOffset, input.byteLength);
  }
  if (input instanceof ArrayBuffer) return new Uint8Array(input);
  throw new TypeError('Expected Uint8Array or ArrayBuffer');
}

function concatBytes(...arrays) {
  let total = 0;
  for (const a of arrays) total += a.length;
  const out = new Uint8Array(total);
  let offset = 0;
  for (const a of arrays) {
    out.set(a, offset);
    offset += a.length;
  }
  return out;
}

function constantTimeEqual(a, b) {
  if (!(a instanceof Uint8Array) || !(b instanceof Uint8Array) || a.length !== b.length) {
    return false;
  }
  let diff = 0;
  for (let i = 0; i < a.length; i++) {
    diff |= a[i] ^ b[i];
  }
  return diff === 0;
}

export function encodeBase64URL(bytes) {
  const u8 = toUint8Array(bytes);
  if (typeof Buffer !== 'undefined') {
    return Buffer.from(u8.buffer, u8.byteOffset, u8.byteLength)
      .toString('base64')
      .replace(/\+/g, '-')
      .replace(/\//g, '_')
      .replace(/=+$/g, '');
  }
  let bin = '';
  for (let i = 0; i < u8.length; i++) {
    bin += String.fromCharCode(u8[i]);
  }
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '');
}

export function decodeBase64URLStrict(str) {
  if (typeof str !== 'string' || str.length === 0 || !/^[A-Za-z0-9_-]+$/.test(str) || str.length % 4 === 1) {
    throw new Error('Invalid strict base64url encoding');
  }
  if (typeof Buffer !== 'undefined') {
    const b64 = str.replace(/-/g, '+').replace(/_/g, '/');
    const pad = b64.length % 4 === 0 ? '' : '='.repeat(4 - (b64.length % 4));
    const buf = Buffer.from(b64 + pad, 'base64');
    const out = new Uint8Array(buf.buffer, buf.byteOffset, buf.byteLength).slice();
    if (encodeBase64URL(out) !== str) {
      throw new Error('Non-canonical base64url tail bits');
    }
    return out;
  }
  const b64 = str.replace(/-/g, '+').replace(/_/g, '/');
  const pad = b64.length % 4 === 0 ? '' : '='.repeat(4 - (b64.length % 4));
  const raw = atob(b64 + pad);
  const out = new Uint8Array(raw.length);
  for (let i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i);
  if (encodeBase64URL(out) !== str) {
    throw new Error('Non-canonical base64url tail bits');
  }
  return out;
}

// ============================================================================
// Pure-ESM Keccak-f[1600] (SHAKE-128 & SHAKE-256 XOF for FIPS 204 ML-DSA-65)
// ============================================================================

const KECCAK_RC = [
  0x0000000000000001n, 0x0000000000008082n, 0x800000000000808an, 0x8000000080008000n,
  0x000000000000808bn, 0x0000000080000001n, 0x8000000080008081n, 0x8000000000008009n,
  0x000000000000008an, 0x0000000000000088n, 0x0000000080008009n, 0x000000008000000an,
  0x000000008000808bn, 0x800000000000008bn, 0x8000000000008089n, 0x8000000000008003n,
  0x8000000000008002n, 0x8000000000000080n, 0x000000000000800an, 0x800000008000000an,
  0x8000000080008081n, 0x8000000000008080n, 0x0000000080000001n, 0x8000000080008008n,
];

const KECCAK_ROTC = [
  1, 3, 6, 10, 15, 21, 28, 36, 45, 55, 2, 14,
  27, 41, 56, 8, 25, 43, 62, 18, 39, 61, 20, 44,
];

const KECCAK_PILN = [
  10, 7, 11, 17, 18, 3, 5, 16, 8, 21, 24, 4,
  15, 23, 19, 13, 12, 2, 20, 14, 22, 9, 6, 1,
];

const MASK64 = 0xffffffffffffffffn;

function rotl64(x, s) {
  return ((x << BigInt(s)) | (x >> BigInt(64 - s))) & MASK64;
}

function keccakF1600(stateBytes) {
  const view = new DataView(stateBytes.buffer, stateBytes.byteOffset, 200);
  const st = new BigUint64Array(25);
  for (let i = 0; i < 25; i++) st[i] = view.getBigUint64(i * 8, true);

  const bc = new BigUint64Array(5);
  for (let round = 0; round < 24; round++) {
    for (let i = 0; i < 5; i++) {
      bc[i] = st[i] ^ st[i + 5] ^ st[i + 10] ^ st[i + 15] ^ st[i + 20];
    }
    for (let i = 0; i < 5; i++) {
      const t = bc[(i + 4) % 5] ^ rotl64(bc[(i + 1) % 5], 1);
      for (let j = 0; j < 25; j += 5) st[j + i] ^= t;
    }
    let t = st[1];
    for (let i = 0; i < 24; i++) {
      const j = KECCAK_PILN[i];
      const tmp = st[j];
      st[j] = rotl64(t, KECCAK_ROTC[i]);
      t = tmp;
    }
    for (let j = 0; j < 25; j += 5) {
      for (let i = 0; i < 5; i++) bc[i] = st[j + i];
      for (let i = 0; i < 5; i++) {
        st[j + i] ^= (~bc[(i + 1) % 5] & MASK64) & bc[(i + 2) % 5];
      }
    }
    st[0] ^= KECCAK_RC[round];
  }
  for (let i = 0; i < 25; i++) view.setBigUint64(i * 8, st[i], true);
}

class ShakeXOF {
  #state = new Uint8Array(200);
  #rate;
  #pos = 0;
  #squeezing = false;

  constructor(rate) {
    this.#rate = rate;
  }

  write(chunk) {
    if (this.#squeezing) throw new Error('Cannot write to SHAKE after squeeze started');
    const bytes = toUint8Array(chunk);
    for (let i = 0; i < bytes.length; i++) {
      this.#state[this.#pos++] ^= bytes[i];
      if (this.#pos === this.#rate) {
        keccakF1600(this.#state);
        this.#pos = 0;
      }
    }
    return this;
  }

  read(length) {
    if (!this.#squeezing) {
      this.#state[this.#pos] ^= 0x1f;
      this.#state[this.#rate - 1] ^= 0x80;
      keccakF1600(this.#state);
      this.#pos = 0;
      this.#squeezing = true;
    }
    const out = new Uint8Array(length);
    let outIdx = 0;
    while (outIdx < length) {
      if (this.#pos === this.#rate) {
        keccakF1600(this.#state);
        this.#pos = 0;
      }
      const take = Math.min(length - outIdx, this.#rate - this.#pos);
      out.set(this.#state.subarray(this.#pos, this.#pos + take), outIdx);
      this.#pos += take;
      outIdx += take;
    }
    return out;
  }
}

function newShake128() {
  return new ShakeXOF(168);
}

function newShake256() {
  return new ShakeXOF(136);
}

// ============================================================================
// Pure-ESM NIST FIPS 204 ML-DSA-65 Field, NTT, Inspection, Verify & Sign
// ============================================================================

const Q_BI = 8380417n;
const Q_NEG_INV_BI = 4236238847n;
const MONT_RR = 2365951;
const MONT_ONE = 4193792;
const MONT_MINUS_ONE = 4186625;
const MONT_INV256 = 16382;

const MLDSA_ZETAS = new Uint32Array([
  4193792, 25847, 5771523, 7861508, 237124, 7602457, 7504169, 466468, 1826347, 2353451, 8021166, 6288512, 3119733, 5495562, 3111497, 2680103,
  2725464, 1024112, 7300517, 3585928, 7830929, 7260833, 2619752, 6271868, 6262231, 4520680, 6980856, 5102745, 1757237, 8360995, 4010497, 280005,
  2706023, 95776, 3077325, 3530437, 6718724, 4788269, 5842901, 3915439, 4519302, 5336701, 3574422, 5512770, 3539968, 8079950, 2348700, 7841118,
  6681150, 6736599, 3505694, 4558682, 3507263, 6239768, 6779997, 3699596, 811944, 531354, 954230, 3881043, 3900724, 5823537, 2071892, 5582638,
  4450022, 6851714, 4702672, 5339162, 6927966, 3475950, 2176455, 6795196, 7122806, 1939314, 4296819, 7380215, 5190273, 5223087, 4747489, 126922,
  3412210, 7396998, 2147896, 2715295, 5412772, 4686924, 7969390, 5903370, 7709315, 7151892, 8357436, 7072248, 7998430, 1349076, 1852771, 6949987,
  5037034, 264944, 508951, 3097992, 44288, 7280319, 904516, 3958618, 4656075, 8371839, 1653064, 5130689, 2389356, 8169440, 759969, 7063561,
  189548, 4827145, 3159746, 6529015, 5971092, 8202977, 1315589, 1341330, 1285669, 6795489, 7567685, 6940675, 5361315, 4499357, 4751448, 3839961,
  2091667, 3407706, 2316500, 3817976, 5037939, 2244091, 5933984, 4817955, 266997, 2434439, 7144689, 3513181, 4860065, 4621053, 7183191, 5187039,
  900702, 1859098, 909542, 819034, 495491, 6767243, 8337157, 7857917, 7725090, 5257975, 2031748, 3207046, 4823422, 7855319, 7611795, 4784579,
  342297, 286988, 5942594, 4108315, 3437287, 5038140, 1735879, 203044, 2842341, 2691481, 5790267, 1265009, 4055324, 1247620, 2486353, 1595974,
  4613401, 1250494, 2635921, 4832145, 5386378, 1869119, 1903435, 7329447, 7047359, 1237275, 5062207, 6950192, 7929317, 1312455, 3306115, 6417775,
  7100756, 1917081, 5834105, 7005614, 1500165, 777191, 2235880, 3406031, 7838005, 5548557, 6709241, 6533464, 5796124, 4656147, 594136, 4603424,
  6366809, 2432395, 2454455, 8215696, 1957272, 3369112, 185531, 7173032, 5196991, 162844, 1616392, 3014001, 810149, 1652634, 4686184, 6581310,
  5341501, 3523897, 3866901, 269760, 2213111, 7404533, 1717735, 472078, 7953734, 1723600, 6577327, 1910376, 6712985, 7276084, 8119771, 4546524,
  5441381, 6144432, 7959518, 6094090, 183443, 7403526, 1612842, 4834730, 7826001, 3919660, 8332111, 7018208, 3937738, 1400424, 7534263, 1976782,
]);

function montReduce(xBI) {
  const t = ((xBI & 0xffffffffn) * Q_NEG_INV_BI) & 0xffffffffn;
  const u = Number((xBI + t * Q_BI) >> 32n);
  return u >= MLDSA65_Q ? u - MLDSA65_Q : u;
}

function montMul(a, b) {
  return montReduce(BigInt(a) * BigInt(b));
}

function fieldAdd(a, b) {
  const s = a + b;
  return s >= MLDSA65_Q ? s - MLDSA65_Q : s;
}

function fieldSub(a, b) {
  const d = a - b + MLDSA65_Q;
  return d >= MLDSA65_Q ? d - MLDSA65_Q : d;
}

function toMontgomery(a) {
  return montMul(a, MONT_RR);
}

function subToMontgomery(a, b) {
  return montMul(a - b + MLDSA65_Q, MONT_RR);
}

function fromMontgomery(a) {
  return montReduce(BigInt(a));
}

function centeredMod(a) {
  const x = fromMontgomery(a);
  return x <= (MLDSA65_Q >> 1) ? x : x - MLDSA65_Q;
}

function infinityNorm(a) {
  const x = fromMontgomery(a);
  return x <= (MLDSA65_Q >> 1) ? x : MLDSA65_Q - x;
}

function polyNTT(src) {
  const f = new Uint32Array(src);
  let m = 0;
  for (let len = 128; len >= 1; len >>= 1) {
    for (let start = 0; start < 256; start += 2 * len) {
      const zeta = MLDSA_ZETAS[++m];
      for (let j = start; j < start + len; j++) {
        const t = montMul(zeta, f[j + len]);
        f[j + len] = fieldSub(f[j], t);
        f[j] = fieldAdd(f[j], t);
      }
    }
  }
  return f;
}

function polyInvNTT(src) {
  const f = new Uint32Array(src);
  let m = 255;
  for (let len = 1; len < 256; len <<= 1) {
    for (let start = 0; start < 256; start += 2 * len) {
      const zeta = MLDSA_ZETAS[m--];
      for (let j = start; j < start + len; j++) {
        const t = f[j];
        f[j] = fieldAdd(t, f[j + len]);
        f[j + len] = montReduce(BigInt(zeta) * BigInt(f[j + len] - t + MLDSA65_Q));
      }
    }
  }
  for (let i = 0; i < 256; i++) {
    f[i] = montMul(f[i], MONT_INV256);
  }
  return f;
}

function nttAdd(a, b) {
  const out = new Uint32Array(256);
  for (let i = 0; i < 256; i++) out[i] = fieldAdd(a[i], b[i]);
  return out;
}

function nttSub(a, b) {
  const out = new Uint32Array(256);
  for (let i = 0; i < 256; i++) out[i] = fieldSub(a[i], b[i]);
  return out;
}

function nttMul(a, b) {
  const out = new Uint32Array(256);
  for (let i = 0; i < 256; i++) out[i] = montMul(a[i], b[i]);
  return out;
}

function sampleNTT(rho, s, r) {
  const g = newShake128();
  g.write(rho);
  g.write(new Uint8Array([s, r]));
  const poly = new Uint32Array(256);
  let j = 0;
  let buf = g.read(168);
  let off = 0;
  while (j < 256) {
    if (off + 3 > buf.length) {
      buf = g.read(168);
      off = 0;
    }
    const v = (buf[off] | (buf[off + 1] << 8) | (buf[off + 2] << 16)) & 0x7fffff;
    off += 3;
    if (v < MLDSA65_Q) {
      poly[j++] = toMontgomery(v);
    }
  }
  return poly;
}

function expandMatrixA65(rho) {
  const A = new Array(MLDSA65_K * MLDSA65_L);
  for (let r = 0; r < MLDSA65_K; r++) {
    for (let s = 0; s < MLDSA65_L; s++) {
      A[r * MLDSA65_L + s] = sampleNTT(rho, s, r);
    }
  }
  return A;
}

function sampleInBall65(cTilde) {
  const h = newShake256();
  h.write(cTilde);
  const signs = h.read(8);
  const c = new Uint32Array(256);
  for (let i = 256 - MLDSA65_TAU; i < 256; i++) {
    let jByte = h.read(1)[0];
    while (jByte > i) {
      jByte = h.read(1)[0];
    }
    c[i] = c[jByte];
    const bitIdx = i + MLDSA65_TAU - 256;
    const bit = (signs[bitIdx >> 3] >> (bitIdx & 7)) & 1;
    c[jByte] = bit === 0 ? MONT_ONE : MONT_MINUS_ONE;
  }
  return c;
}

function highBits32(x) {
  let r1 = (x + 127) >>> 7;
  r1 = Math.imul(r1, 1025) + (1 << 21);
  r1 >>>= 22;
  return r1 & 0x0f;
}

function decompose32(montElem) {
  const x = fromMontgomery(montElem);
  const r1 = highBits32(x);
  let r0 = x - r1 * 2 * MLDSA65_GAMMA2;
  if (r0 > (MLDSA65_Q >> 1)) {
    r0 -= MLDSA65_Q;
  }
  return { r1, r0 };
}

function useHint32Poly(wPoly, hPoly) {
  const out = new Uint8Array(256);
  for (let i = 0; i < 256; i++) {
    const { r1, r0 } = decompose32(wPoly[i]);
    if (hPoly[i] === 1) {
      out[i] = r0 > 0 ? (r1 + 1) & 0x0f : (r1 + 15) & 0x0f;
    } else {
      out[i] = r1;
    }
  }
  return out;
}

function w1Encode32(w1Poly) {
  const out = new Uint8Array(128);
  for (let i = 0; i < 256; i += 2) {
    out[i >> 1] = (w1Poly[i] & 0x0f) | ((w1Poly[i + 1] & 0x0f) << 4);
  }
  return out;
}

/**
 * Inspects and validates FIPS 204 `ML-DSA-65` public key bytes (`1952B`).
 */
export function inspectMLDSA65PublicKey(pkBytes) {
  const pk = toUint8Array(pkBytes);
  if (pk.length !== MLDSA65_PUBLIC_KEY_BYTES) {
    throw new Error(`Invalid ML-DSA-65 public key size: expected ${MLDSA65_PUBLIC_KEY_BYTES}B, got ${pk.length}B`);
  }
  const rho = pk.slice(0, 32);
  const t1 = new Array(MLDSA65_K);
  let off = 32;
  for (let r = 0; r < MLDSA65_K; r++) {
    const coeffs = new Uint16Array(256);
    for (let i = 0; i < 256; i += 4) {
      const b0 = pk[off];
      const b1 = pk[off + 1];
      const b2 = pk[off + 2];
      const b3 = pk[off + 3];
      const b4 = pk[off + 4];
      coeffs[i] = b0 | ((b1 & 0x03) << 8);
      coeffs[i + 1] = (b1 >> 2) | ((b2 & 0x0f) << 6);
      coeffs[i + 2] = (b2 >> 4) | ((b3 & 0x3f) << 4);
      coeffs[i + 3] = (b3 >> 6) | (b4 << 2);
      off += 5;
    }
    t1[r] = coeffs;
  }
  const tr = newShake256().write(pk).read(64);
  return { rho, t1, tr, byteLength: pk.length };
}

/**
 * Inspects and structurally validates a FIPS 204 `ML-DSA-65` signature (`3309B`),
 * checking `c_tilde` (48B), hint weight <= omega (55), monotonic hint index ordering,
 * zeroed spare hint indices, and `||z||_inf < gamma1 - beta` (`524092`).
 */
export function inspectMLDSA65Signature(sigBytes) {
  const sig = toUint8Array(sigBytes);
  if (sig.length !== MLDSA65_SIGNATURE_BYTES) {
    throw new Error(`Invalid ML-DSA-65 signature size: expected ${MLDSA65_SIGNATURE_BYTES}B, got ${sig.length}B`);
  }
  const cTilde = sig.slice(0, MLDSA65_CTILDE_BYTES);
  const z = new Array(MLDSA65_L);
  let off = MLDSA65_CTILDE_BYTES;
  let maxZInfinityNorm = 0;

  for (let idx = 0; idx < MLDSA65_L; idx++) {
    const poly = new Uint32Array(256);
    for (let i = 0; i < 256; i += 2) {
      const w0 = (sig[off] | (sig[off + 1] << 8) | (sig[off + 2] << 16)) & 0xfffff;
      const w1 = ((sig[off + 2] >> 4) | (sig[off + 3] << 4) | (sig[off + 4] << 12)) & 0xfffff;
      off += 5;
      const m0 = subToMontgomery(MLDSA65_GAMMA1, w0);
      const m1 = subToMontgomery(MLDSA65_GAMMA1, w1);
      const n0 = infinityNorm(m0);
      const n1 = infinityNorm(m1);
      if (n0 > maxZInfinityNorm) maxZInfinityNorm = n0;
      if (n1 > maxZInfinityNorm) maxZInfinityNorm = n1;
      poly[i] = m0;
      poly[i + 1] = m1;
    }
    z[idx] = poly;
  }

  const hintBuf = sig.subarray(off);
  if (hintBuf.length !== MLDSA65_OMEGA + MLDSA65_K) {
    throw new Error('Malformed ML-DSA-65 hint vector length');
  }
  const h = new Array(MLDSA65_K);
  let cursor = 0;
  for (let i = 0; i < MLDSA65_K; i++) {
    const hPoly = new Uint8Array(256);
    const limit = hintBuf[MLDSA65_OMEGA + i];
    if (limit < cursor || limit > MLDSA65_OMEGA) {
      throw new Error(`Invalid ML-DSA-65 hint limit ${limit} (omega=${MLDSA65_OMEGA})`);
    }
    const first = cursor;
    while (cursor < limit) {
      if (cursor > first && hintBuf[cursor - 1] >= hintBuf[cursor]) {
        throw new Error('Non-monotonic ML-DSA-65 hint index ordering');
      }
      hPoly[hintBuf[cursor]] = 1;
      cursor++;
    }
    h[i] = hPoly;
  }
  const hintWeight = cursor;
  for (let i = cursor; i < MLDSA65_OMEGA; i++) {
    if (hintBuf[i] !== 0) {
      throw new Error('Non-zero padding in ML-DSA-65 hint indices');
    }
  }
  if (maxZInfinityNorm >= MLDSA65_GAMMA1_MINUS_BETA) {
    throw new Error(
      `ML-DSA-65 ||z||_inf bound violated: ${maxZInfinityNorm} >= ${MLDSA65_GAMMA1_MINUS_BETA}`,
    );
  }

  return {
    cTilde,
    z,
    h,
    hintWeight,
    maxZInfinityNorm,
    withinZBound: maxZInfinityNorm < MLDSA65_GAMMA1_MINUS_BETA,
    withinOmegaBound: hintWeight <= MLDSA65_OMEGA,
  };
}

function computeMLDSAMessageMu(tr, messageBytes, contextStr) {
  const ctxBytes = textEncoder.encode(contextStr || '');
  if (ctxBytes.length > 255) {
    throw new Error('ML-DSA context exceeds 255 bytes');
  }
  return newShake256()
    .write(tr)
    .write(new Uint8Array([0, ctxBytes.length]))
    .write(ctxBytes)
    .write(messageBytes)
    .read(64);
}

/**
 * Cryptographically verifies a FIPS 204 `ML-DSA-65` signature over `messageBytes`,
 * executing full structural, hint-weight, `||z||_inf`, and NTT polynomial `w'_1` commitment checks.
 */
export function verifyMLDSA65(pkBytes, messageBytes, sigBytes, context = COMPOSITE_PQ_DOMAIN_MLDSA65_ED25519) {
  try {
    const pkInfo = inspectMLDSA65PublicKey(pkBytes);
    const sigInfo = inspectMLDSA65Signature(sigBytes);
    const mu = computeMLDSAMessageMu(pkInfo.tr, toUint8Array(messageBytes), context);

    const A = expandMatrixA65(pkInfo.rho);
    const t1Hat = new Array(MLDSA65_K);
    for (let i = 0; i < MLDSA65_K; i++) {
      const shifted = new Uint32Array(256);
      for (let j = 0; j < 256; j++) {
        shifted[j] = toMontgomery(pkInfo.t1[i][j] << MLDSA65_D);
      }
      t1Hat[i] = polyNTT(shifted);
    }

    const cHat = polyNTT(sampleInBall65(sigInfo.cTilde));
    const zHat = sigInfo.z.map((zp) => polyNTT(zp));

    const shake = newShake256().write(mu);
    for (let i = 0; i < MLDSA65_K; i++) {
      let wHat = new Uint32Array(256);
      for (let j = 0; j < MLDSA65_L; j++) {
        wHat = nttAdd(wHat, nttMul(A[i * MLDSA65_L + j], zHat[j]));
      }
      wHat = nttSub(wHat, nttMul(cHat, t1Hat[i]));
      const wApprox = polyInvNTT(wHat);
      const w1 = useHint32Poly(wApprox, sigInfo.h[i]);
      shake.write(w1Encode32(w1));
    }

    const computedCTilde = shake.read(MLDSA65_CTILDE_BYTES);
    return constantTimeEqual(sigInfo.cTilde, computedCTilde);
  } catch {
    return false;
  }
}

function sampleBoundedPolyEta4(rhoPrime, index) {
  const h = newShake256().write(rhoPrime).write(new Uint8Array([index, 0]));
  const poly = new Uint32Array(256);
  let j = 0;
  let buf = h.read(136);
  let off = 0;
  while (j < 256) {
    if (off >= buf.length) {
      buf = h.read(136);
      off = 0;
    }
    const byte = buf[off++];
    const b0 = byte & 0x0f;
    const b1 = byte >>> 4;
    if (b0 <= 8) poly[j++] = subToMontgomery(4, b0);
    if (j < 256 && b1 <= 8) poly[j++] = subToMontgomery(4, b1);
  }
  return poly;
}

function power2Round(montElem) {
  const r = fromMontgomery(montElem);
  const r1 = (r + (1 << (MLDSA65_D - 1)) - 1) >>> MLDSA65_D;
  const r0Mont = subToMontgomery(r, r1 << MLDSA65_D);
  return { r1, r0Mont };
}

function pkEncode65(rho, t1) {
  const out = new Uint8Array(MLDSA65_PUBLIC_KEY_BYTES);
  out.set(rho, 0);
  let off = 32;
  for (let r = 0; r < MLDSA65_K; r++) {
    const w = t1[r];
    for (let i = 0; i < 256; i += 4) {
      const c0 = w[i];
      const c1 = w[i + 1];
      const c2 = w[i + 2];
      const c3 = w[i + 3];
      out[off] = c0 & 0xff;
      out[off + 1] = ((c0 >>> 8) | (c1 << 2)) & 0xff;
      out[off + 2] = ((c1 >>> 6) | (c2 << 4)) & 0xff;
      out[off + 3] = ((c2 >>> 4) | (c3 << 6)) & 0xff;
      out[off + 4] = (c3 >>> 2) & 0xff;
      off += 5;
    }
  }
  return out;
}

function expandMask20(nonce, counter) {
  const h = newShake256()
    .write(nonce)
    .write(new Uint8Array([counter & 0xff, (counter >>> 8) & 0xff]));
  const raw = h.read(640);
  const poly = new Uint32Array(256);
  let off = 0;
  for (let i = 0; i < 256; i += 2) {
    const w0 = (raw[off] | (raw[off + 1] << 8) | (raw[off + 2] << 16)) & 0xfffff;
    const w1 = ((raw[off + 2] >>> 4) | (raw[off + 3] << 4) | (raw[off + 4] << 12)) & 0xfffff;
    off += 5;
    poly[i] = subToMontgomery(MLDSA65_GAMMA1, w0);
    poly[i + 1] = subToMontgomery(MLDSA65_GAMMA1, w1);
  }
  return poly;
}

function bitPack20(poly, out, offset) {
  let off = offset;
  for (let i = 0; i < 256; i += 2) {
    const w0 = MLDSA65_GAMMA1 - centeredMod(poly[i]);
    const w1 = MLDSA65_GAMMA1 - centeredMod(poly[i + 1]);
    out[off] = w0 & 0xff;
    out[off + 1] = (w0 >>> 8) & 0xff;
    out[off + 2] = ((w0 >>> 16) & 0x0f) | ((w1 << 4) & 0xf0);
    out[off + 3] = (w1 >>> 4) & 0xff;
    out[off + 4] = (w1 >>> 12) & 0xff;
    off += 5;
  }
  return off;
}

/**
 * Deterministically derives a FIPS 204 `ML-DSA-65` key pair from a 32-byte seed,
 * matching Go 1.27 `mldsa.NewPrivateKey(mldsa.MLDSA65(), seed32)` bit-for-bit.
 */
export function deriveMLDSA65KeyPair(seed32) {
  const seed = toUint8Array(seed32);
  if (seed.length !== MLDSA65_SEED_BYTES) {
    throw new Error('ML-DSA-65 seed must be 32 bytes');
  }
  const xi = newShake256().write(seed).write(new Uint8Array([MLDSA65_K, MLDSA65_L]));
  const rho = xi.read(32);
  const rhoPrime = xi.read(64);
  const K = xi.read(32);

  const A = expandMatrixA65(rho);
  const s1Hat = new Array(MLDSA65_L);
  for (let r = 0; r < MLDSA65_L; r++) {
    s1Hat[r] = polyNTT(sampleBoundedPolyEta4(rhoPrime, r));
  }
  const s2Hat = new Array(MLDSA65_K);
  for (let r = 0; r < MLDSA65_K; r++) {
    s2Hat[r] = polyNTT(sampleBoundedPolyEta4(rhoPrime, MLDSA65_L + r));
  }

  const t1 = new Array(MLDSA65_K);
  const t0Hat = new Array(MLDSA65_K);
  for (let i = 0; i < MLDSA65_K; i++) {
    let tHat = s2Hat[i];
    for (let j = 0; j < MLDSA65_L; j++) {
      tHat = nttAdd(tHat, nttMul(A[i * MLDSA65_L + j], s1Hat[j]));
    }
    const tPoly = polyInvNTT(tHat);
    const t1Row = new Uint16Array(256);
    const t0Row = new Uint32Array(256);
    for (let j = 0; j < 256; j++) {
      const { r1, r0Mont } = power2Round(tPoly[j]);
      t1Row[j] = r1;
      t0Row[j] = r0Mont;
    }
    t1[i] = t1Row;
    t0Hat[i] = polyNTT(t0Row);
  }

  const publicKey = pkEncode65(rho, t1);
  const tr = newShake256().write(publicKey).read(64);
  return { publicKey, tr, K, A, s1Hat, s2Hat, t0Hat };
}

/**
 * Signs `messageBytes` deterministically under FIPS 204 `ML-DSA-65` (`SignDeterministic`),
 * matching Go 1.27 `mldsa.PrivateKey.SignDeterministic` bit-for-bit.
 */
export function signMLDSA65Deterministic(derivedKey, messageBytes, context = COMPOSITE_PQ_DOMAIN_MLDSA65_ED25519) {
  const mu = computeMLDSAMessageMu(derivedKey.tr, toUint8Array(messageBytes), context);
  const rndZero = new Uint8Array(32);
  const nonce = newShake256().write(derivedKey.K).write(rndZero).write(mu).read(64);
  const gamma2Beta = MLDSA65_GAMMA2 - MLDSA65_BETA;

  let kappa = 0;
  for (;;) {
    const y = new Array(MLDSA65_L);
    const yHat = new Array(MLDSA65_L);
    for (let r = 0; r < MLDSA65_L; r++) {
      y[r] = expandMask20(nonce, kappa + r);
      yHat[r] = polyNTT(y[r]);
    }
    kappa += MLDSA65_L;

    const w = new Array(MLDSA65_K);
    const shakeW1 = newShake256().write(mu);
    for (let i = 0; i < MLDSA65_K; i++) {
      let wHat = new Uint32Array(256);
      for (let j = 0; j < MLDSA65_L; j++) {
        wHat = nttAdd(wHat, nttMul(derivedKey.A[i * MLDSA65_L + j], yHat[j]));
      }
      w[i] = polyInvNTT(wHat);
      const w1 = new Uint8Array(256);
      for (let j = 0; j < 256; j++) w1[j] = highBits32(fromMontgomery(w[i][j]));
      shakeW1.write(w1Encode32(w1));
    }

    const cTilde = shakeW1.read(MLDSA65_CTILDE_BYTES);
    const cHat = polyNTT(sampleInBall65(cTilde));

    const z = new Array(MLDSA65_L);
    let reject = false;
    for (let j = 0; j < MLDSA65_L; j++) {
      const cs1 = polyInvNTT(nttMul(cHat, derivedKey.s1Hat[j]));
      const zPoly = nttAdd(y[j], cs1);
      for (let idx = 0; idx < 256; idx++) {
        if (infinityNorm(zPoly[idx]) >= MLDSA65_GAMMA1_MINUS_BETA) {
          reject = true;
          break;
        }
      }
      if (reject) break;
      z[j] = zPoly;
    }
    if (reject) continue;

    const cs2 = new Array(MLDSA65_K);
    for (let i = 0; i < MLDSA65_K; i++) {
      cs2[i] = polyInvNTT(nttMul(cHat, derivedKey.s2Hat[i]));
      const r0Check = nttSub(w[i], cs2[i]);
      for (let idx = 0; idx < 256; idx++) {
        const { r0 } = decompose32(r0Check[idx]);
        if (Math.abs(r0) >= gamma2Beta) {
          reject = true;
          break;
        }
      }
      if (reject) break;
    }
    if (reject) continue;

    const h = new Array(MLDSA65_K);
    let hintCount = 0;
    for (let i = 0; i < MLDSA65_K; i++) {
      const ct0 = polyInvNTT(nttMul(cHat, derivedKey.t0Hat[i]));
      for (let idx = 0; idx < 256; idx++) {
        if (infinityNorm(ct0[idx]) >= MLDSA65_GAMMA2) {
          reject = true;
          break;
        }
      }
      if (reject) break;

      const hPoly = new Uint8Array(256);
      const rPlusZ = nttSub(w[i], cs2[i]);
      const rElem = nttAdd(rPlusZ, ct0);
      for (let idx = 0; idx < 256; idx++) {
        const v1 = highBits32(fromMontgomery(rPlusZ[idx]));
        const r1 = highBits32(fromMontgomery(rElem[idx]));
        if (v1 !== r1) {
          hPoly[idx] = 1;
          hintCount++;
        }
      }
      h[i] = hPoly;
    }
    if (reject || hintCount > MLDSA65_OMEGA) continue;

    const sig = new Uint8Array(MLDSA65_SIGNATURE_BYTES);
    sig.set(cTilde, 0);
    let off = MLDSA65_CTILDE_BYTES;
    for (let j = 0; j < MLDSA65_L; j++) {
      off = bitPack20(z[j], sig, off);
    }
    let hIdx = 0;
    for (let i = 0; i < MLDSA65_K; i++) {
      for (let j = 0; j < 256; j++) {
        if (h[i][j] !== 0) {
          sig[off + hIdx] = j;
          hIdx++;
        }
      }
      sig[off + MLDSA65_OMEGA + i] = hIdx;
    }
    return sig;
  }
}

// ============================================================================
// Composite JWK, RFC 7638 Thumbprint & CompositePQJWTInspector
// ============================================================================

export function buildCompositePQSigningInput(signingInputBytes, context = '') {
  const ctxBytes = textEncoder.encode(context);
  if (ctxBytes.length > 255) {
    throw new Error('Composite PQ context exceeds 255 bytes');
  }
  return concatBytes(
    textEncoder.encode(COMPOSITE_PQ_PREFIX),
    textEncoder.encode(COMPOSITE_PQ_DOMAIN_MLDSA65_ED25519),
    new Uint8Array([ctxBytes.length]),
    ctxBytes,
    toUint8Array(signingInputBytes),
  );
}

export function validateCompositePQPublicJWK(jwk) {
  if (!jwk || typeof jwk !== 'object' || Array.isArray(jwk)) {
    throw new Error('Composite PQ JWK must be a JSON object');
  }
  for (const field of FORBIDDEN_JWK_PRIVATE_FIELDS) {
    if (Object.prototype.hasOwnProperty.call(jwk, field)) {
      throw new Error(`Composite PQ public JWK must not contain private key field "${field}"`);
    }
  }
  if (jwk.kty !== COMPOSITE_PQ_JWK_KTY || jwk.alg !== ALG_MLDSA65_ED25519) {
    throw new Error(`Expected kty="AKP" and alg="MLDSA65-Ed25519", got kty="${jwk.kty}" alg="${jwk.alg}"`);
  }
  const mlBytes = decodeBase64URLStrict(jwk.x_mldsa65);
  const edBytes = decodeBase64URLStrict(jwk.x_ed25519);
  if (mlBytes.length !== MLDSA65_PUBLIC_KEY_BYTES) {
    throw new Error(`Invalid x_mldsa65 size: expected ${MLDSA65_PUBLIC_KEY_BYTES}B, got ${mlBytes.length}B`);
  }
  if (edBytes.length !== ED25519_PUBLIC_KEY_BYTES) {
    throw new Error(`Invalid x_ed25519 size: expected ${ED25519_PUBLIC_KEY_BYTES}B, got ${edBytes.length}B`);
  }
  inspectMLDSA65PublicKey(mlBytes);
  return { mlBytes, edBytes };
}

/**
 * Computes the canonical RFC 7638 SHA-256 JWK Thumbprint via WebCrypto `crypto.subtle.digest('SHA-256', ...)`,
 * matching Go `ComputeCompositePQJWKThumbprint` byte-for-byte.
 */
export async function computeCompositePQJWKThumbprint(jwk) {
  validateCompositePQPublicJWK(jwk);
  const canonical = JSON.stringify({
    alg: ALG_MLDSA65_ED25519,
    kty: COMPOSITE_PQ_JWK_KTY,
    x_ed25519: jwk.x_ed25519,
    x_mldsa65: jwk.x_mldsa65,
  });
  const digest = await getSubtleCrypto().digest('SHA-256', textEncoder.encode(canonical));
  return encodeBase64URL(new Uint8Array(digest));
}

export class CompositePQJWTInspector {
  static parse(compactJWT) {
    if (typeof compactJWT !== 'string' || compactJWT.length === 0 || compactJWT.length > 65536 || /\s/.test(compactJWT)) {
      throw new Error('Malformed or oversized composite PQ JWT');
    }
    const parts = compactJWT.split('.');
    if (parts.length !== 3 || !parts[0] || !parts[1] || !parts[2]) {
      throw new Error('Expected 3-part compact JWS structure');
    }

    const headerBytes = decodeBase64URLStrict(parts[0]);
    const payloadBytes = decodeBase64URLStrict(parts[1]);
    const sigBytes = decodeBase64URLStrict(parts[2]);

    const header = JSON.parse(textDecoder.decode(headerBytes));
    if (!header || typeof header !== 'object' || Array.isArray(header)) {
      throw new Error('Invalid JWS protected header');
    }
    if (Object.prototype.hasOwnProperty.call(header, 'crit')) {
      throw new Error('Unsupported critical JWS header extension');
    }
    if (header.alg !== ALG_MLDSA65_ED25519) {
      throw new Error(`Unsupported composite JWS alg "${header.alg}"`);
    }
    if (sigBytes.length !== COMPOSITE_PQ_SIGNATURE_BYTES) {
      throw new Error(
        `Invalid composite signature length: expected ${COMPOSITE_PQ_SIGNATURE_BYTES}B, got ${sigBytes.length}B`,
      );
    }

    const payload = JSON.parse(textDecoder.decode(payloadBytes));
    const mldsa65Signature = sigBytes.slice(0, MLDSA65_SIGNATURE_BYTES);
    const ed25519Signature = sigBytes.slice(MLDSA65_SIGNATURE_BYTES);
    const mldsaInspection = inspectMLDSA65Signature(mldsa65Signature);

    return {
      header,
      payload,
      signingInputBytes: textEncoder.encode(`${parts[0]}.${parts[1]}`),
      mldsa65Signature,
      ed25519Signature,
      mldsaInspection: {
        hintWeight: mldsaInspection.hintWeight,
        maxZInfinityNorm: mldsaInspection.maxZInfinityNorm,
        withinZBound: mldsaInspection.withinZBound,
        withinOmegaBound: mldsaInspection.withinOmegaBound,
      },
    };
  }

  static encodeEnvelope({ header, payload, mldsa65Signature, ed25519Signature }) {
    const mlSig = toUint8Array(mldsa65Signature);
    const edSig = toUint8Array(ed25519Signature);
    if (mlSig.length !== MLDSA65_SIGNATURE_BYTES || edSig.length !== ED25519_SIGNATURE_BYTES) {
      throw new Error('Composite JWS envelope requires 3309B ML-DSA-65 and 64B Ed25519 signatures');
    }
    inspectMLDSA65Signature(mlSig);
    const hdrObj = { ...header, alg: ALG_MLDSA65_ED25519 };
    const b64Hdr = encodeBase64URL(textEncoder.encode(JSON.stringify(hdrObj)));
    const b64Payload = encodeBase64URL(textEncoder.encode(JSON.stringify(payload)));
    const b64Sig = encodeBase64URL(concatBytes(mlSig, edSig));
    return `${b64Hdr}.${b64Payload}.${b64Sig}`;
  }

  static async computeThumbprint(jwk) {
    return computeCompositePQJWKThumbprint(jwk);
  }

  /**
   * Verifies BOTH the classical Ed25519 half (via WebCrypto `crypto.subtle.verify`) AND
   * the post-quantum FIPS 204 `ML-DSA-65` half (structural/hint/`||z||_inf` + NTT commitment check).
   */
  static async verify(compactJWT, jwk, options = {}) {
    const parsed = CompositePQJWTInspector.parse(compactJWT);
    const resolvedJWK = jwk || parsed.header.jwk;
    const { mlBytes, edBytes } = validateCompositePQPublicJWK(resolvedJWK);

    if (options.expectedTyp && String(parsed.header.typ || '').toLowerCase() !== String(options.expectedTyp).toLowerCase()) {
      throw new Error(`Unexpected JWT typ "${parsed.header.typ}" (expected "${options.expectedTyp}")`);
    }

    const compositeMessage = buildCompositePQSigningInput(parsed.signingInputBytes, options.context || '');

    const subtle = getSubtleCrypto();
    const edCryptoKey = await subtle.importKey('raw', edBytes, { name: 'Ed25519' }, false, ['verify']);
    const edValid = await subtle.verify({ name: 'Ed25519' }, edCryptoKey, parsed.ed25519Signature, compositeMessage);
    const pqValid = verifyMLDSA65(
      mlBytes,
      compositeMessage,
      parsed.mldsa65Signature,
      COMPOSITE_PQ_DOMAIN_MLDSA65_ED25519,
    );

    if (!edValid || !pqValid) {
      throw new Error('Composite MLDSA65-Ed25519 signature verification failed');
    }

    const claims = parsed.payload;
    if (options.expectedIssuer && claims.iss !== options.expectedIssuer) {
      throw new Error(`JWT issuer mismatch: got "${claims.iss}"`);
    }
    if (options.expectedAudience) {
      const audList = Array.isArray(claims.aud) ? claims.aud : (claims.aud ? [claims.aud] : []);
      if (!audList.includes(options.expectedAudience)) {
        throw new Error('JWT audience mismatch');
      }
    }

    if (!options.skipTimeValidation) {
      const nowSec = typeof options.nowSeconds === 'number'
        ? options.nowSeconds
        : Math.floor(Date.now() / 1000);
      const skew = typeof options.clockSkewSeconds === 'number' ? options.clockSkewSeconds : 60;
      if (typeof claims.exp === 'number' && nowSec > claims.exp + skew) {
        throw new Error('Composite PQ JWT has expired');
      }
      if (typeof claims.nbf === 'number' && nowSec + skew < claims.nbf) {
        throw new Error('Composite PQ JWT is not yet valid (nbf)');
      }
      if (typeof claims.iat === 'number' && claims.iat > nowSec + skew) {
        throw new Error('Composite PQ JWT iat is in the future');
      }
    }

    const jkt = await computeCompositePQJWKThumbprint(resolvedJWK);
    return {
      valid: true,
      header: parsed.header,
      claims,
      jkt,
      mldsaInspection: parsed.mldsaInspection,
    };
  }
}

// ============================================================================
// Post-Quantum Sender-Constrained RFC 9449 DPoP Client Helper
// ============================================================================

export function normalizePQDPoPHTU(rawUrl) {
  const u = new URL(String(rawUrl));
  const protocol = u.protocol.toLowerCase();
  if (protocol !== 'http:' && protocol !== 'https:') {
    throw new Error('DPoP htu requires http or https scheme');
  }
  if (u.username || u.password) {
    throw new Error('DPoP htu must not include userinfo credentials');
  }
  let host = u.hostname.toLowerCase();
  let port = u.port;
  if ((protocol === 'http:' && port === '80') || (protocol === 'https:' && port === '443')) {
    port = '';
  }
  const authority = port ? `${host}:${port}` : host;
  const pathname = u.pathname || '/';
  return `${protocol}//${authority}${pathname}`;
}

export async function computePQDPoPATH(accessToken) {
  const digest = await getSubtleCrypto().digest('SHA-256', textEncoder.encode(String(accessToken)));
  return encodeBase64URL(new Uint8Array(digest));
}

export class PQDPoPClientHelper {
  #mldsaKey;
  #edPrivKey;
  #publicJWK;
  #jkt;
  #nonceByOrigin = new Map();
  #replaySet = new Set();

  constructor({ mldsaKey, edPrivKey, publicJWK, jkt }) {
    this.#mldsaKey = mldsaKey;
    this.#edPrivKey = edPrivKey;
    this.#publicJWK = Object.freeze({ ...publicJWK });
    this.#jkt = jkt;
  }

  static async fromSeed(seed64) {
    const seed = toUint8Array(seed64);
    if (seed.length !== COMPOSITE_PQ_SEED_BYTES) {
      throw new Error(`Composite PQ seed must be ${COMPOSITE_PQ_SEED_BYTES} bytes`);
    }
    const mlSeed = seed.subarray(0, 32);
    const edSeed = seed.subarray(32, 64);

    const mldsaKey = deriveMLDSA65KeyPair(mlSeed);
    const subtle = getSubtleCrypto();
    const pkcs8 = concatBytes(ED25519_PKCS8_PREFIX, edSeed);
    const edPrivKey = await subtle.importKey('pkcs8', pkcs8, { name: 'Ed25519' }, true, ['sign']);
    const exportedEd = await subtle.exportKey('jwk', edPrivKey);

    const publicJWK = {
      kty: COMPOSITE_PQ_JWK_KTY,
      alg: ALG_MLDSA65_ED25519,
      x_mldsa65: encodeBase64URL(mldsaKey.publicKey),
      x_ed25519: exportedEd.x,
    };
    const jkt = await computeCompositePQJWKThumbprint(publicJWK);
    return new PQDPoPClientHelper({ mldsaKey, edPrivKey, publicJWK, jkt });
  }

  static async generate() {
    const seed64 = new Uint8Array(COMPOSITE_PQ_SEED_BYTES);
    globalThis.crypto.getRandomValues(seed64);
    try {
      return await PQDPoPClientHelper.fromSeed(seed64);
    } finally {
      seed64.fill(0);
    }
  }

  get publicJWK() {
    return this.#publicJWK;
  }

  get jkt() {
    return this.#jkt;
  }

  async signCompositeJWT(claims, options = {}) {
    const header = {
      alg: ALG_MLDSA65_ED25519,
      ...(options.embedJWK ? { jwk: { ...this.#publicJWK } } : {}),
      kid: options.kid || this.#jkt,
      typ: options.typ || 'JWT',
    };
    const b64Hdr = encodeBase64URL(textEncoder.encode(JSON.stringify(header)));
    const b64Payload = encodeBase64URL(textEncoder.encode(JSON.stringify(claims || {})));
    const signingInput = textEncoder.encode(`${b64Hdr}.${b64Payload}`);
    const compositeMsg = buildCompositePQSigningInput(signingInput, options.context || '');

    const mlSig = signMLDSA65Deterministic(this.#mldsaKey, compositeMsg, COMPOSITE_PQ_DOMAIN_MLDSA65_ED25519);
    const edSigBuf = await getSubtleCrypto().sign({ name: 'Ed25519' }, this.#edPrivKey, compositeMsg);
    const edSig = new Uint8Array(edSigBuf);

    return `${b64Hdr}.${b64Payload}.${encodeBase64URL(concatBytes(mlSig, edSig))}`;
  }

  async createProof({ method, url, accessToken = '', nonce = '', jti = '', iat }) {
    const htm = String(method || '').trim().toUpperCase();
    if (!htm) throw new Error('HTTP method (htm) is required for PQ-DPoP proof');
    const htu = normalizePQDPoPHTU(url);
    const origin = new URL(htu).origin;

    let resolvedJTI = String(jti || '').trim();
    if (!resolvedJTI) {
      const rnd = new Uint8Array(16);
      globalThis.crypto.getRandomValues(rnd);
      resolvedJTI = encodeBase64URL(rnd);
    }
    const resolvedIAT = typeof iat === 'number' ? iat : Math.floor(Date.now() / 1000);
    const resolvedNonce = nonce || this.#nonceByOrigin.get(origin) || '';

    const claims = {
      htm,
      htu,
      iat: resolvedIAT,
      jti: resolvedJTI,
    };
    if (accessToken) {
      claims.ath = await computePQDPoPATH(accessToken);
    }
    if (resolvedNonce) {
      claims.nonce = resolvedNonce;
    }

    const header = {
      typ: 'dpop+jwt',
      alg: ALG_MLDSA65_ED25519,
      jwk: { ...this.#publicJWK },
    };
    const b64Hdr = encodeBase64URL(textEncoder.encode(JSON.stringify(header)));
    const b64Payload = encodeBase64URL(textEncoder.encode(JSON.stringify(claims)));
    const signingInput = textEncoder.encode(`${b64Hdr}.${b64Payload}`);
    const compositeMsg = buildCompositePQSigningInput(signingInput, '');

    const mlSig = signMLDSA65Deterministic(this.#mldsaKey, compositeMsg, COMPOSITE_PQ_DOMAIN_MLDSA65_ED25519);
    const edSigBuf = await getSubtleCrypto().sign({ name: 'Ed25519' }, this.#edPrivKey, compositeMsg);
    const edSig = new Uint8Array(edSigBuf);

    return `${b64Hdr}.${b64Payload}.${encodeBase64URL(concatBytes(mlSig, edSig))}`;
  }

  async verifyProof(compactProof, options = {}) {
    const parsed = CompositePQJWTInspector.parse(compactProof);
    if (parsed.header.typ !== 'dpop+jwt' || !parsed.header.jwk) {
      throw new Error('Expected typ="dpop+jwt" with embedded public jwk');
    }
    const verified = await CompositePQJWTInspector.verify(compactProof, parsed.header.jwk, {
      expectedTyp: 'dpop+jwt',
      nowSeconds: options.nowSeconds,
      clockSkewSeconds: options.clockSkewSeconds ?? 60,
    });

    const claims = verified.claims;
    if (!claims.jti || typeof claims.jti !== 'string') {
      throw new Error('Missing jti in PQ-DPoP proof');
    }
    if (options.expectedMethod && claims.htm !== String(options.expectedMethod).toUpperCase()) {
      throw new Error(`PQ-DPoP htm mismatch: got "${claims.htm}"`);
    }
    if (typeof claims.htu !== 'string' || claims.htu.includes('?') || claims.htu.includes('#')) {
      throw new Error('PQ-DPoP htu must not contain query or fragment');
    }
    if (options.expectedUrl && normalizePQDPoPHTU(claims.htu) !== normalizePQDPoPHTU(options.expectedUrl)) {
      throw new Error('PQ-DPoP htu mismatch');
    }
    if (options.expectedAccessToken) {
      const wantATH = await computePQDPoPATH(options.expectedAccessToken);
      if (claims.ath !== wantATH) {
        throw new Error('PQ-DPoP ath mismatch');
      }
    }
    if (options.expectedJKT && verified.jkt !== options.expectedJKT) {
      throw new Error('PQ-DPoP cnf.jkt thumbprint mismatch');
    }
    if (options.expectedTokenClaims?.cnf?.jkt && verified.jkt !== options.expectedTokenClaims.cnf.jkt) {
      throw new Error('PQ-DPoP token cnf.jkt mismatch');
    }
    if (options.expectedNonce && claims.nonce !== options.expectedNonce) {
      throw new Error('PQ-DPoP nonce mismatch');
    }

    const replayStore = options.replaySet || this.#replaySet;
    const replayKey = `${verified.jkt}:${claims.jti}`;
    if (replayStore.has(replayKey)) {
      throw new Error('Replayed PQ-DPoP proof jti rejected');
    }
    replayStore.add(replayKey);

    return {
      jkt: verified.jkt,
      claims,
      publicJWK: parsed.header.jwk,
      mldsaInspection: verified.mldsaInspection,
    };
  }

  async fetchWithPQDPoP(url, { method = 'GET', accessToken = '', headers = {}, body, fetchImpl = globalThis.fetch } = {}) {
    if (typeof fetchImpl !== 'function') {
      throw new Error('fetch implementation is required');
    }
    const origin = new URL(String(url)).origin;
    const buildHeaders = async (nonceOverride = '') => {
      const proof = await this.createProof({ method, url, accessToken, nonce: nonceOverride });
      const out = { ...headers, DPoP: proof };
      if (accessToken) {
        out.Authorization = `DPoP ${accessToken}`;
      }
      return out;
    };

    let resp = await fetchImpl(url, { method, headers: await buildHeaders(), body });
    const nextNonce = resp.headers?.get?.('DPoP-Nonce') || resp.headers?.get?.('dpop-nonce') || '';
    if (nextNonce) {
      this.#nonceByOrigin.set(origin, nextNonce);
    }
    if ((resp.status === 401 || resp.status === 400) && nextNonce) {
      resp = await fetchImpl(url, { method, headers: await buildHeaders(nextNonce), body });
      const rotated = resp.headers?.get?.('DPoP-Nonce') || resp.headers?.get?.('dpop-nonce') || '';
      if (rotated) this.#nonceByOrigin.set(origin, rotated);
    }
    return resp;
  }
}
