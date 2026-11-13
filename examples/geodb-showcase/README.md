# examples/geodb-showcase

Standalone reference application consuming `github.com/ericsonweah/rawgo/primitives/geodb` directly without MVC. Demonstrates `EU-ONLY` / `US-ONLY` data-residency pinning at query compilation time, latency-aware read/write splitting, and Read-Your-Own-Writes causal consistency tokens (`MinLSN` + `HLCTimestamp`).
