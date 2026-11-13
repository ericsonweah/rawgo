# `github.com/ericsonweah/rawgo/primitives/fountain`

Zero-dependency Algebraic Coding & Rateless Fountain Codes engine:
- **Robust Soliton Distribution**: Exact Luby Ideal + Robust spike $\tau(d)$ distribution for $K$ source blocks.
- **Luby Transform (`LT`) Rateless Fountain Codec**: Unlimited droplet generation (`LTEncoder`) and hybrid Iterative Belief-Propagation Peeling + $\text{GF}(2)$ Gaussian Elimination decoder (`LTDecoder`) over arbitrary packet-erasure channels.
- **Algebraic Syndrome & $\text{GF}(2)[x]$ Polynomial Engine**: Systematic Hamming(7,4) single-bit error correction with syndrome extraction and $\text{GF}(2)[x]$ polynomial long division.
