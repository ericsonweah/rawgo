# Changelog (`rawgo-auth`)

All notable changes to `github.com/ericsonweah/rawgo/primitives/auth` are documented in this file.

## `v0.15.0` — RFC 9497 `VOPRF(P-256, SHA-256)` & RFC 9576/9577/9578 Unlinkable Privacy Pass Tokens, W3C Device-Bound Session Credentials (`DBSC`), & Post-Quantum Composite RFC 9421 HTTP Message Signatures (`alg="mldsa65-ed25519"`)

### Added
- **RFC 9497 Verifiable Oblivious PRF (`P256-SHA256`) & RFC 9576/9577/9578 Unlinkable Privacy Pass Anonymous Rate-Limit Tokens (`voprf_privacypass_dbsc_pqhttpsig.go`, `errors.go`)**:
  - `Version = "v0.15.0"`, `HashToCurveP256SSWU` (RFC 9380 §8.2 `P256_XMD:SHA-256_SSWU_RO_` with `expand_message_xmd` + Simplified SWU `Z = -10` + Jacobian P-256 point addition), `VOPRFIssuer` (`GenerateVOPRFIssuer`, `DeriveVOPRFIssuer`, `NewVOPRFIssuerFromScalar` with redacted `String()` / `GoString()` / `MarshalJSON()`), `VOPRFBlind`, `VOPRFEvaluate`, `VerifyVOPRFDLEQProof` (Chaum–Pedersen DLEQ proof $\pi = (c, s)$ verifying $\log_G(Y) = \log_M(Z)$), and `VOPRFFinalize` (`ErrInvalidVOPRFPoint`, `ErrInvalidVOPRFScalar`, `ErrInvalidVOPRFProof`).
  - `PrivacyPassIssuer`, `PrivacyPassChallenge`, `PrivacyPassToken` (`130`-byte RFC 9578 Type `0x0001`), `PreparePrivacyPassTokenRequest`, `FinalizePrivacyPassToken`, `VerifyPrivacyPassToken`, `ServeTokenIssuanceHTTP`, and `RequirePrivateTokenMiddleware` enforcing information-theoretically unlinkable `Authorization: PrivateToken token=...` redemption with atomic double-spend strike detection (`ErrInvalidPrivacyPassToken`, `ErrPrivacyPassDoubleSpend`).
- **W3C Device-Bound Session Credentials (`DBSC`, `voprf_privacypass_dbsc_pqhttpsig.go`, `errors.go`)**:
  - `DBSCServer` (`NewDBSCServer`, `IssueRegistrationTrigger`, `IssueRefreshChallenge`, `VerifySessionRequest`, `RevokeSession`, `Middleware`), `DBSCSessionRegistration`, `DBSCRefreshChallenge`, `StartDBSCSession`, `RefreshDBSCSession`, and `CreateDBSCProofJWT` (`ErrDBSCRegistrationInvalid`, `ErrDBSCChallengeInvalid`, `ErrDBSCProofInvalid`, `ErrDBSCSessionInvalid`).
  - Implements `Sec-Session-Registration: (ES256 EdDSA);path=...;challenge=...` and `Sec-Session-Challenge` / `Sec-Session-Response` (`typ: "dbsc+jwt"` over `ES256` P-256 and `EdDSA` Ed25519) short-lived hardware-bound cookie rotation, defeating stolen-session-cookie replay across devices and rotation epochs.
- **Post-Quantum Composite RFC 9421 HTTP Message Signatures + RFC 9530 `Content-Digest` (`voprf_privacypass_dbsc_pqhttpsig.go`, `http_signatures_rfc9421.go`)**:
  - `HTTPSigAlgMLDSA65Ed25519` (`"mldsa65-ed25519"`), `CompositePQHTTPSigContext` (`"RFC9421-HTTP-Message-Signatures"`), `PQHTTPMessageSignOptions`, `PQHTTPMessageVerifyOptions`, `SignPQCompositeHTTPMessage`, `VerifyPQCompositeHTTPMessage`, and `RequirePQHTTPMessageSignatureMiddleware`.
  - Extends RFC 9421 canonical signature bases (`@method`, `@target-uri`, `@authority`, `content-digest` `sha-256=:...:`) with Go 1.27 stdlib `crypto/mldsa` (`ML-DSA-65`, `3309B`) + `crypto/ed25519` (`64B`) dual verification (`3373B` composite signature), unsigned-body smuggling rejection, and `HTTPSignatureNonceCache` replay-window enforcement.
- **Companion Browser/Node Vanilla ESM (`@rawgo/frontend@1.14.0`, `frontend/auth/privacy_pass_dbsc.js`, `frontend/security/http_sig_content_digest.js`)**:
  - Zero-dependency P-256 `VOPRF` blinding/DLEQ verification + `PrivacyPassWallet` (`Authorization: PrivateToken token=...` auto-redemption), W3C `DBSCClient` (non-extractable WebCrypto `ECDSA P-256` / `Ed25519` `Sec-Session-Challenge` proof signing), RFC 9530 `computeContentDigestHeader`, RFC 9421 `mldsa65-ed25519` composite HTTP signer/verifier, and W3C Trusted Types & CSP Nonce Guard (`installRawGoTrustedTypesPolicy`).

## `v0.14.0` — WebAuthn Level 3 PRF Envelope Vault Hierarchy, RFC 9396 RAR + PQ-DPoP Cryptographic Transaction Binding & RFC 9470 Step-Up, OpenID `CAEP` Zero-Trust Stream Engine, & Selective-Disclosure Salted Merkle Credentials

