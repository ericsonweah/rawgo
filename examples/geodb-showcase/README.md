# examples/geodb-showcase

Standalone reference application consuming `rawgo.local/primitives/geodb` directly without MVC. Demonstrates `EU-ONLY` / `US-ONLY` data-residency pinning at query compilation time, latency-aware read/write splitting, and Read-Your-Own-Writes causal consistency tokens (`MinLSN` + `HLCTimestamp`).
