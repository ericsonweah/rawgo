# Security Model & Threat Mitigations — `rawgo-routes` (`primitives/router` `v0.2.0`)

`rawgo-routes` enforces consistent normalization across route selection, parameter extraction, middleware authorization, mount boundary rewriting, and reverse URL generation so proxies, routers, and handlers never disagree on resource identity.

---

## 1. Path Normalization, Encoding, & Traversal Defenses

1. **Pre-Match Request Target Validation (`inspectIncomingTarget`)**:
   - Requests whose path exceeds `Options.MaxPathBytes` (default `4096` bytes) are rejected immediately with **`414 URI Too Long`** before segment matching or heap allocation.
   - Missing leading `/`, NUL bytes (`\x00` or `%00`), ASCII control characters (`0x00–0x1F`, `0x7F`, raw or percent-decoded), and malformed percent-escapes (`%`, `%2`, `%ZZ`) are rejected immediately with **`400 Bad Request`** (never reaching route handlers or `Fallback`).
   - Optional strict UTF-8 enforcement (`Options.RequireValidUTF8Path = true`) rejects invalid UTF-8 byte sequences in raw or unescaped segments with **`400 Bad Request`**.
2. **Single-Decode Percent-Encoding Invariant (Zero Double-Decoding)**:
   - When `r.URL.RawPath != ""` and matches `r.URL.Path` under RFC 3986 rules, `Router` splits segments strictly on **raw** `/` boundaries and performs **at most one** `url.PathUnescape` per parameter segment.
   - `%2F` / `%2f` is **never** treated as a path separator (`/admin%2Fsecret` cannot match static route `/admin/secret`), while `/objects/{key}/meta` decodes `/objects/team%2Flogo.png/meta` cleanly into `key == "team/logo.png"`.
   - `%252F` decodes **once** to literal `"%2F"`, never `"/"`.
   - Applications sitting behind proxies that normalize encoded slashes inconsistently can set `Options.RejectEncodedSlashes = true` (`%2F` -> `400`) and/or `Options.RejectEncodedBackslashes = true` (`%5C` / `\` -> `400`).
3. **Universal Dot-Segment Rejection (`.` and `..`)**:
   - Any raw or single-unescaped `.` or `..` segment (`/files/../etc/passwd`, `/users/%2e%2e/admin`, `/static/.`) is rejected with **`404 Not Found`** across **all** routes (literal, parameterized, catch-all, and mounts) and **never** falls through to `Fallback` handlers that might serve static files.
4. **Interior Repeated Slashes (`//`) & Trailing-Slash Policy**:
   - Interior empty segments (`/api//users`) are **never** silently collapsed into `/api/users` during matching (preventing ACL bypasses where an upstream proxy sees `/api//users` while a backend matches `/api/users`). Only `SlashPolicy: SlashRedirect` redirects `/api//users` to canonical `/api/users` via safe sanitized redirect (`301` for `GET`/`HEAD`, `308` for non-idempotent methods, preserving `RawQuery`).
   - Trailing slashes follow explicit `SlashPolicy`: `SlashNormalize` (default: `/users/` matches `/users`), `SlashStrict` (`/users/` != `/users`), or `SlashRedirect` (`301`/`308` canonical redirect).

---

## 2. Host Routing & Proxy Header Trust (`TrustedHostPolicy`)

1. **Canonical Host Normalization**:
   - Hostnames are ASCII lowercased (`API.Example.COM` -> `api.example.com`), optional `:port` suffixes are stripped safely, IPv6 literals preserve bracket canonicalization (`[::1]:8080` -> `[::1]`), and trailing FQDN dots (`api.example.com.`) are normalized consistently.
2. **Zero Implicit Trust in `Forwarded` / `X-Forwarded-Host`**:
   - By default (`Options.TrustedHostPolicy == nil` or `TrustForwardedHeaders == false`), `Router` **completely ignores** `Forwarded` and `X-Forwarded-Host` headers and routes strictly on `r.Host`. An attacker cannot spoof `X-Forwarded-Host: admin.internal` to hit internal `Domain(...)` routes.
   - Proxy host headers are consulted **only** when `TrustedHostPolicy{TrustForwardedHeaders: true}` is configured **and** the immediate peer IP (`r.RemoteAddr`) matches `TrustedProxyCIDRs` or `TrustedPeerFunc`. Even when trusted, malformed or multi-host header values containing whitespace, `/`, `\`, `@`, or control bytes are rejected and fall back safely to `r.Host`.

---

## 3. Safe Redirects, Reverse URLs, CORS/OPTIONS, & Body Bounds

- **Open-Redirect & Header Injection Defense**: `Redirect`, `PermanentRedirect`, and `SlashRedirect` pass destinations through `sanitizeRedirectTarget`, stripping CR/LF/NUL bytes and neutralizing scheme-relative (`//evil.com`), backslash (`/\evil.com`), and dangerous scheme (`javascript:`, `data:`, `vbscript:`) targets to `"/"` while preserving `307`/`308` method semantics and `r.URL.RawQuery`.
- **Safe Reverse URL Escaping (`URL`, `URLQuery`, `URLHost`)**: Dynamic parameter values are escaped with `url.PathEscape` (preventing `/` or `?` injection into single-segment parameters), constraint-checked before emission, and formatted with `net.JoinHostPort`-safe IPv6 host brackets in `URLHost`.
- **Explicit CORS & `OPTIONS` Separation**: Automatic `OPTIONS` handling (`DisableAutoOptions == false`) responds with `204 No Content` and an accurate `Allow` header (including `OPTIONS *` server-wide discovery) and **never** emits `Access-Control-Allow-Origin` or grants cross-origin permissions implicitly.
- **Request Body & Multipart Boundaries**: `Options.MaxBodyBytes` (default `10 MiB`, disable via `-1`) wraps non-empty request bodies in `http.MaxBytesReader`. HTML form method spoofing (`EnableMethodOverride: true`) inspects `_method` **only** on `POST` requests with `application/x-www-form-urlencoded` content type—never consuming `multipart/form-data` upload streams. Surrounding `net/http.Server` instances remain responsible for `ReadHeaderTimeout`, `MaxHeaderBytes`, `ReadTimeout`, `WriteTimeout`, and `IdleTimeout`.

---

## 4. Complexity Bounds, Observability Privacy, & `Dispatcher[M]` Safety

- **Bounded Pattern & Input Complexity**:
  - HTTP `Router` caps pattern length, segment count (`MaxPatternSegments`, default `64`), parameter captures (`MaxParamsPerRoute`, default `32`), and incoming path bytes (`MaxPathBytes`, default `4096`). Go's linear-time `regexp` (RE2) guarantees `O(segment length)` constraint matching with zero catastrophic backtracking.
  - `Dispatcher[M]` caps key bytes (`MaxKeyBytes`, default `512`), segments (`MaxSegments`, default `32`), and captures (`MaxCaptures`, default `16`), rejecting NUL/control bytes with `ErrMalformedKey` in constant-bounded time.
- **Low-Cardinality, PII-Free Telemetry & No Public Debug Endpoint**:
  - `RouteEvent` and `DispatchEvent` expose only route name, static pattern template (`RoutePattern` / `MatchedPattern`), method, status, `Outcome`, and `Duration`—never raw URLs, query parameters, headers, payloads, or parameter values.
  - `Router.Routes()` and `Dispatcher.Routes()` return read-only metadata snapshots in Go code and **never** register an automatic HTTP diagnostic endpoint.
