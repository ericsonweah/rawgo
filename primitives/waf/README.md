# `github.com/ericsonweah/rawgo/primitives/waf`

Zero-dependency eBPF/BPF-style bytecode packet/request filter VM, OWASP CRS-style L7 Web Application Firewall (WAF) lexical taint analyzer, JA3/TLS & HTTP/2 client fingerprint scorer, and token-bucket behavioural tarpit shield for Go.

## Capabilities

- **BPF-Style Bytecode Filter VM (`BPFProgram`, `BPFInstruction`, `CompileBPFRule`)**:
  - Deterministic register/scratch VM (`OpLoadField`, `OpLoadHeader`, `OpJumpEq`, `OpJumpContains`, `OpJumpGT`, `OpAddScore`, `OpRetVerdict`) with bounded instruction metering.
- **OWASP CRS-Style Lexical Taint Analyzer (`AnalyzeTaint`)**:
  - Multi-pass URL/entity normalization + lexical detection for SQL Injection (`SQLi`), Cross-Site Scripting (`XSS`), Server-Side Request Forgery (`SSRF`), Path Traversal (`LFI`), and Command Injection (`RCE`).
- **JA3/TLS & HTTP/2 Fingerprint Scoring (`ScoreClientFingerprint`)**:
  - Computes canonical JA3 strings and hashes from TLS handshake metadata + HTTP/2 settings and flags TLS/User-Agent mismatches and scanner signatures.
- **Token-Bucket Tarpit & HTTP Middleware (`Shield`)**:
  - Anomaly threshold scoring (`VerdictAllow`, `VerdictChallenge`, `VerdictTarpit`, `VerdictBlock`), progressive tarpit delay computation, and structured attack telemetry for `/_rawgo/inspector`.
