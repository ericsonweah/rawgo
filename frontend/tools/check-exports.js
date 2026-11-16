#!/usr/bin/env node
'use strict';

import { access, readFile } from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const pkg = JSON.parse(await readFile(path.join(root, 'package.json'), 'utf8'));
const failures = [];
let exportedCount = 0;
let importAliasCount = 0;

for (const [subpath, definition] of Object.entries(pkg.exports || {})) {
  if (subpath.includes('*')) continue;
  const target = typeof definition === 'string' ? definition : definition?.import || definition?.default;
  if (!target) {
    failures.push(`${subpath}: missing export target`);
    continue;
  }
  const abs = path.resolve(root, target);
  try {
    await access(abs);
    await import(`${pathToFileURL(abs).href}?exports-check=${Date.now()}-${exportedCount}`);
    exportedCount++;
  } catch (error) {
    failures.push(`${subpath} -> ${target}: ${error?.stack || error}`);
  }
}

for (const [alias, target] of Object.entries(pkg.imports || {})) {
  if (alias.includes('*') || String(target).includes('*')) continue;
  const abs = path.resolve(root, target);
  try {
    await access(abs);
    const resolvedURL = import.meta.resolve(alias);
    const expectedURL = pathToFileURL(abs).href;
    if (resolvedURL !== expectedURL) {
      failures.push(`imports[${alias}] resolved to ${resolvedURL}, expected ${expectedURL}`);
      continue;
    }
    importAliasCount++;
  } catch (error) {
    failures.push(`imports[${alias}] -> ${target}: ${error?.stack || error}`);
  }
}

const rootMod = await import(`${pathToFileURL(path.join(root, 'index.js')).href}?root-surface=${Date.now()}`);
for (const symbol of [
  'RAWGO_FRONTEND_VERSION',
  'FRONTEND_VERSION',
  'Reactive',
  'UniversalView',
  'ViewStudio',
  'LiveBrowser',
  'LiveStudio',
  'BrowserEvents',
  'UniversalEvents',
  'EventsStudio',
  'Editor',
  'EditorStudio',
  'EditorEnterprise',
  'Highlighter',
  'HighlighterStudio',
  'WsClient',
  'PwaClient',
  'Push',
  'Helpers',
  'Components',
  'Sdspa',
  'Auth',
  'AI',
  'I18n',
  'Feature',
  'Nexos',
  'CRDT',
  'Admin',
  'Storage',
  'SCIMFilterBuilder',
  'SCIMPatchBuilder',
  'SCIMDirectoryClient',
  'SSFReceiverClient',
  'CompositePQJWTInspector',
  'PQDPoPClientHelper',
  'derivePRFVaultKeys',
  'wrapVaultDEKWithPRF',
  'unwrapVaultDEKWithPRF',
  'canonicalizeRARAuthorizationDetails',
  'computeRARDigestBase64Url',
  'parseRFC9470WWWAuthenticate',
  'OPFSWALJournal',
  'MemoryWALDriver',
  'OPFSDirectoryWALDriver',
  'computeIEEECRC32',
  'computeRFC9162MerkleTreeHash',
  'ResumableIslandController',
  'ViewTransitionNavigator',
  'PeritextDoc',
  'MoveTree',
  'installRawGoFrontendGlobals',
]) {
  if (!(symbol in rootMod)) {
    failures.push(`@rawgo/frontend root export missing: ${symbol}`);
  }
}

if (rootMod.RAWGO_FRONTEND_VERSION !== '1.13.0') {
  failures.push(`Expected RAWGO_FRONTEND_VERSION === "1.13.0", got "${rootMod.RAWGO_FRONTEND_VERSION}"`);
}
if (exportedCount !== 49) {
  failures.push(`Expected 49 exact package entrypoints, got ${exportedCount}`);
}
if (importAliasCount !== 36) {
  failures.push(`Expected 36 #imports aliases, got ${importAliasCount}`);
}

