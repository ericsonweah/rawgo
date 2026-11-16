#!/usr/bin/env node
'use strict';

import assert from 'node:assert/strict';
import { pathToFileURL } from 'node:url';

import {
  RAWGO_FRONTEND_VERSION,
  FRONTEND_VERSION,
  Auth,
  Storage,
  OPFSWALJournal,
  MemoryWALDriver,
  OPFSDirectoryWALDriver,
  computeIEEECRC32,
  computeRFC9162MerkleTreeHash,
  derivePRFVaultKeys,
  wrapVaultDEKWithPRF,
  unwrapVaultDEKWithPRF,
  canonicalizeRARAuthorizationDetails,
  computeRARDigestBase64Url,
  parseRFC9470WWWAuthenticate,
} from '../index.js';

import * as prfAliasMod from '#auth/prf-stepup-rar';
import * as walAliasMod from '#storage/opfs-wal-sync';

const utf8Encoder = new TextEncoder();
const utf8Decoder = new TextDecoder();

function bytesToHex(u8) {
  return Array.from(u8, (b) => b.toString(16).padStart(2, '0')).join('');
}

async function sha256Bytes(u8) {
  return new Uint8Array(await globalThis.crypto.subtle.digest('SHA-256', u8));
}

function concatBytes(...arrays) {
  const total = arrays.reduce((acc, a) => acc + a.byteLength, 0);
  const out = new Uint8Array(total);
  let off = 0;
  for (const a of arrays) {
    out.set(a, off);
    off += a.byteLength;
  }
  return out;
}

