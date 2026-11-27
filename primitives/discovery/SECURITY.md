# Security Guidance & Trust Boundaries — `rawgo-discovery`

## 1. Authentication & Authorization (`security.go`, `http.go`)
- **Network Control Plane**: Configure `ServerConfig{RequireAuth: true, Authenticator: ..., Authorizer: NewScopedAuthorizer()}` for all non-loopback deployments.
  - `TokenAuthenticator`: Uses constant-time SHA-256 digest comparisons (`subtle.ConstantTimeCompare`) over Bearer or `X-Discovery-Token` credentials.
  - `HMACAuthenticator`: Verifies `HMAC-SHA256(method + "\n" + path + "\n" + query + "\n" + timestamp + "\n" + nonce + "\n" + sha256(body))`, enforces clock-skew bounds (`MaxSkew`, default 5m), and blocks replay attacks using a bounded FIFO nonce cache (`MaxNonces`, default 4096).
  - `MTLSAuthenticator`: Extracts verified client certificate identities (`CommonName`, `URIs`, `DNSNames`) from `r.TLS.VerifiedChains`.
- **Operation & Scope Boundaries (`ScopedAuthorizer`)**:
  - Separates `RoleReader` (`OpResolve`, `OpWatch`, `OpList`), `RoleRegistrar` (adds `OpRegister`, `OpRenew`, `OpUpdate`, `OpDeregister`), `RoleDiagnostics` (`OpDiagnostics` and `IncludeIneligible: true`), and `RoleAdmin`.
  - Enforces `AllowedNamespaces` and `AllowedServices` prefix/exact patterns and binds `OwnerID` to `Principal.ID` so one service principal cannot hijack, renew, update, or deregister another principal's instance.

## 2. Input Validation, Wildcard Rejection & Secret Redaction
- **Wildcard Listener Protection**: By default (`AllowUnspecifiedAddr: false`), `0.0.0.0` and `::` are rejected as advertised endpoint addresses to prevent services from accidentally advertising unroutable listener bindings.
- **Sensitive Metadata Protection**: By default (`RejectSensitiveMetadata: true`), metadata keys matching `secret`, `password`, `token`, `api_key`, `private_key`, `credential`, `authorization`, `cookie`, or `bearer` are rejected at registration time, and `RedactedClone()` replaces any sensitive key values with `"[REDACTED]"` in logs, hooks, and HTTP responses.

## 3. Active Prober SSRF & DNS-Rebinding Protection (`DestinationPolicy`)
- **Blocked Destinations**: `DestinationPolicy` always blocks unspecified (`0.0.0.0/8`, `::/128`), multicast (`224.0.0.0/4`, `ff00::/8`), broadcast, and link-local cloud metadata (`169.254.0.0/16`, `169.254.169.254`, `fe80::/10`) addresses, as well as dangerous infrastructure ports (`22`, `23`, `25`, `110`, `143`, `445`, `3306`, `5432`, `6379`, `11211`, `27017`) unless explicitly listed in `AllowedPorts`.
- **DNS Rebinding Defense**: `SafeDialContext` resolves DNS once, validates **every** returned IP against `DestinationPolicy`, and dials the verified IP literal directly so a dual-record or short-TTL DNS rebinding attack cannot redirect the socket to an internal metadata IP.
- **Redirect & Credential Defense**: `NewSafeProbeHTTPClient` disables HTTP redirects (`http.ErrUseLastResponse`) and never attaches cookies or registry credentials.

## 4. Trust Boundaries & Remaining Limits
- An unauthenticated local `Registry` or `Server` (`RequireAuth: false`) does **not** prevent impersonation; impersonation protection requires enabling `Authenticator` + `ScopedAuthorizer` over TLS/mTLS.
- Health/readiness probes provide operational evidence of endpoint reachability, not a guarantee that the next business request will succeed.
