# `examples/ai-showcase` — Standalone `github.com/ericsonweah/rawgo/primitives/ai` Reference App

Demonstrates direct standalone usage of `github.com/ericsonweah/rawgo/primitives/ai` (`v0.1.0`) on Go's standard `net/http` without importing `github.com/ericsonweah/rawgo/mvc`:

- `POST /api/ai/generate` — Synchronous multi-provider generation (`gemini-3.8-flash` default when `GEMINI_API_KEY` is set, offline `DeterministicProvider` fallback).
- `POST /api/ai/stream` — Incremental W3C Server-Sent Events (`text/event-stream`) via `ai.WriteSSEResponse`, compatible with `@rawgo/frontend/ai` (`AIStreamClient`).
- `POST /api/ai/triage` — Generic reflection-driven JSON Schema structured output via `ai.GenerateStructured[TriageDecision]`.
- `POST /api/ai/agent` — Bounded multi-turn tool execution via `ai.RunToolLoop` preserving `thought` `signature` steps.
- `GET /healthz` — Active provider list and atomic `BudgetTracker` snapshot.

## Verification

```sh
GOWORK=off GOPROXY=off CGO_ENABLED=0 GOTOOLCHAIN=local go test -race -v ./...
```