// ============================================================================
// 1. WebAuthn Level 3 PRF Vault Key Hierarchy & Go 1.27 Golden Vector Parity
// ============================================================================
async function testPRFVaultHierarchyAndTamperRejection() {
  assert.equal(RAWGO_FRONTEND_VERSION, '1.15.0');
  assert.equal(FRONTEND_VERSION, '1.15.0');
  assert.equal(Auth.derivePRFVaultKeys, derivePRFVaultKeys);
  assert.equal(prfAliasMod.derivePRFVaultKeys, derivePRFVaultKeys);
  assert.equal(walAliasMod.OPFSWALJournal, OPFSWALJournal);
  assert.equal(Storage.OPFSWALJournal, OPFSWALJournal);

  // Exact Go v0.14.0 golden vector (`TestCrossLanguageGoldenVectorsPRFAndRAR`)
  const prfVector = new Uint8Array(32);
  for (let i = 0; i < 32; i++) prfVector[i] = i + 1;

  const ks = await derivePRFVaultKeys(prfVector, {
    rpId: '  APP.RAWGO.DEV ',
    credentialId: 'cred_vector_01==',
    epoch: 7,
    extractable: true,
  });

  assert.equal(ks.rpId, 'app.rawgo.dev');
  assert.equal(ks.credentialId, 'cred_vector_01');
  assert.equal(ks.epoch, 7);
  assert.equal(ks.hasSecondOutput, false);
  assert.equal(ks.keySetId, 'G9-MTJ33h4wrUsQPltn7Yw');

  const rawKEK = new Uint8Array(await globalThis.crypto.subtle.exportKey('raw', ks.kek));
  const rawCommit = new Uint8Array(await globalThis.crypto.subtle.exportKey('raw', ks.commitmentKey));
  assert.equal(
    bytesToHex(rawKEK),
    '6d5eb50bfe03b39a2c672680e1272eb6aa6edd72259e36c3390b5bdf9f24e06f',
    'HKDF-SHA256 KEK must match Go auth v0.14.0 bit-for-bit'
  );
  assert.equal(
    bytesToHex(rawCommit),
    '7add968f43fb311e7aff91256a436d7db28ab20209b2a318feac2855aa8f55ee',
    'HKDF-SHA256 commitment key must match Go auth v0.14.0 bit-for-bit'
  );

  // Dual PRF output must domain-separate from single PRF output
  const prfSecond = new Uint8Array(32);
  for (let i = 0; i < 32; i++) prfSecond[i] = 0xa0 + i;
  const ksDual = await derivePRFVaultKeys({ first: prfVector, second: prfSecond }, {
    rpId: 'app.rawgo.dev',
    credentialId: 'cred_vector_01',
    epoch: 7,
  });
  assert.equal(ksDual.hasSecondOutput, true);
  assert.notEqual(ksDual.keySetId, ks.keySetId);

  // Reject invalid PRF inputs
  await assert.rejects(() => derivePRFVaultKeys(new Uint8Array(32), { rpId: 'app.rawgo.dev', credentialId: 'c1' }));
  await assert.rejects(() => derivePRFVaultKeys(prfVector.subarray(0, 16), { rpId: 'app.rawgo.dev', credentialId: 'c1' }));

  // Wrap & Unwrap DEK with authenticated AAD + commitment verification
  const dek = new Uint8Array(32);
  for (let i = 0; i < 32; i++) dek[i] = (0x5a ^ i) & 0xff;

  const envDefault = await wrapVaultDEKWithPRF(ks, dek, { vaultId: 'vault:fx:primary' });
  const unwrappedDefault = await unwrapVaultDEKWithPRF(ks, envDefault, { vaultId: 'vault:fx:primary' });
  assert.deepEqual(unwrappedDefault, dek);

  // Wrap & Unwrap with explicit caller additionalData context
  const envWithAAD = await wrapVaultDEKWithPRF(ks, dek, {
    vaultId: 'vault:fx:primary',
    additionalData: 'tenant=inst_01;purpose=settlement-signing',
  });
  assert.ok(envWithAAD.aad_context);
  const unwrappedWithAAD = await unwrapVaultDEKWithPRF(ks, envWithAAD, {
    vaultId: 'vault:fx:primary',
    additionalData: 'tenant=inst_01;purpose=settlement-signing',
  });
  assert.deepEqual(unwrappedWithAAD, dek);

  // Missing or mismatched additionalData must be rejected
  await assert.rejects(() => unwrapVaultDEKWithPRF(ks, envWithAAD, { vaultId: 'vault:fx:primary' }));
  await assert.rejects(() =>
    unwrapVaultDEKWithPRF(ks, envWithAAD, {
      vaultId: 'vault:fx:primary',
      additionalData: 'tenant=inst_02;purpose=settlement-signing',
    })
  );

  // Wrong vaultId or epoch keyset must be rejected
  await assert.rejects(() => unwrapVaultDEKWithPRF(ks, envDefault, { vaultId: 'vault:fx:other' }));
  const ksEpoch8 = await derivePRFVaultKeys(prfVector, {
    rpId: 'app.rawgo.dev',
    credentialId: 'cred_vector_01',
    epoch: 8,
  });
  await assert.rejects(() => unwrapVaultDEKWithPRF(ksEpoch8, envDefault, { vaultId: 'vault:fx:primary' }));

  // Corrupting commitment, ciphertext, or nonce must fail closed
  const flipBase64UrlFirstChar = (s) => (s[0] === 'A' ? 'B' : 'A') + s.slice(1);
  await assert.rejects(() =>
    unwrapVaultDEKWithPRF(ks, { ...envDefault, commitment: flipBase64UrlFirstChar(envDefault.commitment) })
  );
  await assert.rejects(() =>
    unwrapVaultDEKWithPRF(ks, { ...envDefault, ciphertext: flipBase64UrlFirstChar(envDefault.ciphertext) })
  );
  await assert.rejects(() =>
    unwrapVaultDEKWithPRF(ks, { ...envDefault, nonce: flipBase64UrlFirstChar(envDefault.nonce) })
  );
}