### Added
- **WebAuthn Level 3 PRF Envelope Vault Key Hierarchy (`prf_vault_rar_dpop_caep_selective.go`, `errors.go`)**:
  - `Version = "v0.14.0"`, `PRFVaultEnvelopeVersion` (`"prf-vault-v1"`), `PRFVaultKeySet` (redacted `String()` / `GoString()` / `MarshalJSON()` + `Zeroize()`), `WrappedPRFEnvelope`, `DeriveWebAuthnPRFVaultKeySet`, `WrapDEKWithWebAuthnPRF`, `UnwrapDEKWithWebAuthnPRF`, `RotateWebAuthnPRFEnvelope`, and `ErrPRFVaultEnvelopeInvalid`.
  - Domain-separated `crypto/hkdf` SHA-256 derivation over `(rpID, credentialID, prfFirstOutput32, prfSecondOutput32, epoch)` producing separate AES-256-GCM Key-Encryption Key (`KEK`) and HMAC-SHA-256 commitment key material, wrapping/unwrapping per-vault Data Encryption Keys (`DEK`s) with canonical AAD and zero-plaintext-leak monotonic epoch rotation.
- **RFC 9396 RAR + RFC 9449 PQ-DPoP Cryptographic Transaction Binding & RFC 9470 Step-Up Enforcement (`prf_vault_rar_dpop_caep_selective.go`, `errors.go`)**:
  - `RARTypeFXSettlement` (`"urn:rawgo:fx:settlement"`), `FinancialRARTxDetail` (`instructed_amount_minor`, `currency`, `creditor_bic`, `uetr`), `CanonicalizeRARAuthorizationDetails` (RFC 8785 JCS), `ComputeRARDigestBase64URL`, `RARBoundDPoPBundle`, `IssueRARBoundPQToken`, `CreateRARBoundPQDPoPProof`, `VerifyRARBoundPQTransaction`, `EvaluateRFC9470StepUpPolicy`, `RFC9470StepUpDecision`, `RARStepUpRequiredError`, and `ErrRARTransactionBindingMismatch`.
  - Dual-binds `rar_sha256` inside BOTH the `MLDSA65-Ed25519` composite access token (`cnf.rar_sha256` + `rar_sha256`) AND the per-request `PQ-DPoP` proof (`ath` + `rar_hash`), rejecting replay, UETR double-settlement, 1-cent amount tampering, or insufficient `acr`/`auth_time` (emitting exact RFC 9470 `WWW-Authenticate: Bearer error="insufficient_user_authentication", acr_values="...", max_age=...` challenge headers).
- **OpenID Shared Signals `CAEP` Continuous Access Evaluation & Selective-Disclosure Salted Merkle Credentials (`prf_vault_rar_dpop_caep_selective.go`, `errors.go`)**:
  - `CAEPEventType` (`session-revoked`, `token-claims-change`, `credential-change`, `assurance-level-change`, `device-compliance-change`), `CAEPStreamEngine` (`NewCAEPStreamEngine`, `Subscribe`, `DrainEvents`, `IngestSignedCAEPEvent`), `EmitCAEPEvent` (signing post-quantum `MLDSA65-Ed25519` RFC 8417 `secevent+jwt` SETs omitting `exp`), and `EvaluateSessionZeroTrustPosture`.
  - `SelectiveMerkleCredential`, `SelectivePresentation`, `IssueSelectiveMerkleCredential`, `DeriveSelectiveMerklePresentation`, `VerifySelectiveMerklePresentation`, `ErrInvalidSelectiveMerkleCredential`, and `ErrInvalidSelectiveMerklePresentation` implementing `ML-DSA-65 + Ed25519`-signed salted binary Merkle-tree credentials with 128-bit CSPRNG per-leaf blinding salts, optional decoy leaves, W3C Status List revocation checks, and `kb+merkle-pq+jwt` holder key binding (`0` information leaked about undisclosed claims).
- **Companion Browser/Node Vanilla ESM (`@rawgo/frontend@1.13.0`, `frontend/auth/prf_stepup_rar.js`, `frontend/storage/opfs_wal_sync.js`)**:
  - Pure WebCrypto `derivePRFVaultKeys`, `wrapVaultDEKWithPRF`, `unwrapVaultDEKWithPRF`, `canonicalizeRARAuthorizationDetails`, `computeRARDigestBase64Url` (bit-for-bit compatible with Go `auth v0.14.0`), `parseRFC9470WWWAuthenticate`, and `OPFSWALJournal` (IEEE CRC32 torn-frame recovery + RFC 9162 `0x00`/`0x01` SHA-256 Merkle root).

## `v0.13.0` — IETF JOSE Composite Hybrid Post-Quantum Signatures (`MLDSA65-Ed25519`), Post-Quantum RFC 9449 DPoP, & RFC 9180 HPKE Token Envelopes

### Added
- **IETF JOSE Composite Hybrid Post-Quantum Signatures (`pq_composite_jwt_dpop_hpke.go`, `errors.go`)**:
  - `Version = "v0.13.0"`, `AlgMLDSA65Ed25519` (`"MLDSA65-Ed25519"`), `CompositePQKeyPair` (`GenerateCompositePQKeyPair`, deterministic `DeriveCompositePQKeyPair(seed64 []byte)` with redacted `String()` / `GoString()` / `MarshalJSON()`), `CompositePQPublicKey`, `ErrInvalidCompositePQKey`, and `ErrInvalidCompositePQSignature`.
  - `SignCompositePQJWT`, `VerifyCompositePQJWT`, and `BuildCompositePQSigningInput` implementing `draft-ietf-jose-pq-composite-sigs` domain-separated hybrid signing over Go 1.27 stdlib `crypto/mldsa` (`mldsa.MLDSA65()`, FIPS 204 `ML-DSA-65`) + `crypto/ed25519`, strictly rejecting signatures if either the post-quantum lattice half or the classical Ed25519 half is corrupted or stripped.
  - `ExportCompositePQJWK`, `ParseCompositePQJWK` (`kty: "AKP"`, `x_mldsa65`, `x_ed25519`, rejecting private key members), and RFC 7638 canonical SHA-256 JWK thumbprint computation (`ComputeCompositePQJWKThumbprint`).