for (const authSymbol of [
  'PasskeyClient',
  'DPoPClient',
  'generateDPoPKeyPair',
  'computeJWKThumbprintSHA256',
  'CIBAClient',
  'generateCIBANotificationToken',
  'JARClient',
  'RARBuilder',
  'generateJARKeyPair',
  'validateAuthorizationDetails',
  'serializeAuthorizationDetails',
  'isAuthorizationDetailsSubset',
  'encryptJARRequestObject',
  'decryptJARRequestObject',
  'parseSDJWT',
  'selectSDJWTDisclosures',
  'createSDJWTPresentation',
  'buildOpenID4VCIProofJWT',
  'computeWebAuthnPRFSalt',
  'deriveWebAuthnPRFKey',
  'buildPRFExtensionInputs',
  'extractPRFExtensionResults',
  'isPasskeyConditionalUIAvailable',
  'prepareConditionalPasskeyRequestOptions',
  'evaluateDCQLQuery',
  'encryptVPResponseJWE',
  'decryptVPResponseJWE',
  'buildVPAuthorizationResponse',
  'computeContentDigestSHA256',
  'buildRFC9421SignatureBase',
  'signHTTPMessageRFC9421',
  'verifyHTTPMessageRFC9421',
  'inspectWebAuthnAttestation',
  'CBORTag',
  'cborTag',
  'encodeCBOR',
  'decodeCBOR',
  'parseMDOC',
  'selectMDOCDisclosures',
  'computeMDOCSessionTranscript',
  'issueMDOC',
  'createMDOCDevicePresentation',
  'decodeStatusListJWT',
  'getStatusAtIndex',
  'parseStepUpWWWAuthenticate',
  'fetchWithStepUpAuth',
  'parseCredentialOffer',
  'createOpenID4VCIKeyProof',
  'exchangePreAuthorizedCode',
  'requestVerifiableCredential',
  'requestBatchVerifiableCredentials',
  'pollDeferredCredential',
  'exchangeTokenRFC8693',
  'extractDelegationChain',
  'verifySecurityEventToken',
  'pollCAEPStream',
  'CAEPClientSessionGuard',
  'generateGNAPClientKeyPair',
  'computeGNAPAccessTokenHash',
  'computeGNAPInteractHash',
  'verifyGNAPInteractCallback',
  'createGNAPDetachedJWS',
  'requestGNAPGrant',
  'continueGNAPGrant',
  'rotateGNAPToken',
  'revokeGNAPToken',
  'fetchWithGNAPBoundToken',
  'deriveHybridEnvelopeKey',
  'generateClientEnvelopeKeyPair',
  'sealClientHybridEnvelope',
  'openClientHybridEnvelope',
  'SCIMRequestError',
  'SCIMPreconditionError',
  'SCIMFilterBuilder',
  'SCIMPatchBuilder',
  'SCIMDirectoryClient',
  'signSecurityEventToken',
  'SSFReceiverClient',
  'inspectMLDSA65PublicKey',
  'inspectMLDSA65Signature',
  'verifyMLDSA65',
  'deriveMLDSA65KeyPair',
  'signMLDSA65Deterministic',
  'buildCompositePQSigningInput',
  'validateCompositePQPublicJWK',
  'computeCompositePQJWKThumbprint',
  'normalizePQDPoPHTU',
  'computePQDPoPATH',
  'CompositePQJWTInspector',
  'PQDPoPClientHelper',
  'derivePRFVaultKeys',
  'wrapVaultDEKWithPRF',
  'unwrapVaultDEKWithPRF',
  'canonicalizeRARAuthorizationDetails',
  'computeRARDigestBase64Url',
  'parseRFC9470WWWAuthenticate',
]) {
  if (!rootMod.Auth || typeof rootMod.Auth[authSymbol] !== 'function') {
    failures.push(`@rawgo/frontend/auth export missing: ${authSymbol}`);
  }
}

for (const storageSymbol of [
  'OPFSWALJournal',
  'MemoryWALDriver',
  'OPFSDirectoryWALDriver',
  'computeIEEECRC32',
  'computeRFC9162MerkleTreeHash',
  'rfc9162LeafHash',
  'rfc9162NodeHash',
]) {
  if (!rootMod.Storage || typeof rootMod.Storage[storageSymbol] !== 'function') {
    failures.push(`@rawgo/frontend/storage/opfs-wal-sync export missing: ${storageSymbol}`);
  }
}

