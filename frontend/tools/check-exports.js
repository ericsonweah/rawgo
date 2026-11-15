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
  'installRawGoFrontendGlobals',
]) {
  if (!(symbol in rootMod)) {
    failures.push(`@rawgo/frontend root export missing: ${symbol}`);
  }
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
]) {
  if (!rootMod.Auth || typeof rootMod.Auth[authSymbol] !== 'function') {
    failures.push(`@rawgo/frontend/auth export missing: ${authSymbol}`);
  }
}

if (failures.length) {
  for (const failure of failures) {
    process.stderr.write(`${failure}\n`);
  }
  process.exitCode = 1;
} else {
  process.stdout.write(`Validated ${exportedCount} @rawgo/frontend exact package entrypoints, ${importAliasCount} #imports aliases, and root surface: OK\n`);
}
