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
