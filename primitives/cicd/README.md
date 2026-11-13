# `rawgo-cicd` (`github.com/ericsonweah/rawgo/primitives/cicd` `v0.2.0`)

**`rawgo-cicd`** is RawGo's zero-dependency, production-grade Continuous Integration, Continuous Delivery, and Deployment Automation primitive. It provides declarative JSON and programmatic pipeline definitions, matrix expansion, deterministic topological DAG planning, bounded concurrent execution, manual approval gates, secret-redacting log buffers, content-addressable SHA-256 artifact storage, SLSA-aligned Ed25519/HMAC-SHA256 build provenance attestations, and Rolling/Blue-Green/Canary deployment orchestration with automatic rollback.

---

## 1. Architectural Identity & Non-Goals

- **100% Zero Third-Party Dependencies**: Built exclusively with the Go standard library (`bytes`, `cmp`, `context`, `crypto/ed25519`, `crypto/hmac`, `crypto/rand`, `crypto/sha256`, `crypto/subtle`, `encoding/hex`, `encoding/json`, `errors`, `fmt`, `html`, `maps`, `net/http`, `os`, `os/exec`, `path/filepath`, `slices`, `strings`, `sync`, `time`).
- **Complete Standalone Independence**: `go.mod` contains zero `require` or `replace` directives. `rawgo-cicd` never imports another RawGo primitive or RawGo MVC.
- **Explicit Trust Boundaries**:
  - In-process Go `TaskHandlerFunc`s and explicit-argv `exec.CommandContext` subprocesses run within the host OS process user boundary (not a kernel/VM sandbox).
  - The built-in `"exec"` action requires an explicit `[]string` command vector and never invokes `sh -c` implicitly, preventing shell command injection.

---

## 2. Core Capabilities

### A. Pipeline Definition, Matrix Expansion & Deterministic DAG Planning (`pipeline_and_dag.go`)
- **`PipelineSpec` & `TaskSpec`**: Declarative JSON (`ParsePipelineJSON`) or programmatic definitions with `Needs` DAG edges, `Matrix` cartesian expansion (`map[string][]string`), `IfParamEquals` / `ConditionFunc`, `Retries`, `RetryBackoff`, `Timeout`, `ContinueOnError`, `RequiresApproval`, and `CacheKey`.
- **`CompilePlan`**: Expands matrix templates into deterministic instances (e.g., `test[go=1.27,os=linux]`), rewires downstream `Needs` automatically, detects cycles (`ErrCycleDetected`) and missing dependencies (`ErrUnknownDependency`), and produces topological `Layers` (`[][]PlannedTask`).

### B. Execution Engine, Leases, Approval Gates & Secret Redaction (`engine_and_workers.go`)
- **`Engine.ExecutePipeline`**: Executes topological layers in parallel up to `MaxConcurrency`, supports `FailFast` or `ContinueOnError`, skips downstream tasks when required upstream dependencies fail, and resumes interrupted runs idempotently via `RunOptions.ResumeRun`.
- **Manual Approval Gates**: Tasks with `RequiresApproval: true` transition to `StatusAwaitingApproval` until `ApproveTask` or `RejectTask` is called, recording an `ApprovalRecord` audit trail.
- **`SecretScrubber`**: Automatically scrubs registered secret values (`[REDACTED]`) from all task logs and error outputs before persistence.
- **Durable State (`MemoryStateStore` & Atomic `FileStateStore`)**: Persists `PipelineRun` and per-task `TaskResult` records.

### C. Content-Addressable Artifacts, Build Cache & Provenance (`artifacts_cache_and_provenance.go`)
- **`ArtifactStore`**: Content-addressable (`sha256:<hex>`) blob store with automatic deduplication, quota enforcement (`ErrArtifactQuotaExceeded`), and SHA-256 verification on `Get` (`ErrArtifactCorrupted`).
- **`BuildCache`**: Concurrency-safe keyed cache (`SaveCache`, `RestoreCache`, `InvalidatePrefix`, `Stats`).
- **SLSA-Aligned Provenance**: `SignProvenanceHMAC` / `VerifyProvenanceHMAC` and `SignProvenanceEd25519` / `VerifyProvenanceEd25519`.

### D. Continuous Delivery, Strategies, Rollback & Webhooks (`deployments_and_triggers.go`)
- **`DeploymentManager`**: Environment concurrency locks (`ErrEnvironmentLocked`), promotion prerequisite verification (`ErrPromotionPrerequisiteFailed`), `StrategyRolling`, `StrategyBlueGreen`, and `StrategyCanary` step execution, `VerifyHealth`, and **automatic `Rollback` to the previous healthy version** on failure.
- **Webhooks & Dashboard**: Constant-time `VerifyWebhookSignature`, `TriggerFilter.Match`, and self-contained vanilla HTML/CSS/JS `DashboardHandler`.

---

## 3. Verification Commands

```bash
cd primitives/cicd
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v -race ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -bench=. -benchmem -run=^$ ./...
```
