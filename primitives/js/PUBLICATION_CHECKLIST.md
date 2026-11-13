# Publication & Release Readiness Checklist (`github.com/ericsonweah/rawgo/primitives/js`)

| Gate | Requirement | Status | Evidence |
|---|---|---|---|
| **1. Zero Third-Party Dependencies** | `go.mod` has zero `require`/`replace`; browser assets use vanilla JS & native Web APIs only | **PASS** | `primitives/js/go.mod`, `rawgo verify-deps` |
| **2. Isolated Temp-Dir Verification** | Copies `primitives/js` outside workspace and runs `go test` with `GOWORK=off GOPROXY=off CGO_ENABLED=0` and empty `GOMODCACHE` | **PASS** | `scripts/verify_isolation.sh` |
| **3. Browser Use Without Go** | `rawgo-js.mjs` and `rawgo-js.iife.js` work directly in static HTML (`examples/js-showcase/static/index.html`) | **PASS** | `examples/js-showcase/static/index.html`, `TestBrowserHarnessInHeadlessChrome` |
| **4. Real-Browser Verification** | Executes 11 browser test suites + 5 benchmarks in Headless Chrome (`156.0`) | **PASS** | `primitives/js/browser_test.go` (`11/11 PASS`) |
| **5. Security & CSP Hardening** | Zero `eval`/`new Function`; allowlist HTML/URL sanitizer; prototype-pollution protection; SRI & CSP hashes | **PASS** | `primitives/js/SECURITY.md`, `primitives/js/js_test.go` |
| **6. Accessibility Verification** | ARIA live announcements, `422` field error binding (`aria-invalid` + `aria-describedby`), focus routing, reduced motion | **PASS** | `primitives/js/ACCESSIBILITY.md`, `test-suite.mjs` |
| **7. Standalone & MVC Integration** | Consumed directly by `examples/js-showcase` and integrated into `mvc` (`mvc/js_mvc.go`) | **PASS** | `examples/js-showcase/main_test.go`, `mvc/js_mvc_test.go` |

## Remaining Public Metadata Before External Publishing

Per `AGENTS.md`, no public Git remote or public Go module domain has been authorized yet:
- Module path is currently `github.com/ericsonweah/rawgo/primitives/js` (`v1.0.0` candidate).
- Before external publication, replace `github.com/ericsonweah/rawgo/primitives/js` with the user-designated public module domain.