- **Post-Quantum Sender-Constrained RFC 9449 DPoP (`pq_composite_jwt_dpop_hpke.go`)**:
  - `CreatePQDPoPProof`, `VerifyPQDPoPProof`, `VerifyPQDPoPProofString`, `BindCompositePQConfirmationJKT`, and `VerifyCompositePQTokenConfirmation` issuing and validating `typ: "dpop+jwt"` proofs signed with `MLDSA65-Ed25519` (`htm`, normalized `htu`, `iat` freshness, `DPoPReplayCache` `jti` anti-replay, `ath` SHA-256 access-token hash, `DPoP-Nonce`, and `cnf.jkt` confirmation).
- **RFC 9180 HPKE Encrypted Token / Assertion Envelopes (`pq_composite_jwt_dpop_hpke.go`, `errors.go`)**:
  - `GenerateHPKERecipientKeyPair`, `DeriveHPKERecipientKeyPair`, `SealHPKETokenEnvelope`, `OpenHPKETokenEnvelope`, `BuildHPKETokenAAD`, `HPKETokenEnvelope.EncodeCompact`, and `DecodeHPKETokenEnvelopeCompact` over Go 1.27 stdlib `crypto/hpke` (`MLKEM768X25519` X-Wing default, `MLKEM768`, `DHKEM`) with length-framed `issuer|audience|purpose` authenticated `aad` context binding (`ErrInvalidHPKEKey`, `ErrInvalidHPKEEnvelope`).
- **Companion Browser/Node Vanilla ESM (`@rawgo/frontend@1.12.0`, `frontend/auth/pqc_hybrid.js`)**:
  - Pure-ESM `CompositePQJWTInspector` & `PQDPoPClientHelper` supporting composite `MLDSA65-Ed25519` JWS parsing/encoding, WebCrypto SHA-256 RFC 7638 composite JWK thumbprints, WebCrypto Ed25519 verification, and FIPS 204 `ML-DSA-65` parameter/size/hint/`||z||_∞` & NTT polynomial commitment verification.

## `v0.12.0` — RFC 7643 / RFC 7644 `SCIM 2.0` Enterprise Provisioning Server & OpenID `SSF` / `RISC` Transmitter/Receiver

### Added
- **RFC 7643 / RFC 7644 `SCIM 2.0` Enterprise Provisioning Server (`scim2_and_ssf_risc.go`, `errors.go`)**:
  - `Version = "v0.12.0"`, `SCIMServer` (`NewSCIMServer`, `Handler()`, `ServeHTTP`) serving `application/scim+json` across `/scim/v2/ServiceProviderConfig`, `/scim/v2/Schemas`, `/scim/v2/ResourceTypes`, `/scim/v2/Users` (`GET` list/filter/sort/paginate `startIndex`/`count`, `POST` `201`, `GET /{id}`, `PUT /{id}`, `PATCH /{id}`, `DELETE /{id}` `204`), `/scim/v2/Groups`, and `/scim/v2/Bulk` (`BulkRequest` with `bulkId:` path & payload cross-reference resolution and `failOnErrors` threshold).
  - Recursive-descent RFC 7644 §3.4.2.2 Filter AST parser & evaluator (`ParseSCIMFilter`, `EvaluateSCIMFilter`) supporting `eq`, `ne`, `co`, `sw`, `ew`, `pr`, `gt`, `ge`, `lt`, `le`, boolean `and`/`or`/`not` precedence, parenthesized grouping, case-insensitive attribute paths, Enterprise User schema URNs, and multi-valued `valuePath` filters (`emails[type eq "work" and value ew "@rawgo.dev"]`).
  - Atomic RFC 7644 §3.5.2 `PatchOp` engine (`ApplySCIMPatchOp`) with transactional rollback and SHA-256 weak `ETag` (`W/"..."`) + `If-Match` `412 Precondition Failed` optimistic concurrency control (`ErrSCIMNotFound`, `ErrSCIMUniqueness`, `ErrSCIMInvalidFilter`, `ErrSCIMInvalidPatch`, `ErrSCIMInvalidSyntax`, `ErrSCIMInvalidPath`, `ErrSCIMMutability`, `ErrSCIMPreconditionFailed`, `ErrSCIMTooMany`).
- **OpenID Shared Signals Framework (`SSF`) & `RISC` Transmitter/Receiver (`scim2_and_ssf_risc.go`, `openid4vci_tokenexchange_caep.go`)**:
  - `SSFStreamServer` (`NewSSFStreamServer`, `IssueSET`, `VerifySET`, `PublishEvent`, `PollEvents`, `Handler()`) supporting `email`, `iss_sub`, `opaque`, and `scim`/`uri` `SETSubjectID` subjects (`typ: "secevent+jwt"`, explicitly rejecting `exp` confusion so SETs cannot be replayed as OAuth access tokens) across CAEP & RISC event URIs (`CAEPEventSessionRevoked`, `CAEPEventTokenClaimsChange`, `CAEPEventCredentialChange`, `RISCEventAccountDisabled`, `RISCEventAccountPurged`, `RISCEventCredentialCompromise`, `RISCEventAccountEnabled`, `RISCEventSessionsRevoked`).
  - Supports both RFC 8935 Push Delivery (`POST /ssf/events` -> `202 Accepted` or `400` `SSFDeliveryErr`) and RFC 8936 Poll Delivery (`POST /ssf/poll` with deterministic `ack`, `setErrs`, `maxEvents` including `0` ack-only requests, and `returnImmediately`), plus automatic `SCIMServer` -> `SSFStreamServer` emission of `account-disabled` / `session-revoked` / `account-purged` SETs when a SCIM User is patched `active: false` or deleted.
