# `rawgo-auth` (`github.com/ericsonweah/rawgo/primitives/auth`)

`rawgo-auth` (`v0.12.0`) is RawGo's production-grade, 100% zero-third-party-dependency authentication, account lifecycle, multifactor (TOTP + recovery codes + FIDO2 Passkeys with WebAuthn Level 3 `prf`, Conditional UI, & `packed`/`fido-u2f` Hardware Attestation), token/API-key, OIDC Relying Party, FAPI 2.0 OAuth2/OIDC Authorization Server (PKCE, DPoP, PAR, Device, DCR, mTLS, CIBA, JWS/JWE JAR, RAR, RFC 8693 Token Exchange, RFC 9470 Step-Up Authentication), RFC 9635 Grant Negotiation and Authorization Protocol (`GNAP`), NIST FIPS 203 Post-Quantum Hybrid Key Encapsulation (`X25519MLKEM768`) Envelopes & Confidential Tokens, RFC 7643 / RFC 7644 `SCIM 2.0` Enterprise Directory Provisioning (`Users`, `Groups`, `Bulk`, Filter AST, atomic `PatchOp`, weak `ETag`), OpenID Shared Signals Framework (`SSF`) & `RISC` / `CAEP` 1.0 Continuous Access Evaluation (`secevent+jwt` RFC 8417, RFC 8935 Push, RFC 8936 Poll), RFC 9901 SD-JWT (`dc+sd-jwt`), ISO/IEC 18013-5 `mso_mdoc` (`org.iso.18013.5.1.mDL`), IETF OAuth Status List (`statuslist+jwt`), OpenID4VCI 1.0 Verifiable Credential Issuer, OpenID4VP 1.0 & DCQL Verifier, RFC 9421 HTTP Message Signatures + RFC 9530 `Content-Digest`, and authorization (`Gate`) primitive.

It is completely self-contained (`primitives/auth/go.mod` has **zero `require` and zero `replace` directives**) and operates equally well in standalone standard-library `net/http` applications and inside the composed `github.com/ericsonweah/rawgo/mvc` framework.

---

## Key Capabilities

1. **Identity & Account Lifecycle**:
   - Multi-tenant account isolation (`TenantID`, normalized email and username uniqueness per tenant).
   - Account statuses (`StatusActive`, `StatusUnverified`, `StatusLocked`, `StatusDisabled`) and monotonic `SecurityEpoch` for instant global session/remember-me invalidation on password change, reset, or MFA modification.
   - Redacted `Account` and `Principal` formatting (`String()`, `GoString()`, `MarshalJSON()`) that never leaks password hashes, TOTP seeds, or raw tokens.
2. **Memory-Hard Password Hashing & Transparent Migration**:
   - Pure-Go RFC 9106 `Argon2id` (OWASP default: `m=19456 KiB`, `t=2`, `p=1`) and RFC 8018 `PBKDF2-HMAC-SHA256/512` (via Go 1.24+ standard library `crypto/pbkdf2`).
   - Optional server-side secret `Peppers` keyring with `kid` rotation (`HMAC-SHA256` pre-hashing).
   - Bounded KDF concurrency semaphore (`MaxConcurrent`, `AcquireTimeout`, `ErrConcurrencyLimit`) protecting servers from CPU/memory exhaustion under login floods.
   - Constant-time `VerifyOrDummy` to defeat timing-based account enumeration when an email/username does not exist.
   - Transparent upgrade (`VerifyAndUpgrade`) from legacy 5-field `$pbkdf2-sha256$i=...` hashes (`primitives/security`) or older parameters to current `Argon2id` parameters on login.
3. **Single-Use Atomic Challenges**:
   - Purpose-bound challenges (`PurposeEmailVerification`, `PurposePasswordReset`, `PurposeMagicLink`, `PurposeMFAPending`, `PurposeStepUp`, `PurposeOIDCState`).
   - 256-bit CSPRNG tokens stored only as SHA-256 digests (`TokenHash`) and consumed atomically via `ChallengeStore.ConsumeChallenge` (`ErrChallengeConsumed`, `ErrChallengeExpired`, `ErrChallengeInvalid`).
4. **Two-Phase MFA (RFC 6238 TOTP + Recovery Codes) & Step-Up Assurance**:
   - `BeginMFAEnrollment` stores an AES-256-GCM encrypted pending secret (`MFAPendingCiphertext`) without activating MFA until `ConfirmMFAEnrollment` verifies a valid TOTP code.
   - `AuthenticatePassword` returns `StageMFARequired` with a nil `Principal` and a short-lived single-use `MFAPendingTicket` so pre-MFA state never grants authenticated access.
   - `VerifyMFALogin` enforces monotonic TOTP step tracking (`CompareAndSetMFAStep`) to prevent replay within the same 30-second window, or atomically consumes one of 8 single-use recovery codes, yielding an `AssuranceAAL2` `Principal`.
   - `StepUpWithPassword` / `StepUpWithMFA` and `RequireStepUpMiddleware` protect sensitive operations (`DisableMFA`, `ReplaceMFA`).
5. **Scoped Opaque API Keys & Split Selector/Validator Remember-Me Tokens**:
   - `IssueAPIKey`, `VerifyAPIKey`, `RotateAPIKey`, `RevokeAPIKey` (`rgo_live_<id>_<secret>` with SHA-256 hashed secrets and scope enforcement).
   - `IssueRememberToken` and `AuthenticateRememberToken` (`rgo_rm_<selector>.<validator>`) with atomic validator rotation on every use and automatic theft detection (`ErrRememberTokenTheft` purging all persistent sessions for the victim account if a stale validator is replayed).
6. **Dual-Bucket Anti-Lockout Login Throttler**:
   - Keyed independently by `(ClientIP, Account)` and by `ClientIP` so an attacker from IP A cannot lock out a legitimate user logging in from IP B.
