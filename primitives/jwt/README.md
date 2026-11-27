# `rawgo-jwt` (`github.com/ericsonweah/rawgo/primitives/jwt` `v0.3.0`)

**Production-Grade, 100% Zero-Third-Party-Dependency JWT, JWS, JWK/JWKS, Deterministic CBOR, COSE, and CWT Primitive for Go**

`rawgo-jwt` extends Go's native `crypto/*` and `encoding/*` standard library foundations into a complete, security-hardened JSON Web Token (RFC 7519), JSON Web Signature (RFC 7515), JSON Web Algorithms (RFC 7518 / RFC 8037 / RFC 9864), JSON Web Key Set (RFC 7517 / RFC 7638), Deterministic CBOR (RFC 8949), COSE (RFC 9052 / RFC 9053 / RFC 9679), and CBOR Web Token (RFC 8392 / RFC 8747) module.

It has **zero third-party or `golang.org/x` dependencies**, **zero dependencies on other RawGo primitives**, starts **zero background goroutines on import or construction**, and works identically in standalone Go services and inside RawGo MVC.

---

## 1. Supported Standards Profile & Explicit Non-Goals

| Specification | Scope Delivered in `rawgo-jwt` |
|---|---|
| **RFC 7515** | JWS Compact Serialization (`header.payload.signature`), strict unpadded Base64URL with canonical trailing-bit verification, `crit` (Critical) header validation (§4.1.11), and media-type `typ` normalization (§4.1.9). |
| **RFC 7517** | JWK (`OKP`, `EC`, `RSA`, `oct`) and JWKS (`ExportJWKS`, `ImportJWKS`, `JWKSHandler`), `use` (`"sig"`) and `key_ops` (`"sign"`, `"verify"`) enforcement, plus `RemoteJWKSSource`. |
| **RFC 7518 (JWA)** | `HS256`, `HS384`, `HS512`, `RS256`, `RS384`, `RS512`, `PS256`, `PS384`, `PS512`, `ES256` (P-256), `ES384` (P-384), `ES512` (P-521, 132-byte fixed `R \|\| S`). |
| **RFC 7519 (JWT)** | `RegisteredClaims` (`iss`, `sub`, `aud`, `exp`, `nbf`, `iat`, `jti`), strict `NumericDate` (integer/float JSON numbers), and polymorphic `ClaimStrings` (`aud` string or array). |
| **RFC 7638** | Canonical SHA-256 JWK Thumbprint (`Key.Thumbprint()`, `JWK.Thumbprint()`). |
| **RFC 7800** | Proof-of-Possession `cnf` confirmation claim (`jkt` and `x5t#S256` thumbprint binding via `ValidationPolicy.ExpectedThumbprint`). |
| **RFC 8037 & RFC 9864** | Edwards-curve Digital Signature Algorithm over Ed25519: supports both fully-specified `Ed25519` (RFC 9864) and `EdDSA` (RFC 8037) with configurable `AllowEdDSAAlias`. |
| **RFC 8725 (JWT BCP)** | Unconditional `"none"` rejection, algorithm-to-key binding, duplicate JSON key rejection (including Unicode escapes), embedded key header (`jwk`/`jku`/`x5c`/`x5u`) rejection, and explicit `typ` / `tu` purpose isolation. |
| **RFC 9068** | OAuth 2.0 JWT Access Token profile via `NewAccessTokenPolicy` and `SignOptions{Typ: "at+jwt"}`. |
| **RFC 8949 (v0.2.0)** | Core Deterministic CBOR Codec (`MarshalDeterministicCBOR`, `UnmarshalCBOR`, `ValidateDeterministicCBOR`) supporting major types `0..7`, shortest-length integers/floats, canonical bytewise lexicographic map key sorting (§4.2.1), and strict rejection of indefinite-length or non-canonical CBOR. |
| **RFC 9052 / 9053 / 9679 (v0.2.0)** | `COSE_Sign1` (`SignCOSESign1` / `VerifyCOSESign1` for `EdDSA` `-8`, `ES256` `-7` IEEE P1363 `r\|\|s`, `HMAC 256/256` `5`), `COSE_Encrypt0` (`EncryptCOSEEncrypt0` / `DecryptCOSEEncrypt0` for `A256GCM` `3`), `COSEKey` (`OKP`, `EC2`, `Symmetric`), and RFC 9679 `COSEKeyThumbprint`. |
| **RFC 8392 / 8747 (v0.2.0)** | CBOR Web Token (`IssueCWT` / `VerifyAndValidateCWT`) supporting integer claims `1..8` (`iss`, `sub`, `aud`, `exp`, `nbf`, `iat`, `cti`, `cnf` Proof-of-Possession keys), custom claims, and clock-skew-aware validation. |

