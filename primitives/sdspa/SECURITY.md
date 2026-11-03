# `rawgo-sdspa` Security Model & Guarantees

`rawgo-sdspa` is engineered as a security-sensitive navigation and DOM-coordination boundary. It honors standard browser security mechanisms and enforces defense-in-depth across URL validation, HTTP Fetch Metadata, authentication/session transitions, caching, CSP, and real-time subscriptions.

---

## 1. Threat Mitigations & Enforced Controls

### A. Unsafe URL Schemes & Open-Redirect Prevention
- **Server (`ValidateSafeNavigationURL`)**: Rejects `javascript:`, `data:`, `vbscript:`, `file:`, `blob:`, control characters / CRLF header injection (`\r`, `\n`), protocol-relative URLs (`//evil.example`), and backslash-prefixed open redirects (`/\evil.example`). External `http:`/`https:` targets are blocked on `Redirect`, `ForceReload`, `PushNavigate`, and `Wrap` `3xx Location` validation unless `Config.AllowExternalRedirects` is explicitly enabled.
- **Client (`isSafeHttpUrl` & `normalizeSameOriginUrl`)**: Intercepts only `http:` and `https:` URLs matching `window.location.origin`. Fallback navigation (`window.location.assign`) strictly gates URLs through `isSafeHttpUrl`, preventing `javascript:` execution even on unintercepted or failed links.

### B. Cross-Origin & Cross-Site Subrequest Defense (`Sec-Fetch-Site`)
- **`ValidateFetchMetadata`**: Enforced by default on all `X-RawGo-SPA` / `X-RawGo-Prefetch` requests and `/_sdspa/events` SSE connections. Any request carrying `Sec-Fetch-Site: cross-site` (or `same-site` unless `AllowSameSiteSecFetch` is set) is immediately rejected with `403 Forbidden` and counted in `EngineStats.CrossSiteBlocked`.
- **`Cross-Origin-Resource-Policy: same-origin`** and **`X-Content-Type-Options: nosniff`** are set on built-in `client.js` and `client.css` endpoints.

### C. CSRF & HTTP Semantics Preservation
- Enhanced `<form>` submissions preserve standard HTTP methods (`GET`, `POST`, `formmethod`), hidden `_csrf` inputs, `SameSite` cookies, and server-side CSRF middleware checks without bypass.
- Speculative `X-RawGo-Prefetch: 1` requests are restricted strictly to `GET`/`HEAD` on the server (`405 Method Not Allowed` otherwise) and skip mutating URL patterns (`/logout`, `/signout`, `/delete`, `/destroy`, `/revoke`) on the client.

### D. Sensitive Response Caching & Session Transitions
- **Authenticated `no-store` Default**: When `Config.IsAuthenticated(r)` returns `true` (or upstream sets `Cache-Control: no-store` or method != `GET`), `Engine` automatically emits `X-RawGo-SPA-Cache: no-store`. The client refuses to store `no-store` or `no-cache` responses in its prefetch cache.
- **Session Epoch Cache Purge (`X-RawGo-SPA-Epoch`)**: When `Config.SessionEpochProvider(r)` changes (e.g., `"guest"` -> `"user:42"` on login, or `"user:42"` -> `"guest"` on logout/timeout), `client.js` immediately purges both its prefetch cache and `[data-sdspa-keep-alive]` DOM cache so authenticated fragments can never bleed across user sessions.
- **CDN / Shared Cache Poisoning Prevention**: Every response appends `Vary: X-RawGo-SPA, X-RawNode-SPA, X-RawGo-SPA-Outlets, X-RawGo-SPA-Layout, X-RawGo-Fragment, Sec-Fetch-Site`.

### E. XSS & Untrusted Markup Boundaries
- Server HTML rendering uses Go's context-aware `html/template` (`HeadTags`, `FormatOOBTemplate`, `RenderPage`).
- Client partial parsing uses `new DOMParser().parseFromString(html, 'text/html')` (inert document parsing without executing inline scripts). Inline `<script>` tags inside morphed outlets are **not** re-executed unless explicitly opted in via `data-sdspa-eval="always"`.
- Strict **Content Security Policy (CSP)** compatibility: `client.js` uses zero `eval()`, zero `new Function()`, and zero inline `on*` handlers; `HeadHTML(nonce)` propagates per-request CSP nonces cleanly.

### F. Real-Time SSE Authorization & Bounded Resources
- **Fail-Closed Topic Authorization**: `/_sdspa/events` allows only `global` and `public:*` topics when `Config.TopicAuthorizer` is `nil`; any private topic (`user:*`, `admin`, `tenant:*`) is rejected with `403 Forbidden` unless explicitly approved by `TopicAuthorizer`.
- **DoS & Memory Caps**:
  - `MaxBufferedHTMLBytes` (default `4 MiB`) bounds server HTML buffering during automatic outlet extraction.
  - `SSEMaxClients` (default `512`), `SSESendBufferSize` (default `32`), and `SSEReplayCapacity` (default `128`) bound server real-time memory.
  - Client prefetch cache (`30` entries / `2 MiB`) and keep-alive cache (`10` entries) enforce strict LRU eviction.

---

## 2. Consuming Application Responsibilities

1. Escape all user-controlled values with `html/template` before placing HTML strings into `Page.Outlets` or `OOBSwap.HTML`.
2. Enforce server-side authentication, authorization, and CSRF middleware on all mutating routes—never rely on client-side link visibility as an access control.
3. Configure `IsAuthenticated` and `SessionEpochProvider` whenever serving personalized or authenticated views.