7. **Browser `SessionBridge`, Open-Redirect Guard & OAuth2/OIDC Relying Party**:
   - `SessionBridge` interface with built-in standalone `SignedCookieSessionBridge` (automatic session ID regeneration on login/elevation) and `mvc.MVCSessionBridge` (`rawgo-session` integration).
   - `ValidateReturnURL` blocks open redirects (`//evil.com`, `\`, `javascript:`, unapproved external hosts).
   - `BeginOIDCFlow` and `CompleteOIDCFlow` with PKCE (`S256`), single-use `state`, `nonce`, `HS256`/`RS256` ID token verification, and safe verified-email linking (`AllowVerifiedEmailAutoLink`).
8. **Authorization `Gate`**:
   - Role-to-permission grants (including wildcard `*` and prefix `logs.*`), resource ownership policies (`PolicyFunc`), API-key scope intersection, and strict multi-tenant boundary checks (`ErrTenantMismatch`).
9. **FIDO2 / WebAuthn Level 3 Passkeys & Multi-Provider OAuth 2.0 + PKCE SSO (`v0.3.0`)**:
   - Bounded RFC 8949 CBOR & COSE (`ES256`, `EdDSA`, `RS256`) registration/assertion verification (`BeginPasskeyRegistration`, `FinishPasskeyRegistration`, `BeginPasskeyLogin`, `FinishPasskeyLogin`) with monotonic `signCount` clone detection, server-persisted UV policy, Signal API `accepted_credential_ids` / HTTP `404` `unknown_credential_id` responses, and `KnownAuthenticatorName` UX labels.
   - Multi-provider OAuth 2.0 + PKCE `S256` SSO & authenticated account linking (`GitHubOAuth2Preset`, `GoogleOAuth2Preset`, `GitLabOAuth2Preset`, `MicrosoftEntraOAuth2Preset`, `BeginOAuth2Flow`, `CompleteOAuth2Flow`, `UnlinkOAuthIdentity`) with `ErrCannotRemoveLastAuthFactor` lockout protection.
10. **FAPI 2.0 / Modern OAuth 2.0 Security Extensions (`v0.4.0`)**:
   - **RFC 9449 DPoP (`Demonstrating Proof-of-Possession`)**: RFC 7638 canonical JWK SHA-256 thumbprints (`ComputeJWKThumbprintSHA256`, rejecting embedded private/symmetric key fields), asymmetric `dpop+jwt` proof verification (`VerifyDPoPProof` over `ES256` P-256 IEEE P1363/ASN.1 and `RS256`), bounded `jti` replay cache, normalized `htu`/`htm`/`ath`/`iat` checks, stateless HMAC `DPoP-Nonce` challenge/rotation (`RequireDPoPNonce`, `NextDPoPNonce`), `cnf.jkt` sender-constrained access & refresh tokens, `DPoPResourceMiddleware` (`Authorization: DPoP <token>` with strict `Bearer` downgrade rejection), and companion zero-dependency browser WebCrypto `DPoPClient` (`@rawgo/frontend/auth`).
   - **RFC 9126 Pushed Authorization Requests (`PAR`, `POST /oauth/par`)**: Short-lived single-use `urn:ietf:params:oauth:request_uri:<random>` tickets (`PushAuthorizationRequest`, `PARHandler`, `OAuthClientConfig.RequirePAR`) with `client_id`, `S256` PKCE, and `dpop_jkt` binding.
   - **RFC 8628 Device Authorization Grant (`POST /oauth/device_authorization` + `GrantTypeDeviceCode`)**: Unambiguous consonant `user_code` (`XXXX-XXXX` over `BCDFGHJKLMNPQRSTVWXZ`), `StartDeviceAuthorization`, `ApproveDeviceAuthorization`, `DenyDeviceAuthorization`, and RFC 8628 §3.5 polling state machine (`authorization_pending`, `slow_down` with dynamic `+5s` interval escalation, `access_denied`, `expired_token`).
   - **RFC 7591 Dynamic Client Registration (`POST /oauth/register`)**: Opt-in `EnableDynamicClientRegistration` with optional constant-time `InitialRegistrationToken` Bearer guard, RFC 9700 redirect URI validation, public (`none` + mandatory S256 PKCE) and confidential (`client_secret_basic`, `client_secret_post`, `tls_client_auth`, `self_signed_tls_client_auth`, `private_key_jwt`) registration.
11. **RFC 8705 Mutual-TLS (`mTLS`) & OpenID Connect CIBA Core 1.0 (`v0.5.0`)**:
   - **RFC 8705 OAuth 2.0 Mutual-TLS Client Authentication & Certificate-Bound Tokens**: `ComputeCertThumbprintSHA256` (`x5t#S256`), secure-by-default `ExtractClientCertificate` (`r.TLS.PeerCertificates[0]`, with opt-in RFC 9440 `:base64-der:` / URL-escaped PEM reverse-proxy header support only when `MTLSExtractOptions.TrustClientCertHeader == true`), PKI `tls_client_auth` (enforcing the RFC 8705 §2.1.2 single-identifier registration invariant across Subject DN / SAN DNS / SAN URI / SAN IP / SAN Email + optional `TrustedClientCAs` chain validation), `self_signed_tls_client_auth` (thumbprint / PEM / JWK `x5c[0]` leaf pinning), `cnf["x5t#S256"]` binding on access, ID, and refresh tokens (supporting dual `jkt` + `x5t#S256` confirmation), and `MTLSResourceMiddleware` / `VerifyMTLSRequest` (`MethodMTLS`).
   - **OpenID Connect CIBA Core 1.0 (`Client-Initiated Backchannel Authentication`)**: `POST /oauth/bc-authorize` (`BackchannelAuthorizeHandler`, `StartBackchannelAuth`) requiring confidential client auth and `GrantTypeCIBA` (`urn:openid:params:oauth:grant-type:ciba`), single-hint resolution (`login_hint`, `id_token_hint`, `login_hint_token` via `IssueLoginHintToken`), `binding_message` / `user_code` / `requested_expiry` / `client_notification_token` validation, consumption-device approval/denial (`ApproveBackchannelAuth`, `DenyBackchannelAuth`, `POST /oauth/ciba/verify`), and full `poll` (`authorization_pending`, `slow_down` `+5s`, `access_denied`, `expired_token`, single-use `auth_req_id` redemption), `ping` (Bearer callback notification + `/oauth/token` redemption), and `push` (direct token/denial callback push + `/oauth/token` `unauthorized_client` rejection) delivery modes.
12. **RFC 9101 JWT-Secured Authorization Requests (`JAR`) & RFC 9396 Rich Authorization Requests (`RAR`) (`v0.6.0`)**:
   - **RFC 9101 JWT-Secured Authorization Requests (`JAR`)**: Asymmetric client-JWKS verification (`VerifyAuthorizationRequestObject`, `AuthorizationRequestClaims`) over `ES256`, `RS256`, and `EdDSA` (`OKP`/`Ed25519`) accepting `typ: "oauth-authz-req+jwt"` or `"JWT"` while strictly rejecting `alg: "none"`, symmetric `HS256` algorithm confusion, missing/mismatched `iss != client_id`, wrong `aud != server.Issuer`, expired `exp`, excessive lifetime (`exp - iat > 3600s`), stale `iat`, future `nbf`, replayed `jti`, nested `request`/`request_uri` claims (RFC 9101 §5), outer `client_id` mismatch, and unregistered `redirect_uri`. Supported across `POST /oauth/par`, `GET|POST /oauth/authorize`, and Signed CIBA `POST /oauth/bc-authorize`, with server-wide and per-client FAPI 2.0 `RequireSignedRequestObject`, per-client `RequestObjectSigningAlg` pinning, and `DisableRequestObject`.
   - **RFC 9396 Rich Authorization Requests (`RAR`, `authorization_details`)**: Structured fine-grained authorization objects (`AuthorizationDetail`, `ParseAuthorizationDetailsJSON`, `ValidateAuthorizationDetail`) preserving standard fields (`type`, `locations`, `actions`, `datatypes`, `identifier`, `privileges`) alongside lossless custom top-level domain `Fields` (including exact 64-bit integer precision) with strict 16 KiB / 32-item / depth-8 / 128-key bounds, duplicate-key rejection, and `__proto__`/`constructor`/`prototype` key rejection. Enforces server `AuthorizationDetailsTypesSupported`, per-client `AuthorizationDetailsTypes`, custom `AuthorizationDetailValidator`, and privilege-escalation-proof subset narrowing (`NarrowAuthorizationDetails`, `ValidateAndNarrowAuthorizationDetails`) across `/oauth/authorize` consent and `/oauth/token` (`authorization_code`, `refresh_token`, `device_code`, and `ciba` grants). Embeds `authorization_details` in `at+jwt` access tokens, token responses, and `/oauth/introspect`, and enforces resource-server access via `HasAuthorizationDetail`, `RequireAuthorizationDetailMiddleware`, and `AuthorizationDetailFromContext` (including co-binding with RFC 9449 DPoP `cnf.jkt` and RFC 8705 mTLS `cnf["x5t#S256"]`).
13. **RFC 9101 JWE-Encrypted JAR (`JWS-in-JWE`), RFC 9901 SD-JWT (`dc+sd-jwt`) + OpenID4VCI, & WebAuthn Level 3 `prf` + Conditional UI (`v0.7.0`)**:
   - **RFC 9101 JWE-Encrypted Request Objects (`JWS-in-JWE`, RFC 7516 / RFC 7518)**: Pure-Go Compact JWE (`protected.encryptedKey.iv.ciphertext.tag`) encryption & decryption (`EncryptJARRequestObject`, `DecryptJARRequestObject`, `JWEKeyMaterial`, `ParseJWEPublicKeyFromJWK`) supporting `"RSA-OAEP-256"`, `"ECDH-ES"` (`P-256` & `X25519` + NIST SP 800-56A Concat KDF), and `"ECDH-ES+A256KW"` (Concat KDF + RFC 3394 AES-256 Key Wrap/Unwrap) with `"A256GCM"` content encryption. Enforces `<= 64 KiB` bounds, rejects `"alg": "none"` and unconfigured `"alg": "dir"`, validates curve points via `crypto/ecdh`, requires `cty` `"JWT"` or `"oauth-authz-req+jwt"` + signed 3-part inner JWS (preventing unsigned payload encryption bypasses), publishes `use: "enc"` JWKs in `GET /.well-known/jwks.json`, advertises `request_object_encryption_alg_values_supported` and `request_object_encryption_enc_values_supported` in OIDC discovery, and enforces `OAuth2ServerConfig.RequireEncryptedRequestObject` across `/oauth/authorize`, `/oauth/par`, and `/oauth/bc-authorize`.
   - **RFC 9901 Selective-Disclosure JWT (`SD-JWT`, `dc+sd-jwt`) & OpenID4VCI Credential Issuance**: Salted selective disclosures (`IssueSDJWT`, `SelectSDJWTDisclosures`, `CreateSDJWTPresentation`, `VerifySDJWTPresentation`) with 128-bit CSPRNG salts, sorted `_sd` SHA-256 digests, `SDJWTArrayElement` selective array disclosures (`{"...": digest}`), configurable `DecoyCount`, `ES256`/`RS256`/`EdDSA` issuer signatures, and `kb+jwt` holder key-binding verification (`cnf.jwk`, `sd_hash`, `aud`, `nonce`, `iat`). Integrated into `OAuth2Server` via `GET /.well-known/openid-credential-issuer`, `POST /oauth/nonce` (single-use `c_nonce`), and `POST /oauth/credential` (`Bearer` or `DPoP` access token + optional `openid_credential` RAR + `openid4vci-proof+jwt` proof verification + `CredentialClaimsResolver`).
   - **WebAuthn Level 3 `prf` Extension & Passkey Conditional UI**: `AuthenticationExtensionsClientInputsJSON` (`extensions.prf.eval` & `evalByCredential`), `EnablePRF`/`PRFEvalFirst`/`PRFEvalSecond`, `ConditionalMediation` (`BeginConditionalPasskeyLogin`, omitting `allowCredentials` and setting `mediation: "conditional"`), `FinishPasskeyRegistrationWithExtensions` / `FinishPasskeyLoginWithExtensions` surfacing `WebAuthnPRFResult` (`Enabled`, `First`, `Second` with automatic log redaction), `ComputeWebAuthnPRFSalt` (`SHA-256("WebAuthn PRF\x00" || domainInput)`), and `DeriveWebAuthnPRFKey` (RFC 5869 `crypto/hkdf` SHA-256).
14. **OpenID4VP 1.0 & DCQL, RFC 9421 HTTP Message Signatures + RFC 9530 `Content-Digest`, & FIDO2 Hardware Attestation (`v0.8.0`)**:
   - **OpenID4VP 1.0 & Digital Credentials Query Language (`DCQL`)**: `DCQLQuery`, `DCQLCredentialQuery`, `DCQLClaimQuery`, `DCQLCredentialSet`, `ValidateDCQLQuery`, `EvaluateDCQLQuery`, and `MatchDCQLCredentials` matching `id`, `format` (`"dc+sd-jwt"` / `"vc+sd-jwt"`), `meta.vct_values`, nested object/index/wildcard `claims` paths + `values` filters, and combinational `credential_sets`. Stateful bounded-TTL `OAuth2Server` verifier ceremony (`CreateVPSession`, `GetVPRequestObject`, `SubmitVPResponse`, `GetVPResult`, `POST|GET /oauth/vp/request`, `POST /oauth/vp/response`, `GET /oauth/vp/result`) supporting `direct_post` and JWE-encrypted `direct_post.jwt` (`EncryptVPAuthorizationResponseJWE`, `DecryptVPAuthorizationResponseJWE`, `client_metadata.jwks`), signed `oauth-authz-req+jwt` / `vp-authz-req+jwt` Request Objects, single-use replay consumption, and strict `kb+jwt` `aud == client_id` + `nonce == request.nonce` verification.
   - **RFC 9421 HTTP Message Signatures & RFC 9530 `Content-Digest`**: `ComputeContentDigestSHA256`, `VerifyContentDigestSHA256` (preserving `r.Body` for downstream handlers), `BuildRFC9421SignatureBase` (`@method`, `@target-uri`, `@authority`, `@scheme`, `@request-target`, `@path`, `@query`, `@status`, and lowercased multi-value HTTP headers with CRLF injection rejection), `SignHTTPRequest`, `VerifyHTTPRequestSignature`, `HTTPSignatureNonceCache` replay defense, and `HTTPSignatureMiddleware` / `HTTPSignatureFromContext` across `"ed25519"`, `"ecdsa-p256-sha256"` (RFC 9421 §3.3.3 64-byte raw `r || s` WebCrypto-interoperable encoding), `"rsa-pss-sha512"` (salt length 64), `"rsa-v1_5-sha256"`, and `"hmac-sha256"`.
   - **FIDO2 / WebAuthn Hardware Attestation Verification**: Opt-in `WebAuthnConfig` policy (`AttestationConveyance`, `RequireAttestation`, `AllowedAttestationFormats`, `TrustedAttestationRoots`, `AllowedAAGUIDs`) and `VerifyWebAuthnAttestationObject` supporting `"none"`, `"packed"` (full/AttCA `x5c` X.509v3 non-CA + OID `1.3.6.1.4.1.45724.1.1.4` `id-fido-gen-ce-aaguid` OCTET STRING verification + `TrustedAttestationRoots` chain validation, and COSE self-attestation), and `"fido-u2f"` (`0x00 || rpIdHash || clientDataHash || credentialID || 0x04||X||Y`), populating `PasskeyCredential.AAGUID`, `AttestationFormat`, and `AttestationType`.
15. **ISO/IEC 18013-5 `mso_mdoc` Credentials & OpenID4VP DCQL, IETF OAuth Status List (`statuslist+jwt`), & RFC 9470 Step-Up Authentication (`v0.9.0`)**:
   - **ISO/IEC 18013-5 `mso_mdoc` (`org.iso.18013.5.1.mDL`) & OpenID4VP Integration**: Pure-Go RFC 8949 CBOR (`CBORTag` Tag `24` `0xd8 0x18 <bstr>`, Tag `0`, Tag `1004`) + RFC 9052 `COSE_Sign1` (`ES256` `-7` & `EdDSA` `-8`) `Document` and `DeviceResponse` issuance, selective disclosure, holder device signing, and verifier validation (`IssueMDOC`, `ParseMDOC`, `SelectMDOCDisclosures`, `ComputeMDOCSessionTranscript`, `CreateMDOCDevicePresentation`, `VerifyMDOCPresentation`). Enforces `MobileSecurityObject` `valueDigests` SHA-256 checks over every disclosed `Tag24(IssuerSignedItemBytes)` (preventing value tampering, forged `digestID`s, and namespace swaps), `validityInfo` (`validFrom <= now <= validUntil`), holder `DeviceAuthentication` `COSE_Sign1` bound to OpenID4VP `SessionTranscript` (`(clientID, nonce, jwkThumbprint, responseURI)`), and DCQL `format: "mso_mdoc"` (`meta.doctype_value`, 2-segment `[namespace, elementIdentifier]` claim paths) across `EvaluateDCQLQuery` and `POST /oauth/vp/response`.
   - **IETF OAuth Status List (`statuslist+jwt`, `draft-ietf-oauth-status-list`)**: 1-bit (`0=VALID, 1=INVALID`) and 2-bit (`0=VALID, 1=INVALID, 2=SUSPENDED`) compressed status bitstrings (`NewStatusList`, `Set`, `Get`, `EncodeCompressed`, `DecodeCompressedStatusList`) using `compress/zlib` + `base64.RawURLEncoding` with strict `io.LimitReader` decompression bounds (`MaxStatusListDecompressedBytes = 1 MiB`) against zip-bomb DoS. Signed `typ: "statuslist+jwt"` tokens (`IssueStatusListToken`, `VerifyStatusListToken`, `CheckCredentialStatusRef`) and `OAuth2Server` live status-list hosting (`RegisterStatusList`, `UpdateCredentialStatus`, `GET /oauth/statuslist/{id}` serving `application/statuslist+jwt` + `Cache-Control`) automatically enforce `ErrCredentialRevoked` and `ErrCredentialSuspended` during both SD-JWT and `mso_mdoc` verification.
   - **RFC 9470 OAuth 2.0 Step-Up Authentication Challenge Protocol**: Propagates `acr` (`ACRPhishingResistantHardware`, `ACRMultiFactor`, `ACRPassword`) and `auth_time` across `/oauth/par`, `/oauth/authorize`, JAR request objects, authorization codes, `at+jwt` access tokens, OIDC `id_token`s, refresh token rotation, and `/oauth/introspect` (`acr_values`, `max_age`, `unmet_authentication_requirements` rejection). Resource servers enforce step-up assurance via `StepUpAuthMiddleware` (`401 WWW-Authenticate: Bearer realm="...", error="insufficient_user_authentication", acr_values="...", max_age=...`), paired with Go `ParseWWWAuthenticateStepUp` and browser ESM `fetchWithStepUpAuth` (`@rawgo/frontend@1.8.0`).
16. **OpenID4VCI 1.0 Verifiable Credential Issuance, RFC 8693 OAuth 2.0 Token Exchange, & OpenID Shared Signals / CAEP 1.0 Continuous Access Evaluation (`v0.10.0`)**:
   - **OpenID for Verifiable Credential Issuance 1.0 (`OpenID4VCI`)**: `CreateCredentialOffer` (`openid-credential-offer://?credential_offer=...` supporting `urn:ietf:params:oauth:grant-type:pre-authorized_code` with constant-time `tx_code` PIN verification and `authorization_code` `issuer_state`), single-use `POST /oauth/vci/nonce` (`c_nonce`), `VerifyOpenID4VCIKeyProof` (`typ: "openid4vci-proof+jwt"` over `ES256` & `EdDSA`, `jwk` or `did:jwk` header binding, `invalid_proof` on replay/mismatch), `POST /oauth/vci/credential` & `POST /oauth/vci/batch_credential` issuing holder-bound `dc+sd-jwt` (`cnf.jwk`) and ISO/IEC 18013-5 `mso_mdoc` (`deviceKeyInfo` `COSE_Key`) credentials with optional `StatusListReference`, and deferred issuance (`202 Accepted` `transaction_id` + `POST /oauth/vci/deferred_credential`).
   - **RFC 8693 OAuth 2.0 Token Exchange (`urn:ietf:params:oauth:grant-type:token-exchange`)**: Standalone `ExchangeToken` and `/oauth/token` integration supporting microservice delegation (`actor_token` + nested RFC 8693 §4.1 `act` provenance chain `{"sub", "client_id", "act"}`) and policy-gated impersonation, `may_act` authorization enforcement (`invalid_target` / `access_denied` on unauthorized actors), live CAEP revocation verification on `subject_token`, and zero-privilege-escalation scope/audience downscoping.
   - **OpenID Shared Signals Framework (`SSF`) & CAEP 1.0 Continuous Access Evaluation (`secevent+jwt` RFC 8417)**: `IssueSecurityEventToken` & `VerifySecurityEventToken` (`typ: "secevent+jwt"`, `sub_id` `iss_sub` / `opaque` / `email` / `session_id`, omitting `exp` per RFC 8417 §2.2 and rejecting regular access/ID tokens), `CAEPStreamHub` (`POST|GET /oauth/ssf/streams`, `PublishCAEPEvent`, RFC 8935 Push `application/secevent+jwt` -> `202 Accepted`, RFC 8936 Poll `POST /oauth/ssf/poll` with `ack`, `maxEvents`, `returnImmediately`), and `CAEPStateCache` + `CAEPMiddleware` enforcing sub-second `401 invalid_token` (`caep_session_revoked`) on `session-revoked` / `credential-change` / non-compliant `device-compliance-change` SETs and `401 insufficient_user_authentication` RFC 9470 step-up challenges on `assurance-level-change` downgrades—paired with zero-dependency browser ESM (`@rawgo/frontend@1.9.0`).
17. **RFC 9635 Grant Negotiation and Authorization Protocol (`GNAP`) & NIST FIPS 203 Post-Quantum Hybrid Key Encapsulation (`X25519MLKEM768`) (`v0.11.0`)**:
   - **RFC 9635 GNAP Authorization Server & Resource Enforcement**: `GNAPServer` (`POST /gnap/tx`, `POST /gnap/continue/{id}`, `POST /gnap/token/rotate`, `POST /gnap/token/revoke`, `POST /gnap/introspect`), fine-grained `AccessRight` negotiation (`type`, `actions`, `locations`, `datatypes`, `identifier`, `privileges`), asymmetric client instance key proofing (`httpsig` RFC 9421 `ecdsa-p256-sha256` / `ed25519` and `jwsd` `Detached-JWS` over `ES256` & `EdDSA` with `ath`, body SHA-256, timestamp freshness, and replay nonce cache), interactive `interact` start (`redirect` + `user_code`) & RFC 9635 §4.2.3 `interact_ref` hash verification (`ComputeGNAPInteractHash`, `VerifyGNAPInteractHash`), single-use rotated `continue` access tokens (replaying a consumed continuation token immediately revokes the entire grant and all issued access tokens!), key-bound access token rotation & revocation, and `GNAPResourceMiddleware` / `VerifyGNAPBoundResourceRequest`.
   - **NIST FIPS 203 Post-Quantum Hybrid Key Encapsulation (`X25519MLKEM768`) Envelopes & Confidential Tokens**: Pure Go 1.27 stdlib `crypto/mlkem` (`ML-KEM-768`) + `crypto/ecdh` (`X25519`) + `crypto/hkdf` (`SHA-256` over `ss_mlkem || ss_x25519 || ek_x25519 || pk_x25519 || sha256(ek_mlkem)`, domain-separated by `"RawGo-X25519MLKEM768-AES256GCM-v1"`) + `AES-256-GCM` (`GenerateX25519MLKEM768KeyPair`, `SealHybridPQEnvelope`, `OpenHybridPQEnvelope`, `IssuePQHybridConfidentialToken`, `VerifyPQHybridConfidentialToken`), paired with zero-dependency browser WebCrypto ESM (`@rawgo/frontend@1.10.0`, `frontend/auth/gnap_pqhybrid.js`).
18. **RFC 7643 / RFC 7644 `SCIM 2.0` Enterprise Provisioning Server & OpenID `SSF` / `RISC` Transmitter/Receiver (`v0.12.0`)**:
   - **RFC 7643 / RFC 7644 `SCIM 2.0` Enterprise Directory Server (`SCIMServer`, `scim2_and_ssf_risc.go`)**: Full `net/http` `application/scim+json` handler mounting `/scim/v2/ServiceProviderConfig`, `/scim/v2/Schemas`, `/scim/v2/ResourceTypes`, `/scim/v2/Users` (`GET` list/filter/sort/paginate `startIndex`/`count`, `POST` `201`, `GET /{id}`, `PUT /{id}`, `PATCH /{id}`, `DELETE /{id}` `204`), `/scim/v2/Groups`, and `/scim/v2/Bulk` (`BulkRequest` with `bulkId:` cross-references across paths & nested JSON payloads and `failOnErrors` halting). Includes a recursive-descent RFC 7644 §3.4.2.2 Filter AST parser & evaluator (`ParseSCIMFilter`, `EvaluateSCIMFilter`: `eq`, `ne`, `co`, `sw`, `ew`, `pr`, `gt`, `ge`, `lt`, `le`, `and`/`or`/`not`, parenthesized grouping, case-insensitive paths, Enterprise User URN extensions, and element-scoped `valuePath` filters like `emails[type eq "work" and value ew "@rawgo.dev"]`), atomic `PatchOp` (`ApplySCIMPatchOp`), and SHA-256 weak `ETag` (`W/"..."`) + `If-Match` `412 Precondition Failed` optimistic concurrency control.
   - **OpenID Shared Signals Framework (`SSF`) & `RISC` Transmitter/Receiver (`SSFStreamServer`, `scim2_and_ssf_risc.go`)**: Signs and verifies RFC 8417 Security Event Tokens (`typ: "secevent+jwt"`, `email`/`iss_sub`/`opaque`/`scim` URI `sub_id`s, explicitly rejecting `exp` confusion so SETs cannot be replayed as OAuth access tokens) across CAEP & RISC event URIs (`session-revoked`, `token-claims-change`, `credential-change`, `account-disabled`, `account-purged`, `credential-compromise`) over both RFC 8935 Push Delivery (`POST /ssf/events` -> `202 Accepted` or `400` `SSFDeliveryErr`) and RFC 8936 Poll Delivery (`POST /ssf/poll` with deterministic `ack`, `setErrs`, `maxEvents`, `returnImmediately`). Automatically emits signed `account-disabled` + `session-revoked` (and `account-purged` on delete) SETs when a SCIM User is patched `active: false` or deleted, paired with `@rawgo/frontend@1.11.0` (`frontend/auth/scim_ssf.js`).

---

## Standalone Quick Start

```go
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auth"
)

func main() {
	ctx := context.Background()

	authn, err := auth.NewAuthenticator(auth.Config{
		Store:         auth.NewMemoryStore(),
		Hasher:        auth.DefaultPasswordHasher(),
		EncryptionKey: []byte("32-byte-server-master-secret-key"),
	})
	if err != nil {
		panic(err)
	}

	// 1. Register an account
	reg, err := authn.Register(ctx, auth.RegisterInput{
		TenantID:   "acme",
		Email:      "alice@acme.example",
		Password:   "CorrectHorseBatteryStaple!99",
		Roles:      []string{"admin"},
		AutoVerify: true,
	})
	if err != nil {
		panic(err)
	}

	// 2. Authenticate with password
	loginRes, err := authn.AuthenticatePassword(ctx, auth.LoginInput{
		TenantID:   "acme",
		Identifier: "alice@acme.example",
		Password:   "CorrectHorseBatteryStaple!99",
		ClientIP:   "192.0.2.10",
	})
	if err != nil {
		panic(err)
	}
	fmt.Printf("Authenticated: %s (Assurance: %s)\n", loginRes.Principal.Email, loginRes.Principal.Assurance)

	// 3. Issue and verify a scoped API key
	key, err := authn.IssueAPIKey(ctx, reg.Account.ID, "ci-runner", []string{"Builds:read"}, 24*time.Hour)
	if err != nil {
		panic(err)
	}
	p, _, err := authn.VerifyAPIKey(ctx, key.RawKey, "Builds:read")
	if err != nil {
		panic(err)
	}
	fmt.Printf("API Key verified for account %s\n", p.AccountID)
}
```

---

## RFC 9700 / FAPI 2.0 OAuth2 & OpenID Connect 1.0 Authorization Server (`OAuth2Server`)

`primitives/auth` includes a standalone, zero-dependency OAuth 2.0 (RFC 6749 + RFC 9700 Security Best Current Practice + FAPI 2.0 extensions + RFC 8693 Token Exchange + RFC 9470 Step-Up Authentication), OpenID Connect 1.0, OpenID Shared Signals & CAEP 1.0 (`secevent+jwt`), OpenID4VCI 1.0, IETF OAuth Status List (`statuslist+jwt`), and OpenID4VP 1.0 (`dc+sd-jwt`, `vc+sd-jwt`, & ISO/IEC 18013-5 `mso_mdoc`) Authorization, Credential & Verifier Server (`NewOAuth2Server`, `OAuth2ServerConfig`, `v0.10.0`) built exclusively on Go's `crypto/*` and `compress/zlib` standard library (`HS256`, `RS256`, `ES256`, `EdDSA`, `RSA-OAEP-256`, `ECDH-ES`, `ECDH-ES+A256KW`, `A256GCM`):

- **Authorization Code + Mandatory PKCE (`S256`, RFC 7636)**: `plain` and missing code challenges are rejected per RFC 9700; redirect URIs require exact registered matching (no wildcard or prefix matching); `response_type=token` implicit grants are disabled.
- **RFC 9101 JWT-Secured Authorization Requests (`JAR`, Signed JWS & Nested `JWS-in-JWE`)**:
  - `VerifyAuthorizationRequestObject` decrypts 5-part Compact JWE request objects (`RSA-OAEP-256`, `ECDH-ES`, `ECDH-ES+A256KW` over `P-256`/`X25519` + `A256GCM`, requiring `cty: "JWT"` or `"oauth-authz-req+jwt"`) via `RequestObjectEncryptionKeys` and verifies the inner 3-part JWS (`typ: "oauth-authz-req+jwt"` or `"JWT"`) against registered `ClientJWKS` (`ES256`, `RS256`, `EdDSA`), enforcing `iss == client_id`, `aud` matching `Issuer`, `exp`/`iat`/`nbf` freshness (`exp - iat <= 3600s`), single-use `jti` replay protection, outer `client_id` match, and RFC 9101 §5 prohibition of nested `request`/`request_uri` claims while rejecting `alg: "none"` and symmetric `HS256` algorithm confusion (`ErrInvalidRequestObject`, `ErrInvalidJWE`).
  - Supported across `POST /oauth/par`, `GET|POST /oauth/authorize`, and Signed CIBA `POST /oauth/bc-authorize`, with server-wide (`RequireSignedRequestObject`, `RequireEncryptedRequestObject`) and per-client (`OAuthClientConfig.RequireSignedRequestObject`, `RequestObjectSigningAlg`) FAPI 2.0 enforcement (`DisableRequestObject` returns `ErrRequestNotSupported`). External remote `request_uri` HTTP dereferencing remains intentionally disabled (only server-issued PAR `urn:ietf:params:oauth:request_uri:...` URIs are accepted; external URIs fail with `ErrInvalidRequestURI` to prevent SSRF).
- **RFC 9396 Rich Authorization Requests (`RAR`, `authorization_details`)**:
  - `ParseAuthorizationDetailsJSON` and `ValidateAuthorizationDetail` parse and validate structured `AuthorizationDetail` arrays (16 KiB max payload, 32 max items, depth 8, 128 max keys/object, duplicate-key rejection, `__proto__`/`constructor`/`prototype` key rejection), preserving custom top-level domain `Fields` losslessly alongside standard `type`, `locations`, `actions`, `datatypes`, `identifier`, and `privileges` fields (`ErrInvalidAuthorizationDetails`).
  - `NarrowAuthorizationDetails` and `ValidateAndNarrowAuthorizationDetails` enforce strict subset narrowing (rejecting any privilege escalation across `type`, `actions`, `locations`, `datatypes`, `privileges`, `identifier`, or custom `Fields`) at `/oauth/authorize` consent and `/oauth/token` (`authorization_code`, `refresh_token`, `device_code`, and `ciba` grants).
  - Resource enforcement via `HasAuthorizationDetail`, `RequireAuthorizationDetailMiddleware` (`401` on missing/invalid/sender-mismatched token, `403 insufficient_scope` on missing type/action/location, `200` + `AuthorizationDetailFromContext` on match), `at+jwt` `authorization_details` claims, and `/oauth/introspect` `authorization_details` responses, co-bound seamlessly with RFC 9449 DPoP (`cnf.jkt`) and RFC 8705 mTLS (`cnf["x5t#S256"]`).
- **RFC 9449 DPoP Sender-Constrained Tokens**:
  - `ComputeJWKThumbprintSHA256` computes RFC 7638 canonical JSON SHA-256 thumbprints (`EC`, `RSA`, and `OKP`/`Ed25519`) while rejecting any JWK containing private or symmetric members (`d`, `p`, `q`, `dp`, `dq`, `qi`, `oth`, `k`).
  - `VerifyDPoPProof` validates compact `dpop+jwt` headers/signatures (`ES256` IEEE P1363/ASN.1, `RS256`, & `EdDSA`), `htm`, normalized query/fragment-stripped `htu`, `iat` skew, bounded `jti` replay cache, `ath` access-token hash, and server-issued HMAC `DPoP-Nonce` (`ErrDPoPNonceRequired`).
  - Sender-constrained tokens bind `cnf: {"jkt": "<thumbprint>"}` on `access_token` (`token_type: "DPoP"`) and bind `refresh_token` rotation to the same `jkt`. `OAuth2Server.DPoPResourceMiddleware` and `SanctumGuardMiddleware` strictly reject `Authorization: Bearer` downgrade attempts on `cnf.jkt` tokens (`401 invalid_token`).
- **RFC 9126 Pushed Authorization Requests (`PAR`)**: `POST /oauth/par` (`PushAuthorizationRequest`, `PARHandler`) authenticates clients, validates inline or JAR-signed PKCE `S256`, `redirect_uri`, `response_type=code`, optional `authorization_details`, and optional `DPoP` / `dpop_jkt`, and issues short-lived single-use `urn:ietf:params:oauth:request_uri:...` tickets (`201 Created`, default TTL `60s`), with per-client `RequirePAR` enforcement at `/oauth/authorize`.
- **RFC 8628 Device Authorization Grant**: `POST /oauth/device_authorization` (`StartDeviceAuthorization`) issues high-entropy `device_code` and human-readable `XXXX-XXXX` consonant `user_code` (`BCDFGHJKLMNPQRSTVWXZ`), paired with `ApproveDeviceAuthorization` / `DenyDeviceAuthorization` and `/oauth/token` (`GrantTypeDeviceCode`) enforcing `authorization_pending`, `slow_down` (`+5s` dynamic polling interval increment), `access_denied`, and `expired_token`.
- **RFC 7591 Dynamic Client Registration (`DCR`)**: Opt-in `POST /oauth/register` (`EnableDynamicClientRegistration`, optional `InitialRegistrationToken` Bearer token) validating `ValidateOAuthRedirectURI`, grant types, and `token_endpoint_auth_method` (`none` or confidential `client_secret_basic` / `client_secret_post` storing only `HashClientSecretSHA256`).
- **RFC 8705 Mutual-TLS (`mTLS`) Client Auth & Certificate-Bound Tokens**:
  - `tls_client_auth` (CA-validated client certificates matching a single registered Subject DN or SAN DNS/URI/IP/Email attribute per RFC 8705 §2.1.2) and `self_signed_tls_client_auth` (pinned leaf SHA-256 thumbprint, PEM, or JWK `x5c[0]`), plus `private_key_jwt` (`ES256`/`RS256`/`EdDSA`), across `/oauth/token`, `/oauth/par`, `/oauth/revoke`, `/oauth/introspect`, `/oauth/device_authorization`, and `/oauth/bc-authorize`.
  - Certificate-bound tokens embed `cnf: {"x5t#S256": "<sha256-thumbprint>"}` (standalone or combined with `jkt`), bind refresh token rotation to the same client certificate thumbprint, and enforce proof-of-possession in `MTLSResourceMiddleware`, `VerifyMTLSRequest`, `RequireAuthorizationDetailMiddleware`, `UserInfoHandler`, and `SanctumGuardMiddleware`.
- **OpenID Connect CIBA Core 1.0**:
  - `POST /oauth/bc-authorize` (`StartBackchannelAuth`, accepting plain parameters or RFC 9101 signed `request` JWTs + RFC 9396 `authorization_details`) and `POST /oauth/ciba/verify` (`ApproveBackchannelAuth`, `DenyBackchannelAuth`) supporting `poll`, `ping`, and `push` delivery modes, issuing ID tokens with `auth_req_id` (`urn:openid:params:jwt:claim:auth_req_id`), `at_hash`, and `rt_hash`.
- **Refresh Token Rotation & Replay Family Revocation**: Every refresh-token redemption rotates the token within a tracked token family; replaying an already-rotated refresh token or consumed authorization code immediately revokes the entire grant family (`ErrRefreshTokenReplay`, `ErrAuthorizationCodeReplay`).
- **Cryptographically Distinct Token Types**:
  - **OIDC `id_token`**: `typ: "JWT"`, carrying `iss`, `sub`, `aud` (client ID), `iat`, `exp`, `at_hash`, optional `rt_hash` / `auth_req_id` / `cnf`, `nonce`, and profile/email claims when `openid` scope is authorized.
  - **RFC 9068 `access_token`**: `typ: "at+jwt"`, carrying `iss`, `sub`, `aud` (resource audience), `client_id`, `scope`, `jti`, optional `authorization_details` (RFC 9396) and `cnf` (`jkt` and/or `x5t#S256`), `iat`, and `exp`—preventing cross-token confusion between identity assertions and resource tokens.
- **Standard Endpoints (`OAuth2Server.Handler()`)**:
  - `GET /.well-known/openid-configuration` & `GET /.well-known/oauth-authorization-server` (advertising `jwks_uri`, `request_parameter_supported`, `request_uri_parameter_supported`, `require_signed_request_object`, `require_encrypted_request_object`, `request_object_signing_alg_values_supported`, `request_object_encryption_alg_values_supported`, `request_object_encryption_enc_values_supported`, `authorization_details_types_supported`, `tls_client_certificate_bound_access_tokens`, `dpop_signing_alg_values_supported`, `pushed_authorization_request_endpoint`, `device_authorization_endpoint`, `backchannel_authentication_endpoint`, `backchannel_token_delivery_modes_supported`, and conditional `registration_endpoint`)
  - `GET /.well-known/jwks.json` (server public encryption JWKs `use: "enc"` + OpenID4VCI credential signing JWK `use: "sig"`)
  - `GET /.well-known/openid-credential-issuer`, `POST /oauth/vci/nonce` (`POST /oauth/nonce`), `POST /oauth/vci/credential` (`POST /oauth/credential`), `POST /oauth/vci/batch_credential`, & `POST /oauth/vci/deferred_credential` (OpenID4VCI 1.0 `dc+sd-jwt` & `mso_mdoc` Verifiable Credential single, batch, and deferred issuance)
  - `POST /oauth/ssf/streams`, `GET /oauth/ssf/streams`, `POST /oauth/ssf/poll`, & `POST /oauth/ssf/push` (OpenID Shared Signals Framework & CAEP 1.0 RFC 8417 `secevent+jwt` stream management, RFC 8936 poll delivery, and RFC 8935 push delivery)
  - `POST /oauth/vp/request`, `GET /oauth/vp/request`, `POST /oauth/vp/response`, & `GET /oauth/vp/result` (OpenID4VP 1.0 `direct_post` & `direct_post.jwt` + DCQL Verifiable Presentation verification across `dc+sd-jwt`, `vc+sd-jwt`, and ISO/IEC 18013-5 `mso_mdoc`)
  - `GET /oauth/statuslist/{id}` (IETF OAuth Status List `application/statuslist+jwt` compressed revocation/suspension bitstring endpoint with `Cache-Control`)
  - `POST /oauth/par` (RFC 9126 Pushed Authorization Requests, with optional RFC 9101 JWS/JWE `request`, RFC 9396 `authorization_details`, and RFC 9470 `acr_values` / `max_age`)
  - `GET /oauth/authorize` & `POST /oauth/authorize` (caller-authenticated consent, direct PKCE, inline signed/encrypted `request`, or single-use PAR `request_uri`, plus RAR consent narrowing and RFC 9470 `acr_values` / `max_age` enforcement)
  - `POST /oauth/device_authorization` & `POST /oauth/device/verify` (RFC 8628 Device Flow)
  - `POST /oauth/bc-authorize` & `POST /oauth/ciba/verify` (OpenID Connect CIBA Core 1.0, including Signed/Encrypted CIBA `request` & RAR)
  - `POST /oauth/register` (RFC 7591 Dynamic Client Registration when enabled)
  - `POST /oauth/token` (`authorization_code`, `refresh_token`, `client_credentials`, `urn:ietf:params:oauth:grant-type:device_code`, `urn:openid:params:oauth:grant-type:ciba`, `urn:ietf:params:oauth:grant-type:pre-authorized_code`, and `urn:ietf:params:oauth:grant-type:token-exchange`, with RFC 9396 `authorization_details` narrowing)
  - `POST /oauth/revoke` (RFC 7009) & `POST /oauth/introspect` (RFC 7662, including `authorization_details`, `cnf`, `acr`, `auth_time`, `act`, `may_act`, and live CAEP revocation status)
  - `GET /oauth/userinfo` (OIDC UserInfo enforcing `DPoP` `jkt` and/or `mTLS` `x5t#S256` proof-of-possession when bound)
- **Explicit Supported Profile (`v0.11.0`)**: RFC 9635 GNAP (`POST /gnap/tx`, `POST /gnap/continue/{id}`, `POST /gnap/token/rotate`, `POST /gnap/token/revoke`, `POST /gnap/introspect`, `httpsig` & `jwsd`, single-use continuation rotation & replay revocation), NIST FIPS 203 `X25519MLKEM768` Post-Quantum Hybrid Envelopes & Confidential Tokens, Authorization Code + PKCE `S256`, OpenID4VCI 1.0 (`pre-authorized_code` + `tx_code`, `openid4vci-proof+jwt`, single/batch/deferred `dc+sd-jwt` & `mso_mdoc` issuance), RFC 8693 OAuth 2.0 Token Exchange (`subject_token`, `actor_token`, nested `act` delegation chains, `may_act`, zero-privilege-escalation downscoping), OpenID Shared Signals & CAEP 1.0 Continuous Access Evaluation (RFC 8417 `secevent+jwt`, RFC 8935 Push, RFC 8936 Poll, `CAEPStateCache`, `CAEPMiddleware`), RFC 9470 OAuth 2.0 Step-Up Authentication Challenge Protocol (`acr_values`, `max_age`, `acr`, `auth_time`, `StepUpAuthMiddleware`), RFC 9101 JWT-Secured Authorization Requests (`JAR` JWS via `ClientJWKS` + Nested `JWS-in-JWE` via `RSA-OAEP-256`, `ECDH-ES`, and `ECDH-ES+A256KW` with `A256GCM`; external remote `request_uri` dereferencing intentionally excluded), RFC 9396 Rich Authorization Requests (`RAR` `authorization_details`), RFC 9901 Selective-Disclosure JWT (`SD-JWT` `dc+sd-jwt` + `kb+jwt`), ISO/IEC 18013-5 `mso_mdoc` (`org.iso.18013.5.1.mDL` over RFC 8949 CBOR Tag `24` & RFC 9052 `COSE_Sign1`), IETF OAuth Status List (`statuslist+jwt` 1-bit & 2-bit compressed bitstrings), OpenID4VP 1.0 (`direct_post`, `direct_post.jwt`, DCQL across `dc+sd-jwt`, `vc+sd-jwt`, and `mso_mdoc`), RFC 9421 HTTP Message Signatures & RFC 9530 `Content-Digest`, WebAuthn Level 3 `prf` Extension, Conditional UI, & `packed`/`fido-u2f` Hardware Attestation, RFC 9449 DPoP, RFC 8705 Mutual-TLS (`tls_client_auth`, `self_signed_tls_client_auth`, `x5t#S256` Certificate-Bound Tokens), OpenID Connect CIBA Core 1.0 (`poll`, `ping`, `push`), RFC 9126 PAR, RFC 8628 Device Authorization Grant, RFC 7591 Dynamic Client Registration, Refresh Token Rotation, Client Credentials, Revocation, Introspection, UserInfo, JWKS, and Discovery.

---

## MVC Composition (`github.com/ericsonweah/rawgo/mvc`)

Inside `github.com/ericsonweah/rawgo/mvc`, `app.Auth`, `app.AuthGate`, `app.AuthBridge` (`MVCSessionBridge` backed by `rawgo-session`), and `app.OAuth2Server` are pre-configured and wired into `app.Events`, `app.Metrics`, starter auth routes (`.Default()` overridable `/auth/*`), Sanctum stateful SPA cookie + CSRF / personal access token authentication, and permission-scoped `app.AdminResources`:

```go
app.Router.Use(app.AuthMiddleware(true, "/login"))

app.Router.Post("/login", func(w http.ResponseWriter, r *http.Request) {
	res, err := app.LoginWithPassword(w, r, auth.LoginInput{
		Identifier: r.FormValue("email"),
		Password:   r.FormValue("password"),
	})
	// Automatically regenerates rawgo-session ID and binds Principal on success
	_ = res
	_ = err
})
```

---

## Isolated Verification Commands

```bash
cd primitives/auth
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off go test -race ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -run=^$ -bench=. -benchmem ./...
```
