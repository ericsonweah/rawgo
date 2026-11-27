'use strict';

/**
 * @rawgo/frontend/storage/opfs-wal-sync (v1.13.0)
 *
 * Zero-dependency Append-Only Binary Write-Ahead Log (`OPFSWALJournal`) backed by
 * Browser Origin Private File System (`FileSystemDirectoryHandle` / `navigator.storage.getDirectory()`)
 * when available, with a deterministic in-memory `Uint8Array` backing driver (`MemoryWALDriver`)
 * for headless, SSR, and Node.js environments.
 *
 * Frame wire format (20-byte header + variable payload):
 *   [0..3]   magic      uint32 BE (`0x5247574c` = "RGWL")
 *   [4..11]  seq        uint64 BE (1-based strictly monotonic sequence number)
 *   [12..15] crc32      uint32 BE (IEEE 802.3 CRC-32 over `seq || payloadLen || payload`)
 *   [16..19] payloadLen uint32 BE (byte length of `payload`)
 *   [20..]   payload    raw record bytes
 *
 * Merkle root format:
 *   RFC 9162 §2.1.1 SHA-256 Merkle Tree Hash (`0x00` leaf prefix, `0x01` interior node prefix),
 *   wire-compatible bit-for-bit with `github.com/ericsonweah/rawgo/primitives/sbom` `v0.2.0`.
 */

export const WAL_FRAME_MAGIC = 0x5247574c; // "RGWL"
export const WAL_FRAME_HEADER_BYTES = 20;
export const DEFAULT_WAL_MAX_PAYLOAD_BYTES = 4 * 1024 * 1024; // 4 MiB
export const RFC9162_EMPTY_ROOT_HEX =
  'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855';

const utf8Encoder = new TextEncoder();
const utf8Decoder = new TextDecoder('utf-8', { fatal: false });

// Precompute IEEE 802.3 CRC-32 lookup table (reflected polynomial 0xedb88320).
const IEEE_CRC32_TABLE = (() => {
  const table = new Uint32Array(256);
  for (let i = 0; i < 256; i++) {
    let c = i;
    for (let k = 0; k < 8; k++) {
      c = (c & 1) !== 0 ? (0xedb88320 ^ (c >>> 1)) : (c >>> 1);
    }
    table[i] = c >>> 0;
  }
  return table;
})();

function resolveWebCrypto(customCrypto) {
  const c = customCrypto || globalThis.crypto;
  if (!c || !c.subtle) {
    throw new Error('WebCrypto API (crypto.subtle) is required');
  }
  return c;
}