// ============================================================================
// 2. RFC 9396 RAR Canonical SHA-256 Vectors & RFC 9470 Step-Up Challenge Parser
// ============================================================================
async function testRARDigestVectorsAndRFC9470StepUpParser() {
  // Out-of-order property insertion must canonicalize to exact Go RFC 8785 JCS JSON & SHA-256
  const fxDetailsPermutedA = [
    {
      uetr: '97ed4827-7b6f-4491-a06f-b548d5a7512d',
      instructed_amount_minor: 12500099,
      type: 'urn:rawgo:fx:settlement',
      locations: ['https://fx.rawgo.dev/v1/settlements'],
      creditor_bic: 'DEUTDEFFXXX',
      currency: 'USD',
      actions: ['settle'],
      datatypes: [], // empty optional RFC 9396 array omitted per Go parity
      identifier: '', // empty optional identifier omitted per Go parity
    },
  ];
  const fxDetailsPermutedB = [
    {
      type: 'urn:rawgo:fx:settlement',
      actions: ['settle'],
      currency: 'USD',
      creditor_bic: 'DEUTDEFFXXX',
      instructed_amount_minor: 12500099,
      locations: ['https://fx.rawgo.dev/v1/settlements'],
      uetr: '97ed4827-7b6f-4491-a06f-b548d5a7512d',
    },
  ];

  const expectedCanon =
    '[{"actions":["settle"],"creditor_bic":"DEUTDEFFXXX","currency":"USD","instructed_amount_minor":12500099,"locations":["https://fx.rawgo.dev/v1/settlements"],"type":"urn:rawgo:fx:settlement","uetr":"97ed4827-7b6f-4491-a06f-b548d5a7512d"}]';
  assert.equal(canonicalizeRARAuthorizationDetails(fxDetailsPermutedA), expectedCanon);
  assert.equal(canonicalizeRARAuthorizationDetails(fxDetailsPermutedB), expectedCanon);

  const digestA = await computeRARDigestBase64Url(fxDetailsPermutedA);
  const digestB = await computeRARDigestBase64Url(fxDetailsPermutedB);
  assert.equal(digestA, 'TrC51Ygxwh5QC5LwG6_jXwFgQVD-GGXm0_O1uN8xpO0');
  assert.equal(digestB, digestA);

  // +1 minor unit tamper must produce a completely different SHA-256 digest
  const digestTampered = await computeRARDigestBase64Url([
    { ...fxDetailsPermutedB[0], instructed_amount_minor: 12500100 },
  ]);
  assert.notEqual(digestTampered, digestA);

  // Reject malformed RAR inputs
  assert.throws(() => canonicalizeRARAuthorizationDetails([]));
  assert.throws(() => canonicalizeRARAuthorizationDetails([{ type: '' }]));
  assert.throws(() => canonicalizeRARAuthorizationDetails([{ type: 'urn:rawgo:fx:settlement', bad: Number.NaN }]));

  // RFC 9470 WWW-Authenticate challenge parsing
  const hdr =
    'Bearer realm="fx-settlement", error="insufficient_user_authentication", acr_values="urn:rawgo:loa:3:passkey-prf urn:rawgo:loa:3:fido2", max_age=120, scope="fx:settle fx:approve", error_description="higher authentication context class (acr) required"';
  const parsed = parseRFC9470WWWAuthenticate(hdr);
  assert.ok(parsed);
  assert.equal(parsed.scheme, 'Bearer');
  assert.equal(parsed.realm, 'fx-settlement');
  assert.equal(parsed.error, 'insufficient_user_authentication');
  assert.equal(parsed.isStepUpRequired, true);
  assert.deepEqual(parsed.acrValues, ['urn:rawgo:loa:3:passkey-prf', 'urn:rawgo:loa:3:fido2']);
  assert.deepEqual(parsed.acr_values, ['urn:rawgo:loa:3:passkey-prf', 'urn:rawgo:loa:3:fido2']);
  assert.equal(parsed.maxAge, 120);
  assert.equal(parsed.max_age, 120);
  assert.equal(parsed.scope, 'fx:settle fx:approve');
  assert.deepEqual(parsed.scopes, ['fx:settle', 'fx:approve']);
  assert.equal(parsed.errorDescription, 'higher authentication context class (acr) required');
  assert.equal(parsed.error_description, 'higher authentication context class (acr) required');

  // Multi-challenge header with DPoP + quoted max_age
  const multiHdr =
    'Basic realm="legacy", DPoP error="insufficient_user_authentication", acr_values="urn:rawgo:loa:3:passkey-prf", max_age="60"';
  const parsedMulti = parseRFC9470WWWAuthenticate(multiHdr);
  assert.ok(parsedMulti);
  assert.equal(parsedMulti.scheme, 'DPoP');
  assert.equal(parsedMulti.maxAge, 60);
  assert.deepEqual(parsedMulti.acrValues, ['urn:rawgo:loa:3:passkey-prf']);

  // Non-step-up or malformed headers must return null
  assert.equal(parseRFC9470WWWAuthenticate('Bearer error="invalid_token", error_description="expired"'), null);
  assert.equal(parseRFC9470WWWAuthenticate('Bearer error="insufficient_user_authentication", max_age=-5'), null);
  assert.equal(parseRFC9470WWWAuthenticate('Bearer error="insufficient_user_authentication"\r\nX-Injected: 1'), null);
  assert.equal(parseRFC9470WWWAuthenticate(''), null);
}

