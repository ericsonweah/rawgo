# RawGo Flagship Application: Global Threat-Intelligence Graph, LSM Storage, Aho-Corasick DPI & Shamir KMS Mesh (`examples/sovereign-cyber-defense`)

`examples/sovereign-cyber-defense` is a 100% zero-third-party-dependency global threat-intelligence property graph, deep packet inspection, Log-Structured Merge-Tree storage, and Shamir threshold KMS platform uniting 7 RawGo primitives:

1. **`primitives/graph`**: Property graph engine with variable-length Cypher pattern queries (`ExecuteCypher`), weighted Dijkstra lateral-movement shortest paths (`ShortestPathDijkstra`), and iterative `PageRank`.
2. **`primitives/automata`**: Aho-Corasick multi-pattern failure automaton (`BuildAhoCorasick`) and Blumer $O(N)$ Suffix Automaton longest common payload substring (`BuildSuffixAutomaton`, `LongestCommonSubstring`).
3. **`primitives/gossip`**: Hayashibara $\Phi$-accrual failure detector (`PhiAccrualDetector`), SWIM membership refutation, and 16-bucket SHA-256 Merkle anti-entropy reconciliation (`AntiEntropyStore`).
4. **`primitives/lsm`**: Log-Structured Merge-Tree key-value store (`Open`, `Put`, `Get`) with Bloom filters, prefix-compressed SSTables, leveled compaction, and WAL crash recovery.
5. **`primitives/sharding`**: Mirrokni bounded-load consistent hashing ring (`LocateBounded`) and Highest Random Weight (HRW) Rendezvous partition rebalancing (`PlanRebalance`).
6. **`primitives/vault`**: GF($2^8$) 3-of-5 Shamir's Secret Sharing seal/unseal lifecycle (`Initialize`, `SubmitUnsealShare`) and multi-epoch envelope KMS key rotation (`EncryptEnvelope`, `RotateKey`, `RewrapEnvelope`).
7. **`primitives/nexosjs` (v0.2.0)**: Nested layout hierarchy (`/clusters/:clusterId/{threat-graph,dpi-automata,shamir-vault}`) with partial leaf layout diffing.

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
