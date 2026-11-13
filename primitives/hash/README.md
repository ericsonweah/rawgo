# `rawgo-hash` (`github.com/ericsonweah/rawgo/primitives/hash`)

**`rawgo-hash`** is RawGo's zero-dependency, standalone hashing, password-protection, MAC, key-derivation, and filesystem integrity primitive.

It extends Go's standard library cryptographic and non-cryptographic foundations (`crypto/sha256`, `crypto/sha512`, `crypto/sha3`, `crypto/hmac`, `crypto/hkdf`, `crypto/pbkdf2`, `crypto/subtle`, `crypto/rand`, `hash/crc32`, `hash/crc64`, `hash/fnv`, `hash/adler32`, `hash/maphash`) with pure-Go implementations of **RFC 7693 BLAKE2b** (`BLAKE2b-256`, `BLAKE2b-384`, `BLAKE2b-512`, and keyed BLAKE2b MACs) and **RFC 9106 Argon2** (`Argon2id`, `Argon2i`, `Argon2d`, `v=19`).

## Architectural Guarantees

- **100% Zero Third-Party Dependencies**: Uses only the Go standard library and RawGo-owned implementation code. No `golang.org/x/crypto` or external packages.
- **Complete Standalone Independence**: `primitives/hash/go.mod` contains zero `require` and zero `replace` directives. It builds and tests in complete isolation (`GOWORK=off GOPROXY=off`).
- **Dual Integration**: Works directly in any Go application (see `examples/hash-showcase`) and integrates into `github.com/ericsonweah/rawgo/mvc` via its public API (`App.Passwords`, `App.KeyHierarchy`, `App.WebhookSigner`, `App.GenerateManifest`).

## Capability Matrix

| Subsystem | Algorithms & Capabilities |
|---|---|
| **Cryptographic Digests** | `SHA-224`, `SHA-256` (default), `SHA-384`, `SHA-512`, `SHA-512/224`, `SHA-512/256`, `SHA3-224`, `SHA3-256`, `SHA3-384`, `SHA3-512`, `BLAKE2b-256`, `BLAKE2b-384`, `BLAKE2b-512`. Legacy `SHA-1` and `MD5` are disabled by default and require explicit `Options{AllowLegacy: true}`. |
| **Digest Encodings & W3C SRI** | Binary, Hex, Base64, Base64Raw, Base64URL, self-describing `<alg>:<hex>` (`Prefixed`), W3C Subresource Integrity (`<alg>-<base64>`, `ParseSRI`, `VerifySRI` with multi-token strongest-algorithm selection). |
| **Extendable-Output (XOF)** | `SHAKE128`, `SHAKE256`, `CSHAKE128`, `CSHAKE256` (one-shot and streaming `*sha3.SHAKE`). |
| **Streaming & Multi-Hash** | `Hasher`, `HashReader` (context-cancellable + `MaxBytes` DoS guard), `MultiHasher`, `MultiHashReader` (single-pass multi-digest calculation), `HashingReader`, `HashingWriter`. |
| **Password Hashing** | `PasswordManager` supporting `Argon2id` (default), `Argon2i`, `PBKDF2-SHA256`, and `PBKDF2-SHA512`; PHC string encoding (`$argon2id$v=19$m=...,t=...,p=...$<salt>$<tag>`); compatibility with `rawgo-security` `$pbkdf2-sha256$i=...` hashes; `InspectPasswordHash`, `NeedsRehash`, `VerifyAndUpgrade`, `VerifyOrDummy` (timing-safe user-enumeration defense), and optional `SecretKey` pepper. |
| **MAC & Webhook Signing** | `NewHMAC`, `ComputeHMAC`, `ComputeHMACReader`, `VerifyHMAC`, `ComputeBLAKE2bMAC`, `ComputeCSHAKEMAC`, `MACRing` (zero-downtime key rotation), `WebhookSigner` (`t=<unix>,v1=<hex>` replay-protected signatures). |
| **Key Derivation (KDF)** | High-entropy RFC 5869 `HKDFExtract`, `HKDFExpand`, `HKDFKey`, `DeriveSubkey`, `KeyHierarchy` (domain-separated subkey derivation); password-based RFC 8018 `PBKDF2Key` and RFC 9106 `Argon2idKey`/`Argon2iKey`/`Argon2dKey`. |
| **Non-Cryptographic Checksums** | Separate `ChecksumAlgorithm` type (`CRC32IEEE`, `CRC32Castagnoli`, `CRC32Koopman`, `CRC64ISO`, `CRC64ECMA`, `Adler32`, `FNV32`, `FNV32a`, `FNV64`, `FNV64a`, `FNV128`, `FNV128a`) and `MapHasher` (`hash/maphash`). |
| **Filesystem & Manifests** | `HashFile`, `VerifyFile`, `MultiHashFile`, `GenerateManifest`, `GenerateManifestFS` (`io/fs.FS`), `HashDir`, `ParseChecksumManifest`, `Manifest.VerifyDir` / `VerifyFS` with `SymlinkPolicy` (`SymlinkReject`, `SymlinkIgnore`, `SymlinkFollowFiles`) and traversal protection. |

## Quick Start

### 1. Cryptographic Digests & W3C SRI

```go
package main

import (
	"fmt"
	"github.com/ericsonweah/rawgo/primitives/hash"
)

func main() {
	d := hash.SHA256String("hello rawgo")
	fmt.Println(d.Prefixed()) // sha256:...
	fmt.Println(d.SRI())      // sha256-...

	if err := hash.VerifyFormatted(d.Prefixed(), []byte("hello rawgo")); err != nil {
		panic(err)
	}
}
```

### 2. Password Hashing & Transparent Migration

```go
pm, err := hash.NewPasswordManager() // Defaults to Argon2id (v=19, m=19456 KiB, t=2, p=2)
if err != nil {
	panic(err)
}

encoded, err := pm.Hash("correct-horse-battery-staple")
if err != nil {
	panic(err)
}

matched, upgradedHash, err := pm.VerifyAndUpgrade(encoded, "correct-horse-battery-staple")
// If encoded used an older algorithm (e.g. PBKDF2) or lower work factors,
// upgradedHash is non-empty and ready to persist.
```

### 3. Key Rotation & Webhook Signatures

```go
signer, err := hash.NewWebhookSigner(hash.SHA256, 5*time.Minute, currentKey, previousKey)
header, err := signer.Sign(payload, time.Now().UTC())
err = signer.Verify(payload, header, time.Now().UTC())
```

### 4. Deterministic Directory Manifests

```go
manifest, err := hash.GenerateManifest(ctx, "./dist", hash.WalkOptions{
	Algorithm:  hash.BLAKE2b_256,
	SkipHidden: true,
})
report, err := manifest.VerifyDir(ctx, "./dist", true)
```

## Isolated Verification

```bash
cd primitives/hash
GOWORK=off GOPROXY=off GOSUMDB=off go test -v -race ./...
GOWORK=off GOPROXY=off GOSUMDB=off go test -run=^$ -bench=. -benchmem -benchtime=200ms ./...
```
