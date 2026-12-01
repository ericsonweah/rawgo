'use strict';

import * as Reactive from './reactive/index.js';
import * as UniversalView from './view/universal/index.js';
import * as ViewStudio from './view/studio/index.js';
import * as LiveBrowser from './live/browser/index.js';
import * as LiveStudio from './live/studio/index.js';
import * as BrowserEvents from './events/browser/index.js';
import * as UniversalEvents from './events/universal/index.js';
import * as EventsStudio from './events/studio/index.js';
import * as Editor from './editor/index.js';
import * as EditorStudio from './editor/studio/index.js';
import * as EditorEnterprise from './editor/enterprise/index.js';
import * as Highlighter from './highlighter/index.js';
import * as HighlighterStudio from './highlighter/studio/index.js';
import * as WsClient from './ws-client/index.js';
import { PwaClient } from './pwa/PwaClient.js';
import * as Push from './push/index.js';
import * as Helpers from './helpers/index.js';
import * as Components from './components/index.js';
import * as Sdspa from './sdspa/index.js';
import * as Auth from './auth/index.js';
import * as AI from './ai/index.js';
import * as I18n from './i18n/index.js';
import * as Feature from './feature/index.js';
import * as Nexos from './nexos/index.js';
import * as CRDT from './crdt/index.js';
import * as Admin from './admin/index.js';
import * as Booking from './booking/index.js';
import * as Storage from './storage/opfs_wal_sync.js';
import * as Security from './security/http_sig_content_digest.js';
import * as Crypto from './crypto/mls_treekem_ratchet.js';
import {
  SCIMFilterBuilder,
  SCIMPatchBuilder,
  SCIMDirectoryClient,
  SSFReceiverClient,
} from './auth/scim_ssf.js';
import {
  CompositePQJWTInspector,
  PQDPoPClientHelper,
} from './auth/pqc_hybrid.js';
import {
  derivePRFVaultKeys,
  wrapVaultDEKWithPRF,
  unwrapVaultDEKWithPRF,
  canonicalizeRARAuthorizationDetails,
  computeRARDigestBase64Url,
  parseRFC9470WWWAuthenticate,
} from './auth/prf_stepup_rar.js';
import {
  hashToCurveP256SSWU,
  voprfBlind,
  verifyVOPRFDLEQProof,
  voprfFinalize,
  PrivacyPassWallet,
  DBSCClient,
} from './auth/privacy_pass_dbsc.js';
import {
  computeContentDigestHeader,
  verifyContentDigestHeader,
  buildCanonicalHTTPMessageSignatureBase,
  derivePQCompositeHTTPSigner,
  generatePQCompositeHTTPSigner,
  signHTTPMessage,
  verifyHTTPMessage,
  signPQCompositeHTTPMessage,
  verifyPQCompositeHTTPMessage,
  HTTPSignatureReplayWindowCache,
  CSPNonceGuard,
  installRawGoTrustedTypesPolicy,
} from './security/http_sig_content_digest.js';
import {
  OPFSWALJournal,
  MemoryWALDriver,
  OPFSDirectoryWALDriver,
  computeIEEECRC32,
  computeRFC9162MerkleTreeHash,
} from './storage/opfs_wal_sync.js';
import {
  ResumableIslandController,
  ViewTransitionNavigator,
} from './nexos/resumable_transitions.js';
import {
  PeritextDoc,
  MoveTree,
} from './crdt/index.js';
import {
  encodeDeterministicCBOR,
  computeCOSEKeyThumbprint,
  signCOSESign1ES256,
  verifyCOSESign1ES256,
  createCWTPoPPresentation,
  extractJARMTokenFromLocation,
  verifyJARMResponseJWT,
  JARMReplayCache,
} from './auth/cose_cwt_jarm.js';
import {
  treeKEMDirectPath,
  treeKEMCopath,
  deriveMLSEpochSecrets,
  DoubleRatchetClient,
} from './crypto/mls_treekem_ratchet.js';

export const RAWGO_FRONTEND_VERSION = '1.15.0';
export const FRONTEND_VERSION = RAWGO_FRONTEND_VERSION;

