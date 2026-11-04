// Package cicd provides RawGo's zero-dependency, production-grade Continuous
// Integration, Continuous Delivery, and Deployment Automation primitive.
//
// Core capabilities:
//   - Declarative JSON and programmatic pipeline definitions with matrix expansion,
//     parameterized workflows, cycle detection, and deterministic topological DAG planning.
//   - Bounded concurrent DAG execution engine with retry/backoff, deadlines,
//     fail-fast or continue-on-error policies, manual approval gates, secret-redacting
//     logs, durable state recovery, and local + remote lease-based workers.
//   - Content-addressable SHA-256 artifact store with deduplication and quota enforcement,
//     scoped build caching, and Ed25519/HMAC-SHA256 SLSA-aligned build provenance attestations.
//   - Continuous delivery orchestration supporting environment locks, promotion gates,
//     Rolling, Blue-Green, and Canary deployment strategies, health verification,
//     and automatic rollback to the previous healthy release on failure.
//   - Constant-time HMAC-SHA256 repository webhook verification, branch/tag trigger
//     matching, and a self-contained vanilla HTML/CSS/JS operational dashboard.
package cicd
