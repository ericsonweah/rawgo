# `github.com/ericsonweah/rawgo/primitives/iam` — Enterprise IAM, SCIM 2.0, SAML 2.0, OpenID Federation 1.0 & OAuth 2.0 Client Attestation (`v0.2.0`)

`github.com/ericsonweah/rawgo/primitives/iam` is a 100% zero-third-party-dependency standalone Go primitive (`CGO_ENABLED=0`, Go standard library only) providing enterprise directory provisioning, multi-protocol federation, trust chain verification, and hardware/posture-bound client authentication:

- **OpenID Federation 1.0 (`v0.2.0`)**:
  - Compact JWS signing & verification (`EdDSA` via `crypto/ed25519` and `ES256` via `crypto/ecdsa` P-256) with RFC 7517 `FederationJWK` / `FederationJWKS` curve validation.
  - `EntityStatementClaims` (`typ: "entity-statement+jwt"`), `SignEntityStatement`, `ParseAndVerifyEntityStatement`, and multi-hop `VerifyTrustChain` enforcing self-signed leaf/anchor configurations, cryptographic subordinate key linkage, `iat`/`exp` freshness (`ErrFederationStatementExpired`), cycle detection (`ErrFederationCycleDetected`), `max_path_length` (`ErrFederationPathLengthExceeded`), `allowed_entity_types` (`ErrFederationEntityTypeDisallowed`), and RFC 5280-style DNS `naming_constraints` (`Permitted` / `Excluded` -> `ErrFederationNamingViolation`).
  - Normative 7-operator Metadata Policy engine (`CombineMetadataPolicies`, `ApplyMetadataPolicy`) implementing `value`, `add`, `default`, `one_of`, `subset_of`, `superset_of`, and `essential` (`*bool`) with deterministic superior-vs-subordinate conflict detection (`ErrMetadataPolicyConflict`) and leaf metadata compliance verification (`ErrMetadataPolicyViolation`).
  - Delegated `TrustMarkClaims` (`typ: "trust-mark+jwt"`, `IssueTrustMark`, `VerifyTrustMark` enforcing `trust_mark_issuers` on the Trust Anchor) and `net/http` `FederationAuthorityServer` serving `GET /.well-known/openid-federation`, `GET /federation/fetch`, `GET /federation/list`, `GET /federation/resolve`, and `GET /federation/trust_mark_status`.
- **IETF OAuth 2.0 Attestation-Based Client Authentication (`v0.2.0`)**:
  - `IssueClientAttestation` (`typ: "oauth-client-attestation+jwt"`, binding `sub = client_id`, `cnf.jwk` client instance public key, and attested posture claims) and `CreateClientAttestationPoP` (`typ: "oauth-client-attestation-pop+jwt"`).
  - `ClientAttestationVerifier` (`VerifyTokens`, `VerifyHeaders`, `Middleware`, `IssueChallenge`) enforcing trusted Attester JWKS verification, `cnf.jwk` proof-of-possession signature validation, audience (`aud`), bounded `iat` freshness, server-issued `challenge` nonces, and an O(1) bounded LRU/TTL `jti` anti-replay strike register (`ErrAttestationPoPReplay`).
- **RFC 7643 / RFC 7644 SCIM 2.0 Provisioning Protocol**:
  - Core `User` (`urn:ietf:params:scim:schemas:core:2.0:User`) and `Group` (`urn:ietf:params:scim:schemas:core:2.0:Group`) schemas with ETag optimistic concurrency (`W/"v1"`, `If-Match`, `412 Precondition Failed`).
  - Complete RFC 7644 SCIM 2.0 Filter AST Lexer, Parser & Evaluator (`eq`, `ne`, `co`, `sw`, `ew`, `pr`, `gt`, `ge`, `lt`, `le`, `and`, `or`, `not`, parentheses, and nested dot/value paths).
  - RFC 7644 `PATCH` JSON Path operations (`add`, `replace`, `remove` with value filter selectors such as `members[value eq "u-1"]`).
  - RFC 7644 `/Bulk` atomic/best-effort batch operations with `bulkId:` cross-reference resolution and `failOnErrors` threshold enforcement.
- **Enterprise SAML 2.0 IdP/SP Federation Engine**:
  - Canonical SAML 2.0 `AuthnRequest` and signed `Response` / `Assertion` builder, XML parser, XSW-hardened signature verifier (`HMAC-SHA256` & `Ed25519`), `Conditions` (`NotBefore` / `NotOnOrAfter` + clock-skew tolerance), `AudienceRestriction`, and `InResponseTo` replay guard.
- **Directory Sync Reconciliation & JIT Tenant Role Mapping**:
  - Declarative `RoleMappingRule`s mapping IdP groups and attributes (`groups`, `department`, `title`) to tenant roles and scopes, plus incremental directory snapshot diffing (`ReconcileDirectorySnapshot`).

## Verification

```bash
cd primitives/iam
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go vet ./...
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -count=1 ./...
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run=^$ -bench=. -benchmem -benchtime=100ms -count=3 ./...
```