- **Companion Browser/Node Vanilla ESM (`@rawgo/frontend@1.11.0`, `frontend/auth/scim_ssf.js`)**:
  - Zero-dependency `SCIMFilterBuilder`, `SCIMPatchBuilder`, `SCIMDirectoryClient`, and `SSFReceiverClient` (`verifySecurityEventToken` over WebCrypto Ed25519/ECDSA P-256, `pollEvents` with automatic `ack` queue, and reactive event listeners).

## `v0.11.0` — RFC 9635 Grant Negotiation and Authorization Protocol (`GNAP`) & NIST FIPS 203 Post-Quantum Hybrid Key Encapsulation (`X25519MLKEM768`)

### Added
- **RFC 9635 Grant Negotiation and Authorization Protocol (`gnap_and_pqhybrid.go`, `errors.go`)**:
  - `GNAPServer` + `http.Handler` routes (`POST /gnap/tx`, `POST /gnap/continue/{id}`, `POST /gnap/token/rotate`, `POST /gnap/token/revoke`, `POST /gnap/introspect`), `AccessRight` (`type`, `actions`, `locations`, `datatypes`, `identifier`, `privileges`), `ErrInvalidGNAPRequest`, `ErrGNAPKeyProofInvalid`, `ErrGNAPContinuationConsumed`, `ErrGNAPInteractHashMismatch`, and `ErrGNAPTransactionDenied`.
  - Asymmetric client instance key proofing supporting RFC 9421 `httpsig` (`SignGNAPRequestHTTPSig`, `ecdsa-p256-sha256` & `ed25519`) and RFC 9635 §7.3.3 `Detached-JWS` (`CreateGNAPDetachedJWS` over `ES256` P-256 and `EdDSA` Ed25519 with `htm`, `uri`, `created`, `nonce` replay cache, `ath`, and body SHA-256 digest).
  - Interactive `interact` start (`redirect` + `user_code`) and finish (`ApproveInteraction`, `ApproveByUserCode`, `DenyInteraction`, `ComputeGNAPInteractHash`, `VerifyGNAPInteractHash` per RFC 9635 §4.2.3), single-use rotated `continue` access tokens (presenting a consumed continuation token immediately revokes the grant transaction and all issued access tokens!), key-bound GNAP access token rotation & revocation, and `GNAPResourceMiddleware` / `VerifyGNAPBoundResourceRequest`.
- **NIST FIPS 203 Post-Quantum Hybrid Key Encapsulation (`X25519MLKEM768`) Envelopes & Confidential Tokens (`gnap_and_pqhybrid.go`, `errors.go`)**:
  - `GenerateX25519MLKEM768KeyPair`, `ParseX25519MLKEM768PublicKey`, `ParseX25519MLKEM768PrivateKey` (with redacted `String()` / `GoString()`), `SealHybridPQEnvelope`, and `OpenHybridPQEnvelope` over Go 1.27 stdlib `crypto/mlkem` (`ML-KEM-768`), `crypto/ecdh` (`X25519`), `crypto/hkdf` (`SHA-256` over `ss_mlkem || ss_x25519 || ek_x25519 || pk_x25519 || sha256(ek_mlkem)` domain-separated `"RawGo-X25519MLKEM768-AES256GCM-v1"`), and `AES-256-GCM`, rejecting bit-flips in ML-KEM-768 ciphertexts, X25519 ephemeral shares, AAD, nonces, ciphertexts, or GCM tags (`ErrInvalidPQHybridKey`, `ErrInvalidPQHybridEnvelope`).
  - `IssuePQHybridConfidentialToken` and `VerifyPQHybridConfidentialToken` wrapping `ES256`/`EdDSA`-signed JWT/GNAP claims inside compact `pqh1...` quantum-resistant confidential envelopes.
- **Companion Browser/Node Vanilla ESM (`@rawgo/frontend@1.10.0`, `frontend/auth/gnap_pqhybrid.js`)**:
  - Zero-dependency WebCrypto ES256 key-bound GNAP client (`generateGNAPClientKeyPair`, `createGNAPDetachedJWS`, `requestGNAPGrant`, `computeGNAPInteractHash`, `verifyGNAPInteractCallback`, `continueGNAPGrant`, `rotateGNAPToken`, `revokeGNAPToken`, `fetchWithGNAPBoundToken`) and classical/hybrid envelope client helpers (`deriveHybridEnvelopeKey`, `generateClientEnvelopeKeyPair`, `sealClientHybridEnvelope`, `openClientHybridEnvelope`).

## `v0.10.0` — OpenID4VCI 1.0 Verifiable Credential Issuance, RFC 8693 OAuth 2.0 Token Exchange, and OpenID Shared Signals / CAEP 1.0 Continuous Access Evaluation

### Added
- **OpenID for Verifiable Credential Issuance 1.0 (`openid4vci_tokenexchange_caep.go`, `oauth2_jwe_sdjwt.go`, `oauth2_server.go`)**:
  - `GrantTypePreAuthorizedCode` (`"urn:ietf:params:oauth:grant-type:pre-authorized_code"`), `OpenID4VCIProofJWTType` (`"openid4vci-proof+jwt"`), `CredentialFormatSDJWTVC` (`"dc+sd-jwt"`), `CredentialFormatMSOMDOC` (`"mso_mdoc"`), `ErrInvalidCredentialOffer`, `ErrIssuancePending`, and `ErrInvalidTransactionID`.
  - Extended `CredentialIssuerMetadata` (`GET /.well-known/openid-credential-issuer`) advertising `credential_issuer`, `authorization_servers`, `credential_endpoint`, `batch_credential_endpoint`, `deferred_credential_endpoint`, `nonce_endpoint`, and `credential_configurations_supported` for both `dc+sd-jwt` and `mso_mdoc` (`cryptographic_binding_methods_supported: ["jwk", "cose_key"]`, `proof_signing_alg_values_supported: ["ES256", "EdDSA"]`).
  - `CreateCredentialOffer` (`openid-credential-offer://?credential_offer=...` deep-link URI) and `OAuth2Server.CreateServerCredentialOffer` supporting `pre-authorized_code` (with constant-time `tx_code` PIN enforcement and single-use replay rejection at `/oauth/token`) and `authorization_code` (`issuer_state`) grants, returning access tokens authorized for the offered `credential_configuration_ids` plus fresh `c_nonce` & `c_nonce_expires_in`.
  - `VerifyOpenID4VCIKeyProof` verifying `typ == "openid4vci-proof+jwt"`, asymmetric `ES256`/`EdDSA` signatures (strictly rejecting `"none"` and symmetric `HS*`), holder public keys via `jwk` or `did:jwk:...`, `aud == credential_issuer`, fresh `iat`, and single-use `c_nonce` (`invalid_proof` per OpenID4VCI §7.2.2.1).
  - `POST /oauth/vci/nonce`, `POST /oauth/vci/credential`, `POST /oauth/vci/batch_credential`, and `POST /oauth/vci/deferred_credential` issuing holder-bound `dc+sd-jwt` (`IssueSDJWT`) and ISO/IEC 18013-5 `mso_mdoc` (`IssueMDOC`) credentials with optional `StatusListReference`, multi-proof `proofs.jwt` batch binding, and `202 Accepted` `transaction_id` deferred redemption (`EnqueueDeferredCredential`, `CompleteDeferredCredential`).
