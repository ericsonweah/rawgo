# `github.com/ericsonweah/rawgo/primitives/waf` (`v0.2.0`)

Zero-dependency eBPF/BPF-style bytecode packet/request filter VM, **Zero-ReDoS Libinjection-Style Lexical SQLi & XSS Engine**, OWASP CRS Inbound/Outbound Anomaly Middleware, JA3/JA4/TLS & HTTP/2 client fingerprint scorer, Aho-Corasick multi-pattern automaton, Kolmogorov NCD anomaly scorer, and token-bucket tarpit shield for Go `1.27+`.

## Capabilities

- **Zero-ReDoS Libinjection-Style Lexical SQLi & XSS Engine (`TokenizeSQL`, `AnalyzeSQLiLexical`, `AnalyzeXSSLexical`)**:
  - Strictly linear $O(n)$ finite-state SQL lexer & token-folding engine folding comments (`/**/1`, `--`, `#`), unwrapping MySQL executable comments (`/*!50000 ... */`), handling string escapes and hex/binary literals, and matching structural <=5-token fingerprints (`s&1c`, `1UEok`, `s;Kkn`, `s&(Ef`, `s&f(1`) across unquoted/single-quote/double-quote contexts with **zero `regexp` backtracking**.
  - Context-aware HTML/JS attribute, event-handler (`onerror=`, `<svg/onload=`), dangerous URI scheme (`javascript:`, `vbscript:`, `data:text/html`), DOM sink, and template-injection (`{{...}}`, `${...}`) lexical XSS analyzer with multi-pass URL/HTML-entity/JS-escape normalization.
- **Inbound/Outbound Anomaly-Scoring CRS Middleware (`AnomalyPolicy`, `WAFInspectionVerdict`, `NewAnomalyWAFMiddleware`)**:
  - Combines lexical SQLi/XSS, multi-encoded path-traversal canonicalization (`CanonicalizeAndCheckPathTraversal`), streaming JSON depth/key/string limits, sliding-window per-client IP and JA-fingerprint burst rate scoring, CRS 951xxx outbound SQL-error/private-key leak suppression, and structured `WAFInspectionVerdict` audit callbacks.
- **BPF-Style Bytecode Filter VM, Aho-Corasick Scanner, Kolmogorov NCD & Tarpit Shield (`BPFProgram`, `AhoCorasickThreatScanner`, `ScorePayloadKolmogorovNCDAnomaly`, `Shield`)**:
  - Deterministic register/scratch VM with bounded instruction metering, single-pass Aho-Corasick failure automaton, Lempel-Ziv NCD complexity anomaly detection, and progressive token-bucket tarpitting.