// ============================================================================
// 3. OPFSWALJournal CRC-32 Corruption / Torn-Frame Recovery & RFC 9162 Merkle Root
// ============================================================================
function createMockOPFSDirectoryHandle({ useSyncAccessHandle = false } = {}) {
  const files = new Map();
  return {
    files,
    async getFileHandle(name, { create = false } = {}) {
      if (!files.has(name)) {
        if (!create) throw new Error(`ENOENT: ${name}`);
        files.set(name, new Uint8Array(0));
      }
      if (useSyncAccessHandle) {
        return {
          async createSyncAccessHandle() {
            return {
              getSize() {
                return files.get(name).byteLength;
              },
              read(target, { at = 0 } = {}) {
                const cur = files.get(name);
                const slice = cur.subarray(at, at + target.byteLength);
                target.set(slice);
                return slice.byteLength;
              },
              write(chunk, { at = 0 } = {}) {
                const cur = files.get(name);
                const end = Math.max(cur.byteLength, at + chunk.byteLength);
                const next = new Uint8Array(end);
                next.set(cur);
                next.set(chunk, at);
                files.set(name, next);
                return chunk.byteLength;
              },
              truncate(len) {
                files.set(name, files.get(name).slice(0, len));
              },
              flush() {},
              close() {},
            };
          },
        };
      }
      return {
        async getFile() {
          const cur = files.get(name);
          return {
            size: cur.byteLength,
            async arrayBuffer() {
              return cur.slice().buffer;
            },
          };
        },
        async createWritable({ keepExistingData = false } = {}) {
          let working = keepExistingData ? files.get(name).slice() : new Uint8Array(0);
          let cursor = 0;
          return {
            async seek(pos) {
              cursor = pos;
            },
            async write(chunk) {
              const u8 = chunk instanceof Uint8Array ? chunk : new Uint8Array(chunk);
              const end = Math.max(working.byteLength, cursor + u8.byteLength);
              const next = new Uint8Array(end);
              next.set(working);
              next.set(u8, cursor);
              working = next;
              cursor += u8.byteLength;
            },
            async truncate(len) {
              working = working.slice(0, len);
              if (cursor > len) cursor = len;
            },
            async close() {
              files.set(name, working);
            },
          };
        },
      };
    },
  };
}