- **RFC 8693 OAuth 2.0 Token Exchange (`openid4vci_tokenexchange_caep.go`, `oauth2_server.go`)**:
  - `GrantTypeTokenExchange` (`"urn:ietf:params:oauth:grant-type:token-exchange"`), `TokenTypeAccessToken` (`"urn:ietf:params:oauth:token-type:access_token"`), `TokenTypeIDToken` (`"urn:ietf:params:oauth:token-type:id_token"`), `TokenTypeJWT` (`"urn:ietf:params:oauth:token-type:jwt"`), and `ErrInvalidTarget` (`"invalid_target"`).
  - Standalone `ExchangeToken(req, policy)` and `OAuth2Server` `/oauth/token` integration validating `subject_token` + `subject_token_type` (including live CAEP revocation status), delegation (`actor_token` + `actor_token_type`) and policy-gated impersonation, `may_act` authorization enforcement, nested RFC 8693 §4.1 `act` delegation chain construction (`UnrollDelegationChain`), and zero-privilege-escalation scope/audience downscoping.
- **OpenID Shared Signals Framework (`SSF`) & CAEP 1.0 Continuous Access Evaluation (`openid4vci_tokenexchange_caep.go`, `errors.go`, `status_list_and_stepup.go`)**:
  - `SecurityEventTokenTyp` (`"secevent+jwt"`), `CAEPEventSessionRevoked`, `CAEPEventTokenClaimsChange`, `CAEPEventCredentialChange`, `CAEPEventAssuranceLevelChange`, `CAEPEventDeviceComplianceChange`, `ErrInvalidSecurityEventToken`, and `ErrCAEPSessionRevoked`.
  - `IssueSecurityEventToken` and `VerifySecurityEventToken` compliant with RFC 8417 (`typ: "secevent+jwt"`, `jti`, `iss`, `iat`, `aud`, `txn`, `sub_id` supporting `iss_sub` / `opaque` / `email` / `session_id`, `events`; omitting `exp` by default per RFC 8417 §2.2 and rejecting regular OAuth/OIDC tokens).
  - `CAEPStreamHub` (`NewCAEPStreamHub`) supporting stream management (`POST|GET /oauth/ssf/streams`), `PublishCAEPEvent`, RFC 8935 Push Delivery (`Content-Type: application/secevent+jwt` -> `202 Accepted`), and RFC 8936 Poll Delivery (`POST /oauth/ssf/poll` with `ack`, `maxEvents`, `returnImmediately`).
  - `CAEPStateCache` and `CAEPMiddleware` immediately rejecting unexpired tokens with `401 Unauthorized` (`WWW-Authenticate: Bearer error="invalid_token", error_description="caep_session_revoked"`) upon revocation/compromise/non-compliance SETs and issuing RFC 9470 `401 WWW-Authenticate: Bearer error="insufficient_user_authentication", acr_values="..."` challenges upon `assurance-level-change` downgrades.
- **Companion Browser/Node Vanilla ESM (`@rawgo/frontend@1.9.0`, `frontend/auth/openid4vci_tokenexchange_caep.js`)**:
  - Zero-dependency WebCrypto OpenID4VCI 1.0 helpers (`parseCredentialOffer`, `createOpenID4VCIKeyProof`, `exchangePreAuthorizedCode`, `requestVerifiableCredential`, `requestBatchVerifiableCredentials`, `pollDeferredCredential`), RFC 8693 helpers (`exchangeTokenRFC8693`, `extractDelegationChain`), and RFC 8417 / CAEP 1.0 helpers (`verifySecurityEventToken`, `pollCAEPStream`, `CAEPClientSessionGuard`).

## `v0.9.0` — ISO/IEC 18013-5 `mso_mdoc` Credentials & OpenID4VP DCQL, IETF OAuth Status List (`statuslist+jwt`), and RFC 9470 Step-Up Authentication

### Added
- **RFC 8949 CBOR Tag Support (`webauthn_cbor.go`)**:
  - `CBORTag`, `CBORTagDateTimeString` (`0`), `CBORTagEncodedCBORBytes` (`24` / `0xd8 0x18 <bstr>`), and `CBORTagFullDate` (`1004`), preserving full backward compatibility and depth/size limits across `EncodeCBOR` and `DecodeCBOR`.
