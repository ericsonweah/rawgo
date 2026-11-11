# Sovereign Zero-Day Polymorphic Threat & Encrypted Traffic Intelligence Center, Kolmogorov LZ76/NCD Clustering, MDL Baseline & Chordal Attack-Graph Isolation

`examples/sovereign-kolmogorov-threat` is a zero-third-party-dependency flagship application uniting **8 standalone RawGo primitives** (`primitives/kolmogorov`, `primitives/waf`, `primitives/chordal`, `primitives/kalmansmooth`, `primitives/tsdb`, `primitives/ergodic`, `primitives/router`, `primitives/view`).

## Capabilities Demonstrated
1. **Algorithmic Information Theory: LZ76 Complexity, Cilibrasi-Vitányi NCD & Rissanen MDL (`primitives/kolmogorov` + `primitives/waf`)**: Distinguishes repetitive benign API traffic from high-entropy shellcode (`ComputeLZ76Complexity`), clusters mutated malware variants (`ComputeNormalizedCompressionDistance`), identifies covert C2 beacon drift orders (`SelectPolynomialOrderMDL`), and quarantines polymorphic exploits (`ScorePayloadKolmogorovNCDAnomaly`).
2. **Chordal Clique-Tree Attack-Graph Separator Isolation (`primitives/chordal`)**: Extracts maximal privilege cliques and minimal separator cuts (`AnalyzeChordalGraph`) via Rose-Tarjan-Lueker LexBFS.
3. **RTS Telemetry Smoothing & Markov Kill-Chain MFPT (`primitives/kalmansmooth`, `primitives/tsdb`, `primitives/ergodic`)**: Denoises exfiltration volume trajectories (`RunRTSSmoother2D`, `SmoothTimeSeriesRTS1D`) and computes Mean First-Passage Times from initial compromise to crown-jewel exfiltration (`AnalyzeMarkovChainErgodicity`).

## Verification
```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
