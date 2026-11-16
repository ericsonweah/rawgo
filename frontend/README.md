# `@rawgo/frontend` (`1.14.0`)

`@rawgo/frontend` (`1.14.0`) is RawGo's unified, **100% zero-dependency** isomorphic Browser & Node 20+ vanilla ES2022+ ESM suite (`0` npm dependencies, `0` `node_modules`, `0` bundlers required, `0` dynamic string-to-code execution).

- **Exact Package Entrypoints**: `51` (`exports` in `package.json`)
- **Subpath `#imports` Aliases**: `38` (`imports` in `package.json`)
- **Embedded Reactive Core**: `@rawgo/reactive` (`2.2.0`)

---

## Highlights in `1.14.0`

1. **RFC 9497 `VOPRF(P-256, SHA-256)`, Unlinkable Privacy Pass Wallet & W3C Device-Bound Session Credentials (`@rawgo/frontend/auth/privacy-pass-dbsc`, `#auth/privacy-pass-dbsc`)**:
   - `hashToCurveP256SSWU`, `voprfBlind`, `verifyVOPRFDLEQProof`, and `voprfFinalize` implementing RFC 9380 `P256_XMD:SHA-256_SSWU_RO_` and RFC 9497 Chaum–Pedersen DLEQ proof verification (`pi = (c, s)`), bit-for-bit interoperable with Go `primitives/auth` (`v0.15.0`).
   - `PrivacyPassWallet`, `parsePrivateTokenWWWAuthenticate`, and `formatPrivateTokenAuthorizationHeader` supporting RFC 9577 / RFC 9578 Type `0x0001` (`130`-byte) unlinkable `Authorization: PrivateToken token=...` auto-redemption and single-use token stockpiling.
   - `DBSCClient`, `parseSecSessionRegistration`, and `parseSecSessionChallenge` implementing W3C Device-Bound Session Credentials (`Sec-Session-Registration`, `Sec-Session-Challenge`, `Sec-Session-Response` `typ: "dbsc+jwt"`) backed by **non-extractable** (`extractable: false`) WebCrypto `ECDSA P-256` (`ES256`) and `Ed25519` (`EdDSA`) keys.
2. **Post-Quantum Composite RFC 9421 HTTP Message Signatures, RFC 9530 `Content-Digest`, & W3C Trusted Types / CSP Nonce Guard (`@rawgo/frontend/security/http-sig-content-digest`, `#security/http-sig-content-digest`, `Security` root namespace)**:
   - `computeContentDigestHeader` & `verifyContentDigestHeader` (`sha-256=:<base64>:`).
   - `buildCanonicalHTTPMessageSignatureBase`, `derivePQCompositeHTTPSigner`, `generatePQCompositeHTTPSigner`, `signHTTPMessage`, `verifyHTTPMessage`, `signPQCompositeHTTPMessage`, `verifyPQCompositeHTTPMessage`, and `HTTPSignatureReplayWindowCache` supporting `alg="mldsa65-ed25519"` (WebCrypto `Ed25519` + pure-ESM FIPS 204 `ML-DSA-65` reused cleanly from `./auth/pqc_hybrid.js`), `ed25519`, and `ecdsa-p256-sha256`.
   - `installRawGoTrustedTypesPolicy`, `sanitizeTrustedHTML`, `validateTrustedScriptURL`, `isValidCSPNonce`, `extractCSPNonce`, and `CSPNonceGuard` protecting DOM HTML/ScriptURL/Script sinks and enforcing >=128-bit CSP nonces.
3. **Preserved Suite Modules**:
   - `Reactive` (`./reactive`, `2.2.0`), `UniversalView` (`./view`), `LiveBrowser` / `LiveStudio` (`./live`), `BrowserEvents` / `UniversalEvents` (`./events`), `Editor` / `Highlighter`, `WsClient` (`./ws-client`), `PwaClient` (`./pwa`), `Push` (`./push`), `Auth` (`./auth`, `./auth/pqc-hybrid`, `./auth/prf-stepup-rar`, `./auth/scim`, `./auth/ssf`, `./auth/gnap`, `./auth/openid4vci`, `./auth/openid4vp`, `./auth/mdoc`), `Storage` (`./storage/opfs-wal-sync`), `Admin` (`./admin`, `#admin`), `CRDT` (`./crdt`), `Nexos` (`./nexos`, `./nexos/resumable-transitions`), `AI` (`./ai`), `I18n` (`./i18n`), and `Feature` (`./feature`).

---

## Verification

```bash
cd frontend
npm run check
node tools/test-privacy-pass-dbsc-httpsig.mjs
```
