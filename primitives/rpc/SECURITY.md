# `rawgo-rpc` Security Model & Boundary Defenses

## 1. Transport Encryption & Verified Peer Identity (`VerifiedPeerIdentity`)

- **TLS 1.2+ & Mutual TLS (`mTLS`)**:
  - `BuildServerTLSConfig` and `BuildClientTLSConfig` enforce `tls.VersionTLS12` minimum.
  - When `ProductionMode: true` and `AllowInsecurePlaintext: false`, constructing or starting a `Server` or `Client` over TCP/HTTP without TLS fails fast with `ErrInsecureTransportDisallowed`.
- **Strict Separation of Verified Identity from Caller Assertions**:
  - `ExtractVerifiedPeerIdentity` populates `VerifiedPeerIdentity` (`SubjectCommonName`, `Organizations`, `DNSNames`, `URIs`, `SPIFFEID`, `SerialNumber`, `ClientCertVerified`) directly from `tls.ConnectionState.VerifiedChains`.
  - `CallInfo.VerifiedPeer` is stored in a dedicated field (`VerifiedPeerFromContext(ctx)`) and can **never** be overwritten or spoofed by caller-controlled metadata headers (`CallInfo.RequestMetadata`).

## 2. Authentication, Replay Defense & Authorization

- **`BearerTokenAuthenticator`**: Uses `crypto/subtle.ConstantTimeCompare` to prevent timing side-channel attacks.
- **`HMACAuthenticator`**:
  - Signs `<keyID>|<service>|<method>|<version>|<timestampMs>|<nonce>|<sha256(payload)>` using HMAC-SHA256.
  - Rejects timestamps outside `MaxClockSkew` (default `5m`) with `ErrClockSkewExceeded` (`CodeUnauthenticated`).
  - Tracks nonces in a bounded `MaxNonces` cache (`8192` default), rejecting replayed requests within the skew window with `ErrReplayDetected` (`CodePermissionDenied`).
- **`MTLSAuthenticator`**: Requires `VerifiedPeer.ClientCertVerified == true` and maps certificate subjects/SPIFFE IDs to `Principal` roles.
- **Role & Custom Authorization**: `MethodSpec.RequiredRoles` and `ServerConfig.Authorizer` run **before** admission slot acquisition or handler execution.

## 3. Parser, Memory & Slow-Peer Defenses

- **Pre-Allocation Length Validation**:
  - `ReadWireFrame` validates `HeaderBlockLen <= Limits.MaxHeaderBytes` (`16 KiB` default) and `PayloadLen <= MaxRequestBytes` / `MaxResponseBytes` (`4 MiB` default) **before** calling `make([]byte, ...)`.
  - HTTP `ServeHTTP` checks `r.ContentLength` before reading and wraps `r.Body` in `io.LimitReader(r.Body, MaxRequestBytes+1)`.
- **Gzip Zip-Bomb Protection**:
  - `DecompressGzipBounded` wraps `gzip.Reader` in `io.LimitReader(zr, int64(MaxDecompressedBytes)+1)`, aborting decompression immediately with `CodeMessageTooLarge` if decompressed output exceeds the limit.
- **Slowloris & Incomplete-Frame Defense**:
  - Binary connections apply `IdleTimeout` while waiting for the first byte (`Peek(1)`), and then set a **non-resetting `FrameReadTimeout`** (`10s` default) for reading the complete frame so a slow peer dripping 1 byte per second is disconnected deterministically.
- **Browser Origin Protection (`OriginPolicy`)**:
  - When `ServeHTTP` receives an HTTP request carrying an `Origin` header, `OriginPolicy.ValidateHTTPOrigin` rejects cross-origin browser requests by default (`CodePermissionDenied` / `403 Forbidden`) unless explicitly permitted via `AllowBrowserOrigins` and `AllowedOrigins`.

## 4. Panic Containment & Secret Redaction

- **Handler & Hook Panic Recovery**:
  - Every handler, interceptor, and observability hook is isolated behind `recover()`.
  - Unless `ServerConfig.ExposeInternalErrors` is explicitly enabled, internal error messages and panic values are scrubbed on the wire (`"internal rpc handler error"`) so stack traces and internal credentials never leak to remote callers.
- **Automatic Metadata Redaction**:
  - `RedactMetadata` and `ToWireEnvelope` replace values for keys matching `authorization`, `cookie`, `secret`, `password`, `token`, `api-key`, `rpc-signature`, and `credential` with `"[REDACTED]"`.
- **Bounded Metric Cardinality**:
  - `MetricsCollector` caps distinct `(Service/Method@Version)` metric buckets at `MaxTrackedMethods` (`256` default), routing excess unknown method names to `"_overflow"` so untrusted callers cannot exhaust server memory via metric labels.