async function testOPFSWALJournalAndRFC9162MerkleRoot() {
  // IEEE 802.3 CRC-32 standard check value ("123456789" -> 0xcbf43926)
  assert.equal(computeIEEECRC32(utf8Encoder.encode('123456789')), 0xcbf43926);

  // Empty journal RFC 9162 Merkle root == SHA-256("")
  const memDriver = new MemoryWALDriver();
  const journal = new OPFSWALJournal({ driver: memDriver, preferOPFS: false });
  assert.equal(
    await journal.computeRFC9162MerkleRoot(),
    'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855'
  );

  // Concurrent appendRecord calls serialize cleanly with monotonic seq 1..5
  const payloads = ['tx:alpha', 'tx:bravo', 'tx:charlie', 'tx:delta', 'tx:echo'];
  const appended = await Promise.all(payloads.map((p) => journal.appendRecord(p)));
  assert.deepEqual(
    appended.map((r) => r.seq),
    [1, 2, 3, 4, 5]
  );

  // Verify 5-leaf RFC 9162 Merkle root manually (`k = 4`: Node(MTH(0..4), Leaf(4)))
  const leafHashes = await Promise.all(
    payloads.map((p) => sha256Bytes(concatBytes(new Uint8Array([0x00]), utf8Encoder.encode(p))))
  );
  const n01 = await sha256Bytes(concatBytes(new Uint8Array([0x01]), leafHashes[0], leafHashes[1]));
  const n23 = await sha256Bytes(concatBytes(new Uint8Array([0x01]), leafHashes[2], leafHashes[3]));
  const n0123 = await sha256Bytes(concatBytes(new Uint8Array([0x01]), n01, n23));
  const expectedRoot5 = bytesToHex(
    await sha256Bytes(concatBytes(new Uint8Array([0x01]), n0123, leafHashes[4]))
  );

  assert.equal(await journal.computeRFC9162MerkleRoot(), expectedRoot5);
  assert.equal(await computeRFC9162MerkleTreeHash(payloads), expectedRoot5);

  // Simulate single-bit flip inside frame #4 payload -> detected via IEEE CRC-32 & truncated at frame #4 start!
  const frame4Offset = appended[3].byteOffset;
  memDriver.corruptByte(frame4Offset + 21, 0x04);

  const recovery1 = await journal.replayVerifiedRecords({ truncateOnCorruption: true, decodeText: true });
  assert.equal(recovery1.corrupted, true);
  assert.equal(recovery1.truncated, true);
  assert.equal(recovery1.corruptionReason, 'crc32_mismatch');
  assert.equal(recovery1.corruptedOffset, frame4Offset);
  assert.deepEqual(
    recovery1.records.map((r) => r.text),
    ['tx:alpha', 'tx:bravo', 'tx:charlie']
  );
  assert.equal(memDriver.byteLength, frame4Offset);

  // Subsequent append resumes cleanly at seq = 4!
  const rec4New = await journal.appendRecord('tx:delta-recovered');
  assert.equal(rec4New.seq, 4);

  // Simulate power-loss torn frame tail (partial 9-byte header appended after frame 4)
  const validLenAfter4 = memDriver.byteLength;
  await memDriver.append(new Uint8Array([0x52, 0x47, 0x57, 0x4c, 0, 0, 0, 0, 5]));
  const recoveryTorn = await journal.replayVerifiedRecords({ truncateOnCorruption: true, decodeText: true });
  assert.equal(recoveryTorn.corrupted, true);
  assert.equal(recoveryTorn.truncated, true);
  assert.equal(recoveryTorn.corruptionReason, 'torn_header');
  assert.equal(recoveryTorn.corruptedOffset, validLenAfter4);
  assert.equal(recoveryTorn.records.length, 4);
  assert.equal(recoveryTorn.records[3].text, 'tx:delta-recovered');

  // Verify OPFSDirectoryWALDriver over both async createWritable() and Worker createSyncAccessHandle()
  for (const useSyncAccessHandle of [false, true]) {
    const mockDir = createMockOPFSDirectoryHandle({ useSyncAccessHandle });
    const opfsDriver = new OPFSDirectoryWALDriver(mockDir, 'fx-sync.wal');
    assert.equal(opfsDriver.kind, 'opfs');

    const opfsJournal = await OPFSWALJournal.open({ directoryHandle: mockDir, fileName: 'fx-sync.wal' });
    await opfsJournal.appendRecord({ op: 'credit', amount_minor: 5000 });
    await opfsJournal.appendRecord({ op: 'debit', amount_minor: 1200 });

    // Flip a bit in the 2nd OPFS WAL frame and verify automatic recovery on reopen
    const rawOPFS = mockDir.files.get('fx-sync.wal');
    rawOPFS[rawOPFS.byteLength - 2] ^= 0x80;

    const reopened = new OPFSWALJournal({ directoryHandle: mockDir, fileName: 'fx-sync.wal' });
    const rep = await reopened.replayVerifiedRecords({ truncateOnCorruption: true, decodeText: true });
    assert.equal(rep.corrupted, true);
    assert.equal(rep.truncated, true);
    assert.equal(rep.corruptionReason, 'crc32_mismatch');
    assert.equal(rep.records.length, 1);
    assert.deepEqual(JSON.parse(rep.records[0].text), { op: 'credit', amount_minor: 5000 });
  }
}

export async function runPRFStepUpAndOPFSWALTests() {
  await testPRFVaultHierarchyAndTamperRejection();
  await testRARDigestVectorsAndRFC9470StepUpParser();
  await testOPFSWALJournalAndRFC9162MerkleRoot();
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  await runPRFStepUpAndOPFSWALTests();
  process.stdout.write(
    'Verified @rawgo/frontend v1.13.0 WebAuthn PRF Vault, RFC 9396 RAR SHA-256, RFC 9470 Step-Up & OPFSWALJournal (CRC32 + RFC 9162 Merkle): OK\n'
  );
}