- **ISO/IEC 18013-5 `mso_mdoc` Credentials & OpenID4VP 1.0 Integration (`mdoc_18013.go`, `oauth2_openid4vp.go`)**:
  - `CredentialFormatMSOMDoc` (`"mso_mdoc"`), `MDOCDefaultDocTypeMDL` (`"org.iso.18013.5.1.mDL"`), `MDOCDefaultNamespaceMDL` (`"org.iso.18013.5.1"`), `MDOCDocument`, `MDOCIssuerSignedItem`, `MobileSecurityObject`, `MDOCValidityInfo`, `IssueMDOC`, `ParseMDOC`, `SelectMDOCDisclosures`, `ComputeMDOCSessionTranscript`, `CreateMDOCDevicePresentation`, and `VerifyMDOCPresentation` over RFC 8949 CBOR and RFC 9052 `COSE_Sign1` (`ES256` `-7` and `EdDSA` `-8`).
  - Selective disclosure over `Tag 24` (`IssuerSignedItemBytes`) preserving `MSO.valueDigests` SHA-256 bindings, OpenID4VP `SessionTranscript` (`OID4VPHandover`) binding `(clientID, nonce, jwkThumbprint, responseURI)`, holder `DeviceAuthentication` `COSE_Sign1` verification against `MSO.deviceKeyInfo.deviceKey`, and `DCQLQuery` / `OAuth2Server.SubmitVPResponse` (`POST /oauth/vp/response`) support for `format: "mso_mdoc"`, `DCQLCredentialMeta.DoctypeValue`, and two-segment `[namespace, elementIdentifier]` DCQL claim paths.
- **IETF OAuth Status List (`statuslist+jwt`, `draft-ietf-oauth-status-list`) (`status_list_and_stepup.go`, `oauth2_jwe_sdjwt.go`, `mdoc_18013.go`, `oauth2_server.go`)**:
  - `StatusListJWTTyp` (`"statuslist+jwt"`), `StatusListMediaType` (`"application/statuslist+jwt"`), `StatusValid` (`0`), `StatusInvalid` (`1`), `StatusSuspended` (`2`), `ErrCredentialRevoked`, and `ErrCredentialSuspended`.
  - `StatusList`, `NewStatusList` (`bits: 1` and `bits: 2`), `Set`, `Get`, `EncodeCompressed` (`compress/zlib` + `base64.RawURLEncoding`), `DecodeCompressedStatusList` (strictly bounded via `io.LimitReader` at `MaxStatusListDecompressedBytes = 1 MiB` to defeat zip-bomb DoS), `IssueStatusListToken`, `VerifyStatusListToken`, and `CheckCredentialStatusRef`.
  - End-to-end live revocation and suspension checks across `IssueSDJWT` / `VerifySDJWTPresentation`, `IssueMDOC` / `VerifyMDOCPresentation`, and `OAuth2Server` (`RegisterStatusList`, `UpdateCredentialStatus`, `StatusListResolver`, `StatusListHandler`, `GET /oauth/statuslist/{id}` with `Cache-Control`).
- **RFC 9470 OAuth 2.0 Step-Up Authentication Challenge Protocol (`status_list_and_stepup.go`, `oauth2_server.go`, `oauth2_dpop_par_device.go`, `oauth2_jar_rar.go`)**:
  - `ErrCodeInsufficientUserAuthentication` (`"insufficient_user_authentication"`), `ErrUnmetAuthenticationRequirements` (`"unmet_authentication_requirements"`), `ACRPhishingResistantHardware` (`"urn:rawgo:acr:fido2-hardware"`), `ACRMultiFactor` (`"urn:rawgo:acr:mfa"`), and `ACRPassword` (`"urn:rawgo:acr:pwd"`).
  - `acr_values` and `max_age` support across `/oauth/par`, `/oauth/authorize`, and signed/encrypted JAR request objects, binding `acr` and `auth_time` into auth codes, `at+jwt` access tokens, OIDC `id_token`s, rotated refresh tokens, and RFC 7662 `/oauth/introspect` responses, plus OIDC Discovery `acr_values_supported`.
  - Resource-server enforcement via `StepUpPolicy`, `StepUpTokenInspector`, `StepUpAuthMiddleware` (emitting RFC 9470 `401 WWW-Authenticate: Bearer realm="...", error="insufficient_user_authentication", acr_values="...", max_age=...`), `StepUpTokenFromContext`, and `ParseWWWAuthenticateStepUp`.
- **Companion Browser/Node Vanilla ESM (`@rawgo/frontend@1.8.0`, `frontend/auth/mdoc_statuslist_stepup.js`)**:
  - Zero-dependency WebCrypto + `DecompressionStream('deflate')` `CBORTag`, `encodeCBOR`, `decodeCBOR`, `issueMDOC`, `parseMDOC`, `selectMDOCDisclosures`, `computeMDOCSessionTranscript`, `createMDOCDevicePresentation`, `decodeStatusListJWT`, `getStatusAtIndex`, `parseStepUpWWWAuthenticate`, and `fetchWithStepUpAuth`, plus `mso_mdoc` DCQL support in `evaluateDCQLQuery` and `buildVPAuthorizationResponse`.

## `v0.8.0` — OpenID4VP 1.0 & DCQL, RFC 9421 HTTP Message Signatures + RFC 9530 `Content-Digest`, and FIDO2 Hardware Attestation

### Added
- **OpenID4VP 1.0 Verifier Ceremony & Digital Credentials Query Language (`oauth2_openid4vp.go`, `oauth2_server.go`)**:
  - `DCQLQuery`, `DCQLCredentialQuery`, `DCQLCredentialMeta`, `DCQLClaimQuery`, `DCQLCredentialSet` (defaulting omitted JSON `required` to `true`), `DCQLCredential`, `DCQLEvaluationResult`, `ValidateDCQLQuery`, `EvaluateDCQLQuery`, and `MatchDCQLCredentials` supporting `"dc+sd-jwt"` / `"vc+sd-jwt"`, `meta.vct_values`, nested object/index/wildcard `claims` paths + `values` filters, `claim_sets`, and combinational `credential_sets`.
  - `VPAuthorizationRequest`, `CreateVPAuthorizationRequest`, `EncryptVPAuthorizationResponseJWE`, `DecryptVPAuthorizationResponseJWE`, and stateful bounded-TTL `OAuth2Server` verifier ceremony (`CreateVPSession`, `GetVPRequestObject`, `SubmitVPResponse`, `GetVPResult`, `VPRequestCreateHandler`, `VPRequestObjectHandler`, `VPResponseHandler`, `VPResultHandler`, `POST|GET /oauth/vp/request`, `POST /oauth/vp/response`, `GET /oauth/vp/result`) supporting `direct_post`, `direct_post.jwt` Compact JWE (`client_metadata.jwks`), signed `oauth-authz-req+jwt` / `vp-authz-req+jwt` Request Objects, atomic single-use session consumption, and mandatory `kb+jwt` `aud == client_id` & `nonce == request.nonce` holder binding.
