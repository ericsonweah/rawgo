# RawGo — Verification & Qualification Guide

## 1. Standalone Primitive & Frontend Suite Isolation Proof (`61 Primitives + Frontend Suite`)

To verify that every standalone primitive compiles, vets, and passes all tests from an isolated source copy outside the repository workspace with a fresh empty module cache and downloads disabled — and that `@rawgo/frontend` and `@rawgo/reactive` satisfy their zero-dependency and export contracts in isolation:

```sh
sh scripts/verify_isolation.sh
```

What this script enforces:
- Copies each of the **61 standalone Go primitives** (`primitives/<name>`, including `primitives/unified`, `primitives/editor`, and `primitives/resilience`) into an isolated temporary directory (`mktemp -d`) with no sibling modules.
- Sets `GOMODCACHE` to a fresh empty directory and sets `GOWORK=off`, `GOPROXY=off`, `GOSUMDB=off`, `GOTOOLCHAIN=local`, and `CGO_ENABLED=0`.
- Verifies each primitive `go.mod` contains zero `require` or `replace` directives and its `go list -deps -test -json ./...` graph contains zero `golang.org/x/...` packages.
- Runs `go vet ./...`, `go build ./...`, and `go test ./...` in isolation for all 61 primitives.
- Copies `frontend/` to an isolated temporary directory with zero `node_modules` and executes `node tools/check-zero-deps.js` and `node tools/check-exports.js` for both `@rawgo/reactive` (`v2.1.0`) and `@rawgo/frontend` (`v1.0.0`).

---

## 2. Full Ecosystem Race, Frontend Export & Dependency Audit Suite (`123 Go Modules + Frontend Suite`)

To run `go vet ./...` and `go test -race ./...` across all **61 standalone primitives**, **`mvc`** (including `mvc/cmd/rawgo`), and all **61 reference applications** (`examples/*`, including `examples/unified-showcase`, `examples/editor-showcase`, `examples/resilience-showcase`, `examples/isomorphic-studio`, `examples/rawpress-forge`, and `examples/opsboard` — **123 Go modules** total), followed by the `@rawgo/frontend` + `@rawgo/reactive` zero-dependency/export checks and `rawgo verify-deps` + `rawgo audit`:

```sh
sh scripts/verify_all.sh
```

---

## 3. Standalone Frontend & CLI Audit Commands

```sh
# Verify @rawgo/reactive v2.1.0 zero-dependency & 37 package export entrypoints
cd frontend/reactive && node tools/check-zero-deps.js && node tools/check-exports.js

# Verify @rawgo/frontend v1.0.0 zero-dependency, 20 package entrypoints, 25 #imports & root surface
cd frontend && node tools/check-zero-deps.js && node tools/check-exports.js

# Run the RawGo CLI dependency graph & enterprise security/handoff auditor
cd mvc && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run ./cmd/rawgo verify-deps --root ..
cd mvc && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run ./cmd/rawgo audit --root ..
```

---

## 4. Bounded Fuzzing Verification

To run bounded fuzzing on individual standalone primitives (examples):

```sh
cd primitives/config && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -fuzz=FuzzParseDotEnv -fuzztime=3s ./...
cd primitives/unified && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -fuzz=FuzzClassifyPreface -fuzztime=3s ./...
cd primitives/editor && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -fuzz=FuzzMarkdownAndSanitizer -fuzztime=3s ./...
```

---

## 5. Running & Inspecting Flagship Reference Applications

### OpsBoard (`examples/opsboard`)
```sh
cd examples/opsboard
GOWORK=off go run ./cmd/opsboard
```
Open `http://127.0.0.1:8080/login` in a browser (with JavaScript enabled or disabled) and sign in with:
- Email: `alice@ops.rawgo.local`
- Password: `AlicePassword!123`

### Isomorphic Studio (`examples/isomorphic-studio`), Unified Showcase & Editor Showcase
```sh
cd examples/isomorphic-studio && GOWORK=off go run .
cd examples/unified-showcase && GOWORK=off go run .
cd examples/editor-showcase && GOWORK=off go run .
```