for (const nexosSymbol of [
  'ResumableIslandController',
  'ViewTransitionNavigator',
  'verifyResumableSnapshotSeal',
  'sanitizeViewTransitionName',
  'validateDOMPatchOp',
  'normalizeHydrationStrategy',
  'normalizeCleanPath',
]) {
  if (!rootMod.Nexos || typeof rootMod.Nexos[nexosSymbol] !== 'function') {
    failures.push(`@rawgo/frontend/nexos export missing: ${nexosSymbol}`);
  }
}

for (const crdtSymbol of ['PeritextDoc', 'MoveTree', 'parseCRDTOpId', 'compareCRDTOpId']) {
  if (!rootMod.CRDT || typeof rootMod.CRDT[crdtSymbol] !== 'function') {
    failures.push(`@rawgo/frontend/crdt export missing: ${crdtSymbol}`);
  }
}

for (const adminSymbol of [
  'AdminBlockComposerState',
  'AdminBulkSelectionModel',
  'AdminCommandPaletteController',
  'AdminCollaborativeStudioSession',
  'AdminDeliveryClient',
  'AdminPrivacyBeaconClient',
  'computeBlockReadingStats',
  'mountRawGoAdminEnhancements',
  'isSafeAdminURL',
]) {
  if (!rootMod.Admin || typeof rootMod.Admin[adminSymbol] !== 'function') {
    failures.push(`@rawgo/frontend/admin export missing: ${adminSymbol}`);
  }
}

try {
  const crdtAliasMod = await import('#crdt');
  if (typeof crdtAliasMod.PeritextDoc !== 'function' || typeof crdtAliasMod.MoveTree !== 'function') {
    failures.push('#crdt import alias did not expose PeritextDoc and MoveTree');
  }
  const pqcAliasMod = await import('#auth/pqc-hybrid');
  if (typeof pqcAliasMod.CompositePQJWTInspector !== 'function' || typeof pqcAliasMod.PQDPoPClientHelper !== 'function') {
    failures.push('#auth/pqc-hybrid import alias did not expose CompositePQJWTInspector and PQDPoPClientHelper');
  }
  const resumableAliasMod = await import('#nexos/resumable-transitions');
  if (typeof resumableAliasMod.ResumableIslandController !== 'function' || typeof resumableAliasMod.ViewTransitionNavigator !== 'function') {
    failures.push('#nexos/resumable-transitions import alias did not expose ResumableIslandController and ViewTransitionNavigator');
  }
  const prfAliasMod = await import('#auth/prf-stepup-rar');
  if (typeof prfAliasMod.derivePRFVaultKeys !== 'function' || typeof prfAliasMod.parseRFC9470WWWAuthenticate !== 'function') {
    failures.push('#auth/prf-stepup-rar import alias did not expose derivePRFVaultKeys and parseRFC9470WWWAuthenticate');
  }
  const walAliasMod = await import('#storage/opfs-wal-sync');
  if (typeof walAliasMod.OPFSWALJournal !== 'function' || typeof walAliasMod.computeRFC9162MerkleTreeHash !== 'function') {
    failures.push('#storage/opfs-wal-sync import alias did not expose OPFSWALJournal and computeRFC9162MerkleTreeHash');
  }
  const { runPRFStepUpAndOPFSWALTests } = await import('./test-prf-stepup-and-opfs-wal.mjs');
  await runPRFStepUpAndOPFSWALTests();
} catch (error) {
  failures.push(`#imports dynamic import or v1.13.0 suite failed: ${error?.stack || error}`);
}

if (failures.length) {
  for (const failure of failures) {
    process.stderr.write(`${failure}\n`);
  }
  process.exitCode = 1;
} else {
  process.stdout.write(`Validated ${exportedCount} @rawgo/frontend exact package entrypoints, ${importAliasCount} #imports aliases, and root surface: OK\n`);
}