- **RFC 9421 HTTP Message Signatures & RFC 9530 `Content-Digest` (`http_signatures_rfc9421.go`)**:
  - `ComputeContentDigestSHA256` (`"sha-256=:<base64>:"`) and `VerifyContentDigestSHA256` (restoring `r.Body` for downstream handlers).
  - `RFC9421SignatureParams`, `BuildRFC9421SignatureBase` (`@method`, `@target-uri`, `@authority`, `@scheme`, `@request-target`, `@path`, `@query`, `@status`, and lowercased multi-value HTTP headers with CRLF/NUL injection rejection), `SignRFC9421SignatureBase`, `VerifyRFC9421SignatureBase`, `SignHTTPRequest`, `VerifyHTTPRequestSignature`, `HTTPSignatureNonceCache`, `HTTPSignatureMiddleware`, `WithHTTPSignature`, and `HTTPSignatureFromContext` across `"ed25519"`, `"ecdsa-p256-sha256"` (RFC 9421 §3.3.3 64-byte raw `r || s`), `"rsa-pss-sha512"` (salt length 64), `"rsa-v1_5-sha256"`, and `"hmac-sha256"`.
- **FIDO2 / WebAuthn Hardware Attestation Verification (`passkeys_attestation.go`, `passkeys.go`)**:
  - Backward-compatible `WebAuthnConfig` opt-in policy (`AttestationConveyance`, `RequireAttestation`, `AllowedAttestationFormats`, `TrustedAttestationRoots`, `AllowedAAGUIDs`), `WebAuthnAttestationPolicy`, `VerifiedAttestationResult`, `NormalizeAAGUID`, and `VerifyWebAuthnAttestationObject` supporting `"none"`, `"packed"` (full/AttCA `x5c` X.509v3 non-CA + OID `1.3.6.1.4.1.45724.1.1.4` `id-fido-gen-ce-aaguid` OCTET STRING match + `TrustedAttestationRoots` chain verification, and COSE self-attestation), and `"fido-u2f"`, populating `PasskeyCredential.AAGUID`, `AttestationFormat`, and `AttestationType` on registration.
- **Companion Browser/Node Vanilla ESM (`@rawgo/frontend@1.7.0`, `frontend/auth/openid4vp_httpsig_attestation.js`)**:
  - Zero-dependency WebCrypto `evaluateDCQLQuery`, `buildVPAuthorizationResponse`, `encryptVPResponseJWE`, `decryptVPResponseJWE`, `computeContentDigestSHA256`, `buildRFC9421SignatureBase`, `signHTTPMessageRFC9421`, `verifyHTTPMessageRFC9421`, and `inspectWebAuthnAttestation`.

## `v0.7.0` — JWE-Encrypted JAR (`JWS-in-JWE`), RFC 9901 SD-JWT & OpenID4VCI, and WebAuthn Level 3 `prf` + Conditional UI

### Added
- **RFC 9101 JWE-Encrypted Request Objects (`oauth2_jwe_sdjwt.go`)**:
  - Compact JWE (`RSA-OAEP-256`, `ECDH-ES`, and `ECDH-ES+A256KW` over `P-256` & `X25519` with NIST SP 800-56A Concat KDF, RFC 3394 AES-256 Key Wrap, and `A256GCM`), `JWEKeyMaterial`, `EncryptJARRequestObject`, `DecryptJARRequestObject`, `GET /.well-known/jwks.json`, OIDC encryption discovery metadata, and `RequireEncryptedRequestObject` enforcement across `/oauth/authorize`, `/oauth/par`, and `/oauth/bc-authorize`.
- **RFC 9901 Selective-Disclosure JWT (`SD-JWT`, `dc+sd-jwt`) & OpenID4VCI Credential Issuance (`oauth2_jwe_sdjwt.go`)**:
  - `IssueSDJWT`, `SelectSDJWTDisclosures`, `CreateSDJWTPresentation` (`kb+jwt` with `sd_hash`), `VerifySDJWTPresentation`, plus OpenID4VCI endpoints (`GET /.well-known/openid-credential-issuer`, `POST /oauth/nonce`, `POST /oauth/credential`) supporting `Bearer`/`DPoP` tokens, `openid_credential` RAR constraints, `openid4vci-proof+jwt` key proofs, and `CredentialClaimsResolver`.
- **WebAuthn Level 3 `prf` Extension & Passkey Conditional UI (`passkeys_prf_conditional.go`, `passkeys.go`)**:
  - `AuthenticationExtensionsClientInputsJSON`, `WebAuthnPRFInputsJSON`, `WebAuthnPRFResult`, `BeginConditionalPasskeyLogin`, `FinishPasskeyRegistrationWithExtensions`, `FinishPasskeyLoginWithExtensions`, `ComputeWebAuthnPRFSalt`, and `DeriveWebAuthnPRFKey` (`crypto/hkdf`).

## `v0.3.0` — FIDO2 / WebAuthn Passkeys & Multi-Provider OAuth 2.0 + PKCE SSO

