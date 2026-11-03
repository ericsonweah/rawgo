# Security Policy & Hardening (`rawgo-rawmongo`)

## 1. Credential & Command Redaction

- **URI Password Redaction**: `ClientOptions.RedactedURI()`, `ClientOptions.String()`, and `Client.RedactedURI()` automatically replace any password in `mongodb://` or `mongodb+srv://` connection strings with `[REDACTED]`.
- **Wire Command Monitoring Redaction**: Per the MongoDB Command Monitoring specification, `isSensitiveCommand` in `observability.go` automatically redacts the `Command` and `Reply` BSON payloads of security-sensitive commands before invoking any `CommandMonitor` callback:
  - `authenticate`
  - `saslStart`
  - `saslContinue`
  - `getnonce`
  - `createUser`
  - `updateUser`
  - `copydb`, `copydbsaslstart`, `copydbgetnonce`
  - `hello` / `ismaster` when `speculativeAuthenticate` is present
- **Error Sanitization**: `*AuthError` surfaces actionable diagnostic failure codes without leaking raw plaintext passwords, salted keys, or client proofs in error messages.

---

## 2. Authentication & Transport Security

- **SCRAM-SHA-256 (`RFC 7677`) & SCRAM-SHA-1 (`RFC 5802`)**:
  - Uses CSPRNG (`crypto/rand`) 24-byte nonces.
  - Enforces minimum iteration count (`>= 4096`) to reject downgrade attacks.
  - Verifies the server's `ServerSignature` (`v=`) using constant-time `hmac.Equal` before considering a connection authenticated.
- **TLS 1.2+**:
  - Enforces `tls.VersionTLS12` minimum by default when `TLSEnabled` is active (including automatic activation on `mongodb+srv://` and `MONGODB-X509`).
  - Supports custom root CA bundles (`tlsCAFile`) and mutual TLS client certificates (`tlsCertificateKeyFile`).
- **DNS SRV Parent-Domain Validation**:
  - `ResolveSRV` validates that every target host returned by `_mongodb._tcp.<host>` shares the parent domain of `<host>`, preventing malicious SRV redirection to arbitrary external domains.

---

## 3. NoSQL Operator Injection Defense (`WhereSafeEq` / `ValidateSafeScalar`)

Untrusted user input decoded from JSON or query parameters into `any` / `map[string]any` can contain MongoDB query operators (such as `{"$gt": ""}` or `{"$ne": null}`).
- `ValidateSafeScalar(val)` and `FilterBuilder.SafeEq(field, val)` / `ModelQuery[T].WhereSafeEq(field, val)` explicitly reject maps, `bson.D`, `bson.M`, `bson.Raw`, and any `$`-prefixed keys with `ErrUnsafeQueryOperator` (`rawmongo: unsafe query operator or document in scalar filter value`).

---

## 4. Malformed BSON & Resource Exhaustion Protection

- Every wire `OP_MSG` frame is bounds-checked against `MaxMessageSizeBytes` (`48 MiB` default) before allocation.
- BSON documents are validated against configurable `Limits` (`MaxDocumentSize: 16 MiB`, `MaxNestingDepth: 100`, truncated element bounds checks, negative length rejection, and interior NUL check in CStrings).
- Fuzz targets (`FuzzBSONRawValidateAndDecode`, `FuzzWireOpMsgDecode`, `FuzzParseURI` in `fuzz_bench_test.go`) continuously test malformed binary inputs to guarantee panic-free rejection.
