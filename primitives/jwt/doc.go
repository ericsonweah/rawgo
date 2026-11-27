// Package jwt provides a production-grade, 100% zero-third-party-dependency
// JSON Web Token (JWT), JSON Web Signature (JWS), and JSON Web Key (JWK/JWKS)
// primitive built exclusively on the Go standard library.
//
// Supported Standards Profile:
//   - RFC 7515: JSON Web Signature (JWS) Compact Serialization
//   - RFC 7517: JSON Web Key (JWK) & JWK Set (JWKS)
//   - RFC 7518: JSON Web Algorithms (JWA) — HS256, HS384, HS512, RS256, RS384,
//     RS512, PS256, PS384, PS512, ES256, ES384, ES512
//   - RFC 7519: JSON Web Token (JWT) Registered Claims & NumericDate
//   - RFC 7638: JSON Web Key (JWK) Thumbprint (SHA-256)
//   - RFC 7800: Proof-of-Possession Key Semantics for JWTs (cnf / jkt)
//   - RFC 8037 & RFC 9864: Edwards-Curve Digital Signature Algorithm (EdDSA and
//     fully-specified Ed25519)
//   - RFC 8725: JSON Web Token Best Current Practices (strict algorithm binding,
//     mandatory typ/purpose isolation, embedded key rejection, duplicate JSON
//     member rejection, critical header validation)
//   - RFC 9068: JSON Web Token (JWT) Profile for OAuth 2.0 Access Tokens
//
// Explicit Non-Goals & Unsupported Extensions:
//   - Unsecured JWS ("alg": "none") is unconditionally rejected during both
//     signing and verification.
//   - JWE (RFC 7516 JSON Web Encryption) and nested JWTs ("cty": "JWT") are
//     outside the scope of this JWS-based JWT module and are rejected with
//     deterministic errors; for authenticated payload encryption at the
//     application layer, callers may use encrypted claim envelopes or pair
//     with a dedicated AEAD primitive.
//   - JWS JSON Serialization (General/Flattened) and detached payloads are
//     explicitly out of scope; only JWS Compact Serialization is supported.
//   - Untrusted header-supplied key references ("jku", "jwk", "x5u", "x5c")
//     are rejected by default to prevent SSRF and key-injection attacks.
package jwt
