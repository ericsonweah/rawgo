# RawGo — Verification & Qualification Guide

## 1. Standalone Primitive & Frontend Suite Isolation Proof (`68 Primitives + Frontend Suite`)

To verify that every standalone primitive compiles, vets, and passes all tests from an isolated source copy outside the repository workspace with a fresh empty module cache and downloads disabled — and that `@rawgo/frontend` (`v1.2.0`) and `@rawgo/reactive` (`v2.1.0`) satisfy their zero-dependency, export, Passkey, AI stream, i18n, and feature contracts in isolation:

```sh
sh scripts/verify_isolation.sh
```

What this script enforces:
- Copies each of the **68 standalone Go primitives** (`primitives/<name>`, including `primitives/auth`, `primitives/ai`, `primitives/search`, `primitives/i18n`, `primitives/feature`, `primitives/vector`, `primitives/pdf`, `primitives/image`, `primitives/unified`, `primitives/editor`, and `primitives/resilience`) into an isolated temporary directory (`mktemp -d`) with no sibling modules.
- Sets `GOMODCACHE` to a fresh empty directory and sets `GOWORK=off`, `GOPROXY=off`, `GOSUMDB=off`, `GOTOOLCHAIN=local`, and `CGO_ENABLED=0`.
- Verifies each primitive `go.mod` contains zero `require` or `replace` directives and its `go list -deps -test -json ./...` graph contains zero `golang.org/x/...` packages.
- Runs `go vet ./...`, `go build ./...`, and `go test ./...` in isolation for all 68 primitives.
- Copies `frontend/` to an isolated temporary directory with zero `node_modules` and executes `node tools/check-zero-deps.js` and `node tools/check-exports.js` for `@rawgo/reactive` (`v2.1.0`) plus `check-zero-deps.js`, `check-exports.js`, `test-auth-passkeys.mjs`, `test-ai-stream.mjs`, `test-i18n.mjs`, and `test-feature.mjs` for `@rawgo/frontend` (`v1.2.0`).

---

## 2. Full Ecosystem Race, Frontend Export, Dependency Audit & Release Rehearsal Suite (`137 Go Modules + Frontend Suite`)

To run `go vet ./...` and `go test -race ./...` across all **68 standalone primitives**, **`mvc`** (including `mvc/cmd/rawgo`), and all **68 reference applications** (`examples/*`, including `examples/auth-showcase`, `examples/ai-showcase`, `examples/search-showcase`, `examples/i18n-showcase`, `examples/feature-showcase`, `examples/vector-showcase`, `examples/pdf-showcase`, `examples/image-showcase`, `examples/unified-showcase`, `examples/editor-showcase`, `examples/resilience-showcase`, `examples/isomorphic-studio`, `examples/rawpress-forge`, and `examples/opsboard` — **137 Go modules** total), followed by the `@rawgo/frontend` + `@rawgo/reactive` checks and `rawgo verify-deps` + `rawgo audit` + `rawgo release-prepare --self-test`:

```sh
sh scripts/verify_all.sh
```

---

## 3. Standalone Frontend, CLI Audit & Release Rehearsal Commands

```sh
# Verify @rawgo/reactive v2.1.0 zero-dependency & 37 package export entrypoints
cd frontend/reactive && node tools/check-zero-deps.js && node tools/check-exports.js

# Verify @rawgo/frontend v1.2.0 zero-dependency, 24 package entrypoints, 29 #imports, PasskeyClient, AIStreamClient, I18nClient & FeatureClient
cd frontend && node tools/check-zero-deps.js && node tools/check-exports.js && node tools/test-auth-passkeys.mjs && node tools/test-ai-stream.mjs && node tools/test-i18n.mjs && node tools/test-feature.mjs

# Run the RawGo CLI dependency graph, enterprise security/handoff auditor, primitive self-tests & release rehearsal
cd mvc && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run ./cmd/rawgo verify-deps --root ..
cd mvc && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run ./cmd/rawgo audit --root ..
cd mvc && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run ./cmd/rawgo ai-inspect --self-test
cd mvc && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run ./cmd/rawgo search-inspect --self-test
cd mvc && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run ./cmd/rawgo i18n-inspect --self-test
cd mvc && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run ./cmd/rawgo feature-inspect --self-test
cd mvc && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run ./cmd/rawgo vector-inspect --self-test
cd mvc && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run ./cmd/rawgo pdf-inspect --self-test
cd mvc && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run ./cmd/rawgo image-inspect --self-test
cd mvc && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run ./cmd/rawgo release-prepare --root .. --self-test
```

---

## 4. Bounded Fuzzing Verification

To run bounded fuzzing on individual standalone primitives (examples):

```sh
cd primitives/auth && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -fuzz=FuzzWebAuthnCBORAndAuthData -fuzztime=3s .
cd primitives/ai && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -fuzz=FuzzSSEDecoder -fuzztime=3s .
cd primitives/search && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -fuzz=FuzzParseQueryAndHighlight -fuzztime=3s .
cd primitives/i18n && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -fuzz=FuzzAcceptLanguageAndICUFormat -fuzztime=3s .
cd primitives/feature && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -fuzz=FuzzEvaluateAndBucketing -fuzztime=3s .
cd primitives/vector && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -fuzz=FuzzQuantizeAndSimilarity -fuzztime=3s .
cd primitives/pdf && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -fuzz=FuzzPDFTextEscapingAndInspect -fuzztime=3s .
cd primitives/image && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -fuzz=FuzzStripJPEGMetadataAndImageTag -fuzztime=3s .
cd primitives/config && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -fuzz=FuzzParseDotEnv -fuzztime=3s ./...
cd primitives/unified && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -fuzz=FuzzClassifyPreface -fuzztime=3s ./...
cd primitives/editor && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -fuzz=FuzzMarkdownAndSanitizer -fuzztime=3s ./...
```

---

## 5. Running & Inspecting Flagship & New Reference Applications

### OpsBoard (`examples/opsboard` — Password, TOTP MFA, WebAuthn Passkeys & OAuth2 SSO)
```sh
cd examples/opsboard
GOWORK=off go run ./cmd/opsboard
```
Open `http://127.0.0.1:8080/login` in a browser (with JavaScript enabled or disabled) and sign in with:
- Email: `alice@ops.rawgo.local`
- Password: `AlicePassword!123` (or register/authenticate with a FIDO2 Passkey or OAuth2 PKCE SSO)

### Isomorphic Studio & Next-Frontier Showcases
```sh
cd examples/isomorphic-studio && GOWORK=off go run .
cd examples/auth-showcase && GOWORK=off go run .
cd examples/ai-showcase && GOWORK=off go run .
cd examples/search-showcase && GOWORK=off go run .
cd examples/i18n-showcase && GOWORK=off go run .
cd examples/feature-showcase && GOWORK=off go run .
cd examples/vector-showcase && GOWORK=off go run .
cd examples/pdf-showcase && GOWORK=off go run .
cd examples/image-showcase && GOWORK=off go run .
```
