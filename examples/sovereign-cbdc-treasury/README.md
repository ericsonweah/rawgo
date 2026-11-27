# Sovereign Central Bank Digital Currency (CBDC), RTGS Clearing & Confidential Liquidity Platform (`examples/sovereign-cbdc-treasury`)

**Flagship Application #27** in the RawGo ecosystem: a zero-third-party-dependency Central Bank Digital Currency (CBDC), Real-Time Gross Settlement (RTGS) Merkle ledger, Bulletproofs confidential tranche range-proof verifier, cross-border FX limit order book with Almgren-Chriss execution, Reed-Solomon archival cold storage, and multi-CBDC mBridge BFT settlement platform.

## Composed RawGo Standalone Primitives

1. **`primitives/ledger`**: Double-entry RTGS wholesale clearing (`FED-RESERVE-MASTER`, `ECB-TARGET2-MASTER`, `JPM-TIER1-RESERVE`) with cryptographic SHA-256 Sparse Merkle Tree account inclusion proofs.
2. **`primitives/ipa`**: Recursive $O(\log_2 n)$-round Bulletproofs-style Inner-Product Argument and Pedersen bit-decomposition range proofs verifying confidential CBDC tranche bounds without revealing blinding factors.
3. **`primitives/orderbook`**: Cross-border `CBDC-USD-EUR` limit order book, microprice & order-flow imbalance (OFI), Kyle's $\lambda$ price-impact regression, and Almgren-Chriss optimal execution trajectory.
4. **`primitives/reedsolomon`**: Systematic $\text{GF}(2^8)$ Reed-Solomon erasure & burst-error correction (Berlekamp-Massey + Chien search + Forney algorithm) recovering corrupted RTGS archival state roots.
5. **`primitives/bft`**: Multi-central-bank mBridge HotStuff/PBFT 3-phase consensus (`Prepare` / `Commit` Quorum Certificates) across 4 sovereign central bank validators.
6. **`primitives/payment`**: Penny-exact integer-minor-unit seigniorage dividend allocation (`Largest-Remainder` allocation with zero cent loss).
7. **`primitives/router` + `primitives/view`**: Live HTML dashboard (`/`) and JSON telemetry API (`/api/v1/cbdc/report`, `/healthz`).

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
