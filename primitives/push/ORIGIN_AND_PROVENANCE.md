# `rawgo-push` Origin, Provenance & Test Vector Lineage

## 1. Module Independence & Relationship to Other RawGo Primitives

`rawgo-push` (`primitives/push`, module `github.com/ericsonweah/rawgo/primitives/push`, package `push`) is a completely self-contained Go module with zero `require` or `replace` directives in `go.mod` and zero imports of any sibling RawGo primitive or MVC package.

Per `AGENTS.md` ("RawGo-owned implementation may be incorporated from one primitive into another as native code owned and maintained by the receiving primitive... Track origins so relevant fixes can be evaluated across copies"), the following RawGo-owned architectural patterns were adapted natively into `primitives/push`:

| Concept in `primitives/push` | RawGo Origin | Adaptations Specific to `rawgo-push` |
|---|---|---|
| Outbound SSRF & DNS-Rebinding Guard ([`DestinationPolicy`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/push/security_boundary.go)) | Evolved from RawGo-owned patterns in [`primitives/security/outbound_and_upload.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/security/outbound_and_upload.go) (`SSRFSafePolicy`) and [`primitives/discovery/security.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/discovery/security.go) (`DestinationPolicy`) | Tailored for RFC 8030 capability endpoints: HTTPS-only default, port 443 default, mandatory non-root capability path check, default `3xx` redirect blocking (`ErrRedirectBlocked`), cross-origin `Authorization`/`Crypto-Key` stripping, and injectable `LookupIP` pre-connect DNS rebinding verification. |
| ES256 Fixed 64-Byte `R \|\| S` JWS Signing & Verification ([`vapid.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/push/vapid.go)) | Evolved from RawGo-owned JWS ES256 patterns in [`primitives/jwt/algorithms.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/jwt/algorithms.go) and [`primitives/security/jwt.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/security/jwt.go) | Specialized for RFC 8292 VAPID (`{"typ":"JWT","alg":"ES256"}`), `aud` origin validation, `mailto:`/`https:` `sub` validation, `<= 24h` `exp` enforcement, `Authorization: vapid t=..., k=...` formatting, and origin-isolated `VAPIDTokenCache`. |

---

## 2. Authoritative Published Test Vector Provenance

All cryptographic interoperability vectors in [`rfc_vectors_test.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/push/rfc_vectors_test.go) are taken directly from published IETF RFC specifications:

1. **RFC 8291 Section 5 & Appendix A** (*Message Encryption for Web Push*):
   - Plaintext: `"When I grow up, I want to be a watermelon"`
   - User Agent P-256 key pair (`ua_private`, `ua_public`), 16-byte `auth_secret`, Application Server ephemeral P-256 key pair (`as_private`, `as_public`), 16-byte `salt`, and all intermediate HKDF values (`ecdh_secret`, `PRK_key`, `IKM`, `PRK`, `CEK`, `NONCE`), plus the final 144-octet `aes128gcm` HTTP request body.
2. **RFC 8188 Section 3.1 & Errata ID 5480** (*Encrypted Content-Encoding for HTTP — Single Record*):
   - Plaintext: `"I am the walrus"`, `salt = I1BsxtFttlv3u_Oo94xnmw`, `IKM = yqdlZ-tYemfogSmv7Ws5PQ`, derived `CEK` and `NONCE`, and 53-octet `aes128gcm` output.
3. **RFC 8188 Section 3.2** (*Encrypted Content-Encoding for HTTP — Multiple Records with Padding*):
   - Plaintext: `"I am the walrus"`, `IKM = BO3ZVPxUlnLORbVGMpbT1Q`, `rs = 25`, `keyid = "a1"`, and 73-octet multi-record `aes128gcm` payload.
4. **RFC 8292 Section 2.4** (*Voluntary Application Server Identification (VAPID) for Web Push*):
   - Published `Authorization: vapid t=..., k=...` header verified against P-256 public key `BA1Hxzyi1RUM1b5wjxsn7nGxAszw2u61m164i3MrAIxHF6YK5h4SDYic-dRuU_RCPCfA5aq9ojSwk5Y2EmClBPs` for `aud = "https://push.example.net"`, `exp = 1453523768`, `sub = "mailto:push@example.com"`.
