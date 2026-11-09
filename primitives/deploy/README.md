# `rawgo.local/primitives/deploy`

Zero-dependency content-addressable OCI layer store, sandbox rootfs assembler, and Blue-Green / Canary rollout controller with automatic SLO rollback for Go.

## Capabilities

- **Content-Addressable OCI Layer & Manifest Store (`LayerStore`, `BuildLayerFromFiles`, `BuildManifest`)**:
  - Builds reproducible `tar+gzip` OCI image layers (`application/vnd.oci.image.layer.v1.tar+gzip`) with dual SHA-256 compressed digest and uncompressed `DiffID`.
  - Verifies content-addressable blobs (`VerifyBlob`), extracts layers (`ExtractLayerToMap`), and assembles multi-layer root filesystems (`AssembleRootFS`).
- **Sandbox & Resource Isolation Profiles (`SandboxSpec`, `ResourceQuota`)**:
  - Enforces environment variable allowlists, working directory boundaries, and CPU/memory/file-descriptor quota specifications.
- **Blue-Green & Canary Rollout State Machine (`RolloutController`)**:
  - Progressive canary weight shifting (`[10, 25, 50, 100]`), instant Blue-Green slot promotion (`PromoteBlueGreen`), and automatic zero-downtime SLO rollback (`EvaluateSLO`) on error-rate or P99 latency breaches.
