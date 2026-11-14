# `github.com/ericsonweah/rawgo/primitives/deploy` (`v0.4.0`)

Zero-dependency content-addressable OCI layer store, sandbox rootfs assembler, Blue-Green / Canary rollout controller with automatic SLO rollback, health-gated rolling canary generation supervisor (`RollingCanarySupervisor`), zero-downtime TLS/mTLS certificate rotator, online snapshot retention pruner, and containerless production ops bundle synthesizer for Go.

## Capabilities

- **Content-Addressable OCI Layer & Manifest Store (`LayerStore`, `BuildLayerFromFiles`, `BuildManifest`)**:
  - Builds reproducible `tar+gzip` OCI image layers (`application/vnd.oci.image.layer.v1.tar+gzip`) with dual SHA-256 compressed digest and uncompressed `DiffID`.
  - Verifies content-addressable blobs (`VerifyBlob`), extracts layers (`ExtractLayerToMap`), and assembles multi-layer root filesystems (`AssembleRootFS`).
- **Sandbox & Resource Isolation Profiles (`SandboxSpec`, `ResourceQuota`)**:
  - Enforces environment variable allowlists, working directory boundaries, and CPU/memory/file-descriptor quota specifications.
- **Blue-Green & Canary Rollout State Machine (`RolloutController`, `NewDurableRolloutController`)**:
  - Progressive canary weight shifting (`[10, 25, 50, 100]`), instant Blue-Green slot promotion (`PromoteBlueGreen`), and automatic zero-downtime SLO rollback (`EvaluateSLO`) on error-rate or P99 latency breaches.
- **Versioned `rawx.profile/v1` Multi-Ecosystem Catalog (`BuiltinProfileCatalog`, `ResolveProfilePreset`, `NewStaticReleaseHandler`)**:
  - First-class built-in deployment profiles across 9 ecosystems (`rawgo-service/v1`, `static-edge/v1`, `wasi-worker/v1`, `node-ssr/v1`, `php-web/v1`, `oci-container/v1`, `rawpress-fcgi/v1`, `rawphp-bridge/v1`, `rawpy-bridge/v1`), immutable `ReleaseLayout` atomic symlink staging/activation/rollback with schema compatibility guards, Ed25519 artifact signing (`SignArtifactEd25519` / `VerifyArtifactEd25519`), and traversal-hardened static SPA/asset serving (`NewStaticReleaseHandler`).
- **Linux Kernel & MicroVM Untrusted Isolation Specs (`ProbeHostCapabilities`, `EvaluateUntrustedAdmission`, `ApplyCgroupV2Limits`, `BuildLinuxOCIRuntimeSpec`, `BuildFirecrackerMicroVMSpec`, `WriteIsolationBundle`)**:
  - Probes host isolation substrates, enforces fail-closed untrusted build/workload admission, applies unified Linux `cgroupv2` limits (`memory.max`, `memory.swap.max=0`, `cpu.max`, `pids.max`, `io.max`), and synthesizes OCI Runtime Spec `1.1.0` (`config.json` with 6 namespaces, rootless UID/GID mappings, read-only rootfs, zero Linux capabilities, and default-deny `SCMP_ACT_ERRNO` `seccomp-BPF` allowlists) plus Firecracker microVM (`vm_config.json` + `jailer.json`) bundles.
- **Zero-Downtime Dynamic TLS 1.3 & mTLS Certificate Rotator (`DynamicCertRotator`, `CertRotationSnapshot`)** (`v0.3.0`):
  - Lock-free `sync/atomic.Pointer` swaps over validated X.509 server keypairs and optional client CA pools (`ReloadFromPEM`, `ReloadFromFiles`), rejecting expired leaf certificates while keeping the active bundle intact.
  - Wires both `GetCertificate` and `GetConfigForClient` via `TLSConfig(base)` so server certificates, `ClientCAs`, and `ClientAuth` rotate per TLS 1.3 handshake with zero mutex locks, zero heap allocations on `GetCertificate`, and zero `net.Listener` restarts.
  - Reports RFC 8705 (`x5t#S256` raw base64url SHA-256) leaf thumbprints (`LeafThumbprintSHA256`), rotation counters (`Snapshot`), and proactive renewal windows (`NeedsRenewal`).
- **Online Database Snapshot Retention Pruner (`PruneSnapshotFiles`, `SnapshotPruneResult`)** (`v0.3.0`):
  - Deterministically orders database snapshots by modification time (tie-broken lexicographically by filename), ignores symlinks and `.tmp`/hidden staging files, retains the newest `keepLast` backups, and reports reclaimed bytes.
- **Turnkey Containerless Production Ops Bundle Synthesizer (`SynthesizeProductionBundle`, `VerifyProductionBundle`)** (`v0.3.0`):
  - Synthesizes injection-safe, hardened Linux `systemd` service + online SQLite backup `.service`/`.timer` units, valid macOS `launchd` `.plist` supervision manifests, `0600` sorted `.env.example` templates with zero hardcoded secrets, and deterministic `rawgo.ops.bundle/v1` `BUNDLE_MANIFEST.json` signed and verified with Ed25519 (`SignArtifactEd25519` / `VerifyArtifactEd25519`).
- **Health-Gated Rolling Canary Supervisor (`RollingCanarySupervisor`, `CanaryDriver`, `EvaluateCanaryWindow`)** (`v0.4.0`):
  - Drives in-process or out-of-process `SCM_RIGHTS` generation rollouts (`ExecuteRollout`) across explicit auditable states (`IDLE`, `VERIFYING_BUNDLE`, `STARTING_CANDIDATE`, `PROBING_READINESS`, `OBSERVING_SLO`, `CUTTING_OVER`, `DRAINING_PREVIOUS`, `PROMOTED`, `ROLLED_BACK`) using pure stdlib functional hooks (`CanaryDriver`) and built-in HTTP/TCP readiness probes (`NewHTTPReadinessProbe`, `NewTCPReadinessProbe`).
  - Performs optional pre-flight Ed25519 bundle verification (`VerifyProductionBundle`) before candidate startup, enforces statistical basis-point error rate and nearest-rank `P50`/`P95`/`P99` latency SLO bounds (`CanarySLOPolicy`, `EvaluateCanaryWindow`), automatically invokes `AbortCandidate` into `ROLLED_BACK` with active generation unchanged on any breach, and exposes lock-safe transition audit snapshots (`Snapshot`).
