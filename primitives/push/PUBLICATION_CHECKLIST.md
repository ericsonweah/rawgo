# `rawgo-push` Release & Publication Readiness Checklist

## 1. Verified Local Release Candidate Criteria (`v0.1.0`)
- [x] **Zero Third-Party Dependencies**: `primitives/push/go.mod` contains only `module github.com/ericsonweah/rawgo/primitives/push` and `go 1.27` (`0` `require` directives, `0` `replace` directives).
- [x] **Standalone Isolation**: Builds, vets, passes `-race` tests, fuzz targets, and benchmarks in a temporary isolated directory with `GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0` and an empty `GOMODCACHE`.
- [x] **No Inter-Primitive Dependencies**: Does not import `rawgo-notify`, `rawgo-security`, `rawgo-jwt`, `rawgo-hash`, `rawgo-queue`, or `github.com/ericsonweah/rawgo/mvc`.
- [x] **Zero Import Side Effects**: Importing `github.com/ericsonweah/rawgo/primitives/push` starts zero goroutines, opens zero network sockets, and mutates zero global state.
- [x] **Published RFC Test Vectors**: Verified byte-for-byte against RFC 8291 §5 & Appendix A, RFC 8188 §3.1 & §3.2 (including Errata 5480), and RFC 8292 §2.4.
- [x] **Security & Redaction Hardening**: Socket-level SSRF & DNS-rebinding defense (`DestinationPolicy`), `::ffff:` IPv4-mapped IPv6 unmapping, redirect blocking, key-separation checks, and capability URL / secret redaction across `String()`, `GoString()`, `slog.LogValuer`, and provider error bodies.
- [x] **Dual Integration**: Consumed directly in an ordinary Go application (`examples/push-showcase`) and composed into `github.com/ericsonweah/rawgo/mvc` (`mvc/push_mvc.go`, `mvc/push_mvc_test.go`).

## 2. Unresolved Public Metadata & Live Browser Verification Notes
- **Local Candidate Module Path**: `github.com/ericsonweah/rawgo/primitives/push` (update to final public domain module path when authorized for external proxy publication).
- **License**: Local candidate MIT [`LICENSE`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/push/LICENSE) included; confirm final copyright holder string prior to external publication.
- **Live Vendor Push Services & Real Browser GUI**: Automated verification covers published RFC vectors and local TLS push-service fixtures. Live end-to-end delivery through vendor push services (`fcm.googleapis.com`, `updates.push.services.mozilla.com`, `web.push.apple.com`) requires outbound internet access and interactive browser permission grant in `examples/push-showcase`.
