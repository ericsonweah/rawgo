'use strict';

export {
  bytesToBase64URL,
  base64URLToBytes,
  parseCreationOptions,
  parseRequestOptions,
  serializePublicKeyCredential,
  detectPasskeyCapabilities,
  signalUnknownPasskey,
  signalAcceptedPasskeys,
  signalUserDetailsUpdated,
  PasskeyClient,
} from './passkeys.js';

export {
  computeJWKThumbprintSHA256,
  computeDPoPATH,
  normalizeDPoPHTU,
  generateDPoPKeyPair,
  DPoPClient,
} from './dpop.js';
