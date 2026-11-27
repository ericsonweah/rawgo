# `rawgo-jwt` Security Policy & Threat Model

## 1. Threat Model & Mitigations

| Threat / Vulnerability Class | Mitigation in `rawgo-jwt` |
|---|---|
| **Unsecured JWS (`"alg": "none"`)** | Unconditionally rejected in any ASCII case (`"none"`, `"None"`, `"NONE"`) before key lookup (`ErrNoneAlgorithmDisallowed`). |
| **Algorithm Confusion (RSA/ECDSA Public Key Used as HMAC Secret)** | Every `*jwt.Key` is bound to a specific `jwt.Algorithm`. `Key.validateForOperation` rejects any token whose header `alg` does not match `Key.Alg` (`ErrAlgorithmMismatch`), and `ValidationPolicy.AllowedAlgorithms` enforces an explicit allowlist prior to key resolution. |
| **Polymorphic `EdDSA` vs `Ed25519` Ambiguity (RFC 9864)** | Supports both `jwt.Ed25519` (RFC 9864 fully-specified) and `jwt.EdDSA` (RFC 8037). Cross-matching is disabled by default unless `ValidationPolicy.AllowEdDSAAlias` is explicitly set. |
| **Duplicate JSON Keys & Parser Differential Attacks** | `checkStrictJSONObject` scans both the JOSE header and payload before unmarshaling and rejects duplicate keys at every object depth (`ErrDuplicateJSONMember`), including Unicode-escaped duplicates such as `{"sub":"user","\u0073ub":"admin"}`. |
| **Non-Canonical Base64URL & Token Malleability** | `decodeStrictBase64URL` rejects `=` padding, whitespace, invalid lengths (`len % 4 == 1`), and non-zero trailing pad bits in 2-char and 3-char Base64URL quanta (`ErrNonCanonicalBase64URL`). |
| **Oversized Tokens & Deep JSON Nesting DoS** | `ParseLimits` enforces `MaxTokenBytes` (16 KiB), `MaxHeaderBytes` (4 KiB), `MaxPayloadBytes` (12 KiB), and `MaxJSONDepth` (16) before cryptographic verification or struct unmarshaling. |
| **Header-Injected Keys & SSRF (`jku`, `jwk`, `x5u`, `x5c`)** | Any token containing `jku`, `jwk`, `x5u`, or `x5c` in the JOSE header is rejected with `ErrEmbeddedKeyDisallowed`. |
| **Unhandled Critical Extensions (`crit`)** | Per RFC 7515 §4.1.11, `crit` must be non-empty, contain no standard header names or duplicates, appear in the header, and every entry must be explicitly listed in `ValidationPolicy.SupportedCriticalHeaders` (`ErrUnsupportedCriticalHeader`). |
| **Unknown-`kid` Remote JWKS Refresh Floods** | `RemoteJWKSSource` enforces `MinRefreshInterval` (default 30s), singleflight request coalescing, `https://` by default, no HTTP redirects by default, `RequestTimeout` (5s), and `MaxResponseBytes` (256 KiB). |
| **Access vs Refresh Token Confusion** | `Manager` stamps `"tu": "access"` (`PurposeAccess`) on access tokens and `"tu": "refresh"` (`PurposeRefresh`) on refresh tokens, enforcing `ExpectedPurpose` on verification. |
| **Refresh Token Replay** | `RefreshReuseDetector` tracks token families (`fid`) and single-use refresh JTIs; replaying a rotated refresh token revokes the entire token family (`ErrRefreshTokenReused`). |
| **Secret Material Leakage in Logs/Errors** | `Key.String()` and `Key.GoString()` always format symmetric secrets as `[REDACTED]`. `ValidationError` never includes secret bytes or raw token strings. |
| **Weak Cryptographic Keys** | Enforces RFC 7518 minimums: `HS256 >= 32 bytes`, `HS384 >= 48 bytes`, `HS512 >= 64 bytes`, `RSA >= 2048 bits` (with odd exponent `>= 3`), and NIST curve point-on-curve checks for `P-256`, `P-384`, and `P-521` (`ErrWeakKey` / `ErrInvalidKey`). |

## 2. Production Deployment Checklist
1. Always supply an explicit `AllowedAlgorithms` slice (or use `jwt.NewAccessTokenPolicy`).
2. Always validate `Issuer` (`iss`), `Audience` (`aud`), and `ExpiresAt` (`exp`).
3. Keep `ClockSkew` small (e.g., `30 * time.Second`).
4. Use asymmetric algorithms (`Ed25519` or `ES256`) when multiple services verify tokens issued by an authority; publish public keys via `KeyRing.JWKSHandler()`.
5. Never use `InspectUnverified` for authentication or authorization decisions.
