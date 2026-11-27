# Changelog — `rawgo-cicd` (`github.com/ericsonweah/rawgo/primitives/cicd`)

## `v0.2.0` (2026-11-04)

- Initial production release of `github.com/ericsonweah/rawgo/primitives/cicd` (`v0.2.0`) as RawGo's 32nd standalone zero-dependency primitive.
- Added declarative JSON and programmatic pipeline definitions (`PipelineSpec`, `TaskSpec`), cartesian `Matrix` expansion, cycle detection (`ErrCycleDetected`), and Kahn topological layer planning (`CompilePlan`).
- Added bounded concurrent DAG execution engine (`Engine.ExecutePipeline`) with retry/backoff, timeouts, conditional execution, manual approval gates (`ApproveTask` / `RejectTask`), `SecretScrubber`, worker leases (`AcquireLease`, `HeartbeatLease`), and durable state stores (`MemoryStateStore`, `FileStateStore`).
- Added content-addressable SHA-256 `ArtifactStore` with deduplication and quota enforcement, `BuildCache`, and SLSA-aligned provenance signing/verification (`SignProvenanceHMAC`, `SignProvenanceEd25519`).
- Added `DeploymentManager` supporting environment locks, promotion gates, `StrategyRolling`, `StrategyBlueGreen`, and `StrategyCanary`, health verification, and automatic rollback, plus `VerifyWebhookSignature` and `DashboardHandler`.
