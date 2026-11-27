# Sovereign Planetary Mesh & Zero-Trust Gossip Overlay, Markov Ergodic Kemeny Mixing, Propp-Wilson CFTP & Kolmogorov NCD WAF

`examples/sovereign-planetary-gossip` is a zero-third-party-dependency flagship application uniting **7 standalone RawGo primitives** (`primitives/ergodic`, `primitives/gossip`, `primitives/kolmogorov`, `primitives/waf`, `primitives/matching`, `primitives/router`, `primitives/view`).

## Capabilities Demonstrated
1. **Markov Chain Ergodic Theory & Kemeny-Snell Fundamental Matrix (`primitives/ergodic` + `primitives/gossip`)**: Computes the stationary distribution $\pi$, Fundamental Matrix $Z = (I - P + \mathbf{1}\pi^T)^{-1}$, Mean First-Passage Times $M_{ij}$, Kemeny's constant $K(P)$, entropy rate, and Total-Variation mixing time (`AnalyzeMarkovChainErgodicity`, `AnalyzeGossipErgodicMixingAndKemeny`), plus Propp-Wilson exact Coupling-from-the-Past (`SampleCouplingFromThePast`).
2. **Kolmogorov LZ76 Complexity & Cilibrasi-Vitányi NCD WAF Gate (`primitives/kolmogorov` + `primitives/waf`)**: Computes Lempel-Ziv phrase complexity (`ComputeLZ76Complexity`), Normalized Compression Distance (`ComputeNormalizedCompressionDistance`), and parameter-free polymorphic exploit quarantine (`ScorePayloadKolmogorovNCDAnomaly`).
3. **Edmonds' Blossom Relay Pairing (`primitives/matching`)**: Pairs 6 planetary PoPs into bilateral gossip tunnels (`SolveEdmondsBlossomMatching`).

## Verification
```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
