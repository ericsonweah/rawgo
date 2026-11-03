# Security Architecture & Operational Guardrails — `rawgo-routes`

## 1. HTTP Threat Mitigations

- **Percent-Encoded Slash Path Confusion (`%2F` / `%2f`)**: When `r.URL.RawPath != ""`, segment scanning splits strictly on raw `/` boundaries before `url.PathUnescape`. A request to `/admin%2Fsecret` cannot smuggle into static route `/admin/secret`, while `/objects/team%2Flogo.png/meta` safely decodes `"team/logo.png"` as a single `:key` parameter.
- **Null-Byte Injection (`\x00` / `%00`)**: Rejected immediately at the router boundary with `400 Bad Request`.
- **Wildcard Dot-Segment Traversal (`..`)**: Catch-all routes (`*filepath` / `{filepath...}`) reject uncleaned `..` segments before handler invocation.
- **Open Redirect & Header Injection**: `Redirect`, `PermanentRedirect`, and `SlashRedirect` strip `\r`, `\n`, and `\x00` and neutralize `javascript:`, `data:`, `vbscript:`, `//`, and `/\` targets to `"/"`.
- **Request Body Exhaustion**: Wraps non-empty request bodies with `http.MaxBytesReader` (default `10 MiB`), while avoiding unnecessary wrapper allocations on `http.NoBody` requests.
- **Streaming Multipart Safety**: Method spoofing (`_method`) parses only `application/x-www-form-urlencoded` bodies and never calls `r.FormValue` eagerly on `multipart/form-data` streams.

## 2. WebSocket Threat Mitigations

- **Cross-Site WebSocket Hijacking (CSWSH)**: `DefaultWSUpgrader` enforces strict same-origin `Origin` host matching against `r.Host` by default unless `AllowedOrigins` or `CheckOrigin` is explicitly configured.
- **Pre-Upgrade Admission & Auth**: `WSOptions.AuthHook` and `MaxConcurrentConns` run **before** `101 Switching Protocols` socket hijacking, rejecting unauthorized or overloaded handshakes with standard `401` / `503` HTTP responses.
- **RFC 6455 Frame Integrity & Memory Caps**: Unmasked client frames and invalid RSV/control frames close immediately with `1002 Protocol Error`. Single and fragmented messages exceeding `MaxMessageBytes` close immediately with `1009 Message Too Big` before allocating oversized buffers.

## 3. TCP Threat Mitigations

- **Pre-Allocation Frame Bounds**: Both `LineFramer` and `LengthPrefixedFramer` check `MaxFrameBytes` **before** buffer allocation; a hostile 2 GiB length prefix (`0x7FFFFFFF`) or a newline-less byte flood terminates with `ErrTCPFrameTooLarge` without OOM.
- **Slow-Client & Descriptor Exhaustion**: `IdleTimeout`, `WriteTimeout`, `HandlerTimeout`, and `MaxConcurrentConns` bound per-socket memory and goroutines.

## 4. UDP Threat Mitigations

- **Spoofed-Peer Memory Exhaustion**: `UDPRouter` stores **zero per-peer state by default**. Applications needing peer state opt into `UDPPeerTable`, which enforces both a strict `maxPeers` LRU cap and entry TTL expiration.
- **UDP Reflection / Amplification Guard**: `UDPOptions.MaxResponseAmplification` (e.g., `3`) blocks `UDPContext.Reply` payloads exceeding `N * len(request)` (`ErrUDPAmplificationLimit`).
- **Pre-Dispatch Filtering & Integrity**: `SourceFilter` and `ValidationHook` inspect datagrams prior to route classification, and `DropOnOverload` sheds load non-blockingly when `MaxInFlight` workers are saturated.
