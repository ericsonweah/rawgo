# Sovereign 5G/6G Core Network, E.164 Intelligence, QUIC 1-RTT & Service Mesh Platform (`examples/sovereign-telco-5g`)

`sovereign-telco-5g` is Flagship Application #18 in the RawGo ecosystem, uniting **8 standalone RawGo primitives** (`primitives/phone`, `primitives/quic`, `primitives/servicemesh`, `primitives/netcalc`, `primitives/gossip`, `primitives/sharding`, `primitives/router`, and `primitives/view`) into a zero-third-party-dependency 3GPP Rel-18 5G Standalone (SA) / 6G Core Network control plane.

## Capabilities Demonstrated

1. **52-Region E.164 Subscriber Intelligence, Emergency Detection & AUSF OTP Attestation (`primitives/phone`)**:
   - Normalizes subscriber MSISDNs into canonical E.164 format (`+14155552671`), detects emergency short codes (`911`), runs stateful eSIM provisioning OTP verification challenges, and issues/verifies HMAC-SHA256 attestation tokens.
2. **RFC 9000 QUIC 1-RTT Control-Plane Framing & Packet Header Protection (`primitives/quic`)**:
   - Encodes/decodes RFC 9000 2-bit prefixed variable-length integers, serializes `StreamFrame` + `AckFrame` PFCP session payloads, and seals/opens 1-RTT short-header packets with AEAD + packet-number header protection masks.
3. **xDS Service Mesh Control Plane, P2C + Peak-EWMA UPF Selection & Shadow Mirroring (`primitives/servicemesh`)**:
   - Publishes versioned xDS UPF endpoint snapshots, automatically ejects degraded UPF nodes after consecutive 5xx failures, routes Nnrf/PFCP requests across healthy UPFs via Power-of-Two-Choices (P2C) + Peak-EWMA latency scoring, and mirrors 100% of control traffic to a shadow telemetry tap.
4. **5G Network Slice QoS: Min-Plus Network Calculus PBOO & Parekh-Gallager WFQ (`primitives/netcalc`)**:
   - Computes Le Boudec & Thiran's *Pay-Bursts-Only-Once (PBOO)* end-to-end delay bound across gNodeB DU/CU, Xn backhaul, and UPF N6 hops, and schedules multi-slice packets (`URLLC`, `eMBB`, `mMTC`) using virtual-time Weighted Fair Queueing.
5. **Hayashibara $\Phi$-Accrual gNodeB Heartbeat, SWIM Refutation & 16-Bucket Merkle UDM Anti-Entropy (`primitives/gossip`)**:
   - Monitors gNodeB sector liveness continuously via $\Phi$-accrual, refutes false suspicion on AMF nodes, and reconciles subscriber UDM state across replicas via 16-bucket Merkle anti-entropy digests.
6. **Bounded-Load Consistent Hash Ring AMF Shard Assignment (`primitives/sharding`)**:
   - Assigns subscriber IMSIs to Access and Mobility Management Function (AMF) shards while respecting Google's $(1+\varepsilon)$ bounded-load capacity factor.

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
