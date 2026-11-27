# github.com/ericsonweah/rawgo/primitives/geodb

Standalone zero-dependency Multi-Region Geo-Distributed SQL/Document Partition Placement, Sovereignty Zone Residency Compiler, and Latency-Aware Causal Read-Replica Router for RawGo.

## Capabilities
- **Hybrid Logical Clock (`HLC`) & Causal Consistency Tokens (`hlc_and_causal.go`)**: Monotonic `HLCClock`, `HLCTimestamp`, and `CausalToken` (`MinLSN` + `MinHLC`) guaranteeing Read-Your-Own-Writes across geo-distributed read replicas.
- **Data-Residency Pinning & Latency-Aware Read/Write Splitting (`placement_and_router.go`)**: Enforces `EU-ONLY`, `US-ONLY`, `APAC-ONLY`, and `GLOBAL` sovereignty zones at query compilation time (`ErrDataSovereigntyViolation`), routes writes to the sovereign primary, routes reads to the lowest-latency healthy replica that satisfies the caller's `CausalToken`, and automatically fences lagging replicas (`UsedCausalFallbackToPrimary`).
