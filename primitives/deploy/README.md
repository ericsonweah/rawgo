# `github.com/ericsonweah/rawgo/primitives/deploy`

Zero-dependency content-addressable OCI layer store, sandbox rootfs assembler, and Blue-Green / Canary rollout controller with automatic SLO rollback for Go.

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