export {
  Reactive,
  UniversalView,
  ViewStudio,
  LiveBrowser,
  LiveStudio,
  BrowserEvents,
  UniversalEvents,
  EventsStudio,
  Editor,
  EditorStudio,
  EditorEnterprise,
  Highlighter,
  HighlighterStudio,
  WsClient,
  PwaClient,
  Push,
  Helpers,
  Components,
  Sdspa,
  Auth,
  AI,
  I18n,
  Feature,
  Nexos,
  CRDT,
  Admin,
  Booking,
  Storage,
  Security,
  Crypto,
  SCIMFilterBuilder,
  SCIMPatchBuilder,
  SCIMDirectoryClient,
  SSFReceiverClient,
  CompositePQJWTInspector,
  PQDPoPClientHelper,
  derivePRFVaultKeys,
  wrapVaultDEKWithPRF,
  unwrapVaultDEKWithPRF,
  canonicalizeRARAuthorizationDetails,
  computeRARDigestBase64Url,
  parseRFC9470WWWAuthenticate,
  hashToCurveP256SSWU,
  voprfBlind,
  verifyVOPRFDLEQProof,
  voprfFinalize,
  PrivacyPassWallet,
  DBSCClient,
  encodeDeterministicCBOR,
  computeCOSEKeyThumbprint,
  signCOSESign1ES256,
  verifyCOSESign1ES256,
  createCWTPoPPresentation,
  extractJARMTokenFromLocation,
  verifyJARMResponseJWT,
  JARMReplayCache,
  treeKEMDirectPath,
  treeKEMCopath,
  deriveMLSEpochSecrets,
  DoubleRatchetClient,
  computeContentDigestHeader,
  verifyContentDigestHeader,
  buildCanonicalHTTPMessageSignatureBase,
  derivePQCompositeHTTPSigner,
  generatePQCompositeHTTPSigner,
  signHTTPMessage,
  verifyHTTPMessage,
  signPQCompositeHTTPMessage,
  verifyPQCompositeHTTPMessage,
  HTTPSignatureReplayWindowCache,
  CSPNonceGuard,
  installRawGoTrustedTypesPolicy,
  OPFSWALJournal,
  MemoryWALDriver,
  OPFSDirectoryWALDriver,
  computeIEEECRC32,
  computeRFC9162MerkleTreeHash,
  ResumableIslandController,
  ViewTransitionNavigator,
  PeritextDoc,
  MoveTree,
};

export function installRawGoFrontendGlobals(target = globalThis) {
  if (!target || typeof target !== 'object') return null;
  const ns = {
    version: RAWGO_FRONTEND_VERSION,
    Reactive,
    UniversalView,
    ViewStudio,
    LiveBrowser,
    LiveStudio,
    BrowserEvents,
    UniversalEvents,
    EventsStudio,
    Editor,
    EditorStudio,
    EditorEnterprise,
    Highlighter,
    HighlighterStudio,
    WsClient,
    PwaClient,
    Push,
    Helpers,
    Components,
    Sdspa,
    Auth,
    AI,
    I18n,
    Feature,
    Nexos,
    CRDT,
    Admin,
    Booking,
    Storage,
    Security,
    Crypto,
    ...(target.RawGo || {}),
    ...(target.RawNode || {}),
  };
  target.RawGo = ns;
  target.RawNode = ns;
  target.rawgo = target.rawgo || ns;
  target.rawnode = target.rawnode || ns;
  return ns;
}

installRawGoFrontendGlobals();

export default {
  version: RAWGO_FRONTEND_VERSION,
  Reactive,
  UniversalView,
  ViewStudio,
  LiveBrowser,
  LiveStudio,
  BrowserEvents,
  UniversalEvents,
  EventsStudio,
  Editor,
  EditorStudio,
  EditorEnterprise,
  Highlighter,
  HighlighterStudio,
  WsClient,
  PwaClient,
  Push,
  Helpers,
  Components,
  Sdspa,
  Auth,
  AI,
  I18n,
  Feature,
  Nexos,
  CRDT,
  Admin,
  Booking,
  Storage,
  Security,
  Crypto,
  installRawGoFrontendGlobals,
};
