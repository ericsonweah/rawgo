# `github.com/ericsonweah/rawgo/primitives/ldpc` (`v0.2.0`)

Standalone zero-dependency Go primitive implementing **Robert Gallager's (1962) Low-Density Parity-Check (`LDPC`) Codes**, **Quasi-Cyclic Protograph LDPC (`QCLDPCCodec`)**, $\mathrm{GF}(2)$ Systematic Generator Synthesis, Tanner Bipartite Graph Girth Auditing, and **Turbo-Decoding Message Passing (`TDMP` / Horizontal Row-Layered)** Normalized Min-Sum & Sum-Product LLR Belief Propagation.

## Highlights

- **Quasi-Cyclic Protograph LDPC (`NewQCLDPCCodec`, `NewStandardQCLDPCCodec`)** (`v0.2.0`):
  - Lifts $M_b \times N_b$ protograph shift matrices with $Z \times Z$ circulant permutation blocks (`shift < 0` $\implies \mathbf{0}_{Z \times Z}$, `shift >= 0` $\implies I_Z^{(\text{shift} \bmod Z)}$).
  - Built-in cycle-4-free (`TannerGirth >= 6`) dual-diagonal IEEE 802.11n / 5G-style standard presets at rates **`"1/2"`** ($12 \times 24$), **`"2/3"`** ($8 \times 24$), and **`"3/4"`** ($6 \times 24$) with bit-packed $\mathrm{GF}(2)$ systematic encoding (`Encode`, `EncodeInts`).
- **Turbo-Decoding Message Passing (`DecodeLayeredMinSum` & `DecodeSumProduct`)** (`v0.2.0`):
  - Horizontal row-layered belief propagation updating posterior LLRs in-place across mutually column-disjoint $Z$-check circulant layers with early zero-syndrome termination ($H \hat{c}^\top \equiv 0 \pmod 2$), converging in $\sim 2\times$ fewer iterations than flooding schedules (`DecodeFloodingMinSum`).
- **Column-Preserving $\mathrm{GF}(2)$ Systematic Generator (`SynthesizeSystematicGenerator`, `Decode`)**:
  - Row-reduces arbitrary binary parity-check matrices $H \in \mathrm{GF}(2)^{m \times n}$ to synthesize $G \in \mathrm{GF}(2)^{k \times n}$ ($k = n - \operatorname{rank}_2(H)$) with $G H^\top \equiv 0 \pmod 2$, exact Tanner girth BFS (`ComputeTannerGirth`), and exhaustive $2^k$ Maximum-Likelihood coset cross-verification.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 ./...
GOWORK=off GOPROXY=off CGO_ENABLED=1 go test -race -count=1 ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -run=^$ -bench=. -benchmem -benchtime=50ms -count=3 ./...
```
