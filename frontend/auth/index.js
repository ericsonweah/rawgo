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

export {
  CIBA_GRANT_TYPE,
  CIBADeliveryMode,
  CIBAError,
  generateCIBANotificationToken,
  CIBAClient,
} from './ciba.js';

export {
  JAR_JWT_TYP,
  JARError,
  RARError,
  validateAuthorizationDetail,
  validateAuthorizationDetails,
  parseAuthorizationDetails,
  serializeAuthorizationDetails,
  isAuthorizationDetailSubset,
  isAuthorizationDetailsSubset,
  RARBuilder,
  generateJARKeyPair,
  JARClient,
} from './rar_jar.js';

export {
  JWE_ALG_RSA_OAEP_256,
  JWE_ALG_ECDH_ES,
  JWE_ALG_ECDH_ES_A256KW,
  JWE_ENC_A256GCM,
  SDJWT_TYP,
  SDJWT_VC_TYP,
  SDJWT_KB_TYP,
  OPENID4VCI_PROOF_TYP,
  concatKDFSHA256,
  encryptJARRequestObject,
  decryptJARRequestObject,
  parseSDJWT,
  selectSDJWTDisclosures,
  createSDJWTPresentation,
  buildOpenID4VCIProofJWT,
  computeWebAuthnPRFSalt,
  deriveWebAuthnPRFKey,
  buildPRFExtensionInputs,
  extractPRFExtensionResults,
  isPasskeyConditionalUIAvailable,
  prepareConditionalPasskeyRequestOptions,
} from './jwe_sdjwt_passkey.js';

export {
  OPENID4VP_RESPONSE_TYPE,
  OPENID4VP_MODE_DIRECT_POST,
  OPENID4VP_MODE_DIRECT_POST_JWT,
  OPENID4VP_RESP_JWE_TYP,
  HTTP_SIG_ALG_ED25519,
  HTTP_SIG_ALG_ECDSA_P256_SHA256,
  HTTP_SIG_ALG_RSA_PSS_SHA512,
  HTTP_SIG_ALG_RSA_V1_5_SHA256,
  HTTP_SIG_ALG_HMAC_SHA256,
  evaluateDCQLQuery,
  encryptVPResponseJWE,
  decryptVPResponseJWE,
  buildVPAuthorizationResponse,
  computeContentDigestSHA256,
  buildRFC9421SignatureBase,
  signHTTPMessageRFC9421,
  verifyHTTPMessageRFC9421,
  inspectWebAuthnAttestation,
} from './openid4vp_httpsig_attestation.js';
