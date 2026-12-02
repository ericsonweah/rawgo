// Package gossip provides an epidemic SWIM membership, Hayashibara Phi-Accrual
// failure detection, and Merkle-bucket anti-entropy replication primitive for Go
// with 100% zero third-party dependencies.
//
// # Architecture
//
//   - SWIM Membership & Failure Detection: Direct UDP ("RGS1") PING/ACK probes with
//     indirect PING-REQ(k) relays, suspicion windows, incarnation-number refutation,
//     dead-peer retention reaping, and optional constant-time HMAC-SHA256 authentication.
//   - Hayashibara Phi-Accrual Detector: Sliding-window inter-arrival distribution tracking
//     computing continuous suspicion levels phi(t) = -log10(P_later(t)).
//   - Push-Pull Merkle Anti-Entropy ("RGST1"): 16-bucket incremental SHA-256 Merkle tree
//     exchanging only divergent key-value/tombstone buckets over bounded TCP streams.
package gossip