### Added
- **Zero-Dependency FIDO2 / WebAuthn Level 3 Passkeys (`webauthn_cbor.go`, `passkeys.go`)**:
  - Bounded RFC 8949 deterministic CBOR decoder/encoder (`MaxCBORBytes = 64 KiB`, `MaxCBORDepth = 8`, duplicate-key & unhashable-key safe `CBORMap`) and `authenticatorData` parser (`UP`, `UV`, `BE`, `BS`, `AT`, `ED`).
  - Native COSE_Key cryptographic verification across `ES256` (NIST P-256 with `crypto/ecdh` curve validation), `EdDSA` (`Ed25519`), and `RS256` (`RSA PKCS#1 v1.5`), plus `"none"` and `"packed"` (self & `x5c`) attestation verification.
  - `PasskeyStore` capability interface implemented on `MemoryStore`, `BeginPasskeyRegistration` (conditional `authenticatorAttachment="platform"` on `Promotion=true`, `excludeCredentials`, server-persisted `uv` challenge policy), `FinishPasskeyRegistration`, `BeginPasskeyLogin`, `FinishPasskeyLogin` (`AssuranceAAL2` when `UV=true`, monotonic `signCount` anti-clone detection via `ErrPasskeyClonedOrReplayed`, `ErrPasskeyUnknownCredential` -> HTTP `404` for WebAuthn Signal API), `RenamePasskey`, and `DeletePasskey`.
  - Informational `KnownAuthenticatorName(aaguid)` UX catalog (strictly display-only, never used for security enforcement).
- **Multi-Provider OAuth 2.0 + PKCE (`S256`) & Account Linking (`oauth2_sso.go`)**:
  - `OAuth2ProviderConfig`, `OAuthLinkStore` capability interface on `MemoryStore`, and built-in presets (`GitHubOAuth2Preset` with `/user/emails` primary-verified fallback, `GoogleOAuth2Preset`, `GitLabOAuth2Preset`, `MicrosoftEntraOAuth2Preset`).
  - `BeginOAuth2Flow`, `CompleteOAuth2Flow` (`mode="login"` and `mode="link"`), `ListOAuthLinks`, `UnlinkOAuthIdentity`, and last-factor lockout protection (`ErrCannotRemoveLastAuthFactor`).
  - Turnkey `MountPasskeyAndOAuthRoutes` `net/http` JSON handler mounting.

## `v0.2.0` — Production & Publication Readiness Release

### Added
- **Standalone Module (`github.com/ericsonweah/rawgo/primitives/auth`)**:
  - 100% zero-third-party-dependency authentication and authorization engine with zero `require` and zero `replace` directives in `go.mod`.
- **Identity & Account Lifecycle (`identity_store.go`)**:
  - `Account`, `Principal`, `AccountStatus` (`StatusActive`, `StatusUnverified`, `StatusLocked`, `StatusDisabled`), `AssuranceLevel` (`AssuranceAAL1`, `AssuranceAAL2`, `AssuranceAPIKey`), `AuthMethod`, and monotonic `SecurityEpoch`.
  - Storage contracts (`IdentityStore`, `ChallengeStore`, `TokenStore`, `RememberStore`, `Store`) and thread-safe `MemoryStore`.
  - `SecretCipher` (`AES-256-GCM`) for encrypting MFA TOTP seeds at rest with per-account AAD binding.
- **Password Security & Migration (`password.go`, `argon2_blake2b.go`)**:
  - RFC 9106 `Argon2id` (default 19 MiB, `t=2`, `p=1`) and RFC 8018 `PBKDF2-HMAC-SHA256/512`.
  - `PasswordPolicy` enforcing rune length, byte-length DoS cap (128 bytes), NUL-byte rejection, character classes, and common/custom denylists.
  - Bounded KDF concurrency semaphore (`MaxConcurrent`, `AcquireTimeout`, `ErrConcurrencyLimit`).
  - Constant-time `VerifyOrDummy` to defeat timing-based user enumeration.
  - Backward-compatible parsing and transparent login upgrade (`VerifyAndUpgrade`) for legacy 5-field `$pbkdf2-sha256$i=...` hashes from `primitives/security`.
- **Single-Use Challenges, Two-Phase MFA, API Keys & Remember-Me (`challenges_mfa_tokens.go`)**:
  - Purpose-bound hashed challenges (`PurposeEmailVerification`, `PurposePasswordReset`, `PurposeMagicLink`, `PurposeMFAPending`, `PurposeStepUp`, `PurposeOIDCState`) with atomic single-use `ConsumeChallenge`.
  - Two-phase RFC 6238 TOTP MFA (`BeginMFAEnrollment` -> `ConfirmMFAEnrollment`), `VerifyMFALogin` with `CompareAndSetMFAStep` anti-replay and 8 single-use recovery codes.
  - Scoped opaque API keys (`rgo_live_<id>_<secret>`) with constant-time SHA-256 digest verification, rotation, and revocation.
  - Split `rgo_rm_<selector>.<validator>` persistent login tokens with atomic rotation and theft detection (`ErrRememberTokenTheft`).
  - Dual-bucket `LoginThrottler` keyed by `(ClientIP, Account)` and `ClientIP`.
- **Workflows, HTTP Middleware, OIDC Relying Party & Authorization `Gate` (`workflows_http_authz.go`)**:
  - `Authenticator`, `SessionBridge`, `SignedCookieSessionBridge`, `ValidateReturnURL`, `AuthenticateMiddleware`, `RequireAuthMiddleware`, `RequireAAL2Middleware`, `RequireStepUpMiddleware`.
  - OAuth2/OIDC Relying Party (`BeginOIDCFlow`, `CompleteOIDCFlow`) with PKCE `S256`, `state`, `nonce`, `HS256`/`RS256` ID token validation, and safe verified-email linking.
  - `Gate` authorization supporting RBAC, wildcards, `PolicyFunc` resource ownership, API-key scope intersection, and multi-tenant isolation (`ErrTenantMismatch`).
