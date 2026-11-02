# RawGo — Verification & Qualification Guide

## 1. Standalone Primitive Isolation Proof

To verify that every standalone primitive compiles, vets, and passes all tests from an isolated source copy outside the repository workspace with a fresh empty module cache and downloads disabled:

```sh
sh scripts/verify_isolation.sh
```

What this script enforces for each of the 15 primitives:
- Copies `primitives/<name>` to an isolated temporary directory (`mktemp -d`) with no sibling modules.
- Sets `GOMODCACHE` to a fresh empty directory.
- Sets `GOWORK=off`, `GOPROXY=off`, `GOSUMDB=off`, `GOTOOLCHAIN=local`, and `CGO_ENABLED=0`.
- Verifies `go.mod` contains zero `require` or `replace` directives.
- Runs `go list -deps -test -json ./...`, `go vet ./...`, `go build ./...`, and `go test ./...`.

---

## 2. Full Ecosystem Race & Negative-Path Suite

To run `go vet ./...` and `go test -race ./...` across all 15 primitives, `mvc`, `mvc/cmd/rawgo`, `examples/standalone-showcase`, and `examples/opsboard`, followed by the `rawgo verify-deps` dependency graph auditor:

```sh
sh scripts/verify_all.sh
```

---

## 3. Bounded Fuzzing Verification

To run bounded fuzzing on the configuration `.env` parser:

```sh
cd primitives/config
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -fuzz=FuzzParseDotEnv -fuzztime=3s ./...
```

---

## 4. Running & Inspecting the Flagship Reference App (`OpsBoard`)

```sh
cd examples/opsboard
GOWORK=off go run ./cmd/opsboard
```

Then open `http://127.0.0.1:8080/login` in a browser (or with JavaScript disabled) and sign in with:
- Email: `alice@ops.rawgo.local`
- Password: `AlicePassword!123`