### Explicit Non-Goals & Unsupported Formats
- **Unsecured JWTs (`"alg": "none"`)**: Permanently disallowed during both signing and verification (`ErrNoneAlgorithmDisallowed`).
- **JWE (RFC 7516) & Nested JWTs (`"cty": "JWT"`)**: 5-segment JWE compact tokens and nested JWT headers are deterministically rejected with `ErrNestedTokenUnsupported`.
- **JWS JSON Serialization & Detached Payloads**: Only 3-segment JWS Compact Serialization is supported.
- **Header-Supplied Untrusted Keys (`jwk`, `jku`, `x5c`, `x5u`)**: Rejected with `ErrEmbeddedKeyDisallowed` to prevent SSRF and key-injection attacks.

---

## 2. Quick Start (Standalone Go Application)

### Issuing and Verifying with `NewAccessTokenPolicy`

```go
package main

import (
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/jwt"
)

func main() {
	// 1. Generate an Ed25519 signing key (RFC 9864 fully-specified "Ed25519" algorithm).
	key, err := jwt.GenerateKey("ed25519-2026-11", jwt.Ed25519)
	if err != nil {
		panic(err)
	}

	// 2. Sign strongly-typed claims.
	now := time.Now().UTC()
	claims := jwt.Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "https://auth.example.com",
			Subject:   "user-42",
			Audience:  jwt.ClaimStrings{"https://api.example.com"},
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(15 * time.Minute)),
			ID:        "jti-001",
			Purpose:   jwt.PurposeAccess,
		},
		Roles:  []string{"admin"},
		Scopes: []string{"orders:read", "orders:write"},
	}

	token, err := jwt.Sign(claims, key)
	if err != nil {
		panic(err)
	}

	// 3. Verify using a strict RFC 8725 / RFC 9068 access-token policy.
	policy := jwt.NewAccessTokenPolicy("https://auth.example.com", "https://api.example.com", jwt.Ed25519)
	policy.ExpectedPurpose = jwt.PurposeAccess

	verified, err := jwt.VerifyWithKey[jwt.Claims](token, key, policy)
	if err != nil {
		panic(err)
	}
	fmt.Printf("Verified subject=%s kid=%s scopes=%v\n",
		verified.Registered.Subject, verified.KeyID, verified.Claims.Scopes)
}
```

### Zero-Downtime Key Rotation, JWKS Endpoint & Hardened `RemoteJWKSSource`

```go
ring, _ := jwt.NewKeyRing(k1)
_ = ring.RotatePrimary(k2) // k2 signs new tokens; k1 remains active for verification

// Serve RFC 7517 public JWKS:
http.Handle("/.well-known/jwks.json", ring.JWKSHandler())

// Verify against a remote JWKS endpoint with caching and unknown-kid rate limiting:
remote, err := jwt.NewRemoteJWKSSource(jwt.RemoteJWKSConfig{
	URL:                "https://auth.example.com/.well-known/jwks.json",
	CacheTTL:           15 * time.Minute,
	MinRefreshInterval: 30 * time.Second, // Blocks unknown-kid cache-busting floods
})
defer remote.Close()

verified, err := jwt.VerifyContext[jwt.Claims](ctx, token, remote, policy)
```

### Unverified Inspection (Type-Separated from `VerifiedToken`)

```go
unverified, err := jwt.InspectUnverified[jwt.Claims](token)
if err != nil {
	// Malformed or oversized token
}
// Returns *jwt.UnverifiedToken[T], which cannot be passed to functions expecting *jwt.VerifiedToken[T]:
hdr := unverified.UnverifiedHeader()
```

---

## 3. Isolated Verification Commands

```sh
cd primitives/jwt
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off go test -race ./...
GOWORK=off GOPROXY=off GOSUMDB=off go test -run=^$ -fuzz=FuzzVerifyJWT -fuzztime=5s ./...
GOWORK=off GOPROXY=off GOSUMDB=off go test -run=^$ -bench=. -benchmem ./...
```


## v0.2.0 Capabilities

- **RFC 7638 JWK & RFC 8705 X.509 Thumbprints (`ComputeRFC7638Thumbprint`, `ComputeX509CertThumbprintS256`)**: Canonical SHA-256 base64url thumbprints (`3.10 µs/op`), verified against RFC 7638 §3.1 test vectors.
- **4-State Zero-Downtime Key Rotation (`RotatingKeySet`)**: Explicit `Staged` $\to$ `Active` $\to$ `VerifyGrace` $\to$ `Revoked` lifecycle implementing `KeySource` and `PublicJWKS()`.
- **Sender-Constrained Proof-of-Possession (`IssuePoPBoundToken`, `CreatePoPProof`, `VerifyPoPBoundToken`, `PoPReplayGuard`)**: Dual `cnf.jkt` (RFC 9449 DPoP) and `cnf.x5t#S256` (RFC 8705 mTLS) binding with bounded JTI replay protection.
