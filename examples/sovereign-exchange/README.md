# RawGo Sovereign FinTech Exchange, Clearinghouse & Treasury Platform (`examples/sovereign-exchange`)

Flagship institutional FinTech application built 100% on zero-third-party-dependency RawGo primitives:

1. **Multi-Symbol LMAX Disruptor Lock-Free Limit-Order Book (`primitives/disruptor`)**:
   - Sub-microsecond price-time priority matching (`BTC-USD`, `ETH-USD`), L2 depth snapshots, and VWAP calculation.
2. **Instant Double-Entry Clearinghouse & Merkle-Patricia StateRoot (`primitives/ledger`)**:
   - Atomic maker/taker fee settlement (`10 bps` maker, `20 bps` taker) into balanced double-entry accounts with cryptographic state-root commitments.
3. **Beaver-Triple MPC Dark-Pool Crossing & R1CS/QAP Zero-Knowledge Proof-of-Solvency (`primitives/mpc`, `primitives/zkp`, `primitives/vault`)**:
   - 3-party secret-shared Beaver-triple multiplication for confidential block trade notional calculation and succinct R1CS/QAP polynomial divisibility proofs for institutional reserve solvency.
4. **MiCA (`EU-ONLY`) & SEC/CFTC (`US-ONLY`) Sovereign GeoDB Router & Transactional CDC (`primitives/geodb`, `primitives/schemareg`)**:
   - Query-compilation-time data residency enforcement, HLC/LSN `CausalToken` Read-Your-Own-Writes replica fencing, and `FULL_TRANSITIVE` v1 $\rightarrow$ v2 settlement CDC WAL mining.
5. **Institutional SCIM 2.0 / SAML 2.0 Onboarding, KYC GDPR Art. 17 Crypto-Shredding & 3f+1 PBFT Finality (`primitives/iam`, `primitives/auth`, `primitives/compliance`, `primitives/bft`, `primitives/waf`)**
6. **NexosJS v0.2.0 Live Trading Terminal (`primitives/nexosjs`)**:
   - Nested layouts (`root` $\rightarrow$ `desk-shell`), parallel slots (`@sidebar`, `@risk-inspector`), out-of-order streaming suspense (`B2` L2 VWAP flushing ahead of `B1` ZKP Solvency proof), RSC Flight wire stream, and R1.49 circuit-breaker epoch fencing.

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
