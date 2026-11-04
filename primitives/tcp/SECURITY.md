# Security & Threat Model (`rawgo-tcp`)

## 1. Threat Model & Protections Implemented by `rawgo-tcp`

| Threat / Attack Vector | `rawgo-tcp` Mitigation |
|---|---|
| **Pre-allocation OOM / Giant Frame Header** | `EnvelopeFramer`, `LengthPrefixedFramer`, and `LineFramer` validate declared frame lengths against `MaxFrameBytes` (and `PreAuthMaxFrameBytes` before authentication) using 64-bit overflow-safe arithmetic **before** allocating payload memory (`ErrFrameTooLarge`). |
| **Gzip Compression Bomb (Zip Bomb)** | `DecodeEnvelope` wraps compressed payloads in `io.LimitReader(gr, maxDecompressedBytes+1)` and aborts immediately with `ErrFrameTooLarge` if decompressed output exceeds `MaxFrameBytes`. |
| **Slowloris / Trickle Frame Stalling** | `Server` separates `IdleTimeout` (waiting for the first byte via `Peek(1)`) from a strict, non-resetting `FrameReadTimeout` applied once the first byte of a frame arrives. A peer trickling 1 byte at a time cannot extend the frame deadline and is disconnected (`SlowPeerDisconnects`). |
| **Truncated Frame / Abrupt Disconnect Injection** | `LengthPrefixedFramer`, `LineFramer`, and `EnvelopeFramer` distinguish clean `io.EOF` at a frame boundary from `io.EOF` mid-header, mid-body, or before a line delimiter (`ErrTruncatedFrame`), preventing half-transmitted commands from executing. |
| **Line Delimiter / Frame-Splitting Injection** | `LineFramer.WriteFrame` rejects outbound payloads containing an unescaped delimiter byte (`ErrMalformedFrame`). |
| **TLS Downgrade & Unverified Peer Spoofing** | `TLSConfig` enforces `MinVersion >= tls.VersionTLS12` (TLS 1.2/1.3), verifies hostname (`ServerName`), supports mutual TLS (`tls.RequireAndVerifyClientCert`), and extracts verified X.509 identity (`ExtractTLSIdentity`: CN, SANs, URIs, SHA-256 fingerprint) before route execution. |
| **Accidental Plaintext in Production** | When `ProductionMode: true` and `TLS == nil`, `Validate()` rejects startup unless `AllowInsecurePlaintext: true` is explicitly configured. |
| **Single-Host / Handshake Exhaustion** | Enforces `MaxConns`, `MaxConnsPerIP`, `MaxPendingHandshakes`, `MaxInFlightPerConn`, `MaxQueuedWriteBytes`, and bounded-key `RateLimiter`. |
| **Sensitive Metadata Leakage** | `RedactSensitiveMeta` automatically masks `authorization`, `token`, `secret`, `password`, `api_key`, `credential`, and `cookie` keys (`"[REDACTED]"`) before invoking `EventHook`. |

---

## 2. Deployment & Infrastructure Responsibilities

`rawgo-tcp` operates at the application and socket layer. Production deployments remain responsible for:
- **Volumetric L3/L4 SYN Flood & DDoS Mitigation:** Kernel SYN cookies, firewall rules, and upstream network DDoS protection.
- **OS File Descriptor Limits:** Configuring `ulimit -n` / systemd `LimitNOFILE` above `ServerConfig.MaxConns`.
- **Private Key Storage:** Protecting TLS private keys on disk (`0600` permissions) or injecting PEM material from a secrets manager into `DynamicCertReloader`.