function toUint8Array(input, label = 'bytes') {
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

export function bytesToHex(bytes) {
  const u8 = toUint8Array(bytes, 'bytes');
  let out = '';
  for (let i = 0; i < u8.byteLength; i++) {
    out += u8[i].toString(16).padStart(2, '0');
  }
  return out;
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

/**
 * Computes standard IEEE 802.3 CRC-32 (`uint32` unsigned integer `0..0xffffffff`) over one or more `Uint8Array` chunks.
 *
 * @param  {...Uint8Array} chunks
 * @returns {number}
 */
export function computeIEEECRC32(...chunks) {
  let crc = 0xffffffff;
  for (const raw of chunks) {
    const u8 = toUint8Array(raw, 'crc32Chunk');
    for (let i = 0; i < u8.byteLength; i++) {
      crc = IEEE_CRC32_TABLE[(crc ^ u8[i]) & 0xff] ^ (crc >>> 8);
    }
  }
  return (crc ^ 0xffffffff) >>> 0;
}

function encodeFrameCRC32HeaderInputs(seqBig, payloadLength) {
  const buf = new Uint8Array(12);
  const view = new DataView(buf.buffer);
  view.setBigUint64(0, seqBig, false);
  view.setUint32(8, payloadLength >>> 0, false);
  return buf;
}

/**
 * Encodes a single binary WAL frame (`magic | seq | crc32 | payloadLen | payload`).
 *
 * @param {bigint | number} seq
 * @param {Uint8Array} payloadBytes
 * @returns {{ frame: Uint8Array, crc32: number, seq: number }}
 */
export function encodeWALFrame(seq, payloadBytes) {
  const seqBig = typeof seq === 'bigint' ? seq : BigInt(seq);
  if (seqBig <= 0n || seqBig > 0xffffffffffffffffn) {
    throw new RangeError('WAL sequence number must be a positive uint64');
  }
  const payload = toUint8Array(payloadBytes, 'payloadBytes');
  const crcHeaderInput = encodeFrameCRC32HeaderInputs(seqBig, payload.byteLength);
  const crc32 = computeIEEECRC32(crcHeaderInput, payload);

  const frame = new Uint8Array(WAL_FRAME_HEADER_BYTES + payload.byteLength);
  const view = new DataView(frame.buffer);
  view.setUint32(0, WAL_FRAME_MAGIC, false);
  view.setBigUint64(4, seqBig, false);
  view.setUint32(12, crc32, false);
  view.setUint32(16, payload.byteLength >>> 0, false);
  frame.set(payload, WAL_FRAME_HEADER_BYTES);

  return {
    frame,
    crc32,
    seq: seqBig <= BigInt(Number.MAX_SAFE_INTEGER) ? Number(seqBig) : Number(seqBig),
  };
}

// ============================================================================
// Backing Storage Drivers: MemoryWALDriver & OPFSDirectoryWALDriver
// ============================================================================

/**
 * Deterministic in-memory `Uint8Array` backing WAL storage driver for headless, SSR, and Node.js runtimes.
 */
export class MemoryWALDriver {
  #buffer;

  /**
   * @param {Uint8Array | ArrayBuffer | null} [initialBytes=null]
   */
  constructor(initialBytes = null) {
    if (initialBytes !== null && initialBytes !== undefined) {
      const src = toUint8Array(initialBytes, 'initialBytes');
      this.#buffer = new Uint8Array(src.byteLength);
      this.#buffer.set(src);
    } else {
      this.#buffer = new Uint8Array(0);
    }
  }

  get kind() {
    return 'memory';
  }

  get byteLength() {
    return this.#buffer.byteLength;
  }

  async readAll() {
    const copy = new Uint8Array(this.#buffer.byteLength);
    copy.set(this.#buffer);
    return copy;
  }

  async append(bytes) {
    const chunk = toUint8Array(bytes, 'appendBytes');
    const offset = this.#buffer.byteLength;
    const next = new Uint8Array(offset + chunk.byteLength);
    next.set(this.#buffer, 0);
    next.set(chunk, offset);
    this.#buffer = next;
    return offset;
  }

  async truncate(newByteLength) {
    if (!Number.isInteger(newByteLength) || newByteLength < 0 || newByteLength > this.#buffer.byteLength) {
      throw new RangeError(`Invalid truncate length ${newByteLength} (current=${this.#buffer.byteLength})`);
    }
    const next = new Uint8Array(newByteLength);
    next.set(this.#buffer.subarray(0, newByteLength));
    this.#buffer = next;
  }

  /**
   * Returns a defensive snapshot of the underlying WAL `Uint8Array`.
   */
  toUint8Array() {
    const copy = new Uint8Array(this.#buffer.byteLength);
    copy.set(this.#buffer);
    return copy;
  }

  /**
   * Deterministic fault-injection helper: XORs byte at `byteOffset` with `xorMask`
   * to simulate media bit-rot / single-bit corruption in tests.
   */
  corruptByte(byteOffset, xorMask = 0x01) {
    if (!Number.isInteger(byteOffset) || byteOffset < 0 || byteOffset >= this.#buffer.byteLength) {
      throw new RangeError(`corruptByte offset ${byteOffset} out of range (0..${this.#buffer.byteLength - 1})`);
    }
    this.#buffer[byteOffset] ^= xorMask & 0xff;
  }

  /**
   * Deterministic fault-injection helper: slices raw storage to `partialLength`
   * to simulate power-loss torn frames in tests.
   */
  simulateTornTail(partialLength) {
    if (!Number.isInteger(partialLength) || partialLength < 0 || partialLength > this.#buffer.byteLength) {
      throw new RangeError(`simulateTornTail length ${partialLength} out of range`);
    }
    this.#buffer = this.#buffer.slice(0, partialLength);
  }
}

/**
 * Browser Origin Private File System (`FileSystemDirectoryHandle`) backing WAL driver.
 * Supports both Worker `createSyncAccessHandle()` and main-thread `getFile()` + `createWritable()`.
 */
export class OPFSDirectoryWALDriver {
  #directoryHandle;
  #fileName;

  /**
   * @param {FileSystemDirectoryHandle} directoryHandle
   * @param {string} [fileName='rawgo-journal.wal']
   */
  constructor(directoryHandle, fileName = 'rawgo-journal.wal') {
    if (!directoryHandle || typeof directoryHandle.getFileHandle !== 'function') {
      throw new TypeError('OPFSDirectoryWALDriver requires a valid FileSystemDirectoryHandle');
    }
    const cleanName = String(fileName || '').trim();
    if (!cleanName || cleanName.includes('/') || cleanName.includes('\\') || cleanName === '.' || cleanName === '..') {
      throw new Error(`Invalid OPFS WAL fileName "${fileName}"`);
    }
    this.#directoryHandle = directoryHandle;
    this.#fileName = cleanName;
  }

  get kind() {
    return 'opfs';
  }

  async #getFileHandle() {
    return this.#directoryHandle.getFileHandle(this.#fileName, { create: true });
  }

  async readAll() {
    const fh = await this.#getFileHandle();
    if (typeof fh.createSyncAccessHandle === 'function') {
      const access = await fh.createSyncAccessHandle();
      try {
        const size = access.getSize();
        const out = new Uint8Array(size);
        if (size > 0) {
          access.read(out, { at: 0 });
        }
        return out;
      } finally {
        access.close();
      }
    }
    const file = await fh.getFile();
    const ab = await file.arrayBuffer();
    return new Uint8Array(ab);
  }

  async append(bytes) {
    const chunk = toUint8Array(bytes, 'appendBytes');
    const fh = await this.#getFileHandle();
    if (typeof fh.createSyncAccessHandle === 'function') {
      const access = await fh.createSyncAccessHandle();
      try {
        const offset = access.getSize();
        access.write(chunk, { at: offset });
        access.flush();
        return offset;
      } finally {
        access.close();
      }
    }
    const file = await fh.getFile();
    const offset = file.size;
    const writable = await fh.createWritable({ keepExistingData: true });
    try {
      await writable.seek(offset);
      await writable.write(chunk);
    } finally {
      await writable.close();
    }
    return offset;
  }

  async truncate(newByteLength) {
    if (!Number.isInteger(newByteLength) || newByteLength < 0) {
      throw new RangeError(`Invalid OPFS truncate length ${newByteLength}`);
    }
    const fh = await this.#getFileHandle();
    if (typeof fh.createSyncAccessHandle === 'function') {
      const access = await fh.createSyncAccessHandle();
      try {
        access.truncate(newByteLength);
        access.flush();
        return;
      } finally {
        access.close();
      }
    }
    const writable = await fh.createWritable({ keepExistingData: true });
    try {
      await writable.truncate(newByteLength);
    } finally {
      await writable.close();
    }
  }
}

// ============================================================================
// RFC 9162 §2.1.1 Certificate / Artifact Transparency Merkle Tree Hash
// ============================================================================

/**
 * Computes RFC 9162 §2.1.1 leaf hash `SHA-256(0x00 || leafBytes)`.
 *
 * @param {Uint8Array | ArrayBuffer | string} leaf
 * @param {{ crypto?: Crypto }} [options]
 * @returns {Promise<Uint8Array>}
 */
export async function rfc9162LeafHash(leaf, options = {}) {
  const cryptoObj = resolveWebCrypto(options?.crypto);
  const raw = typeof leaf === 'string' ? utf8Encoder.encode(leaf) : toUint8Array(leaf, 'leaf');
  const buf = new Uint8Array(1 + raw.byteLength);
  buf[0] = 0x00;
  buf.set(raw, 1);
  return new Uint8Array(await cryptoObj.subtle.digest('SHA-256', buf));
}

/**
 * Computes RFC 9162 §2.1.1 interior node hash `SHA-256(0x01 || left32 || right32)`.
 *
 * @param {Uint8Array} left32
 * @param {Uint8Array} right32
 * @param {{ crypto?: Crypto }} [options]
 * @returns {Promise<Uint8Array>}
 */
export async function rfc9162NodeHash(left32, right32, options = {}) {
  const cryptoObj = resolveWebCrypto(options?.crypto);
  const l = toUint8Array(left32, 'left32');
  const r = toUint8Array(right32, 'right32');
  if (l.byteLength !== 32 || r.byteLength !== 32) {
    throw new RangeError('RFC 9162 interior node children must be 32-byte SHA-256 hashes');
  }
  const buf = new Uint8Array(65);
  buf[0] = 0x01;
  buf.set(l, 1);
  buf.set(r, 33);
  return new Uint8Array(await cryptoObj.subtle.digest('SHA-256', buf));
}

function largestPowerOfTwoLessThan(n) {
  let k = 1;
  while ((k << 1) < n && (k << 1) > 0) {
    k <<= 1;
  }
  return k;
}

async function mthFromLeafHashes(leafHashes, cryptoObj) {
  const n = leafHashes.length;
  if (n === 0) {
    return new Uint8Array(await cryptoObj.subtle.digest('SHA-256', new Uint8Array(0)));
  }
  if (n === 1) {
    return leafHashes[0];
  }
  const k = largestPowerOfTwoLessThan(n);
  const [left, right] = await Promise.all([
    mthFromLeafHashes(leafHashes.slice(0, k), cryptoObj),
    mthFromLeafHashes(leafHashes.slice(k), cryptoObj),
  ]);
  return rfc9162NodeHash(left, right, { crypto: cryptoObj });
}

/**
 * Computes the RFC 9162 §2.1.1 SHA-256 Merkle Tree Hash over an ordered array of leaf payloads,
 * matching `github.com/ericsonweah/rawgo/primitives/sbom` `v0.2.0` bit-for-bit.
 *
 * @param {Array<Uint8Array | ArrayBuffer | string>} leaves
 * @param {{ encoding?: 'hex' | 'bytes' | 'base64url', crypto?: Crypto }} [options]
 * @returns {Promise<string | Uint8Array>}
 */
export async function computeRFC9162MerkleTreeHash(leaves, options = {}) {
  if (!Array.isArray(leaves)) {
    throw new TypeError('leaves must be an Array');
  }
  const cryptoObj = resolveWebCrypto(options?.crypto);
  const leafHashes = await Promise.all(
    leaves.map((leaf) => rfc9162LeafHash(leaf, { crypto: cryptoObj }))
  );
  const rootBytes = await mthFromLeafHashes(leafHashes, cryptoObj);
  const encoding = options?.encoding ?? 'hex';
  if (encoding === 'bytes') {
    return rootBytes;
  }
  if (encoding === 'base64url') {
    return bytesToBase64Url(rootBytes);
  }
  return bytesToHex(rootBytes);
}

// ============================================================================
// OPFSWALJournal
// ============================================================================

/**
 * Append-only binary Write-Ahead Log (`magic | seq | crc32 | payload`) with automatic
 * IEEE CRC-32 corruption & torn-frame detection/truncation and RFC 9162 Merkle root verification.
 */
export class OPFSWALJournal {
  #driver;
  #driverPromise = null;
  #directoryHandle;
  #fileName;
  #preferOPFS;
  #maxPayloadBytes;
  #crypto;
  #nextSeq = null;
  #opQueue = Promise.resolve();

  /**
   * @param {object} [options]
   * @param {FileSystemDirectoryHandle | null} [options.directoryHandle=null]
   * @param {{ readAll: Function, append: Function, truncate: Function, kind?: string } | null} [options.driver=null]
   * @param {Uint8Array | ArrayBuffer | null} [options.initialBytes=null]
   * @param {string} [options.fileName='rawgo-journal.wal']
   * @param {boolean} [options.preferOPFS=true]
   * @param {number} [options.maxPayloadBytes=4194304]
   * @param {Crypto} [options.crypto]
   */
  constructor(options = {}) {
    this.#directoryHandle = options.directoryHandle ?? null;
    this.#driver = options.driver ?? null;
    this.#fileName = options.fileName ?? 'rawgo-journal.wal';
    this.#preferOPFS = options.preferOPFS !== false;
    this.#maxPayloadBytes =
      Number.isInteger(options.maxPayloadBytes) && options.maxPayloadBytes > 0
        ? options.maxPayloadBytes
        : DEFAULT_WAL_MAX_PAYLOAD_BYTES;
    this.#crypto = options.crypto;

    if (!this.#driver && (options.initialBytes !== undefined && options.initialBytes !== null)) {
      this.#driver = new MemoryWALDriver(options.initialBytes);
    } else if (!this.#driver && this.#directoryHandle) {
      this.#driver = new OPFSDirectoryWALDriver(this.#directoryHandle, this.#fileName);
    }
  }

  /**
   * Opens a journal and immediately runs a verified recovery pass (`replayVerifiedRecords`).
   *
   * @param {ConstructorParameters<typeof OPFSWALJournal>[0]} [options]
   */
  static async open(options = {}) {
    const journal = new OPFSWALJournal(options);
    await journal.replayVerifiedRecords({ truncateOnCorruption: true });
    return journal;
  }

  async #resolveDriver() {
    if (this.#driver) {
      return this.#driver;
    }
    if (!this.#driverPromise) {
      this.#driverPromise = (async () => {
        if (
          this.#preferOPFS &&
          typeof globalThis.navigator !== 'undefined' &&
          globalThis.navigator?.storage &&
          typeof globalThis.navigator.storage.getDirectory === 'function'
        ) {
          try {
            const rootDir = await globalThis.navigator.storage.getDirectory();
            this.#driver = new OPFSDirectoryWALDriver(rootDir, this.#fileName);
            return this.#driver;
          } catch {
            // Fall back cleanly to deterministic in-memory Uint8Array driver (e.g. opaque origin / headless context)
          }
        }
        this.#driver = new MemoryWALDriver();
        return this.#driver;
      })();
    }
    return this.#driverPromise;
  }

  /**
   * Serializes journal operations so concurrent callers never interleave sequence numbers or byte offsets.
   */
  #enqueue(task) {
    const run = this.#opQueue.then(task, task);
    this.#opQueue = run.then(
      () => undefined,
      () => undefined
    );
    return run;
  }

  /**
   * Returns the active backing driver (`MemoryWALDriver` or `OPFSDirectoryWALDriver`).
   */
  async getDriver() {
    return this.#resolveDriver();
  }

  #normalizeRecordPayload(payload) {
    if (typeof payload === 'string') {
      return utf8Encoder.encode(payload);
    }
    if (payload instanceof Uint8Array || payload instanceof ArrayBuffer || ArrayBuffer.isView(payload)) {
      const view = toUint8Array(payload, 'payload');
      const copy = new Uint8Array(view.byteLength);
      copy.set(view);
      return copy;
    }
    if (payload !== null && typeof payload === 'object') {
      return utf8Encoder.encode(JSON.stringify(payload));
    }
    throw new TypeError('WAL record payload must be a Uint8Array, ArrayBuffer, string, or plain JSON object');
  }

  #scanRawBytes(rawBytes) {
    const view = new DataView(rawBytes.buffer, rawBytes.byteOffset, rawBytes.byteLength);
    const total = rawBytes.byteLength;
    const records = [];
    let offset = 0;
    let expectedSeq = 1n;
    let corrupted = false;
    let corruptedOffset = null;
    let corruptionReason = null;

    while (offset < total) {
      if (offset + WAL_FRAME_HEADER_BYTES > total) {
        corrupted = true;
        corruptedOffset = offset;
        corruptionReason = 'torn_header';
        break;
      }

      const magic = view.getUint32(offset, false);
      if (magic !== WAL_FRAME_MAGIC) {
        corrupted = true;
        corruptedOffset = offset;
        corruptionReason = 'invalid_magic';
        break;
      }

      const seqBig = view.getBigUint64(offset + 4, false);
      const storedCRC32 = view.getUint32(offset + 12, false);
      const payloadLen = view.getUint32(offset + 16, false);

      if (payloadLen > this.#maxPayloadBytes) {
        corrupted = true;
        corruptedOffset = offset;
        corruptionReason = 'payload_too_large';
        break;
      }

      const frameEnd = offset + WAL_FRAME_HEADER_BYTES + payloadLen;
      if (frameEnd > total) {
        corrupted = true;
        corruptedOffset = offset;
        corruptionReason = 'torn_payload';
        break;
      }

      const payloadSlice = rawBytes.slice(offset + WAL_FRAME_HEADER_BYTES, frameEnd);
      const crcHeaderInput = encodeFrameCRC32HeaderInputs(seqBig, payloadLen);
      const computedCRC32 = computeIEEECRC32(crcHeaderInput, payloadSlice);

      if (computedCRC32 !== storedCRC32) {
        corrupted = true;
        corruptedOffset = offset;
        corruptionReason = 'crc32_mismatch';
        break;
      }

      if (seqBig !== expectedSeq) {
        corrupted = true;
        corruptedOffset = offset;
        corruptionReason = 'sequence_gap';
        break;
      }

      records.push({
        seq: Number(seqBig),
        crc32: storedCRC32,
        byteOffset: offset,
        frameLength: WAL_FRAME_HEADER_BYTES + payloadLen,
        payloadLength: payloadLen,
        payload: payloadSlice,
      });

      offset = frameEnd;
      expectedSeq += 1n;
    }

    return {
      records,
      corrupted,
      corruptedOffset,
      discardedBytes: corrupted && corruptedOffset !== null ? total - corruptedOffset : 0,
      corruptionReason,
      validByteLength: offset,
      nextSeq: Number(expectedSeq),
    };
  }

  /**
   * Appends a single binary WAL frame (`magic | seq | crc32 | payloadLen | payload`) to the journal.
   * If prior unrecovered corruption exists at the tail, truncates to the last verified frame boundary first.
   *
   * @param {Uint8Array | ArrayBuffer | string | Record<string, any>} payload
   */
  async appendRecord(payload) {
    const payloadBytes = this.#normalizeRecordPayload(payload);
    if (payloadBytes.byteLength > this.#maxPayloadBytes) {
      throw new RangeError(`WAL payload (${payloadBytes.byteLength}B) exceeds maxPayloadBytes (${this.#maxPayloadBytes}B)`);
    }

    return this.#enqueue(async () => {
      const driver = await this.#resolveDriver();
      if (this.#nextSeq === null) {
        const raw = await driver.readAll();
        const scan = this.#scanRawBytes(raw);
        if (scan.corrupted && scan.corruptedOffset !== null) {
          await driver.truncate(scan.corruptedOffset);
        }
        this.#nextSeq = BigInt(scan.nextSeq);
      }

      const seqBig = this.#nextSeq;
      const { frame, crc32, seq } = encodeWALFrame(seqBig, payloadBytes);
      const byteOffset = await driver.append(frame);
      this.#nextSeq = seqBig + 1n;

      return {
        seq,
        crc32,
        byteOffset,
        frameLength: frame.byteLength,
        payloadLength: payloadBytes.byteLength,
        payload: payloadBytes,
      };
    });
  }

  /**
   * Scans the WAL from byte `0`, verifying frame magic, monotonic `seq`, and IEEE CRC-32 checksums.
   * Detects torn or bit-flipped frames, optionally truncating the tail at the exact corruption boundary.
   *
   * @param {object} [options]
   * @param {boolean} [options.truncateOnCorruption=true]
   * @param {boolean} [options.decodeText=false]
   */
  async replayVerifiedRecords(options = {}) {
    const truncateOnCorruption = options.truncateOnCorruption !== false;
    const decodeText = Boolean(options.decodeText);

    return this.#enqueue(async () => {
      const driver = await this.#resolveDriver();
      const raw = await driver.readAll();
      const scan = this.#scanRawBytes(raw);

      let truncated = false;
      if (scan.corrupted && scan.corruptedOffset !== null && truncateOnCorruption) {
        await driver.truncate(scan.corruptedOffset);
        truncated = true;
      }
      this.#nextSeq = BigInt(scan.nextSeq);

      const records = decodeText
        ? scan.records.map((r) => ({ ...r, text: utf8Decoder.decode(r.payload) }))
        : scan.records;

      return {
        records,
        corrupted: scan.corrupted,
        truncated,
        corruptedOffset: scan.corruptedOffset,
        discardedBytes: scan.discardedBytes,
        corruptionReason: scan.corruptionReason,
        validByteLength: scan.validByteLength,
        nextSeq: scan.nextSeq,
      };
    });
  }

  /**
   * Computes the RFC 9162 §2.1.1 SHA-256 Merkle Tree Hash (`0x00` leaf / `0x01` interior node)
   * over all verified WAL record payloads, matching `sbom v0.2.0` bit-for-bit.
   *
   * @param {{ encoding?: 'hex' | 'bytes' | 'base64url', truncateOnCorruption?: boolean }} [options]
   * @returns {Promise<string | Uint8Array>}
   */
  async computeRFC9162MerkleRoot(options = {}) {
    const truncateOnCorruption = Boolean(options.truncateOnCorruption);
    const replay = await this.replayVerifiedRecords({ truncateOnCorruption });
    const leaves = replay.records.map((r) => r.payload);
    return computeRFC9162MerkleTreeHash(leaves, {
      encoding: options.encoding ?? 'hex',
      crypto: this.#crypto,
    });
  }

  /**
   * Returns a defensive snapshot of raw backing bytes (useful for replication or diagnostics).
   */
  async exportRawBytes() {
    return this.#enqueue(async () => {
      const driver = await this.#resolveDriver();
      return driver.readAll();
    });
  }
}
