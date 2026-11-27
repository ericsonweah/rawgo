# `@rawgo/frontend` (`1.15.0`)

`@rawgo/frontend` (`1.15.0`) is RawGo's unified, **100% zero-dependency** isomorphic Browser & Node 20+ vanilla ES2022+ ESM suite (`0` npm dependencies, `0` `node_modules`, `0` bundlers required, `0` dynamic string-to-code execution).

- **Exact Package Entrypoints**: `53` (`exports` in `package.json`)
- **Subpath `#imports` Aliases**: `40` (`imports` in `package.json`)
- **Embedded Reactive Core**: `@rawgo/reactive` (`2.2.0`)

---

## Highlights in `1.15.0`

1. **RFC 8949 Deterministic CBOR, WebCrypto `ES256` `COSE_Sign1`, RFC 8747 `CWT-PoP`, & OAuth 2.0 / FAPI 2.0 `JARM` (`@rawgo/frontend/auth/cose-cwt-jarm`, `#auth/cose-cwt-jarm`)**:
   - `encodeDeterministicCBOR` & `decodeCBOR` implementing RFC 8949 §4.2.1 Core Deterministic CBOR canonical bytewise lexicographic map sorting, shortest IEEE 754 `float16`/`float32`/`float64` encodings, and bounded definite-length decoding.
   - `signCOSESign1ES256`, `verifyCOSESign1ES256`, `computeCOSEKeyThumbprint` (RFC 9679 SHA-256), and `createCWTPoPPresentation` (RFC 8747 Proof-of-Possession CBOR Web Tokens), bit-for-bit interoperable with Go `primitives/auth` (`v0.16.0`).
   - `extractJARMTokenFromLocation`, `verifyJARMResponseJWT`, and `JARMReplayCache` verifying OAuth 2.0 / OpenID FAPI 2.0 JWT-Secured Authorization Responses (`query.jwt`, `fragment.jwt`, `form_post.jwt`, `jwt`) over WebCrypto `ES256` and `EdDSA` with constant-time `state` CSRF binding and single-use `jti` anti-replay.
2. **RFC 9420 MLS `TreeKEM` Binary Ratchet Tree & Forward-Secret `DoubleRatchetClient` (`@rawgo/frontend/crypto/mls-treekem-ratchet`, `#crypto/mls-treekem-ratchet`, `Crypto` root namespace)**:
   - `treeKEMDirectPath`, `treeKEMCopath`, `treeKEMRoot`, `treeKEMParent`, `treeKEMSibling`, `treeKEMResolution`, `deriveTreeKEMPathSecrets`, and `deriveMLSEpochSecrets` implementing RFC 9420 Appendix C left-balanced binary ratchet tree geometry and §8 MLS epoch key schedules.
   - `DoubleRatchetClient` (`ECDH` P-256 + `HKDF`/`HMAC` SHA-256 + `AES-256-GCM`) with bounded out-of-order skipped-key ring, header-bound AAD authentication, atomic rollback on tampered ciphertexts, and immediate in-memory key zeroization for forward secrecy.
3. **Preserved `1.14.0` & Suite Modules**:
   - `PrivacyPassWallet`, `voprfBlind`, `verifyVOPRFDLEQProof`, `voprfFinalize`, and `DBSCClient` (`./auth/privacy-pass-dbsc`, `#auth/privacy-pass-dbsc`).
   - `Security` (`./security/http-sig-content-digest`, `#security/http-sig-content-digest`), `Storage` (`./storage/opfs-wal-sync`, `#storage/opfs-wal-sync`), `Admin` (`./admin`, `#admin`), `CRDT` (`./crdt`), `Nexos` (`./nexos`, `./nexos/resumable-transitions`), `Reactive` (`./reactive`, `2.2.0`), `UniversalView` (`./view`), `LiveBrowser` / `LiveStudio` (`./live`), `BrowserEvents` / `UniversalEvents` (`./events`), `Editor` / `Highlighter`, `WsClient` (`./ws-client`), `PwaClient` (`./pwa`), `Push` (`./push`), `AI` (`./ai`), `I18n` (`./i18n`), and `Feature` (`./feature`).

---

## Verification

```bash
cd frontend
npm test
npm run check
node tests/cose_mls_wave10.test.mjs
```
