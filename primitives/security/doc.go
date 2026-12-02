// Package security provides zero-third-party-dependency cryptographic, HTTP,
// identity, and runtime boundary primitives for Go services.
//
// Capabilities include RFC 8018 PBKDF2-HMAC-SHA256 password hashing, HKDF-SHA256
// key derivation, AES-256-GCM keyrings, RFC 7519/7515/7517 JWT & JWKS signing and
// verification (HS256/384/512, EdDSA, ES256/384, RS256, PS256, and AEAD-sealed
// JWTs), RFC 6238 TOTP MFA, OAuth2 PKCE, BREACH-resistant CSRF protection, CORS
// and browser security headers, 32-shard fixed-window and token-bucket rate
// limiters, lock-free atomic RBAC/resource authorization gates, Aho-Corasick WAF
// payload scanning, behavioral sandbox guards, and zero-trust outbound egress
// firewalls.
package security
